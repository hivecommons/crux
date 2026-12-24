# libghostty-vt pilot: session layer alternative to tmux

Refs #202. The A/B that has to confirm these numbers on real harnesses:
[tmux-vs-libghostty-ab.md](tmux-vs-libghostty-ab.md).

## Why

Crux drives agent CLIs (claude-code, codex, pi, omp, …) through tmux:
detached sessions, `capture-pane` for screen state, `send-keys` /
bracketed paste for input, `pipe-pane` for transcripts. tmux works and is
tiny (measured 0.21 MB/session shared server, 4.4 MB per-agent server,
N=20 idle), but driving it means CLI scraping and polling
(`capture-pane` ≈ 5 ms per call).

This pilot evaluates libghostty-vt — the MIT terminal-emulation library
Rex is built on — as an in-process shadow terminal: creack/pty spawns
the agent, PTY bytes feed a libghostty-vt terminal, capture/send/wait
are library calls. No renderer, no PTY layer, no threads in the library;
libc only; stable C ABI; Go bindings via `go.mitchellh.com/libghostty`
(cgo, static link).

## Measurements (2026-12-18, 120×40 TUI workload)

Native build from official SHA256-verified source tarballs
(libghostty-vt 1.1.0, zig 0.17.1, ReleaseFast):

| Supervisor | @1 | @20 | @50 | marginal/session |
|---|---|---|---|---|
| libghostty-vt native | 6.4 MB | 9.3 MB | 14.3 MB | **~0.16 MB** |
| tmux (shared server) | — | — | — | 0.21 MB |
| Rex server | 20 MB idle | — | — | 60–66 MB active |
| libghostty WASM (wazero) | 20 MB | 87 MB | 155 MB | ~2.2 MB (dropped) |

- Capture text identical to `tmux capture-pane` on the same workload.
- Capture latency 65 µs in-process vs ~5 ms tmux CLI.
- Gate was ≤ ~1 MB/session marginal and capture fidelity ≥ tmux:
  passed by ~6×.

## Pilot lane (live)

A shared-supervisor pilot is running isolated on karnataka
(systemd user slice, CPUQuota=400%, MemoryMax=8G, prod lanes
untouched): HTTP API on 127.0.0.1 — spawn / capture / send
(bracketed paste) / wait-idle / kill / list / metrics, env allowlist,
secret-scrubbed capture. Supervisor RSS 9.4 MB idle on host;
8.8 MB @1, 11.6 MB @20 locally verified.

## Restart survival

A PTY master dies with the process that holds it, unlike a tmux session.
Crash test: `kill -9` supervisor → sessions die, no orphans. There are now
two ways to run a session:

- `cmd/crux-session` hosts it in its own process, so it survives a restart
  of whatever started it. `pluk attach --backend=libghostty` does this.
- Spawned in a supervisor's process, it still ends with the supervisor. The
  memory figures above are for this mode. One host process per session costs
  more: 1.7 MB PSS each with 20 idle shells (2026-12-21), measured before any
  scrollback builds up.

## Alternatives considered

Rex (best driving API, closed source, pricing unsettled — ergonomics
benchmark only), alacritty_terminal (mature Rust core, sidecar +
DIY key encoding — fallback), wezterm termwiz (complete VT, Rust,
single maintainer), vtparse/vte (parser only, no grid), dtach/abduco
(persistence, no capture), zellij (58–91 MB, disqualifying at 50
agents), k8s exec/attach (isolation, still needs a VT model).

## Proposed path

1. Pilot lane A/B vs tmux driving pi, then claude-code/codex/omp,
   on a fixed task set; crash/restart test included.
2. If marginal ≤ ~1 MB/session and fidelity ≥ tmux hold with real
   harnesses, pilot as an opt-in session backend in Crux behind the
   existing session interface.
3. Packaging: pin libghostty-vt + zig versions, verify tarball
   signatures, cache the ~8.5 min native build in CI.
4. Switch default only after the switch criteria pass
   ([tmux-vs-libghostty-ab.md](tmux-vs-libghostty-ab.md), "Before switching
   the default"); tmux stays as
   fallback backend.

## Backend seam (crux#209)

`agent/sessionbackend` is the spawn/capture/send/wait-idle/kill seam:
tmux default, libghostty-vt opt-in via `CRUX_SESSION_BACKEND=libghostty`
and `-tags libghostty` (default builds refuse cleanly, so the native
dependency never enters the default binary). Shared conformance tests
cover capture, send with bracketed-paste gating, wait-idle and kill.
The Manager follows the same variable: it runs `crux-tmux`, which takes
tmux's command line and keeps the sessions on this seam
([crux-tmux.md](crux-tmux.md)). A/B on real harnesses is still open.
A/B so far: ~0.16 vs 0.21
MB/session marginal, 65 µs vs ~5 ms capture (table above).

CI compiles the tagged backend on every change (crux#215): a dedicated
job builds libghostty-vt 1.1.0 with zig 0.17.1 from the SHA256-verified
release tarballs (cacheing the ~8.5 min native build, per packaging
step 3 above), then runs `go build`/`go vet` with `-tags libghostty`
and the shared conformance suite against the real backend, so the
opt-in path cannot rot silently.

Capture parity with tmux is part of that contract, not just a probe:
the backend answers terminal queries (the write-pty callback queues DSR
and mode replies and `replyLoop` writes them back to the PTY, so a TUI
that waits for a cursor-position reply does not stall), rejoins
soft-wrapped lines (`-J`), and retains 50000 lines like the tmux arm's
`history-limit` (bounded also by a 64 MiB byte cap per session). The
conformance suite asserts all three on both backends.

## pluk

pluk works with sessions of either backend. libghostty sessions are reached
over a per-session socket, described in
[session-control.md](session-control.md). `TestTmuxParity` and
`TestLibghosttyParity` run the same checks against both backends: input, key
names, paste, terminal queries, pipes, resize and large output.

Known differences from tmux: Home and End are sent as xterm's `CSI H` and
`CSI F` (tmux sends `CSI 1~` and `CSI 4~`), and scrollback is bounded by
50000 lines or 64 MiB per session.
