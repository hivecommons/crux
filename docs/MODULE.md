# Crux

Crux is an agent runtime: it starts coding agents (Copilot, Claude, Codex,
Gemini and other CLIs) in managed tmux sessions, feeds them work ("kicks"),
watches their output, restarts or stops them, and exposes all of that as a
Go interface, a command line and a local HTTP+JSON API. It is the runtime
inside [Hive](https://github.com/hivecommons/hive) and is built to run on
its own: this repository is the Go module
`github.com/hivecommons/crux` and imports nothing else in the Hive
repository. (Until 2026-12-14 it was published from Hive's `src/crux` by a
sync workflow; that mirror was retired in
[hivecommons/hive#23890](https://github.com/hivecommons/hive/pull/23890)
and PR #192 here, and this tree is now the source of truth.)

The design record and the boundary rules are in Hive's
[`src/docs/design/crux.md`](https://github.com/hivecommons/hive/blob/v6/src/docs/design/crux.md);
the operator pages are Hive's
[`crux-cli.md`](https://github.com/hivecommons/hive/blob/v6/src/docs/crux-cli.md)
and this repository's [`crux-serve.md`](crux-serve.md). The wire contract
of `crux serve` — every route, its auth model, its failure semantics — is
[`crux-serve.md`](crux-serve.md). Forge-neutral durable event/work lanes
are described in [`crux-lanes.md`](crux-lanes.md).

## What is in the module

| Package | Role |
|---|---|
| `crux` | the public surface: `crux.Runtime` (`Definitions`, `Lifecycle`, `Observer`, `Kicker`), `crux.Process`, `crux.ProjectContext` |
| `crux/agent` | the manager: tmux sessions, backends, restarts, kick delivery, the only place a process is touched |
| `crux/config` | the configuration leaf: `config.AgentConfig` and the other YAML-shaped types, stdlib only |
| `crux/cli` | the `crux` command: `run`, `ps`, `logs`, `kick`, `stop`, `serve`, `agy-turn` (the pane-side agy subprocess), and `--server` remote mode |
| `crux/api`, `crux/serve` | the wire contract of `crux serve` (stdlib-only client and types, `api.RuntimeRoutes`: every `crux.Runtime` method → route) and the server; [`crux-serve.md`](crux-serve.md) is the contract page |
| `crux/api/client` | `client.Runtime`: `crux.Runtime` over the API; what `crux/runtime.New` returns for `CRUX_MODE=sidecar` |
| `crux/effectledger` | the domain-neutral effect ledger: intent is journalled before an external write, the outcome settles as Applied, NotApplied or Unknown, and an Unknown operation is refused until a Reconciler establishes what landed |
| `crux/audit` | the domain-neutral audit chain: an append-only, hash-chained record of actions; `audit.Verify` checks the whole chain offline |
| `crux/gate` | the domain-neutral gate pipeline: ordered `gate.Hook`s each answer Allow, Deny or Hold; the pipeline fails closed and owns no policy |
| `crux/sandbox` (`profile.go`) | the domain-neutral `sandbox.Profile` types: runtime, image, mounts, network policy, secret sources and limits, with `Profile.Run` to launch a command under a profile; the rest of the package is the host runtime the profiles ride on |
| `crux/lanes` | opt-in JetStream durable lanes: neutral project ACLs, event replay, claimable delivery groups and fenced receipts; Hive is an ordinary participant; [`crux-lanes.md`](crux-lanes.md) is the contract page |
| `crux/authz` | the authorization decision seam, shadow mode only (RFC #18988 phase 0/1): `authz.Decide` re-derives the push broker's changed-files decision, a `Shadow` compares it with the existing gate and keeps one decision event per call on a bounded stream; default off (`HIVE_AUTHZ_SHADOW`), enforces nothing, a leaf that imports no other crux package but `logscrub` |
| `crux/checkout`, `crux/runs`, `crux/gates`, `crux/signals`, `crux/cmdlog` | the `crux serve` work services: pinned checkouts (S1), contained runs (S2), human gates (S3), turn signals (S5) and the run command log (S4) |
| `crux/api/callback`, `crux/hivecap` | the hive callback contract (capabilities hive serves the runtime: scoped tokens, agent mint, Bob credential, PRs, Linear, scanners, conditions, host policy, inference routes, effects, usage) and the runtime-side adapters `crux serve --hive-callback` installs; `api.HostSetters` is the table that accounts for every `crux.Host` setter (route / callback / config key / in-process-only) |
| `crux/runtime` | `runtime.New` (mode selection: `CRUX_MODE=inprocess` default, `sidecar`) and `runtime.Supervisor`, the child supervisor hive uses for `crux serve` when `CRUX_SUPERVISE=child` |
| `crux/defs` | the file-based agent-definition loader the module's binary uses |
| `crux/cmd/crux` | the binary |
| the rest | observation and policy: `watchdog`, `trajectory`, `logscrub`, `proxy`, `sandbox` runtimes, `kubejob`, `toolapprove`, `inference`, `openrouter`, `watsonx`, `pushbroker`, `gitidentity`, `agentmode`, `agentparse`, `agentsmd`, `skillreg`, … |

The four mechanism packages — `effectledger`, `audit`, `gate` and the
`Profile` types in `sandbox/profile.go` — are the supported third-party
governance surface: ordinary Go packages that import nothing of Hive and
are held domain-neutral by two CI gates (see "The mechanism contract" in
[CONTRIBUTING.md](../CONTRIBUTING.md) and
[runbooks/ROADMAP.md](../runbooks/ROADMAP.md)). `examples/effectdemo/` is
the in-repo consumer that is deliberately not Hive-shaped.

## Build

```sh
make build                 # -> bin/crux, version from `git describe`
GOWORK=off go build ./cmd/crux   # the same, without make
go install github.com/hivecommons/crux/cmd/crux@latest
```

The Makefile sets `GOWORK=off`, so every target proves the module builds
without a Go workspace. `make test` runs the unit
tests (the `crux/agent` tests need `tmux`), `make vet` vets, `make smoke`
builds and exercises `crux serve` end to end on a private unix socket (no
agents are started; CI runs the same `scripts/smoke.sh`).

## Run an agent

Agent definitions are YAML files. Either the portable `AgentDefinition`
document (the format Hive's dashboard imports and exports):

```yaml
# defs/scout.yaml
apiVersion: hive.kubestellar.io/v1
kind: AgentDefinition
metadata:
  name: scout
  displayName: Scout
spec:
  backend: copilot
  model: claude-sonnet-4-6
  role: scout
  clearOnKick: true
```

or a bare per-agent file, named by its file name (`defs/scout.yaml` defines
`scout`):

```yaml
backend: copilot
model: claude-sonnet-4-6
```

Every key both shapes accept, with its default and which backends honor
it, is in [`agent-definitions.md`](agent-definitions.md).

Then:

```sh
export CRUX_DEFS=./defs            # or --defs ./defs on every command; a single file works too
crux run scout                     # start scout, stream its output, stop it on Ctrl-C
crux run --detach scout            # start it and return
crux ps                            # what is running
crux logs -n 50 scout              # its recent pane output (--buffer, --full, --json)
crux kick scout "look at issue 42" # send it work
crux stop scout
crux run ./defs/scout.yaml         # a definition file can be named directly
```

Agents live under `--workdir` (default `$HIVE_WORK_DIR`, then `$HOME/.crux`).
While a foreground `crux run` is up it serves a control socket in the work
dir, and `ps`, `logs`, `kick` and `stop` talk to it so they see the live
runtime; `--local` builds a fresh one instead.

## Serve the runtime

```sh
crux serve &                                   # unix socket: $CRUX_SOCKET, else $XDG_RUNTIME_DIR/crux/crux.sock
crux serve --socket /run/crux/crux.sock
crux serve --listen 127.0.0.1:7777 --token "$T" # TCP too; loopback only, token required
```

`crux serve` exposes the runtime over HTTP+JSON under `/v1`: list and get
agents, run from a definition, logs (pane, buffer, full, or followed as
server-sent events), kick, stop, health, and an event stream of starts,
stops, kicks and state changes. The contract is `crux/api`, which also has
a Go client (`api.NewClient`). [`crux-serve.md`](crux-serve.md) has every
route, the flag table, the auth model and the failure semantics.

## Remote mode

Every verb except `serve` can drive a `crux serve` instead of an in-process
runtime:

```sh
export CRUX_SERVER=/run/crux/crux.sock   # or --server; unix:///path, host:port and http://… also work
export CRUX_TOKEN=...                    # or --token, when the server has one
crux ps
crux run ./defs/scout.yaml               # the file is read here and sent to the server
crux logs -f scout                       # follows over SSE
```

`crux --version` prints the version embedded at build time
(`-ldflags "-X main.version=…"`, `dev` otherwise).

## Telemetry

The runtime records OpenTelemetry spans (`agent.send_kick`, …), the kick
metrics and the contained-run lifecycle metrics (`crux.runs.outcomes`,
`crux.runs.duration`) through the OTel API, and the binary's `slog` records are
bridged onto the OTel logs signal. Both run instruments carry a
single `outcome` attribute — the run's terminal status (`completed`,
`failed`, `cancelled` or `unfinished`); a run whose duration is not
knowable, such as one marked unfinished by a restart, is counted without a
duration point. The `crux` binary exports them
over OTLP/HTTP only when the standard `OTEL_EXPORTER_OTLP_ENDPOINT` (or a
per-signal `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` /
`OTEL_EXPORTER_OTLP_METRICS_ENDPOINT` / `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT`) is
set; with none set nothing is installed and nothing is sent. Logs honor
`OTEL_LOGS_EXPORTER=none` as an opt-out (alongside
`OTEL_TRACES_EXPORTER=none` / `OTEL_METRICS_EXPORTER=none`), and
`OTEL_EXPORTER_OTLP_LOGS_PROTOCOL` selects the logs transport. Only records
that pass `CRUX_LOG_LEVEL` (warn by default) reach the collector, with
credential-shaped text redacted; the manager runtime, `crux serve` and the runs
service all log through the bridged handler. There is no
`/metrics` endpoint: point crux at an OpenTelemetry Collector and export from
there. Variables and instruments are listed in Hive's
[`crux-cli.md`](https://github.com/hivecommons/hive/blob/v6/src/docs/crux-cli.md#telemetry).

## Using Crux from Go

```go
import (
    "github.com/hivecommons/crux"
    "github.com/hivecommons/crux/agent"
    "github.com/hivecommons/crux/defs"
)

defs, _ := defs.Load("./defs")
var rt crux.Runtime = agent.AsRuntime(agent.NewManager(defs, logger, crux.ProjectContext{}))
```

Everything a host needs is on `crux.Runtime`; `*agent.Manager` is the
constructor and nothing more. Hive itself is such a host: its `hive` binary
builds the manager the same way, and its own `crux` build
(`src/cmd/crux` in the root module) is the binary here with Hive's
`hive.yaml` loader plugged into `cli.DefinitionLoader` in place of
`crux/defs`.

## Boundaries

Nothing under this module imports the Hive root module; the "Module is
standalone" step of CI's build job greps the whole tree for a
`github.com/hivecommons/hive` import and fails the build on one, and
`go.mod` names only `github.com/hivecommons/crux`. `crux/config` and
`crux/api` are stdlib-only. The mechanism packages `effectledger`, `audit`
and `gate` depend only on the standard library (and this module), enforced
by `.github/scripts/check-mechanism-deps.sh`. The tmux-backed tests in
`crux/agent` create and kill real sessions: do not run them from
inside an agent's own tmux pane.
