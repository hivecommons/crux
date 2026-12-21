# tmux vs libghostty-vt A/B

Refs [#216](https://github.com/hivecommons/crux/issues/216),
[#209](https://github.com/hivecommons/crux/issues/209).

**Status: no real-harness results filed yet.** The figures in
[libghostty-pilot.md](libghostty-pilot.md) are synthetic and come from the
pilot supervisor, not from `agent/sessionbackend`. tmux stays the default
until the table below is filled for both arms.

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

A real CLI starts with no prompt, so a run measures an idle TUI and spends no
tokens. Set `HOME` to a scratch directory to keep it away from your own
config, and size N to the host: the CLIs themselves use far more memory than
either backend. Check `first_screen_lines` in the result to see that the CLI
reached its UI.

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

The tmux column is asserted by `TestABSmoke`. The libghostty column was what
the merged adapter's source implied; the query, wrap and scrollback rows are
now implemented and asserted for both backends by the shared conformance
suite (`conformAnswersQueries`, `conformWrapsJoined`,
`conformScrollbackRetained`), which the `-tags libghostty` CI job runs
against the real backend.

| Probe | tmux | libghostty |
|---|---|---|
| Session survives `kill -9` of the supervisor | yes | no: the PTY master dies with it |
| Restarted supervisor can reach that session | **no** | no |
| Cursor-position query (`ESC[6n`) is answered | yes | yes: the write-pty effect writes replies to the PTY |
| Wrapped lines are captured as one line | yes (`-J`) | yes: `WithFormatterUnwrap` |
| 2000 rows of scrollback retained | yes | yes: 50000-line retention (byte cap lifted), capture selects history like tmux's `-S -5000` |

The restart gap is the one that matters before any switch:

- **tmux's restart survival is not usable through the seam today.** The tmux
  backend's socket name contains the supervisor's pid, and the seam has no
  attach or list call. After a restart the agent keeps running, but the new
  supervisor cannot find it. It is a leaked process, not a recovered session.

## Results

| Date | Host | Workload | Backend | N | Marginal PSS/session | Capture p50 / p95 | Failure modes differing from above |
|---|---|---|---|---|---|---|---|

Add one row per run, and attach its JSON line to the PR that files it.

## Before switching the default

From #209, each on real CLIs (claude, codex, pi, omp) at N=20 and N=50:

1. Marginal memory is at most about 1 MB per session.
2. Capture is at least as faithful as tmux, including the wrap and scrollback
   probes, and terminal queries are answered.
3. Capture latency is below tmux's.
4. The restart gap has been observed and its mitigation (shared supervisor
   plus task retry, or a dtach-style shim) accepted.
