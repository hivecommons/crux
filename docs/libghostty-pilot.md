# libghostty-vt pilot: session layer alternative to tmux

Refs #202.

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

## Known gap: restart survival

A PTY master in the supervisor dies with it, unlike tmux sessions.
Crash test: `kill -9` supervisor → sessions die, no orphans.
Pilot model is shared-supervisor + task retry; child-per-session
cost and a dtach shim are the fallbacks if retry is not enough.
This is the main open design question before any switch.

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
4. Switch default only after pilot criteria pass; tmux stays as
   fallback backend.

## Backend seam (crux#209)

`agent/sessionbackend` is the spawn/capture/send/wait-idle/kill seam:
tmux default, libghostty-vt opt-in via `CRUX_SESSION_BACKEND=libghostty`
and `-tags libghostty` (default builds refuse cleanly, so the native
dependency never enters the default binary). Shared conformance tests
cover capture, send with bracketed-paste gating, wait-idle and kill.
Restart survival: PTY master dies with the supervisor; mitigation is
shared-supervisor + task retry, dtach shim as fallback. The Manager
still drives tmux directly — rewiring it onto the seam is the next
step, after A/B on real harnesses. A/B so far: ~0.16 vs 0.21
MB/session marginal, 65 µs vs ~5 ms capture (table above); the A/B
itself is filed in [tmux-vs-libghostty-ab.md](tmux-vs-libghostty-ab.md).

### Adopting the seam (hive-lite, crux#216)

hive-lite vendors Crux as the nested module under `src/crux/` in
hivecommons/hive. Adopting the backend seam is a port, not a fork:

1. Copy `agent/sessionbackend/` into the vendored copy with the
   module-path rewrite (`github.com/hivecommons/crux` →
   `github.com/hivecommons/hive/crux`, the same rewrite the port
   commits apply), and add the two dependencies the tagged build pulls
   in (`creack/pty`, `go.mitchellh.com/libghostty`) to the vendored
   `go.mod`. Default builds are unchanged: the cgo dependency sits
   behind `-tags libghostty` and the stub refuses cleanly without it.
2. The backend is then selectable with no further vendored-file
   changes: `CRUX_SESSION_BACKEND=libghostty` in a `-tags libghostty`
   build, tmux otherwise. `SpawnOptions.Env` is the escape hatch for
   values outside the scrubbed env allowlist.
3. The conformance suite (`agent/sessionbackend/sessionbackend_test.go`)
   is the contract the port must pass unchanged — it is backend-agnostic
   and runs against both backends.

The Manager is not rewired onto the seam yet (a separate change, ruled a
separate PR in the #214 deliberation), so until that lands a vendoring
host that wants the libghostty backend drives `sessionbackend` directly,
the way the pilot lane's supervisor does. The A/B that gates any default
switch is filed in [tmux-vs-libghostty-ab.md](tmux-vs-libghostty-ab.md).
