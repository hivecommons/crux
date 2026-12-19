#!/usr/bin/env python3
"""Measure tmux history retention cost at N concurrent agent-style sessions.

Companion to docs/tmux-history-retention.md (#203). Creates sessions exactly
the way agent/manager_tmux.go does (empty config, private socket, global
history-limit set BEFORE new-session, alternate-screen off, 500x50), fills
every pane past the configured history-limit with a TUI-shaped synthetic
workload (wide lines, 1200-column soft wraps, Unicode, ANSI colour, an
alternate-screen episode, bracketed paste), and records per-setting:

  * tmux server PSS/RSS (Linux /proc smaps_rollup) idle, after the burst with
    history fully populated, and with attached clients; cgroup memory.current
  * idle and active CPU of the tmux servers
  * p50/p95 session startup, full-log capture (-S -<limit>) and watchdog
    capture (-S -2000) latency
  * capture fidelity: joined wraps, intact Unicode, colour text, inline
    alternate-screen content, bracketed-paste markers, retained-line count,
    Pluk pipe-pane line counts and bytes streamed to attached clients

Linux only (PSS and cgroup v2). Run it in a container, never on a host with
live agents: it starts private tmux servers under its own TMUX_TMPDIR.

  python3 scripts/tmux-history-bench.py --limit 10000 --layout separate
  python3 scripts/tmux-history-bench.py --limit 50000 --layout shared --json out.json

--worker is the pane command the harness launches inside each session.
"""

import argparse
import fcntl
import json
import os
import shutil
import statistics
import struct
import subprocess
import sys
import tempfile
import termios
import threading
import time

PANE_COLS = 500
PANE_ROWS = 50
WATCHDOG_LINES = 2000  # agent/manager.go tmuxCaptureLines
WRAP_WIDTH = 1200  # > 2 * PANE_COLS, joins back to one line with -J
# history-limit counts grid rows, not logical lines: one line in 50 wraps to
# three rows, so 50 logical lines occupy 52 rows.
ROWS_PER_50_LINES = 52
UNICODE_TEXT = "日本語テキスト ünïcödé ✓ 🚀"
PASTE_TEXT = "PASTED-ÄÖÜ-€-end"
IDLE_SAMPLE_S = 3.0
ACTIVE_SAMPLE_S = 5.0
CAPTURE_REPEATS = 3
CGROUP_MEM = "/sys/fs/cgroup/memory.current"


# ---------------------------------------------------------------- worker

def worker(args):
    out = open(sys.stdout.fileno(), "w", encoding="utf-8", buffering=1, closefd=False)
    while not os.path.exists(args.start_file):
        time.sleep(0.05)
    half = args.lines // 2
    for n in range(args.lines):
        if n == half:
            # TUI redraw: enter alt screen, clear, draw at a cursor position,
            # leave. Agent sessions run alternate-screen off, so this lands
            # inline in history.
            out.write("\x1b[?1049h\x1b[2J\x1b[H")
            out.write("ALT-SCREEN-CONTENT-TOP\n")
            out.write("\x1b[10;5HALT-SCREEN-CELL\x1b[?1049l\n")
        if n % 100 == 0:
            out.write(f"\x1b[31mCOLOR-{n:06d}\x1b[0m {'c' * 80}\n")
        elif n % 50 == 7:
            out.write(f"WRAP-{n:06d}-{'a' * WRAP_WIDTH}\n")
        elif n % 10 == 3:
            out.write(f"UNI-{n:06d} {UNICODE_TEXT}\n")
        else:
            out.write(f"line-{n:06d} {'x' * 80}\n")
        if n % 1000 == 999:
            time.sleep(0.001)
    out.write("\x1b[?2004hPASTE-READY\n")
    out.flush()
    open(args.ready_file, "w").close()
    line = sys.stdin.buffer.readline()
    out.write("PASTE-GOT:" + repr(line.decode("utf-8", "replace")) + "\n")
    out.write("\x1b[?2004l")
    out.write("DONE\n")
    out.flush()
    open(args.done_file, "w").close()
    time.sleep(3600)


# -------------------------------------------------------------- sampling

def read_pss_rss(pid):
    pss = rss = 0
    try:
        with open(f"/proc/{pid}/smaps_rollup") as f:
            for ln in f:
                if ln.startswith("Pss:"):
                    pss = int(ln.split()[1]) * 1024
                elif ln.startswith("Rss:"):
                    rss = int(ln.split()[1]) * 1024
    except OSError:
        pass
    return pss, rss


