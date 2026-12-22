# tmux vs libghostty-vt A/B

Refs [#216](https://github.com/hivecommons/crux/issues/216),
[#209](https://github.com/hivecommons/crux/issues/209).

**Status: tmux arm filed (synthetic, codex, pi, omp); libghostty arm not run
yet.** The libghostty figures in [libghostty-pilot.md](libghostty-pilot.md)
are synthetic and come from the pilot supervisor, not from
`agent/sessionbackend`. tmux stays the default until the table below is filled
for both arms.

## Running it

The harness is `agent/sessionbackend/ab_test.go`. It drives the backend seam,
so both arms run the same code on the backends a host would select. Run both
arms on the same Linux host, back to back:

```sh
# tmux arm, synthetic workload, N=1,20,50
CRUX_SB_AB=1 go test -count=1 -v -run '^TestAB$' ./agent/sessionbackend/

# libghostty arm (needs libghostty-vt 1.1.0 on PKG_CONFIG_PATH)
CRUX_SB_AB=1 CRUX_SESSION_BACKEND=libghostty \
  go test -tags libghostty -count=1 -v -run '^TestAB$' ./agent/sessionbackend/

# a real CLI instead of the synthetic workload
CRUX_SB_AB=1 CRUX_SB_AB_ARGV='claude' CRUX_SB_AB_NS=1,5,10 \
  go test -count=1 -v -run '^TestAB$' ./agent/sessionbackend/
```

| Variable | Meaning |
|---|---|
| `CRUX_SB_AB_NS` | increasing session counts, default `1,20,50` |
| `CRUX_SB_AB_ARGV` | command to run, split on spaces; default synthetic (2000 rows, then idle) |
| `CRUX_SB_AB_SETTLE` | how long the sessions may take to settle, default `20s` |
| `CRUX_SB_AB_OUT` | file to append the JSON result line to |
| `CRUX_SB_AB_PASSENV` | comma-separated variable names copied into each session, e.g. `HTTPS_PROXY,NODE_EXTRA_CA_CERTS`; only the names are used, values stay out of the result |

A real CLI starts with no prompt, so a run measures an idle TUI and spends no
tokens. Set `HOME` to a scratch directory to keep it away from your own
config, and size N to the host: the CLIs themselves use far more memory than
either backend. A session gets only the seam's allowlisted environment, so
behind a TLS-intercepting proxy name the proxy and CA variables in
`CRUX_SB_AB_PASSENV`, or a CLI that checks its service at startup exits
before drawing its UI. Check `first_screen_lines` in the result to see that
the CLI reached its UI.

`TestABSmoke` runs the same harness at N=1,2 on every backend built in, on
every CI run. Its numbers come from shared runners under the race detector:
they are not results.

## What it measures

- **Memory**: PSS and RSS of the process holding the terminals, which is the
  tmux server or, for libghostty, the test process itself. Compare arms on the
  marginal cost per session; the libghostty points include the Go runtime.
- **Capture latency**: p50/p95 of `Session.Capture`, five per session.
- **Failure modes**: the probes below.

## Failure modes

The tmux column is asserted by `TestABSmoke`. The libghostty column is what
the merged adapter's source implies; no run has confirmed it.

| Probe | tmux | libghostty (expected, from source) |
|---|---|---|
| Session survives `kill -9` of the supervisor | yes | no: the PTY master dies with it |
| Restarted supervisor can reach that session | **no** | no |
| Cursor-position query (`ESC[6n`) is answered | yes | no: no `WithWritePty` handler is registered |
| Wrapped lines are captured as one line | yes (`-J`) | no: `WithFormatterUnwrap` is not set |
| 2000 rows of scrollback retained | yes | unknown: left at the library's default limit |

Two of these matter before any switch:

- **tmux's restart survival is not usable through the seam today.** The tmux
  backend's socket name contains the supervisor's pid, and the seam has no
  attach or list call. After a restart the agent keeps running, but the new
  supervisor cannot find it. It is a leaked process, not a recovered session.
- **Unanswered terminal queries can break real CLIs.** A TUI that waits for a
  reply may stall or exit at startup. The conformance suite does not cover
  this, so passing it does not show that a real CLI works on the backend.

## Results

| Date | Host | Workload | Backend | N | Marginal PSS/session | Capture p50 / p95 | Failure modes differing from above |
|---|---|---|---|---|---|---|---|
| 2026-12-21 | sandbox VM, 8 vCPU, 6 GB, Linux 6.18, tmux 3.3a | synthetic (2000 rows) | tmux | 1 / 20 / 50 | 707 KiB | 4.66 / 4.86 ms (N=1); 4.57 / 5.39 ms (N=50) | none |
| 2026-12-21 | sandbox VM, 8 vCPU, 6 GB, Linux 6.18, tmux 3.3a | codex-cli 0.177.4, idle | tmux | 1 / 5 / 10 | 53 KiB | 2.52 / 2.53 ms (N=1); 2.84 / 3.36 ms (N=10) | none |
| 2026-12-21 | sandbox VM, 8 vCPU, 6 GB, Linux 6.18, tmux 3.3a | pi 1.8.0, idle | tmux | 1 / 5 / 10 | 9 KiB | 2.97 / 2.98 ms (N=1); 2.60 / 3.10 ms (N=10) | none |
| 2026-12-21 | sandbox VM, 8 vCPU, 6 GB, Linux 6.18, tmux 3.3a | omp 19.6.0, idle | tmux | 1 / 5 / 10 | 8 KiB | 3.07 / 3.17 ms (N=1); 2.70 / 3.27 ms (N=10) | none; screen blank at N=1 and N=5 (see notes) |
| 2026-12-21 | sandbox VM, 8 vCPU, 6 GB, Linux 6.18, tmux 3.3a | claude 2.1.337, idle | tmux | — | not measured | — | exits at startup without network access (see notes) |

Add one row per run, and attach its JSON line to the PR that files it.

Notes on the 2026-12-21 tmux runs (their JSON lines are in the PR that
filed them):

- **Real CLIs ran at N=1,5,10, not 20/50.** The host has 6 GB, which cannot
  hold 50 idle CLIs. The tmux server's own cost was tiny at every N, so a
  bigger host is needed only for the CLIs themselves.
- **tmux's memory follows the history it holds, not the session count.** An
  idle TUI draws on the alternate screen and keeps almost no history, so
  marginal PSS is 8–53 KiB per session against 707 KiB for 2000 rows of
  synthetic scrollback. The 1 MB/session gate is about a busy session's
  history, so the synthetic row is the one to compare.
- **tmux capture cost is about 2.5–5 ms** (one `capture-pane` process per
  capture), flat from N=1 to N=50.
- **omp drew nothing within the 20 s settle at N=1 and N=5**
  (`min_screen_bytes` 0); by N=10 every session had a screen. It went idle
  before its first frame, so rerun omp with a longer `CRUX_SB_AB_SETTLE`
  before reading its capture numbers.
- **claude could not be measured here.** With a fresh `HOME` it checks
  `platform.claude.com` at startup and exits ("Pane is dead") when that is
  unreachable. The sandbox blocks that host, even through the proxy passed
  with `CRUX_SB_AB_PASSENV`. A run needs a host where claude can reach its
  service, ideally logged in so it reaches its prompt.
- **The libghostty arm did not run** because this host could not download
  the libghostty-vt sources (`release.files.ghostty.org` timed out through
  the egress proxy). The tmux rows are the baseline that arm is compared
  against.
- The tmux failure-mode probes gave the same answers for every workload as
  the table above, including `restarted_supervisor_reaches_session: false`.

## Before switching the default

From #209, each on real CLIs (claude, codex, pi, omp) at N=20 and N=50:

1. Marginal memory is at most about 1 MB per session.
2. Capture is at least as faithful as tmux, including the wrap and scrollback
   probes, and terminal queries are answered.
3. Capture latency is below tmux's.
4. The restart gap has been observed and its mitigation (shared supervisor
   plus task retry, or a dtach-style shim) accepted.
