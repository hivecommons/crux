# Crux

## What is this?

Crux is a program that runs AI coding agents for you. You give it a short
YAML file that says which agent to run and with which model. Crux starts
the agent, keeps an eye on it, sends it work, and stops it when you say so.
It is the engine inside [Hive](https://github.com/hivecommons/hive), split
out so other projects can use it too.

## Why would I use it?

Running one coding agent by hand is easy. Running several, for hours,
without watching them, is not. Agents hang, crash, lose their place, or
try to do things they were never asked to do. Crux handles that part:

- It starts each agent inside tmux. tmux is a tool that keeps a terminal
  session alive in the background, so the agent keeps running after you
  close your window.
- It supports many agent CLIs behind one interface: Claude, Copilot,
  Gemini, Google Antigravity (`agy`), Goose, Codex, Aider, Bob, Cline,
  `pi`, `opencode`, `kilo`, `muse`, `omp`, `openhands`, `omnigent`,
  `qwen`, `crush`, `droid`, `codewhale`, `kiro`, `grok`, `hermes` and
  `openclaw`. The canonical list is `config.CLIBackends` in
  `config/agent_runtime.go`; when this sentence and that list disagree,
  the list is right. What each backend gets — dedicated launch
  integration, bare-binary passthrough or model-gateway routing, and
  whether the repeated-failure check covers it — is recorded in
  [`docs/backend-support-tiers.md`](docs/backend-support-tiers.md).
- It sends work to a running agent. Crux calls this a "kick". A small
  reminder to a stuck agent is a "nudge".
- It notices when an agent stalls or crashes over and over, and restarts
  or pauses it.
- Inside Hive, every write an agent makes to GitHub goes through a proxy.
  A proxy is a middle step that sees each request before it goes out, so
  it can log the request or refuse it. Crux also has tool approval (an
  allow list of what an agent may call) and an opt-in sandbox (a separate
  container, Kubernetes Job or isolated runtime for each piece of work).
  These parts are wired up by Hive today; a plain `crux run` on your
  laptop does not turn them on for you. The domain-neutral mechanisms
  that stack is built from — the effect ledger, the audit chain, the
  gate pipeline and the sandbox profiles — are plain Go packages you
  can use without Hive; see
  [Governance without Hive](#governance-without-hive).

Hive has run this engine in the open on real repositories. In one five-day
window in October 2026 it made 4,349 agent writes to GitHub, all through
the proxy, with 7 refused and recorded.

## Install

Pick one. Linux and macOS are both tier-1 platforms;
[platform support tiers](docs/platform-support-tiers.md) says what that
promises and what macOS does not do yet.

```sh
# Homebrew (macOS, Linux)
brew install hivecommons/hive/crux

# Go
go install github.com/hivecommons/crux/cmd/crux@latest

# Container image (amd64 and arm64; tmux is already inside)
docker run --rm ghcr.io/hivecommons/crux:0.7.0 --help
```

The container build and release Dockerfiles pin their base images by digest;
Dependabot proposes updates to those pins.

Or download a release archive from the
[releases page](https://github.com/hivecommons/crux/releases). There is
one for darwin and linux, each for amd64 and arm64. The checksums are
signed with cosign. cosign is a tool that proves a file was published by
this repo's release workflow and not changed since. That proof only holds
when you tell cosign which signer to expect, so the identity and issuer
flags below are required: cosign refuses to run without them, and a
wildcard would accept a signature from anyone. To check:

```sh
# from the v0.7.0 release page, download these three files first
cosign verify-blob checksums.txt \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github\.com/hivecommons/crux/\.github/workflows/release\.yml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
sha256sum -c checksums.txt --ignore-missing
tar xzf crux_0.7.0_linux_amd64.tar.gz
./crux --version
```

That archive example is for Linux on amd64. On macOS choose `darwin_arm64`
for Apple Silicon or `darwin_amd64` for Intel from the same release. Keep the
signature-verification command unchanged. macOS includes `shasum`, so verify
the selected archive against its signed checksum before extracting it:

```sh
# Apple Silicon example; use darwin_amd64 in both places on Intel
grep 'crux_0.7.0_darwin_arm64.tar.gz$' checksums.txt | shasum -a 256 -c -
tar xzf crux_0.7.0_darwin_arm64.tar.gz
./crux --version
```

The container image is signed the same way:

```sh
cosign verify ghcr.io/hivecommons/crux:0.7.0 \
  --certificate-identity-regexp '^https://github\.com/hivecommons/crux/\.github/workflows/release\.yml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The agent CLIs themselves (for example `copilot` or `claude`) are not
included. Install and log in to the one you want to run first, and make
sure `tmux` is on your PATH. If you have neither yet, the section below
exercises crux without them.

## Try crux without an agent CLI

Every one of crux's backends launches a real agent CLI, so the full trial
in the next section needs `tmux` plus an installed and logged-in vendor
CLI. The official dependency-free evaluation path is an empty runtime
behind `crux serve`: the same serving process a host drives in production,
started with no definitions and reached over its API in the CLI's remote
mode. It needs no agent CLI and no network. Without `tmux` on PATH,
`serve` and `ps` still work, but `/v1/health` answers 503 naming the
missing session program. [`scripts/smoke.sh`](scripts/smoke.sh) runs this
exact trial in CI on every push to main and every pull request.

```sh
# Terminal 1: serve an empty runtime on a private socket you own.
mkdir -m 700 -p /tmp/crux-trial
crux serve --socket /tmp/crux-trial/crux.sock
# serving 0 agent definition(s) on unix:///tmp/crux-trial/crux.sock

# Terminal 2: drive it in remote mode. No agents are defined, so the
# table is just its header and the JSON form is [].
crux --server /tmp/crux-trial/crux.sock ps
crux --server /tmp/crux-trial/crux.sock ps --json

# The health route, read directly over the socket. A unix socket is a
# file on disk that two programs on the same machine use to talk to each
# other; curl reaches it with --unix-socket.
curl --unix-socket /tmp/crux-trial/crux.sock http://crux/v1/health
```

Stop the server with Ctrl-C in terminal 1; it prints `serve stopped` and
removes the socket.

What this trial exercises, stated honestly: the serving runtime staying
up, the HTTP+JSON API under `/v1` (route tables in
[What crux exposes](#what-crux-exposes)), the CLI in remote mode and a
clean shutdown. What it does not: it runs zero agents. Starting a session
(`crux run`), sending work (`crux kick`), reading pane output and watching
the watchdog restart a crashed agent all need tmux plus a vendor CLI —
that is the next section.

A stub backend that fakes an agent so the supervision loop itself could
be driven without vendor credentials is deliberately not built: it would
be runtime-level surface with no second consumer, the same admission-test
reasoning that keeps the governed standalone preset out (recorded in
[#224](https://github.com/hivecommons/crux/issues/224)). If being able to
exercise `run`, `kick`, `logs` and a watchdog recovery without vendor
credentials would move your adoption decision, open an issue and say so:
that tracked commitment is what would turn a stub backend into a work
item. The decision and its reasoning are recorded in
[#278](https://github.com/hivecommons/crux/issues/278).

## Run your first agent

Make a folder with one definition file:

```sh
mkdir -p defs
cat > defs/scout.yaml <<'YAML'
apiVersion: hive.kubestellar.io/v1
kind: AgentDefinition
metadata:
  name: scout
spec:
  backend: copilot
  model: claude-sonnet-4-6
YAML
```

That file shows the two keys every definition needs. The full schema —
every key both the portable document and the bare per-agent file accept,
with defaults and which backends honor each — is in
[`docs/agent-definitions.md`](docs/agent-definitions.md).

Then run it:

```sh
export CRUX_DEFS=./defs             # where crux looks for definitions
crux run scout                      # start scout and stream its output; Ctrl-C stops it
```

From a second terminal, while it is running:

```sh
crux ps                             # what is running
crux logs -n 50 scout               # the last 50 lines of its screen
crux kick scout "look at issue 42"  # send it work
crux stop scout                     # stop it
```

While `crux run` is still active, `crux ps` should list `scout`; `crux logs
-n 50 scout` should show the agent's startup or prompt. Output varies by
backend. If startup fails, check `command -v tmux` and `command -v copilot`,
then run and authenticate the agent CLI directly before retrying. Do not send
the example issue task until you have a repository and task you intend it to work on.

`crux run` prints `started scout` as soon as the start request is accepted,
before the launch outcome is known, so `started` does not mean the CLI came
up. A launch crux parks as failed (an unknown backend name, a backend CLI that
is not installed, a missing API key or inference endpoint) streams nothing:
`crux run` and `crux logs` stay empty, and `crux ps` shows `failed` with no
reason. The reason is in two places:

- the `WARN` line on `crux run`'s stderr, which names the backend and the
  error (for example `msg="backend binary not found" ... backend=nonexistent-cli`);
- a `HIVE LAUNCH FAILED: <reason and remedy>` line crux types into the agent's
  tmux session, which also says what to change. Read it with
  `tmux attach -t hive-scout` (detach with `Ctrl-b d`) or
  `tmux capture-pane -p -t hive-scout`.

Fix the definition, stop the run, and start it again.

Agent files live under `--workdir` (default `$HIVE_WORK_DIR`, then
`$HOME/.crux`). While `crux run` is in the foreground it opens a small
control socket in that folder, and `ps`, `logs`, `kick` and `stop` use it
to reach the live agent.

## Run it as a service

`crux serve` keeps the runtime up and exposes it over HTTP+JSON, so other
programs (or you, from another shell) can drive it:

The example assumes `/run/crux` already exists and is writable by the service
user; it is not normally writable by an ordinary macOS or Linux user.
For a local trial, use a socket path in a private directory you own instead
and set `CRUX_SERVER` to that same path. Do not make a shared socket world-writable.

```sh
# Serve on a unix socket. A unix socket is a file on disk that two
# programs on the same machine use to talk to each other.
crux serve --socket /run/crux/crux.sock

# From another shell, point the CLI at it.
export CRUX_SERVER=/run/crux/crux.sock
crux ps
crux run ./defs/scout.yaml
crux logs -f scout                  # follow its output
```

`--listen 127.0.0.1:PORT --token T` adds a loopback TCP listener. It
refuses to start without a token. Set `CRUX_TOKEN` instead of passing
`--token` each time. The routes are documented in the
[`crux serve`](docs/crux-serve.md) page; the Go client lives in
`github.com/hivecommons/crux/api`.

`crux serve` starts the pinned-checkout work service **off**: until it is
given an allowlist, every `crux checkout add` against it is refused. Turn
it on with `--checkout-allow`, a comma-separated list of repository URL
prefixes the service may clone (`$CRUX_CHECKOUT_ALLOWLIST` stands in for
the flag). `--checkout-dir` says where the checkouts live (default
`$CRUX_CHECKOUT_DIR`, then `<workdir>/checkouts`) and
`--checkout-max-bytes` caps a checkout's clone plus worktree (default
`$CRUX_CHECKOUT_MAX_BYTES`, then 5 GiB). Two more flags configure the
serving side: `--operator-name` names the principal behind the control
token on the work-services routes (default `$CRUX_OPERATOR_NAME`, then
`operator`), and `--runs-config` points at an opt-in contained-run backend
configuration file (default `$CRUX_RUNS_CONFIG`).

Programs other than you can drive a serve too. The work services
([#114](https://github.com/hivecommons/crux/issues/114)) — pinned
checkouts, contained runs, human gates, the command log, turn signals,
schema-checked agent steps and saved run results — let a driver run work
through crux and get proof of what happened. If you are writing one,
[`docs/work-services-integration-guide.md`](docs/work-services-integration-guide.md)
is the document to wire up from: the verbs with copy-pasteable requests,
auth in both flavors, and the failure drills to run before trusting your
wiring.

When a running service misbehaves (`/v1/health` fails, an agent is stuck,
a release has to be withdrawn), start from the
[runbooks index](runbooks/README.md).

## How it fits with Hive

Hive is a system that runs a whole team of agents against a set of
repositories, with a governor that decides what runs, a dashboard, review
and evidence. Crux is the part of Hive that touches the agent processes.
Hive is its first user and can run Crux as a sidecar: a second process
that sits next to Hive and is reached over the unix socket from
`crux serve`. In-process is still Hive's default, and stays so through
Hive's v7 cutover; what would graduate the sidecar mode is defined in the
[graduation checklist](docs/sidecar-graduation.md), whose open rows (G4 to
G7) are deferred until 2027-06-25 or until a host needs Crux in a separate
process, whichever comes first
([#467](https://github.com/hivecommons/crux/issues/467)). Nothing in Crux
depends on Hive. Hive's
[security model](https://github.com/hivecommons/hive/blob/v6/src/docs/security-model.md)
lists the controls, which ones belong to Crux, and what is still missing.

## Governance without Hive

The wiring above — proxy, tool approval enforcement, sandbox launch, push
broker — is a control plane's worth of work, and Hive is the one control
plane that ships it today. If you are not Hive, what crux offers you is
supervision (`crux run`, kicks, the watchdog, restarts) plus the four
domain-neutral mechanisms that stack is built from. They are ordinary Go
packages in this module, they import nothing of Hive, and they are the
supported way for a third party to govern an agent system without adopting
Hive's control plane:

| Package | The question it answers |
|---|---|
| [`effectledger`](effectledger/) | Did the external write happen, and is it safe to try again? Intent is journalled before the call, the outcome settles as Applied, NotApplied or Unknown, and an Unknown effect is refused until a caller-supplied Reconciler establishes what actually landed. |
| [`audit`](audit/) | Can someone verify afterwards what happened? An append-only, hash-chained record of actions; `audit.Verify` checks the whole chain offline, with no crux runtime running. |
| [`gate`](gate/) | Can ordered checks sit in front of an action? Each `gate.Hook` answers Allow, Deny or Hold; the pipeline fails closed and owns no policy. |
| `sandbox` profiles ([`sandbox/profile.go`](sandbox/profile.go)) | Can untrusted work launch with a known boundary? A `sandbox.Profile` declares the runtime, image, mounts, network policy, secret sources and limits; `Profile.Run` runs a command under it. |

`examples/effectdemo/` is the runnable consumer that is deliberately not
Hive-shaped: it admits one write through a `gate` pipeline (a size rule
that refuses an oversized payload first), launches the writer under a
`sandbox.Profile`, pushes the write through the effect ledger, reconciles
the ambiguous failure against the note the writer left behind, records the
outcome in the audit chain and verifies the chain. From a checkout:

```sh
go run ./examples/effectdemo
```

The packages carry a stability promise ahead of their version number: CI
diffs their exported surface against the last tagged release, nothing
ships a removal or an in-place change outside a major-version decision,
and every change is recorded in the
[API changelog](runbooks/API-CHANGELOG.md). The roadmap's
[stability bar](runbooks/ROADMAP.md) defines what has to be true before
they are called 1.0.

Standalone crux being supervision plus these packages is a scope decision,
not an unfinished wire-up. The roadmap's
[admission test](runbooks/ROADMAP.md) lets a mechanism grow a runtime-level
surface — a one-command "governed standalone" preset — only once a named
second consumer has committed to adopting it, so that preset is
intentionally not built yet. The decision and its reasoning are recorded in
[#224](https://github.com/hivecommons/crux/issues/224). If you are building
a governed agent system on these packages, open an issue and say so: that
tracked commitment is what turns the preset into a work item. A bounded
survey of the plausible consumers (2026-12-29) found none ready to
commit — the survey and its record are in the roadmap's
["The second-consumer criterion is inbound-only"](runbooks/ROADMAP.md)
section — so until one does, that invitation is the criterion's only
live path.

## The config surface keeps Hive's names

Crux's code imports nothing of Hive, but its configuration surface
speaks Hive's vocabulary, and that is a decision, not a leftover. The
definition files are `apiVersion: hive.kubestellar.io/v1`; the work dir
default chain is `--workdir`, then `$HIVE_WORK_DIR`, then `$HOME/.crux`;
the host callback flag is `crux serve --hive-callback`; and the sandbox
pods crux creates in a cluster carry reserved labels under the
`hive.kubestellar.io/` prefix. A third party embedding crux today writes
Hive-grouped YAML and sets `HIVE_*` variables.

The names stay because the definition format is deliberately kept
field-for-field with Hive's `pkg/defsrc.AgentDefinition`
([`defs/definition.go`](defs/definition.go)) — a document written for one
loads in the other — and because no consumer other than Hive exists yet:
renaming would spend effort nobody has asked for and fork a format Hive
depends on. This vocabulary is the permanent public contract. The bar for
revisiting it is the same one the governance scope decision above
recorded — a named second consumer committing to the roadmap's
[admission test](runbooks/ROADMAP.md), at which point Hive-branded config
becomes their adoption friction too — and any crux-owned names adopted
then (a `crux.*` API group, `CRUX_WORK_DIR`, a neutral callback flag)
would ship as backwards-compatible aliases, never as renames. The
decision and its reasoning are recorded in
[#277](https://github.com/hivecommons/crux/issues/277).

## Commands

| Command | What it does |
|---|---|
| `crux run <definition.yaml \| agent>` | Start an agent, stream its output, stop it on Ctrl-C. `--detach` returns right away. |
| `crux ps` | List running agents. `--json` for machine output. |
| `crux logs <agent>` | Show recent output. `-n N`, `--buffer`, `--full`, `--json`; `-f` follows when using `--server`. |
| `crux kick <agent> <message \| ->` | Send work to an agent. `-` reads the message from stdin. |
| `crux stop <agent>` | Stop an agent. |
| `crux serve` | Serve the runtime over HTTP+JSON. `--socket`, `--listen`, `--token`, `--hive-callback`, `--lanes-config`, `--operator-name`, `--checkout-allow`, `--checkout-dir`, `--checkout-max-bytes`, `--runs-config`. |
| `crux runs start\|status\|cancel\|list\|restart\|history` | Contained command runs on a `crux serve` and their saved results. Needs `--server`. |
| `crux checkout add\|rm\|list` | Pinned checkouts under `<workdir>/checkouts`. `-allow` or `$CRUX_CHECKOUT_ALLOWLIST` limits which repos may be added. The serving `crux serve` needs `--checkout-allow` (or `$CRUX_CHECKOUT_ALLOWLIST`); without it the checkout service is off. |
| `crux gate open\|list\|answer\|wait` | Human gates on a `crux serve`: a run waits until a person answers. Needs `--server`. |
| `crux cmdlog list\|show <run>` | The commands a contained run dispatched. Needs `--server`. |
| `crux signal emit\|list <run>` | A contained run's turn signals: where the turn is and how it ended. Needs `--server`. |
| `crux step run\|list\|show <run>` | Schema-checked agent steps inside a `runs start --profile agent` session. Needs `--server`. |
| `crux agy-turn` | Internal. The runtime types this into a pane itself; do not run it by hand. |
| `crux claude-turn` | Internal. One headless Claude Code turn for an agent with `headless_turns`; do not run it by hand. |
| `crux cline-turn` | Internal. One bounded Cline CLI turn run by the runtime for `backend: cline`; do not run it by hand. |
| `crux job-bridge` | Internal. A Kubernetes Job's container command; Hive runs it, not you. |
| `crux substrate-bridge` | Internal. An Agent Substrate actor's entrypoint, serving the bridge Hive drives kicks through; Substrate runs it, not you. |
| `crux --version` | Print the version. |

Each of `runs`, `gate`, `cmdlog`, `signal` and `step` prints its own flags
with `crux <command> help`; `crux --help` covers `checkout`.

Those commands plus `checkout` are the work services: the execution and
evidence layer of the work-services RFC
([#114](https://github.com/hivecommons/crux/issues/114)),
built so a program other than Hive can run work through crux — pin a
checkout, run it contained, hold it at a human gate, read the command log
and turn signals, run schema-checked steps — and get saved records of
what happened. The finish line the RFC set for them, a first end-to-end
driver, is a tracked commitment: the Nous v2 session backend
([#444](https://github.com/hivecommons/crux/issues/444)), parked with a
keep/drop-by date of 2027-06-25. Its crux-side
prerequisites are met: the release decision
([#256](https://github.com/hivecommons/crux/issues/256)) is settled and
the tagged release to build it against is the current one the
[Status](#status) section names, and the
[integration guide](docs/work-services-integration-guide.md) it wires up
from is in this repository. What remains is the driver itself, which is
built outside crux. The work-card contracts companion spec
stays parked behind that first product-to-product handoff, as the RFC
already says.

Global flags: `--workdir`, `--defs` (same as `--config`), `--socket`,
`--local`, `--server`, `--token`, `--log-level` (the level the runtime's and
`serve`'s stderr logs filter at: `debug`, `info`, `warn` or `error`; the
default `warn` drops Info-level operational records such as watchdog
restarts, so raise it to `info` when debugging a stalled fleet). Environment
variables that stand in for them: `CRUX_DEFS`, `CRUX_SERVER`, `CRUX_TOKEN`,
`CRUX_LOG_LEVEL`. (`CRUX_SOCKET` is not used for
the global `--socket`; it sets the listening socket for `crux serve --socket`.
`CRUX_LANES_CONFIG` is the default for `crux serve --lanes-config`.)

## Status

Current release: v0.7.0. This is early software. This line is the single
source for the current release: the versioned install commands above and
the [integration guide](docs/work-services-integration-guide.md) name
the version it states, and a version is stated here only once its tag
has been pushed.

Releases are the consumer surface for the install paths above: one is cut
from `main` every two weeks whenever anything user-visible has merged —
the policy, including what tags do and do not promise, is in
[CONTRIBUTING.md](CONTRIBUTING.md#releases). Hive itself consumes crux on
`main` by pseudo-version pin, not through releases.

What works today: the `crux` CLI (`run`, `ps`, `logs`, `kick`, `stop`),
`crux serve` with its HTTP+JSON API and Go client, remote mode with
`--server`, and the release train (archives, container image, cosign
signatures).

- The GitHub credential custody goal is met. Hive holds the long-lived
  GitHub key, and Crux asks Hive for short-lived, scoped GitHub tokens.
  Vendor logins are accepted as deliberately host-held. The
  [credential custody ledger](docs/credential-custody.md) records why.

What is not there yet:

- Hive does not use the sidecar by default. In-process stays the default
  until the [graduation checklist](docs/sidecar-graduation.md) is met and
  the flip decision is taken. Its rows G4 to G7 are deferred: the decision
  is due by 2027-06-25, or sooner if a host needs Crux in a separate
  process, and no sidecar canary runs meanwhile.
- The per-task sandbox is opt-in. Four runtimes ship, all opt-in: a
  rootless Podman container (the default), a Kubernetes Job, and the
  stronger OpenShell and Agent Substrate runtimes from
  [ADR-0026](https://github.com/hivecommons/hive/blob/v6/src/docs/adr/0026-sandbox-runtime-selection.md).
  OpenShell and Substrate enforce egress, but ADR-0026 measured
  OpenShell slower than the Job runtime (cold 1.67×, warm 2.4×).
  Substrate's latency stays unmeasured by a recorded decision, not
  pending work ([#548](https://github.com/hivecommons/crux/issues/548)):
  no Agent Substrate deployment is available to measure against, so no
  Substrate latency number is claimed and the qualified guidance that
  follows is the standing answer; the measurement can be added when an
  operator provides one. They stay opt-in, and Podman
  and the Job remain the recommended runtimes for isolation. Pick a
  stronger runtime only when your egress-enforcement needs justify the
  latency cost.
- No tenancy, quotas or multi-user auth: one runtime, one owner. This is a
  recorded non-goal, not pending work (see
  [`runbooks/ROADMAP.md`](runbooks/ROADMAP.md#non-goals)). The opt-in
  [lane routes](#opt-in-lane-routes) draw the one boundary Crux does keep:
  a per-project credential, separate from the admin socket and token.
- Standalone `crux run` does not set up the proxy, tool approval, sandbox
  or model routing for you. The governance crux does ship standalone is the
  four Go packages in [Governance without Hive](#governance-without-hive),
  not `crux run` features.
- No consumer outside Hive drives the work services yet. The first
  end-to-end driver — the Nous v2 session backend — is the tracked
  commitment in [#444](https://github.com/hivecommons/crux/issues/444),
  parked with a keep/drop-by date; see [Commands](#commands) for its
  sequencing.

The staged split was tracked in
[hivecommons/hive#14138](https://github.com/hivecommons/hive/issues/14138),
which closed on 2026-10-26. Its one unchecked decision item — whether Hive
consumes the serve API — is carried by the
[sidecar graduation checklist](docs/sidecar-graduation.md). The design record is
[`src/docs/design/crux.md`](https://github.com/hivecommons/hive/blob/v6/src/docs/design/crux.md).

## What crux exposes

**Go integrator reference starts here.** If you only want to operate agents,
the [commands](#commands), [service setup](#run-it-as-a-service), and
[runbooks](runbooks/README.md) are enough. The remaining interfaces and routes
are for programs embedding or calling Crux.

<details>
<summary>Advanced: Go interfaces, HTTP routes, host callbacks, and packages</summary>

Crux has three layers you can build on. Each one is a Go package in this
repository. The first is the Go interface. The second is the same thing
over HTTP. The third is what crux asks the host for in return.

### 1. `crux.Runtime`, the Go interface

`crux.Runtime` lives in [`runtime.go`](runtime.go). It runs in the same
process as the host by default, and can also be backed by the API in
layer 2 (`CRUX_MODE=sidecar`, where `runtime.New` returns a
`client.Runtime`), with no change to the caller. It is made of
eleven smaller interfaces, one per job:

| Role | Methods |
|---|---|
| `Lifecycle` | `Start`, `Stop`, `Restart`, `RestartWithBootstrap`, `RestartAfterModelChange`, `Pause`, `PauseBy`, `Resume`, `IsPaused`, `ResetRestartCount` |
| `Observer` | `GetStatus`, `GetStatusFast`, `AllStatuses`, `ResolveAgent`, `GetOutput`, `GetBufferOutput`, `CaptureFullLog`, `FullLogHeader` |
| `Kicker` | `SendKick`, `SendKickAsync`, `SendKickWithSource`, `ValidateKick`, `KickDispatchState`, `ListKickLogs`, `ReadKickLog`, `SetKickObserver` |
| `Definitions` | `AddAgent`, `RemoveAgent`, `UpdateConfig`, `ReconcileAgents`, `SetModelOverride`, `SetBackendOverride`, `PinCLI`, `PinModel`, `UnpinCLI`, `UnpinModel`, `ClearModeOverrides`, `SyncModeFiles`, `RefreshInferenceRoutes` |
| `Fleet` | `BreakerState`, `EngageBreaker`, `ReleaseBreaker`, `SetACMMLevel`, `GetACMMLevel` (the fleet trust level), `RelaunchBobAgentsAwaitingKey`, `SharedDevUID` |
| `Credentials` | `SubmitLoginCode`, `CopilotToken`, `CopilotTokenSource`, `SetCopilotToken`, `ActivateCopilotToken`, `ReloadClaudeToken`, `ClaudeCredentialCandidatePaths`, `OmpAgentHomes` |
| `Resumer` | `ResumeHandle`, `SendResumeKick`, `SessionID`, `SessionMissing` |
| `Supervisor` | `GovernorMayStart`, `MarkStartupLaunchQueued`, `CheckAndRestartCrashedAgents`, `ConsentWedgedAgents`, `RefreshAgentTokens`, `RefreshAgentTokenFor`, `AgentCredentialRefreshable`, `AgentHasValidCredential`, `AgentCapabilities`, `EffectiveBackend`, `InvocationMetadata`, `RestartTelemetry`, `StartFailureState`, `ProviderErrorBackoffRemaining`, `PauseByCause`, `ArchiveAllKickLogs`, `CountAgentsWithModel`, `CrashOOMSuspected`, `BackendAuthAvailable`, `AgentAuthAvailable`, `SendGitHubAPIBudgetNudge`, `RecordAudit`, `TrajectoryAgents` |
| `Restorer` | `SeedPauseState`, `SeedRestartTelemetry`, `SeedTurnLoss`, `SeedLastKick`, `SeedKickHistory`, `RestoreBreaker` |
| `Background` | `StartAgentTokenRefresh`, `StartCredentialWatchdog`, `StartCopilotSessionRefresh`, `StartTranscriptActivityRefresh`, `StartRepeatFailureMonitor` |
| `Authorizer` | `AuthorizePROpen`, `AuthorizePushBranch`, `AuthorizeIssueOpen`, `AuthorizeMerge`, `AuthorizeReviewRequest` |

In short: `Lifecycle` starts and stops agents. `Observer` reads their state
and screen. `Kicker` sends them work. `Definitions` edits what they are.
`Fleet` acts on all of them at once. `Credentials` handles logins.
`Resumer` picks a past session back up. `Supervisor` is the crash, OOM and
token-refresh loop, plus the telemetry and audit the host reads.
`Restorer` reloads saved state after a restart. `Background` starts the
long-running refresh loops; a runtime may also implement the optional
`BackgroundLoopReporter`, which `GET /v1/health` uses to report each loop's
last tick and whether it has gone stale; a stale loop turns the route's
answer 503, so a prober reading only the status code sees the degradation.
`Authorizer` says yes or no before an agent
opens a PR, pushes, opens an issue, merges, or asks for review.

You get one from `agent.AsRuntime(agent.NewManager(...))`. See
[`docs/MODULE.md`](docs/MODULE.md) for a full example. The [session layer research](docs/session-layer-research.md) records the tmux
requirements, measured overhead and candidate alternatives; [tmux history retention](docs/tmux-history-retention.md) records what the retained scrollback costs at 50 sessions and why the default is 20000 rows.
[`docs/crux-tmux.md`](docs/crux-tmux.md) describes running the sessions on libghostty instead of tmux (`CRUX_SESSION_BACKEND=libghostty`).
[`docs/dashboard-user-sessions.md`](docs/dashboard-user-sessions.md) lists the uid range, groups and directories a host provisions for dashboard user sessions (`HIVE_SESSION_UID_BASE`, `HIVE_SESSIONS_GID`, `HIVE_SESSIONS_*`).

### 2. The wire API

`crux serve` puts the same runtime behind HTTP+JSON under `/v1`, on a unix
socket by default. The contract is in [`api/api.go`](api/api.go) and
[`api/runtime.go`](api/runtime.go). [`api/wire.go`](api/wire.go) holds the
address forms. [`api/runtime.go`](api/runtime.go) also has
`api.RuntimeRoutes`, a table that maps every `crux.Runtime` method to its
route. The server itself is in [`serve/`](serve/).

Routes that mirror a CLI verb:

| Route | Verb | What it does |
|---|---|---|
| `/v1/health` | GET | Server is up. Agent count, uptime, hive callback state, server build. 503 naming the cause when the session program is missing, the lane broker is disconnected or a background loop has gone stale. |
| `/v1/agents` | GET | List agents (`crux ps`). |
| `/v1/agents` | POST | Add a definition and start it (`crux run`). |
| `/v1/agents/{name}` | GET | One agent's status. |
| `/v1/agents/{name}` | DELETE | Forget an agent's definition. |
| `/v1/agents/{name}/logs` | GET | Recent output. `?source=pane\|buffer\|full`, `?n=`, `?follow=1` streams; a chunk that follows lost lines carries `gap` (`cause`, and `lines` when the count is known). |
| `/v1/agents/{name}/kick` | POST | Send work (`crux kick`). |
| `/v1/agents/{name}/kick` | GET | State of the last async kick. |
| `/v1/agents/{name}/stop` | POST | Stop it (`crux stop`). |
| `/v1/events` | GET | Runtime events as a stream. A subscriber more than 64 events behind is dropped and its stream ends; re-sync via `GET /v1/agents`. |

Per-agent routes for the rest of the runtime:

| Route | Verb | What it does |
|---|---|---|
| `/v1/agents/{name}/start` | POST | Start a defined agent. |
| `/v1/agents/{name}/restart` | POST | Restart, with an optional bootstrap prompt. |
| `/v1/agents/{name}/pause` | POST | Pause, with a trigger, reason, actor and cause. |
| `/v1/agents/{name}/resume` | POST | Lift a pause. |
| `/v1/agents/{name}/restart-count` | DELETE | Reset the crash-loop counter. |
| `/v1/agents/{name}/snapshot` | GET | Full status snapshot. |
| `/v1/agents/{name}/kick/validate` | POST | Say why a kick would be refused, without sending one. |
| `/v1/agents/{name}/kicklogs` | GET | List archived kick logs. |
| `/v1/agents/{name}/kicklogs/{id}` | GET | Read one kick log. |
| `/v1/agents/{name}/definition` | PUT | Replace the agent's config. |
| `/v1/agents/{name}/overrides` | PUT | Set the model or backend override. |
| `/v1/agents/{name}/pins/{cli\|model}` | PUT, DELETE | Pin or unpin the CLI version or model. |
| `/v1/agents/{name}/login-code` | POST | Type a device-flow login code. |
| `/v1/agents/{name}/session` | GET | Session id and resume handle. |
| `/v1/agents/{name}/session/kick` | POST | Kick a named past session. |
| `/v1/agents/{name}/supervision` | GET | Supervisor reads: capabilities, backend, restart and failure state, auth. |
| `/v1/agents/{name}/tokens/refresh` | POST | Re-mint this agent's GitHub token. |
| `/v1/agents/{name}/nudge` | POST | Send a nudge that does not count as a kick. |
| `/v1/agents/{name}/seed` | POST | Reload saved pause, restart, kick and turn-loss state. |
| `/v1/agents/{name}/watchdog` | GET | Watchdog observation and last production. |
| `/v1/agents/{name}/watchdog/conditions` | PUT | Set the agent's watchdog conditions. |

Fleet-wide routes:

| Route | Verb | What it does |
|---|---|---|
| `/v1/snapshots` | GET | Snapshot of every agent. |
| `/v1/definitions` | POST | Add a definition without starting it. |
| `/v1/definitions/reconcile` | POST | Add any definitions the runtime does not know yet. |
| `/v1/fleet` | GET | Trust level, shared uid, consent-wedged agents, agent counts. |
| `/v1/fleet/breaker` | GET, PUT | Read, or restore, the fleet breaker. |
| `/v1/fleet/breaker/engage` | POST | Pause every running agent. |
| `/v1/fleet/breaker/release` | POST | Resume the agents the breaker paused. |
| `/v1/fleet/acmm` | PUT | Set the fleet trust level. |
| `/v1/fleet/modes/sync` | POST | Rewrite agent mode files for a trust level. |
| `/v1/fleet/modes/clear` | POST | Drop mode overrides for named agents. |
| `/v1/fleet/inference/refresh` | POST | Re-resolve routes for a gateway backend. |
| `/v1/fleet/relaunch-bob` | POST | Relaunch Bob agents parked on a missing key. |
| `/v1/fleet/startup-queued` | POST | Record the host's staggered boot queue. |
| `/v1/fleet/restart-crashed` | POST | Relaunch crashed agents. |
| `/v1/fleet/tokens/refresh` | POST | Re-mint every agent's GitHub token. |
| `/v1/fleet/kicklogs/archive` | POST | Rotate every agent's kick log. |
| `/v1/credentials/copilot` | GET, PUT | Read or set the shared Copilot token. |
| `/v1/credentials/claude` | GET | Where crux looks for Claude credentials. |
| `/v1/credentials/claude/reload` | POST | Re-read the Claude credential store. |
| `/v1/credentials/omp/homes` | GET | The HOME of every omp agent, where its sign-ins live. |
| `/v1/backends/{backend}/auth` | GET | Whether a backend has credentials. |
| `/v1/audit` | POST | Append a host action to the audit trail. |
| `/v1/trajectory` | GET | Running agents with intent and transcript. |
| `/v1/authorize` | POST | Ask before a PR open, push, issue open, merge or review request. |
| `/v1/watchdog/agents` | GET | Agent names the watchdog should observe. |

`api.Client` in [`api/client.go`](api/client.go) wraps the CLI-shaped
routes: `Health`, `List`, `Get`, `Run`, `Logs`, `FollowLogs`, `Kick`,
`Stop`, `Events`, `WaitReady`, `Status` and `Address`. `Do` reaches any
other route. [`api/client`](api/client) goes one step further:
`client.Runtime` is a full `crux.Runtime` over the API, and is what
`runtime.New` returns when `CRUX_MODE=sidecar`.

#### Wire API compatibility

The wire API is **same-version only**: a client and a server must come
from the same release, or from the same commit. The `v1` in the route
paths is a namespace, not a compatibility promise — routes are still added
during 0.x, and no route change is marked as breaking. The server states
its build on `/v1/health` (`build`, what `crux --version` prints in the
serving process), and the clients this repository ships check it:
`crux --server` warns on stderr when the server's build is known and
differs from its own, and `client.Runtime` (the sidecar mode) logs the
same warning through its `Logger` on `Ready` and offers `CheckVersion`
for a host that wants to refuse the skew instead of warning. A build
without a version — a plain `go build`, which reports `dev` — names no
release and no commit, so it is never warned about. Revisit this when a
second consumer exists or the governance packages' stability bar
([#251](https://github.com/hivecommons/crux/issues/251)) reaches the wire
API: the alternative is a supported skew window (a client from release N
against a server from N or N-1) with a CI lane that builds the two sides
from different commits.

#### Opt-in lane routes

The `/v1/lanes` routes are only present when `crux serve` is started with
`--lanes-config` (or `$CRUX_LANES_CONFIG` set). They live in a separate
project-authenticated auth domain; neither the unix socket nor the legacy
admin token grants lane access — each request must carry a project
credential in the Bearer token. The full contract, including delivery group
semantics, receipt fencing, and replay, is at
[`docs/crux-lanes.md`](docs/crux-lanes.md).

| Route | Verb | What it does |
|---|---|---|
| `/v1/lanes` | GET | Registry of available lanes. |
| `/v1/lanes/{lane}/publish` | POST | Publish a message to a lane. |
| `/v1/lanes/{lane}/events` | GET | Replay messages from a lane. |
| `/v1/lanes/{lane}/groups/{group}/claim` | POST | Claim delivery of a group. |
| `/v1/lanes/{lane}/groups/{group}` | GET | State of a delivery group. |
| `/v1/lanes/{lane}/groups/{group}/recover` | POST | Recover a group. |
| `/v1/lanes/{lane}/groups/{group}/{ack\|nack\|renew}` | POST | Ack, nack, or renew a receipt. |

### 3. The hive callback, what crux asks the host for

This layer runs the other way. Crux never holds a long-lived GitHub key, a
canary list, or any other secret the host owns. It asks the host for each
one when it needs it. The contract is in
[`api/callback/callback.go`](api/callback/callback.go). The host serves
it; crux calls it with `crux serve --hive-callback`. The core set is
`callback.Capabilities`. The rest are optional halves the host may add.
Every call fails closed: if the host is down or says no, crux treats it as
a refusal.

| Method | What the host provides |
|---|---|
| `MintToken` | A short-lived, scoped GitHub token. |
| `MintAgentToken` | A token for one agent at its trust tier. |
| `BobCredential` | The IBM Bob API key and where it came from. |
| `LinearCredential` | The Linear credential to inject. |
| `CreatePR` | Opens a pull request as the host's GitHub App. |
| `RecordREST` | Records one relayed GitHub REST response for accounting. |
| `RateLimit` | The shared GitHub rate-limit bucket snapshot. |
| `RecordUsage` | Records inference token usage. |
| `ScanCanary` | Scans a GitHub write body for planted canaries. |
| `ScanText` | Scans tool payload text. |
| `ReportCondition` | Takes a runtime condition, raised or cleared. |
| `Policy` | One snapshot of the host's policy settings. |
| `RepoAutoMergeEnabled` | Whether one repository allows auto-merge. |
| `SetInferenceRoute` | Tells the host's inference proxy which upstream to use for one agent. |
| `ClearInferenceRoute` | Removes that route. |
| `BeginEffect` | Admits or denies one external write before crux performs it. |
| `EndEffect` | Records how that write turned out. |
| `Configured` | Says whether the host has a given capability at all. |

### Packages shipped with it

- `agent`: the manager. tmux sessions, launch, restarts, kicks. The
  launch dispatch in `agent/backend_launch_cmd.go` builds a
  backend-specific command for the engines it knows by name (claude,
  copilot, gemini, agy, pi, goose, bob, codex, omp, opencode, cline);
  the remaining `config.CLIBackends` entries (aider, kilo, muse,
  openhands, omnigent, qwen, crush, droid, codewhale, kiro, grok,
  hermes, openclaw) launch as a bare binary. `CLIBackends` in
  `config/agent_runtime.go` is the canonical backend list — treat it,
  not this sentence, as the source of truth.
- `proxy`: the GitHub and inference proxy. Policy enforcement at the tool
  boundary: every agent write to GitHub and every model call goes through
  it, with budgets and deny rules. It is deliberately forge-specific —
  GitHub, Linear and inference mediation as Hive wires it; a third party
  composes governance from the domain-neutral mechanisms instead (see
  "The MITM proxy stays forge-specific" in
  [`runbooks/ROADMAP.md`](runbooks/ROADMAP.md)).
- `sandbox`: the opt-in per-task rootless Podman container, with no
  credentials inside. The same package also ships the stronger OpenShell
  and Agent Substrate runtimes (ADR-0026), opt-in via `sandbox.runtime`.
- `kubejob`: the same sandbox as a Kubernetes Job.
- `toolapprove`: the allow list of what an agent may call. It sorts tool
  calls into read-only, GitHub write, PR open and PR merge, and scans
  their text.
- `skillreg`: a local registry of named, versioned agent skills.
- `inference`: works out where an agent's model calls go and how they log
  in. This layer — with `openrouter` and `watsonx` below — is
  deliberately Hive-coupled plumbing, not supported surface: Hive wires
  the routes and owns the provider credentials, and a plain `crux run`
  turns none of it on (see "The inference layer stays Hive-coupled
  plumbing" in [`runbooks/ROADMAP.md`](runbooks/ROADMAP.md)).
- `openrouter`: the OpenRouter scan-to-fund flow that gets a scoped key.
  Hive-coupled plumbing, same scope as `inference`.
- `watsonx`: swaps an IBM Cloud API key for a short-lived IAM token.
  Hive-coupled plumbing, same scope as `inference`.
- `taskmcp`: the read-only, task-scoped MCP handler and wire types a host
  serves to its agents. Hive-coupled plumbing, not supported surface: nothing
  in crux mounts it (see [`docs/task-mcp.md`](docs/task-mcp.md)).
- `watchdog`: the per-agent liveness and readiness loop that heals stalls.
- `trajectory`: a second-model check that an agent is still on task.
- `logscrub`: a log handler that masks tokens and other secrets.
- `pushbroker`: the trusted step that pushes a sandboxed agent's work with
  credentials the sandbox never sees.
- `lanes`: opt-in JetStream durable event/work lanes with project ACLs,
  replay, claimable delivery groups and fenced receipts.
- `gitidentity`: the git identity each agent commits as.
- `agentmode`: the ladder of GitHub permission tiers, one per trust level.
- `agentparse`: parsers for the tables and lists agents print.
- `agentsmd`: reads a repository's `AGENTS.md` and its inline skills.
- `hivecap`: the runtime-side adapters for the hive callback.
- `serve`, `cli`, `cmd`: the HTTP server, the `crux` command, and the binary.

</details>

## Contributing

Crux is developed in this repository. Open issues and pull requests here;
[CONTRIBUTING.md](CONTRIBUTING.md) has the details. Until 2026-12-14 the Go
code was a copy of `src/crux` in
[hivecommons/hive](https://github.com/hivecommons/hive), published by a sync
workflow; that mirror was retired in
[hivecommons/hive#23890](https://github.com/hivecommons/hive/pull/23890).
`v0.4.0` was the last release cut from that copy; `v0.5.0` and later are cut
here.

Hive `v6` still carries an in-tree copy of this module at `src/crux`. The
option-B freeze of that copy decided on 2026-12-23
([#255](https://github.com/hivecommons/crux/issues/255)) was reversed by
the owner's update there the next day — the hive pull request that would
have enacted it
([hivecommons/hive#26580](https://github.com/hivecommons/hive/pull/26580))
closed without merging — so changes to v6's in-tree copy stay allowed and
developing Crux here first is preferred but not enforced. Hive `v7`
consumes this repository directly as a Go module.

CI here is the gate for this code: build, vet, `go test -short -race`,
per-package coverage floors
([`.github/scripts/coverage-floors.sh`](.github/scripts/coverage-floors.sh)),
golangci-lint, govulncheck, the gosec ratchet (a finding
[`.github/gosec-baseline.txt`](.github/gosec-baseline.txt) does not carry
fails the lane), action-pin resolution, the Go
file-size ratchet, a `crux serve` smoke and a goreleaser snapshot. The test
run also re-derives this README's factual tables from the code (the role
table, Commands table, backend list, serve flags and the paths it names),
so a README that falls behind the code fails CI.

Commits must be signed off (`git commit -s`, the DCO), and PR titles start
with an emoji: ✨ feature, 🐛 fix, 📖 docs, 🌱 chore, ⚠️ breaking. Releases
are cut by pushing a `vX.Y.Z` tag here; when Hive wants a specific tag
instead of `main`, it runs `go get github.com/hivecommons/crux@vX.Y.Z`.

Questions? Join the [Hive Commons Discord](https://hivecommons.dev/discord).
Want to see the hive at work? [Watch the hive live on Twitch](https://www.twitch.tv/hivecommons).
Want to talk to the maintainers live? Join the biweekly [Hive Commons community meeting](https://docs.hivecommons.dev/docs/community/meetings).

## Licence

Apache-2.0. Open source under Hive Commons.