def read_cpu_ticks(pid):
    try:
        with open(f"/proc/{pid}/stat") as f:
            fields = f.read().rsplit(")", 1)[1].split()
        return int(fields[11]) + int(fields[12])
    except OSError:
        return 0


def cgroup_mem():
    try:
        with open(CGROUP_MEM) as f:
            return int(f.read())
    except OSError:
        return 0


def mem_sum(pids):
    pss = rss = 0
    for p in pids:
        a, b = read_pss_rss(p)
        pss += a
        rss += b
    return pss, rss


def mib(b):
    return round(b / (1024 * 1024), 3)


def pct(values, p):
    if not values:
        return 0.0
    s = sorted(values)
    k = (len(s) - 1) * p
    lo, hi = int(k), min(int(k) + 1, len(s) - 1)
    return s[lo] + (s[hi] - s[lo]) * (k - lo)


def p50p95(values, scale=1000.0):
    return {"p50": round(pct(values, 0.5) * scale, 2), "p95": round(pct(values, 0.95) * scale, 2)}


# --------------------------------------------------------------- harness

class Bench:
    def __init__(self, args):
        self.args = args
        self.root = tempfile.mkdtemp(prefix="tmux-hist-bench-")
        os.chmod(self.root, 0o700)
        self.tmux_tmp = os.path.join(self.root, "tmux")
        os.makedirs(self.tmux_tmp)
        self.pluk_dir = os.path.join(self.root, "pluk")
        os.makedirs(self.pluk_dir)
        self.start_file = os.path.join(self.root, "start")
        self.env = {k: v for k, v in os.environ.items() if k not in ("TMUX", "TMUX_PANE")}
        self.env.update({"TMUX_TMPDIR": self.tmux_tmp, "LANG": "C.UTF-8", "LC_ALL": "C.UTF-8",
                         "PYTHONIOENCODING": "utf-8", "TERM": "xterm-256color"})
        self.sockets = []
        self.clients = []
        self.client_bytes = {}

    def socket(self, i):
        if self.args.layout == "shared":
            return os.path.join(self.tmux_tmp, "shared.sock")
        return os.path.join(self.tmux_tmp, f"s{i:02d}.sock")

    def tmux(self, sock, *cmd, capture=False, check=True):
        argv = ["tmux", "-f", "/dev/null", "-S", sock, *cmd]
        if capture:
            return subprocess.run(argv, env=self.env, check=check, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL).stdout
        subprocess.run(argv, env=self.env, check=check, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        return b""

    def server_pids(self):
        pids = set()
        for sock in self.sockets:
            try:
                out = self.tmux(sock, "display-message", "-p", "#{pid}", capture=True)
                pids.add(int(out.strip()))
            except (subprocess.CalledProcessError, ValueError):
                pass
        return sorted(pids)

    def worker_pids(self):
        pids = []
        for sock in self.sockets:
            try:
                out = self.tmux(sock, "list-panes", "-a", "-F", "#{pane_pid}", capture=True)
                pids += [int(x) for x in out.split()]
            except (subprocess.CalledProcessError, ValueError):
                pass
        return pids

    def sample(self, label, seconds, extra_pids=()):
        servers = self.server_pids()
        t0 = time.monotonic()
        c0 = sum(read_cpu_ticks(p) for p in servers)
        time.sleep(seconds)
        c1 = sum(read_cpu_ticks(p) for p in servers)
        dt = time.monotonic() - t0
        hz = os.sysconf("SC_CLK_TCK")
        cpu_pct = (c1 - c0) / hz / dt * 100.0
        pss, rss = mem_sum(servers)
        wpss, _ = mem_sum(self.worker_pids())
        cpss, _ = mem_sum(extra_pids)
        n = self.args.sessions
        return {
            "label": label,
            "servers": len(servers),
            "tmux_pss_mib": mib(pss), "tmux_rss_mib": mib(rss),
            "tmux_pss_per_session_mib": mib(pss / n), "tmux_rss_per_session_mib": mib(rss / n),
            "worker_pss_mib": mib(wpss), "client_pss_mib": mib(cpss),
            "cgroup_mib": mib(cgroup_mem()),
            "tmux_cpu_pct": round(cpu_pct, 2),
        }

    # -- phases

    def start_sessions(self):
        lat = []
        worker_lines = self.args.limit + self.args.overfill
        for i in range(self.args.sessions):
            sock = self.socket(i)
            name = f"agent{i:02d}"
            cmd = (f"{sys.executable} {os.path.abspath(__file__)} --worker --lines {worker_lines} "
                   f"--start-file {self.start_file} --ready-file {self.root}/ready-{i} --done-file {self.root}/done-{i}")
            t0 = time.monotonic()
            self.tmux(sock,
                      "set-option", "-g", "history-limit", str(self.args.limit), ";",
                      "set-window-option", "-g", "alternate-screen", "off", ";",
                      "new-session", "-d", "-s", name, "-x", str(PANE_COLS), "-y", str(PANE_ROWS), cmd)
            self.tmux(sock, "display-message", "-p", "-t", name, "#{pid}", capture=True)
            lat.append(time.monotonic() - t0)
            if sock not in self.sockets:
                self.sockets.append(sock)
            if self.args.pluk:
                log = os.path.join(self.pluk_dir, f"{name}.log")
                self.tmux(sock, "pipe-pane", "-t", name, "-o", f"cat >> {log}")
        return lat

    def attach_clients(self):
        for i in range(min(self.args.clients, self.args.sessions)):
            master, slave = os.openpty()
            fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", PANE_ROWS, PANE_COLS, 0, 0))
            proc = subprocess.Popen(["tmux", "-f", "/dev/null", "-S", self.socket(i), "attach", "-t", f"agent{i:02d}"],
                                    env=self.env, stdin=slave, stdout=slave, stderr=slave, start_new_session=True)
            os.close(slave)
            self.client_bytes[i] = 0

            def drain(fd=master, idx=i):
                while True:
                    try:
                        chunk = os.read(fd, 65536)
                    except OSError:
                        return
                    if not chunk:
                        return
                    self.client_bytes[idx] += len(chunk)
            threading.Thread(target=drain, daemon=True).start()
            self.clients.append((proc, master))
        time.sleep(1.0)
        return [p.pid for p, _ in self.clients]

    def wait_files(self, prefix, timeout):
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            if all(os.path.exists(f"{self.root}/{prefix}-{i}") for i in range(self.args.sessions)):
                return True
            time.sleep(0.2)
        return False

    def paste_all(self):
        paste = os.path.join(self.root, "paste.txt")
        with open(paste, "w", encoding="utf-8") as f:
            f.write(PASTE_TEXT + "\n")
        for i in range(self.args.sessions):
            name = f"agent{i:02d}"
            # The worker enables bracketed paste right before PASTE-READY;
            # wait until tmux's parser has drawn it so the paste is bracketed.
            deadline = time.monotonic() + 30
            while time.monotonic() < deadline:
                if b"PASTE-READY" in self.tmux(self.socket(i), "capture-pane", "-p", "-t", name, capture=True):
                    break
                time.sleep(0.05)
            self.tmux(self.socket(i), "load-buffer", "-b", f"p{i}", paste, ";",
                      "paste-buffer", "-p", "-r", "-d", "-b", f"p{i}", "-t", name)

    def capture(self, i, lines):
        name = f"agent{i:02d}"
        t0 = time.monotonic()
        out = self.tmux(self.socket(i), "capture-pane", "-p", "-J", "-t", name, "-S", f"-{lines}", "-E", "-", capture=True)
        return time.monotonic() - t0, out

    def fidelity(self, i, text, worker_lines):
        lines = text.decode("utf-8", "replace").split("\n")
        while lines and lines[-1] == "":
            lines.pop()
        limit = self.args.limit
        wraps = [ln for ln in lines if ln.startswith("WRAP-")]
        unis = [ln for ln in lines if ln.startswith("UNI-")]
        colors = [ln for ln in lines if ln.startswith("COLOR-")]
        pastes = [ln for ln in lines if "PASTE-GOT:" in ln]
        body = [ln for ln in lines if ln.startswith("line-")]
        first_idx = int(body[0].split()[0][5:]) if body else -1
        # tmux frees 10% of history each time the limit is reached
        # (grid.c grid_collect_history), so between 90% and 100% of
        # history-limit rows are retained; the ALT episode's \e[2J also
        # drops up to PANE_ROWS lines.
        expected_first = max(0, worker_lines - limit * 50 // ROWS_PER_50_LINES)
        slack = limit // 10 * 50 // ROWS_PER_50_LINES + PANE_ROWS + 10
        checks = {
            "done_last": bool(lines) and lines[-1] == "DONE",
            "retained_lines": len(lines),
            "retained_within_limit": len(lines) <= limit + PANE_ROWS,
            "first_line_index": first_idx,
            "first_line_index_ok": expected_first - PANE_ROWS - 10 <= first_idx <= expected_first + slack,
            "wraps_joined": bool(wraps) and all(len(ln) == len("WRAP-000000-") + WRAP_WIDTH for ln in wraps),
            "unicode_intact": bool(unis) and all(ln.endswith(UNICODE_TEXT) for ln in unis),
            "colour_text_no_escapes": bool(colors) and not any("\x1b" in ln for ln in colors),
            "alt_screen_inline": any("ALT-SCREEN-CONTENT-TOP" in ln for ln in lines) and any("ALT-SCREEN-CELL" in ln for ln in lines),
            "bracketed_paste_markers": bool(pastes) and "\\x1b[200~" in pastes[-1] and PASTE_TEXT in pastes[-1],
        }
        checks["ok"] = all(v for k, v in checks.items() if k.endswith(("_ok", "joined", "intact", "escapes", "inline", "markers", "done_last", "within_limit")))
        return checks

    def watchdog_window(self, i):
        dt, out = self.capture(i, WATCHDOG_LINES)
        lines = [ln for ln in out.decode("utf-8", "replace").split("\n") if ln]
        return dt, {"lines": len(lines), "has_done": bool(lines) and lines[-1] == "DONE",
                    "has_paste": any("PASTE-GOT:" in ln for ln in lines)}

    def run(self):
        a = self.args
        worker_lines = a.limit + a.overfill
        result = {"limit": a.limit, "layout": a.layout, "sessions": a.sessions, "clients": a.clients,
                  "pluk": a.pluk, "worker_lines": worker_lines, "tmux_version": subprocess.run(
                      ["tmux", "-V"], stdout=subprocess.PIPE, text=True).stdout.strip(),
                  "cgroup_baseline_mib": mib(cgroup_mem()), "samples": []}
        try:
            start_lat = self.start_sessions()
            result["startup_ms"] = p50p95(start_lat)
            result["samples"].append(self.sample("idle-empty", IDLE_SAMPLE_S))
            client_pids = self.attach_clients() if a.clients else []
            if client_pids:
                result["samples"].append(self.sample("idle-empty-clients", IDLE_SAMPLE_S, client_pids))
            open(self.start_file, "w").close()
            t_burst = time.monotonic()
            result["samples"].append(self.sample("active-burst", ACTIVE_SAMPLE_S, client_pids))
            if not self.wait_files("ready", a.timeout):
                raise RuntimeError("workers did not reach PASTE-READY in time")
            self.paste_all()
            if not self.wait_files("done", 60):
                raise RuntimeError("workers did not finish after paste")
            result["burst_s"] = round(time.monotonic() - t_burst, 2)
            time.sleep(2.0)
            result["samples"].append(self.sample("populated-idle", IDLE_SAMPLE_S, client_pids))

            full_lat, wd_lat, fid, wd = [], [], [], []
            full_bytes = 0
            for i in range(a.sessions):
                for r in range(CAPTURE_REPEATS):
                    dt, out = self.capture(i, a.limit)
                    full_lat.append(dt)
                    if r == 0:
                        full_bytes += len(out)
                        fid.append(self.fidelity(i, out, worker_lines))
                    dt, w = self.watchdog_window(i)
                    wd_lat.append(dt)
                    if r == 0:
                        wd.append(w)
            result["full_capture_ms"] = p50p95(full_lat)
            result["full_capture_mib_total"] = mib(full_bytes)
            result["watchdog_capture_ms"] = p50p95(wd_lat)
            result["fidelity_ok"] = sum(1 for f in fid if f["ok"])
            result["fidelity_failures"] = [f for f in fid if not f["ok"]][:3]
            result["retained_lines"] = p50p95([f["retained_lines"] for f in fid], 1.0)
            result["watchdog_ok"] = sum(1 for w in wd if w["has_done"] and w["has_paste"] and w["lines"] >= WATCHDOG_LINES - PANE_ROWS)
            result["samples"].append(self.sample("populated-after-capture", IDLE_SAMPLE_S, client_pids))
            if a.pluk:
                counts = []
                for i in range(a.sessions):
                    with open(os.path.join(self.pluk_dir, f"agent{i:02d}.log"), "rb") as f:
                        counts.append(sum(1 for _ in f))
                result["pluk_lines"] = {"min": min(counts), "max": max(counts), "expected_min": worker_lines}
            if client_pids:
                result["client_bytes"] = {"min": min(self.client_bytes.values()), "max": max(self.client_bytes.values())}
        finally:
            self.cleanup()
        return result

    def cleanup(self):
        for proc, master in self.clients:
            proc.kill()
            try:
                os.close(master)
            except OSError:
                pass
        for sock in self.sockets:
            self.tmux(sock, "kill-server", check=False)
        shutil.rmtree(self.root, ignore_errors=True)


def summarize(r):
    s = {x["label"]: x for x in r["samples"]}
    pop = s.get("populated-idle", {})
    idle = s.get("idle-empty", {})
    act = s.get("active-burst", {})
    print(f"\n== history-limit {r['limit']} / {r['layout']} / {r['sessions']} sessions / tmux {r['tmux_version']}")
    print(f"startup ms p50/p95          {r['startup_ms']['p50']} / {r['startup_ms']['p95']}")
    print(f"idle empty   tmux PSS MiB   {idle.get('tmux_pss_mib')}  ({idle.get('tmux_pss_per_session_mib')}/session)  RSS {idle.get('tmux_rss_mib')}  cpu% {idle.get('tmux_cpu_pct')}")
    print(f"active burst tmux cpu%      {act.get('tmux_cpu_pct')}  burst {r.get('burst_s')}s")
    print(f"populated    tmux PSS MiB   {pop.get('tmux_pss_mib')}  ({pop.get('tmux_pss_per_session_mib')}/session)  RSS {pop.get('tmux_rss_mib')}  cgroup {pop.get('cgroup_mib')} (baseline {r['cgroup_baseline_mib']})")
    print(f"full capture ms p50/p95     {r['full_capture_ms']['p50']} / {r['full_capture_ms']['p95']}   watchdog {r['watchdog_capture_ms']['p50']} / {r['watchdog_capture_ms']['p95']}")
    print(f"retained lines p50          {r['retained_lines']['p50']}  fidelity ok {r['fidelity_ok']}/{r['sessions']}  watchdog ok {r['watchdog_ok']}/{r['sessions']}")
    if "pluk_lines" in r:
        print(f"pluk lines min/max          {r['pluk_lines']['min']} / {r['pluk_lines']['max']} (>= {r['pluk_lines']['expected_min']})")
    if "client_bytes" in r:
        print(f"client bytes min/max        {r['client_bytes']['min']} / {r['client_bytes']['max']}")
    cl = s.get("idle-empty-clients")
    if cl:
        print(f"with {r['clients']} clients  tmux PSS MiB   {cl.get('tmux_pss_mib')}  client PSS {cl.get('client_pss_mib')}  cgroup {cl.get('cgroup_mib')}")
    if r["fidelity_failures"]:
        print("fidelity failures (first 3):", json.dumps(r["fidelity_failures"], ensure_ascii=False))
    print("JSON:", json.dumps(r, ensure_ascii=False))


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--worker", action="store_true", help=argparse.SUPPRESS)
    ap.add_argument("--lines", type=int, help=argparse.SUPPRESS)
    ap.add_argument("--start-file", help=argparse.SUPPRESS)
    ap.add_argument("--ready-file", help=argparse.SUPPRESS)
    ap.add_argument("--done-file", help=argparse.SUPPRESS)
    ap.add_argument("--limit", type=int, default=50000, help="history-limit to create sessions with")
    ap.add_argument("--layout", choices=("shared", "separate"), default="separate",
                    help="one server for all sessions, or one private socket per session (per-UID model)")
    ap.add_argument("--sessions", type=int, default=50)
    ap.add_argument("--clients", type=int, default=10, help="sessions that also get an attached 500x50 client")
    ap.add_argument("--overfill", type=int, default=5000, help="lines emitted beyond the history-limit")
    ap.add_argument("--no-pluk", dest="pluk", action="store_false", help="skip the pipe-pane transcript")
    ap.add_argument("--timeout", type=int, default=900)
    ap.add_argument("--json", help="append the run result as one JSON line to this file")
    args = ap.parse_args()
    if args.worker:
        worker(args)
        return
    if not os.path.exists("/proc/self/smaps_rollup"):
        sys.exit("needs Linux /proc smaps_rollup; run inside a container")
    result = Bench(args).run()
    summarize(result)
    if args.json:
        with open(args.json, "a") as f:
            f.write(json.dumps(result, ensure_ascii=False) + "\n")


if __name__ == "__main__":
    main()
