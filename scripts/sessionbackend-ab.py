#!/usr/bin/env python3
"""A/B the session backends: tmux vs the libghostty-vt pilot supervisor.

Companion to docs/tmux-vs-libghostty-ab.md (#216). Measures, per backend and
per session count N (default 1, 20, 50 — the hive-lite host scale from #202
observed 67 concurrent sessions):

  * memory of the process that owns the sessions — tmux server PSS/RSS
    (Linux /proc smaps_rollup) for the tmux arm, supervisor PSS/RSS for the
    libghostty arm — idle and after a TUI-shaped burst, so the marginal
    cost per session falls out of consecutive N points
  * session startup latency and capture latency (p50/p95), capture taken
    the way agent/sessionbackend takes it (tmux: capture-pane -p -J -S
    -5000; supervisor: the HTTP capture route)
  * capture fidelity on the synthetic workload (joined wraps, intact
    Unicode, plain-text colour lines, inline alt-screen, bracketed-paste
    echo, DONE as the last line)
  * failure modes: restart survival (tmux sessions survive the death of
    the driving process because the server is a peer; the libghostty PTY
    master dies with its supervisor — the documented gap) and orphan
    reaping after the owning process is killed

The tmux arm mirrors agent/sessionbackend/tmux.go exactly: private socket
(-L, own TMUX_TMPDIR), server-wide options ahead of new-session
(remain-on-exit on, history-limit 50000, update-environment emptied), a
scrubbed allowlist client env, argv run directly (no shell). The
libghostty arm drives the pilot supervisor's HTTP API
(docs/libghostty-pilot.md: spawn / capture / send / wait-idle / kill /
list / metrics); it never needs the -tags libghostty build on the
measuring host.

Linux only (PSS via /proc). Run the tmux arm in a container, never on a
host with live agents: it starts a private tmux server under its own
TMUX_TMPDIR. Only pass --supervisor-cmd (a supervisor this harness may
kill -9) on an isolated pilot lane; with --supervisor-url alone the
crash test is skipped so a shared lane is never killed.

  python3 scripts/sessionbackend-ab.py --backend tmux --ns 1,20,50 --json tmux.json
  python3 scripts/sessionbackend-ab.py --backend libghostty --supervisor-cmd ./ghostty-supervisor \
      --supervisor-url http://127.0.0.1:8123 --ns 1,20,50 --json libghostty.json
  python3 scripts/sessionbackend-ab.py --backend tmux --worker-command 'pi --model x' --ns 20

--worker-command replaces the synthetic worker with a real agent CLI
(claude/pi/codex/omp); marker-based fidelity checks are skipped for it
because a real CLI emits no DONE/PASTE-READY markers.
"""

import argparse
import json
import os
import shlex
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

PANE_COLS = 120   # agent/sessionbackend SpawnOptions defaults
PANE_ROWS = 40
HISTORY_LIMIT = 50000  # agent/sessionbackend/tmux.go Spawn
CAPTURE_WINDOW = 5000  # agent/sessionbackend/tmux.go Capture
WRAP_WIDTH = 360  # 3 * PANE_COLS, joins back to one line with -J
UNICODE_TEXT = "日本語テキスト ünïcödé ✓ 🚀"
PASTE_TEXT = "PASTED-ÄÖÜ-€-end"
IDLE_SAMPLE_S = 3.0
ACTIVE_SAMPLE_S = 5.0
CAPTURE_REPEATS = 3
REAP_TIMEOUT_S = 10.0

# Env allowlist mirrored from agent/sessionbackend/sessionbackend.go
# (envAllow + TERM); TMUX_TMPDIR rides along like tmuxClientEnv does.
ENV_ALLOW = ("PATH", "HOME", "USER", "LANG", "TERM", "SHELL", "TMUX_TMPDIR")


# ---------------------------------------------------------------- worker

def worker(args):
    out = open(sys.stdout.fileno(), "w", encoding="utf-8", buffering=1, closefd=False)
    with open(args.pid_file, "w") as f:
        f.write(str(os.getpid()))
    while not os.path.exists(args.start_file):
        time.sleep(0.05)
    half = args.lines // 2
    for n in range(args.lines):
        if n == half:
            # TUI redraw inside the stream, as an alt-screen-agnostic TUI
            # leaves it when alternate-screen is left to the application.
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


