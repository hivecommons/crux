# tmux vs libghostty-vt A/B on real harnesses

[Issue #216](https://github.com/hivecommons/crux/issues/216), the follow-up to the
[backend seam](libghostty-pilot.md#backend-seam-crux209) from
[#209](https://github.com/hivecommons/crux/issues/209). The pilot's numbers
([libghostty-pilot.md](libghostty-pilot.md), measured 2026-12-18) are synthetic:
a native supervisor on one host driving a 120×40 TUI workload. Before any
default switch they must be confirmed on real harnesses — the ~67-concurrent-session
hive-lite host scale from [#202](https://github.com/hivecommons/crux/issues/202),
real claude/pi/codex/omp workloads. **tmux stays the default until they are**
(#209 scope: backend option only).

This page is the filed A/B: what is measured, how a run is performed, the
acceptance criteria, and where results are recorded. The pilot numbers are
carried below as *provisional*; the real-harness table is filled in as runs
are filed.

## What is measured, and why these three

- **RSS per session — marginal and at N=20/N=50.** The hive-lite host ran 67
  concurrent pi sessions; at that scale per-session overhead is the budget.
  Memory is charged to the process that owns the sessions — the tmux server
  for the tmux arm, the supervisor for the libghostty arm — as PSS from
  `/proc/<pid>/smaps_rollup` (shared pages counted once), RSS where it differs.
  Marginal cost is the slope between consecutive N points in one run, so
  one-time process overhead does not pollute it.
- **Capture latency.** The watchdog polls every session; the pilot measured
  ~5 ms per `capture-pane` CLI call against 65 µs in-process. The A/B times
  the capture each backend actually performs — `capture-pane -p -J -S -5000`
  for tmux (the seam's `Capture`), the supervisor's HTTP capture route for
  libghostty — p50/p95 over all sessions, three repetitions each.
- **Failure modes.** Restart survival is the headline gap: tmux sessions
  survive the death of the driving process because the tmux server is a peer
  process, while the libghostty PTY master dies with its supervisor. The A/B
  records it directly — kill the driver (tmux arm) or the supervisor
  (libghostty arm) with `SIGKILL`, count surviving sessions — together with
  orphan reaping: after the owning process is killed, no worker process may
  survive. The mitigation for the gap is shared-supervisor + task retry, with
  a dtach-style shim as the fallback (libghostty-pilot.md).

Capture fidelity is checked on the synthetic workload with the same marker
suite for both arms (joined wide wraps, intact Unicode, colour lines as plain
text, inline alt-screen content, bracketed-paste echo, `DONE` last), so the
two arms' captures are comparable; the pilot additionally found capture text
identical to `tmux capture-pane` on the same workload, which a run confirms
by comparing the fidelity fields rather than diffing raw text across runs.

## Harness

[`scripts/sessionbackend-ab.py`](../scripts/sessionbackend-ab.py) runs one arm
per invocation and appends the full result (every sample, latencies, fidelity,
restart outcome) as one JSON line:

```sh
# tmux arm, in a Linux container (never on a host with live agents)
python3 scripts/sessionbackend-ab.py --backend tmux --ns 1,20,50 --json tmux.json

# libghostty arm, against an isolated pilot lane the harness may kill -9
python3 scripts/sessionbackend-ab.py --backend libghostty \
    --supervisor-cmd ./ghostty-supervisor \
    --supervisor-url http://127.0.0.1:8123 \
    --ns 1,20,50 --json libghostty.json

# real workloads replace the synthetic worker in either arm
python3 scripts/sessionbackend-ab.py --backend tmux --worker-command 'pi' --ns 20
```

The tmux arm mirrors `agent/sessionbackend/tmux.go` exactly: private socket
under its own `TMUX_TMPDIR`, server-wide options ahead of `new-session`
(`remain-on-exit on`, `history-limit` 50000, `update-environment` emptied),
scrubbed allowlist client env, argv run without a shell. The libghostty arm
drives the pilot supervisor's HTTP API
(spawn / capture / send / wait-idle / kill / list / metrics), so the measuring
host never needs the `-tags libghostty` build; the route map lives in one
place in the script if the lane's routes move. With `--supervisor-url` alone
(against an already-running shared lane) the crash test is skipped — the
harness only kills a supervisor it started itself via `--supervisor-cmd`.

Linux only (PSS via `/proc`). The script needs
`/proc/<pid>/smaps_rollup`, so run it inside a container (the tmux-history
bench container from
[tmux-history-retention.md](tmux-history-retention.md#reproducing) works);
the libghostty arm additionally needs to reach the pilot lane.

## Protocol for a filed run

1. **Host and scale.** Run both arms on the same host, back to back, at
   `--ns 1,20,50` (the hive-lite host's 67 sessions sit between the last two
   points; add `--ns 1,20,50,67` when the host is available). Repeat each
   arm twice; file both JSON lines.
2. **Workloads.** One run per arm with the synthetic workload (memory and
   latency comparable with the pilot), then one per arm per real CLI —
   claude, pi, codex, omp — via `--worker-command`. Real-CLI runs skip the
   marker-based fidelity checks (a real CLI emits no `DONE`/`PASTE-READY`)
   and record capture size instead.
3. **Environment.** Record host, kernel, tmux `-V`, whether the run was in a
   container, and for the libghostty arm the supervisor build (libghostty-vt
   version, zig version) and whether it was the shared lane.
4. **Filing.** Append the numbers to the results table below in the PR or
   issue that carried the run, with the JSON attached. Results land here so
   the next person does not re-run them to learn the answer.

## Acceptance criteria

From #209 and the pilot's gate (libghostty-pilot.md), confirmed on real
harnesses before any default switch:

| Criterion | Gate |
| --- | --- |
| Marginal memory per session | ≤ ~1 MB (pilot: ~0.16 vs 0.21 MB — passed by ~6×) |
| Capture fidelity | ≥ tmux: same fidelity marker suite passes; nothing a consumer reads is lost |
| Capture latency | materially below tmux's CLI capture (pilot: 65 µs vs ~5 ms) |
| Failure modes | restart-survival gap accepted with its mitigation (shared-supervisor + task retry, dtach shim fallback) after being observed, not assumed; zero orphans after SIGKILL in both arms |

## Results

### Provisional — pilot, synthetic workload (2026-12-18)

From [libghostty-pilot.md](libghostty-pilot.md); native build from
SHA256-verified source tarballs (libghostty-vt 1.1.0, zig 0.17.1,
ReleaseFast), 120×40 TUI workload:

| Supervisor | @1 | @20 | @50 | marginal/session |
| --- | ---: | ---: | ---: | ---: |
| libghostty-vt native | 6.4 MB | 9.3 MB | 14.3 MB | **~0.16 MB** |
| tmux (shared server) | — | — | — | 0.21 MB |

Capture latency 65 µs in-process vs ~5 ms tmux CLI; capture text identical
to `tmux capture-pane`; `kill -9` supervisor → sessions die, no orphans.
Pilot lane live on the isolated host: supervisor RSS 9.4 MB idle, 8.8 MB @1,
11.6 MB @20.

### Real harnesses

Not yet run — to be filled per the protocol above:

| Run | Host | Workload | N | tmux marginal PSS/session | libghostty marginal PSS/session | tmux capture p50/p95 | libghostty capture p50/p95 | Restart outcome | Filed |
| --- | --- | --- | --- | ---: | ---: | ---: | ---: | --- | --- |
| — | — | — | — | — | — | — | — | — | — |

## Decision rule

The default backend switches only after every criterion passes on real
harnesses, filed above. Until then `CRUX_SESSION_BACKEND` selects libghostty
opt-in (`-tags libghostty` build) and tmux remains the default. A criterion
that fails on real harnesses overrides the pilot's synthetic pass; the
failure and its cause are filed here the same way a pass is.
