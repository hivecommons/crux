# tmux vs libghostty-vt A/B

Refs [#216](https://github.com/hivecommons/crux/issues/216),
[#209](https://github.com/hivecommons/crux/issues/209),
[#272](https://github.com/hivecommons/crux/issues/272).

**Status: tmux arm filed (synthetic, codex, pi, omp); the libghostty arm runs
in CI, paired with a fresh tmux arm on the same runner (see "Running it in
CI"), with rows filed from its `sessionbackend-ab` artifact; real-CLI rows
still need a host run.** The libghostty figures in
[libghostty-pilot.md](libghostty-pilot.md) are synthetic and come from the
pilot supervisor, not from `agent/sessionbackend`. tmux stays the default
until the gates in "Before switching the default" below are met; that
section is the definition of what "A/B proves switch" means (#209, #272).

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

## Running it in CI

The `libghostty` job in `.github/workflows/ci.yml` runs both arms back to
back on one runner and publishes the JSON lines as the `sessionbackend-ab`
artifact, with the pair rendered as a table on the run page. It exists
because that job is the one host that can build libghostty-vt 1.1.0: the
contributor hosts that tried this arm could not download the sources (the
2026-12-21 notes below). Every PR refreshes the pair, and a
`workflow_dispatch` run on `main` refreshes it without a PR.

Read a CI pair as a paired measurement, not a host result. Both arms share
one runner, so the marginal PSS per session and the capture-latency ratio
between the arms are comparable, but the absolute numbers are whatever
runner the pool assigned, whenever it assigned it. File rows from it with
`GitHub-hosted ubuntu-24.04 runner (paired)` in the Host column, and prefer
a host run for the numbers that decide the switch. The arms run without the
race detector (it roughly doubles memory; `TestABSmoke`'s -race numbers are
not results either), and the tmux arm runs from the default untagged build —
it measures the tmux server process, so the `libghostty` build tag cannot
touch its numbers.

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
| Cursor-position query (`ESC[6n`) is answered | yes | yes: the write-pty callback queues replies and `replyLoop` writes them to the PTY |
| Wrapped lines are captured as one line | yes (`-J`) | yes: `WithFormatterUnwrap` |
| 2000 rows of scrollback retained | yes | yes: 50000-line retention (64 MiB byte cap); Capture returns the whole retained history where tmux's `-S -5000` keeps the newest 5000 rows |

The restart gap is the one that matters before any switch:

- **tmux's restart survival is not usable through the seam today.** The tmux
  backend's socket name contains the supervisor's pid, and the seam has no
  attach or list call. After a restart the agent keeps running, but the new
  supervisor cannot find it. It is a leaked process, not a recovered session.
- **At the Manager level the gap is closed by design.** The Manager does not
  spawn sessions in-process: with the libghostty backend it runs `crux-tmux`,
  whose server holds the sessions on the same stable socket paths tmux uses,
  so killing or restarting the Manager leaves sessions alive and reachable in
  both backends ([crux-tmux.md](crux-tmux.md)). How this gap is weighed —
  and what evidence clears it — is defined in "Before switching the
  default" below.

## Results

| Date | Host | Workload | Backend | N | Marginal PSS/session | Capture p50 / p95 | Failure modes differing from above |
|---|---|---|---|---|---|---|---|
| 2026-12-21 | sandbox VM, 8 vCPU, 6 GB, Linux 6.18, tmux 3.3a | synthetic (2000 rows) | tmux | 1 / 20 / 50 | 707 KiB | 4.66 / 4.86 ms (N=1); 4.57 / 5.39 ms (N=50) | none |
| 2026-12-21 | sandbox VM, 8 vCPU, 6 GB, Linux 6.18, tmux 3.3a | codex-cli 0.177.4, idle | tmux | 1 / 5 / 10 | 53 KiB | 2.52 / 2.53 ms (N=1); 2.84 / 3.36 ms (N=10) | none |
| 2026-12-21 | sandbox VM, 8 vCPU, 6 GB, Linux 6.18, tmux 3.3a | pi 1.8.0, idle | tmux | 1 / 5 / 10 | 9 KiB | 2.97 / 2.98 ms (N=1); 2.60 / 3.10 ms (N=10) | none |
| 2026-12-21 | sandbox VM, 8 vCPU, 6 GB, Linux 6.18, tmux 3.3a | omp 19.6.0, idle | tmux | 1 / 5 / 10 | 8 KiB | 3.07 / 3.17 ms (N=1); 2.70 / 3.27 ms (N=10) | none; screen blank at N=1 and N=5 (see notes) |
| 2026-12-21 | sandbox VM, 8 vCPU, 6 GB, Linux 6.18, tmux 3.3a | claude 2.1.337, idle | tmux | — | not measured | — | exits at startup without network access (see notes) |

Add one row per run, and attach its JSON line to the PR that files it. Rows
from CI come from the `sessionbackend-ab` artifact of the
`libghostty backend (-tags libghostty)` job; copy the JSON lines from there
and name the host `GitHub-hosted ubuntu-24.04 runner (paired)`.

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

This section is the definition #209's "tmux stays default until A/B proves
switch" points at (#272). The switch is one change: the default of
`CRUX_SESSION_BACKEND` (`sessionbackend.Select`, and the Manager's choice of
`tmux` versus `crux-tmux`) flipping from tmux to libghostty, shipped as a PR
that also updates this doc's status line and #209/#216. The maintainer's
merge of that PR is the call; anyone may open it once every gate below is
green. Until then tmux stays the default and libghostty-vt stays the opt-in
backend for memory-constrained hosts.

The decision point is the filing of the deciding rows (below), not a
calendar date: once they are in, the gates are read once, and either the
switch PR is opened or tmux is recorded as staying. The gates are not
re-opened without new evidence — a new mitigation, or a materially different
libghostty-vt release.

### Gates

All of the following must hold at the same time, on deciding rows.

1. **Memory.** libghostty's marginal PSS per session is at or below tmux's on
   the same paired run at both N=20 and N=50, synthetic 2000-row workload —
   history cost is what the backend owns, and an idle TUI on the alternate
   screen measures almost none of it (see the 2026-12-21 notes). It must also
   stay at or under 1 MB per session in absolute terms (the bar #209 set). If
   libghostty does not match tmux here there is no case for switching: tmux
   is the more battle-tested server.
2. **Capture latency.** libghostty's capture p95 is below tmux's capture p50
   at both N=20 and N=50 on the same run. Latency is the other reason to
   switch, so the bar is strict rather than merely "below tmux's" — the
   pilot gap is two orders of magnitude (65 µs versus ~5 ms), which makes the
   bar cheap to meet for a backend worth switching to.
3. **Fidelity.** The shared conformance suite — cursor queries answered,
   wrapped lines captured as one, 2000 rows of scrollback retained — passes
   on both backends. The `-tags libghostty` CI job already enforces this on
   every run; a red conformance job blocks the switch outright, regardless of
   the rows.
4. **Restart survival.** Weighed as a gate on Manager-level crash evidence,
   not as an absolute blocker:
   - The seam-level asymmetry in the table above does not decide the switch,
     because neither answer is recovery. tmux's survivor is a leaked process
     the restarted supervisor cannot find; libghostty's in-process session
     dies with its supervisor. The seam measures the backends' worst case,
     not the deployment the default governs.
   - The Manager does not spawn in-process. With
     `CRUX_SESSION_BACKEND=libghostty` it runs `crux-tmux`, a server process
     holding the sessions on the same stable socket paths tmux uses
     ([crux-tmux.md](crux-tmux.md)), so Manager death leaves sessions alive
     and reachable in both backends, and the Manager's missing-session
     recovery finds them again after a restart.
   - The gate: a filed Manager-level crash row. With the libghostty backend
     and sessions under load, `kill -9` the Manager, restart it, and record
     that the sessions survived, the restarted Manager reached them
     (recovery found each one; nothing was spawned twice), and no process was
     orphaned. Until that row exists, restart survival is treated as a
     blocker.
   - What no backend survives: `kill -9` of the server itself — the tmux
     server or the crux-tmux server — kills its sessions. That is symmetric
     between the arms and weighs neither way.
   - Deployments that do spawn sessions in-process (the seam's plain
     `Spawn`, the pilot's shared supervisor) keep the original gap: sessions
     die with the host process, leaving no orphans. The accepted model there
     is shared-supervisor plus task retry, with per-session `cmd/crux-session`
     (`SpawnControlled`, [session-control.md](session-control.md)) as the
     survival mode — measured at 1.7 MB PSS per session (2026-12-21), which
     fails gate 1, so it stays an opt-in for deployments that value survival
     over memory and is not a path to this switch. A deployment without task
     retry wired keeps tmux.

### Deciding rows, and how to get them

- A deciding row comes from one host, both arms run back to back on it the
  same day, non-race builds, using the commands in "Running it". The set must
  cover the synthetic workload at N=1, 20 and 50 and at least one real CLI
  (codex, pi or omp; claude where the host can reach its service) at the
  largest N the host holds — the CLIs themselves use far more memory than
  either backend, so their rows count for capture latency and fidelity, not
  for the memory comparison.
- The host must be able to build libghostty-vt 1.1.0. The contributor hosts
  that tried this arm could not download the sources (2026-12-21 notes
  above), and the `libghostty` CI job is today the one host that builds it,
  so the deciding rows need a maintainer host or the pilot host (karnataka)
  to run the pair. Until one does, the deciding rows cannot be filed — and
  the switch does not happen on CI pairs alone.
- CI pairs (the `sessionbackend-ab` artifact) are regression evidence. They
  keep the arms comparable over time; a pair in which libghostty's marginal
  PSS per session exceeds tmux's, or its capture p95 rises above tmux's p50,
  blocks the switch until a host run re-establishes the gates.