def pid_alive(pid):
    return pid > 0 and os.path.exists(f"/proc/{pid}")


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


def sample_proc(pid, seconds, label):
    t0 = time.monotonic()
    c0 = read_cpu_ticks(pid)
    time.sleep(seconds)
    c1 = read_cpu_ticks(pid)
    dt = time.monotonic() - t0
    hz = os.sysconf("SC_CLK_TCK")
    pss, rss = read_pss_rss(pid)
    return {"label": label, "owner_pss_mib": mib(pss), "owner_rss_mib": mib(rss),
            "owner_cpu_pct": round((c1 - c0) / hz / dt * 100.0, 2)}


# ------------------------------------------------------------- tmux arm

class TmuxArm:
    """Drives sessions the way agent/sessionbackend/tmux.go does."""

    name = "tmux"

    def __init__(self, args):
        self.args = args
        self.root = tempfile.mkdtemp(prefix="crux-sb-ab-")
        os.chmod(self.root, 0o700)
        self.tmux_tmp = os.path.join(self.root, "tmux")
        os.makedirs(self.tmux_tmp)
        self.socket = f"crux-sb-ab-{os.getpid()}"
        env = {k: v for k, v in os.environ.items() if k in ENV_ALLOW}
        env.update({"TMUX_TMPDIR": self.tmux_tmp, "LANG": os.environ.get("LANG", "C.UTF-8"),
                    "TERM": "xterm-256color"})
        self.env = env
        self.sessions = []

    def tmux(self, *cmd, capture=False, check=True):
        argv = ["tmux", "-L", self.socket, *cmd]
        if capture:
            return subprocess.run(argv, env=self.env, check=check,
                                  stdout=subprocess.PIPE, stderr=subprocess.DEVNULL).stdout
        subprocess.run(argv, env=self.env, check=check,
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        return b""

    def owner_pid(self):
        return int(self.tmux("display-message", "-p", "#{pid}", capture=True).strip())

    def spawn(self, sid, argv, env_extra):
        # Server-wide options ahead of new-session, scrubbed env, argv run
        # directly: the exact Spawn shape of agent/sessionbackend/tmux.go.
        args = ["set-option", "-g", "remain-on-exit", "on", ";",
                "set-option", "-g", "history-limit", str(self.args.history_limit), ";",
                "set-option", "-g", "update-environment", "", ";",
                "new-session", "-d", "-s", sid,
                "-x", str(PANE_COLS), "-y", str(PANE_ROWS)]
        for kv in env_extra:
            args += ["-e", kv]
        args += ["--", *argv]
        self.tmux(*args)
        self.sessions.append(sid)

    def capture(self, sid):
        t0 = time.monotonic()
        out = self.tmux("capture-pane", "-t", sid, "-p", "-J", "-S", f"-{self.args.capture_window}",
                        capture=True)
        return time.monotonic() - t0, out.decode("utf-8", "replace")

    def send(self, sid, path):
        buf = "ab-" + sid
        self.tmux("load-buffer", "-b", buf, path, ";",
                  "paste-buffer", "-b", buf, "-t", sid, "-p", "-d")

    def list_sessions(self):
        try:
            out = self.tmux("list-sessions", "-F", "#{session_name}", capture=True, check=False)
        except subprocess.CalledProcessError:
            return []
        return [ln for ln in out.decode().split("\n") if ln]

    def driver_child(self):
        """A stand-in supervisor: a client process capturing in a loop.

        Killing it models the host supervisor dying; the tmux server is a
        peer process, so sessions must survive. Returns (proc, pid_file).
        """
        pid_file = os.path.join(self.root, "driver.pid")
        cmd = [sys.executable, os.path.abspath(__file__), "--driver-child",
               "--socket-name", self.socket, "--tmux-tmpdir", self.tmux_tmp,
               "--pid-file", pid_file, "--", *self.sessions]
        proc = subprocess.Popen(cmd, env=self.env, start_new_session=True,
                                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        deadline = time.monotonic() + 10
        while not os.path.exists(pid_file) and time.monotonic() < deadline:
            time.sleep(0.05)
        return proc, pid_file

    def crash_test(self):
        before = self.owner_pid()
        proc, pid_file = self.driver_child()
        driver_pid = 0
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline:
            try:
                with open(pid_file) as f:
                    driver_pid = int(f.read())
                break
            except (OSError, ValueError):
                time.sleep(0.05)
        if driver_pid <= 0:
            raise RuntimeError("driver child did not report a pid")
        time.sleep(1.0)
        os.kill(driver_pid, signal.SIGKILL)
        proc.wait()
        time.sleep(0.5)
        after = self.owner_pid()
        alive = self.list_sessions()
        result = {
            "driver_killed": True,
            "sessions_before": len(self.sessions),
            "sessions_alive_after_driver_death": len(alive),
            "sessions_survive_driver_death": alive == self.sessions,
            "server_pid_stable": before == after,
        }
        # kill-server must reap every worker: no orphans.
        self.tmux("kill-server", check=False)
        result["orphans"] = self.wait_reaped()
        return result

    def wait_reaped(self):
        pids = self.worker_pids()
        deadline = time.monotonic() + REAP_TIMEOUT_S
        while time.monotonic() < deadline:
            if not any(pid_alive(p) for p in pids):
                return 0
            time.sleep(0.2)
        return sum(1 for p in pids if pid_alive(p))

    def worker_pids(self):
        pids = []
        for f in os.listdir(self.root):
            if f.startswith("pid-"):
                with open(os.path.join(self.root, f)) as fh:
                    pids.append(int(fh.read()))
        return pids

    def cleanup(self):
        self.tmux("kill-server", check=False)
        shutil.rmtree(self.root, ignore_errors=True)


# ------------------------------------------------------- libghostty arm

class LibghosttyArm:
    """Drives the pilot supervisor's HTTP API (docs/libghostty-pilot.md).

    The route map below matches the pilot lane; if the lane's routes move,
    adjust it here — the arm only needs these six operations.
    """

    name = "libghostty"

    def __init__(self, args):
        self.args = args
        self.root = tempfile.mkdtemp(prefix="crux-sb-ab-gh-")
        os.chmod(self.root, 0o700)
        self.url = args.supervisor_url.rstrip("/")
        self.proc = None
        self.sessions = []
        if args.supervisor_cmd:
            self.proc = subprocess.Popen(shlex.split(args.supervisor_cmd),
                                         start_new_session=True,
                                         stdout=subprocess.DEVNULL,
                                         stderr=subprocess.DEVNULL)
            self.wait_ready()

    def http(self, method, path, payload=None):
        data = json.dumps(payload).encode() if payload is not None else None
        req = urllib.request.Request(self.url + path, data=data, method=method,
                                     headers={"Content-Type": "application/json"})
        with urllib.request.urlopen(req, timeout=30) as resp:
            body = resp.read()
            return json.loads(body) if body else {}

    def wait_ready(self):
        deadline = time.monotonic() + self.args.supervisor_start_timeout
        while time.monotonic() < deadline:
            try:
                self.http("GET", "/metrics")
                return
            except (urllib.error.URLError, OSError, ValueError):
                time.sleep(0.2)
        raise RuntimeError(f"supervisor did not answer {self.url}/metrics in time")

    def owner_pid(self):
        if self.proc:
            return self.proc.pid
        m = self.http("GET", "/metrics")
        return int(m.get("pid", 0))

    def spawn(self, sid, argv, env_extra):
        self.http("POST", "/spawn", {"id": sid, "argv": argv, "cols": PANE_COLS,
                                     "rows": PANE_ROWS, "env": env_extra})
        self.sessions.append(sid)

    def capture(self, sid):
        t0 = time.monotonic()
        out = self.http("GET", f"/capture?id={sid}")
        return time.monotonic() - t0, str(out.get("text", ""))

    def send(self, sid, text):
        self.http("POST", "/send", {"id": sid, "text": text})

    def crash_test(self):
        if not self.proc or not pid_alive(self.proc.pid):
            return {"crash_test": "skipped: supervisor not owned by this harness "
                                  "(--supervisor-url only; a shared lane is never killed)"}
        pids = self.worker_pids()
        os.kill(self.proc.pid, signal.SIGKILL)
        self.proc.wait()
        # The documented restart-survival gap: the PTY master dies with the
        # supervisor, so sessions go with it — and no worker may orphan.
        deadline = time.monotonic() + REAP_TIMEOUT_S
        while time.monotonic() < deadline and any(pid_alive(p) for p in pids):
            time.sleep(0.2)
        orphans = sum(1 for p in pids if pid_alive(p))
        reachable = False
        try:
            self.http("GET", "/list")
            reachable = True
        except (urllib.error.URLError, OSError, ValueError):
            pass
        return {"supervisor_killed": True,
                "supervisor_reachable_after_kill": reachable,
                "sessions_before": len(self.sessions),
                "sessions_survive_supervisor_death": False,
                "expected_gap": "PTY master dies with the supervisor "
                                "(docs/libghostty-pilot.md: shared-supervisor + task retry); "
                                "recorded as the documented outcome, evidenced by the "
                                "unreachable supervisor and zero orphans",
                "orphans": orphans}

    def worker_pids(self):
        pids = []
        for f in os.listdir(self.root):
            if f.startswith("pid-"):
                with open(os.path.join(self.root, f)) as fh:
                    pids.append(int(fh.read()))
        return pids

    def cleanup(self):
        for sid in list(self.sessions):
            try:
                self.http("POST", "/kill", {"id": sid})
            except (urllib.error.URLError, OSError, ValueError):
                pass
        if self.proc and pid_alive(self.proc.pid):
            self.proc.terminate()
            try:
                self.proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                self.proc.kill()
        shutil.rmtree(self.root, ignore_errors=True)


def driver_child(args):
    """Loop captures against the private socket until killed."""
    env = {k: v for k, v in os.environ.items() if k in ENV_ALLOW}
    env["TMUX_TMPDIR"] = args.tmux_tmpdir
    env.setdefault("TERM", "xterm-256color")
    with open(args.pid_file, "w") as f:
        f.write(str(os.getpid()))
    sessions = args.sessions
    while True:
        for sid in sessions:
            subprocess.run(["tmux", "-L", args.socket_name, "capture-pane", "-t", sid,
                            "-p", "-J", "-S", f"-{CAPTURE_WINDOW}"],
                           env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        time.sleep(0.1)


# -------------------------------------------------------------- harness

def fidelity(text, synthetic):
    if not synthetic:
        lines = [ln for ln in text.split("\n") if ln]
        return {"synthetic": False, "capture_lines": len(lines), "capture_chars": len(text)}
    lines = text.split("\n")
    while lines and lines[-1] == "":
        lines.pop()
    wraps = [ln for ln in lines if ln.startswith("WRAP-")]
    unis = [ln for ln in lines if ln.startswith("UNI-")]
    colors = [ln for ln in lines if ln.startswith("COLOR-")]
    pastes = [ln for ln in lines if "PASTE-GOT:" in ln]
    checks = {
        "synthetic": True,
        "done_last": bool(lines) and lines[-1] == "DONE",
        "wraps_joined": bool(wraps) and all(len(ln) == len("WRAP-000000-") + WRAP_WIDTH for ln in wraps),
        "unicode_intact": bool(unis) and all(ln.endswith(UNICODE_TEXT) for ln in unis),
        "colour_text_no_escapes": bool(colors) and not any("\x1b" in ln for ln in colors),
        "alt_screen_inline": any("ALT-SCREEN-CONTENT-TOP" in ln for ln in lines)
                             and any("ALT-SCREEN-CELL" in ln for ln in lines),
        "bracketed_paste_echo": bool(pastes) and "\\x1b[200~" in pastes[-1] and PASTE_TEXT in pastes[-1],
        "retained_lines": len(lines),
    }
    checks["ok"] = all(v for k, v in checks.items() if isinstance(v, bool) and k != "synthetic")
    return checks


class Bench:
    def __init__(self, args):
        self.args = args
        if args.backend == "libghostty" and not args.supervisor_url:
            sys.exit("the libghostty arm needs --supervisor-url (and --supervisor-cmd "
                     "if the harness should start, and may kill, its own supervisor)")
        self.arm = TmuxArm(args) if args.backend == "tmux" else LibghosttyArm(args)
        self.spawned = 0
        self.synthetic = not args.worker_command

    def worker_argv(self, sid):
        if self.args.worker_command:
            return shlex.split(self.args.worker_command), []
        ready = os.path.join(self.arm.root, f"ready-{sid}")
        done = os.path.join(self.arm.root, f"done-{sid}")
        pidf = os.path.join(self.arm.root, f"pid-{sid}")
        start = os.path.join(self.arm.root, f"start-{sid}")
        argv = [sys.executable, os.path.abspath(__file__), "--worker",
                "--lines", str(self.args.lines), "--pid-file", pidf,
                "--start-file", start, "--ready-file", ready, "--done-file", done]
        # Extra pairs ride on SpawnOptions.Env, the seam's escape hatch for
        # values outside the scrubbed allowlist.
        return argv, [f"PYTHONIOENCODING=utf-8"]

    def start_file(self, sid):
        return os.path.join(self.arm.root, f"start-{sid}")

    def wait_files(self, prefix, sids, timeout):
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            if all(os.path.exists(os.path.join(self.arm.root, f"{prefix}-{s}")) for s in sids):
                return True
            time.sleep(0.2)
        return False

    def point(self, n):
        """Spawn up to n sessions, burst, sample, capture; return one point."""
        a = self.args
        arm = self.arm
        new_sids = []
        start_lat = []
        while self.spawned < n:
            sid = f"agent{self.spawned:02d}"
            argv, env_extra = self.worker_argv(sid)
            t0 = time.monotonic()
            arm.spawn(sid, argv, env_extra)
            start_lat.append(time.monotonic() - t0)
            new_sids.append(sid)
            self.spawned += 1
        owner = arm.owner_pid()
        point = {"n": n,
                 "startup_ms": p50p95(start_lat) if start_lat else None,
                 "idle": sample_proc(owner, IDLE_SAMPLE_S, "idle-empty")}
        # Release the burst for the sessions spawned at this point.
        if self.synthetic:
            for sid in new_sids:
                open(self.start_file(sid), "w").close()
            if new_sids and not self.wait_files("ready", new_sids, a.timeout):
                raise RuntimeError("workers did not reach PASTE-READY in time")
            self.paste_all(new_sids)
            if new_sids and not self.wait_files("done", new_sids, 120):
                raise RuntimeError("workers did not finish after paste")
            time.sleep(2.0)
        else:
            time.sleep(ACTIVE_SAMPLE_S)
        point["populated"] = sample_proc(owner, IDLE_SAMPLE_S, "populated-idle")
        lat, fid = [], []
        for sid in arm.sessions:
            for r in range(CAPTURE_REPEATS):
                dt, text = arm.capture(sid)
                lat.append(dt)
                if r == 0:
                    fid.append(fidelity(text, self.synthetic))
        point["capture_ms"] = p50p95(lat)
        point["fidelity_ok"] = sum(1 for f in fid if f.get("ok") or not f.get("synthetic", True))
        point["fidelity"] = fid[0] if fid else None
        return point

    def paste_all(self, sids):
        paste = os.path.join(self.arm.root, "paste.txt")
        with open(paste, "w", encoding="utf-8") as f:
            f.write(PASTE_TEXT + "\n")
        for sid in sids:
            # Wait until the pane shows the prompt before pasting, so the
            # paste is bracketed (same race a human would hit).
            deadline = time.monotonic() + 30
            while time.monotonic() < deadline:
                dt, text = self.arm.capture(sid)
                if "PASTE-READY" in text:
                    break
                time.sleep(0.05)
            if isinstance(self.arm, TmuxArm):
                self.arm.send(sid, paste)
            else:
                with open(paste, encoding="utf-8") as f:
                    self.arm.send(sid, f.read())

    def marginal(self, points):
        out = {}
        for i in range(1, len(points)):
            p0, p1 = points[i - 1], points[i]
            dn = p1["n"] - p0["n"]
            if dn <= 0:
                continue
            k = f"{p0['n']}->{p1['n']}"
            out[k] = {"pss_mib_per_session": round((p1["populated"]["owner_pss_mib"]
                                                    - p0["populated"]["owner_pss_mib"]) / dn, 3),
                      "rss_mib_per_session": round((p1["populated"]["owner_rss_mib"]
                                                    - p0["populated"]["owner_rss_mib"]) / dn, 3)}
        return out

    def run(self):
        a = self.args
        result = {"backend": self.arm.name, "ns": a.ns, "worker": a.worker_command or "synthetic",
                  "history_limit": a.history_limit if a.backend == "tmux" else None,
                  "capture_window": a.capture_window, "points": []}
        if a.backend == "tmux":
            result["tmux_version"] = subprocess.run(["tmux", "-V"], stdout=subprocess.PIPE,
                                                    text=True).stdout.strip()
        try:
            for n in a.ns:
                result["points"].append(self.point(n))
            result["marginal"] = self.marginal(result["points"])
            result["restart"] = self.arm.crash_test()
        finally:
            self.arm.cleanup()
        return result


def summarize(r):
    print(f"\n== {r['backend']} / {r.get('tmux_version', 'pilot supervisor')} / "
          f"worker {r['worker']} / Ns {r['ns']}")
    for p in r["points"]:
        print(f"N={p['n']:3d}  startup ms p50/p95 {p['startup_ms']['p50'] if p['startup_ms'] else '-'} / "
              f"{p['startup_ms']['p95'] if p['startup_ms'] else '-'}   "
              f"idle PSS {p['idle']['owner_pss_mib']} MiB (cpu {p['idle']['owner_cpu_pct']}%)   "
              f"populated PSS {p['populated']['owner_pss_mib']} MiB / RSS {p['populated']['owner_rss_mib']} MiB   "
              f"capture ms p50/p95 {p['capture_ms']['p50']} / {p['capture_ms']['p95']}   "
              f"fidelity ok {p['fidelity_ok']}/{p['n']}")
    for k, v in r.get("marginal", {}).items():
        print(f"marginal {k}: {v['pss_mib_per_session']} MiB PSS / {v['rss_mib_per_session']} MiB RSS per session")
    print("restart:", json.dumps(r["restart"], ensure_ascii=False))
    print("JSON:", json.dumps(r, ensure_ascii=False))


def main():
    ap = argparse.ArgumentParser(description=__doc__,
                                 formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--worker", action="store_true", help=argparse.SUPPRESS)
    ap.add_argument("--driver-child", action="store_true", help=argparse.SUPPRESS)
    ap.add_argument("--pid-file", help=argparse.SUPPRESS)
    ap.add_argument("--start-file", help=argparse.SUPPRESS)
    ap.add_argument("--ready-file", help=argparse.SUPPRESS)
    ap.add_argument("--done-file", help=argparse.SUPPRESS)
    ap.add_argument("--socket-name", help=argparse.SUPPRESS)
    ap.add_argument("--tmux-tmpdir", help=argparse.SUPPRESS)
    ap.add_argument("sessions", nargs="*", help=argparse.SUPPRESS)
    ap.add_argument("--backend", choices=("tmux", "libghostty"), default="tmux",
                    help="arm to measure: the tmux seam backend, or the libghostty-vt pilot supervisor")
    ap.add_argument("--ns", default="1,20,50",
                    help="comma-separated session counts to measure marginal cost across")
    ap.add_argument("--lines", type=int, default=20000,
                    help="synthetic workload lines per session per point")
    ap.add_argument("--history-limit", type=int, default=HISTORY_LIMIT,
                    help="tmux history-limit the sessions are created with (seam default 50000)")
    ap.add_argument("--capture-window", type=int, default=CAPTURE_WINDOW,
                    help="scrollback rows per capture, as the seam's Capture requests")
    ap.add_argument("--worker-command",
                    help="real agent CLI to run instead of the synthetic worker (claude/pi/codex/omp)")
    ap.add_argument("--supervisor-cmd",
                    help="command that starts the libghostty pilot supervisor; the harness kills it -9 "
                         "for the crash test, so only point it at an isolated lane")
    ap.add_argument("--supervisor-url", help="base URL of the pilot supervisor HTTP API")
    ap.add_argument("--supervisor-start-timeout", type=int, default=60)
    ap.add_argument("--timeout", type=int, default=900)
    ap.add_argument("--json", help="append the run result as one JSON line to this file")
    args = ap.parse_args()

    if args.worker:
        worker(args)
        return
    if args.driver_child:
        driver_child(args)
        return
    if not os.path.exists("/proc/self/smaps_rollup"):
        sys.exit("needs Linux /proc smaps_rollup; run inside a container")
    args.ns = [int(x) for x in args.ns.split(",") if x.strip()]
    if args.ns != sorted(args.ns) or len(set(args.ns)) != len(args.ns):
        sys.exit("--ns must be strictly increasing")

    result = Bench(args).run()
    summarize(result)
    if args.json:
        with open(args.json, "a") as f:
            f.write(json.dumps(result, ensure_ascii=False) + "\n")


if __name__ == "__main__":
    main()
