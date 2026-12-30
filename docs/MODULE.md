# Crux

Crux is an agent runtime: it starts coding agents (Copilot, Claude, Codex,
Gemini and other CLIs) in managed tmux sessions, feeds them work ("kicks"),
watches their output, restarts or stops them, and exposes all of that as a
Go interface, a command line and a local HTTP+JSON API. It is the runtime
inside [Hive](https://github.com/hivecommons/hive) and is built to run on
its own: this repository is the Go module `github.com/hivecommons/crux`
and depends on nothing in the Hive repository.

The roadmap is in [`runbooks/ROADMAP.md`](../runbooks/ROADMAP.md) and the
original design record is Hive's
[`design/crux.md`](https://github.com/hivecommons/hive/blob/v6/src/docs/design/crux.md).
The HTTP API is described in [`crux-serve.md`](crux-serve.md), and
forge-neutral durable event/work lanes in [`crux-lanes.md`](crux-lanes.md).
The command-line reference is Hive's
[`crux-cli.md`](https://github.com/hivecommons/hive/blob/v6/src/docs/crux-cli.md).

## What is in the module

| Package | Role |
|---|---|
| `crux` | the public surface: `crux.Runtime` (eleven interface roles: `Lifecycle`, `Observer`, `Kicker`, `Definitions`, `Fleet`, `Credentials`, `Resumer`, `Supervisor`, `Restorer`, `Background`, `Authorizer`; their methods are in the README's CI-checked [role table](../README.md#1-cruxruntime-the-go-interface)), `crux.Process`, `crux.ProjectContext` |
| `crux/agent` | the manager: tmux sessions, backends, restarts, kick delivery, the only place a process is touched |
| `crux/config` | the configuration leaf: `config.AgentConfig` and the other YAML-shaped types, stdlib only |
| `crux/cli` | the `crux` command: the agent verbs (`run`, `ps`, `logs`, `kick`, `stop`) and `serve`, the work services a driver wires up (`runs`, `checkout`, `gate`, `cmdlog`, `signal`, `step`; [`work-services-integration-guide.md`](work-services-integration-guide.md)), the internal entry points the runtime itself runs (`agy-turn`, `claude-turn`, `cline-turn`, `job-bridge`, `substrate-bridge`), and `--server` remote mode. The verb list lives in one place: the Commands table in the repository [`README.md`](../README.md), which CI re-derives from this package's dispatch |
| `crux/api`, `crux/serve` | the wire contract of `crux serve` (stdlib-only client and types, `api.RuntimeRoutes`: every `crux.Runtime` method → route) and the server |
| `crux/api/client` | `client.Runtime`: `crux.Runtime` over the API; what `crux/runtime.New` returns for `CRUX_MODE=sidecar` |
| `crux/authz` | the authorization decision seam, shadow mode only (phase 0/1 of the design record in [`authz-shadow-seam.md`](authz-shadow-seam.md); the RFC that proposed it, hivecommons/hive#18988, closed by a merge sweep): `authz.Decide` re-derives the push broker's changed-files decision, a `Shadow` compares it with the existing gate and keeps one decision event per call on a bounded stream; default off (`HIVE_AUTHZ_SHADOW`), enforces nothing, a leaf that imports no other crux package but `logscrub`; parked behind the keep/drop tracker #483 |
| `crux/lanes` | opt-in JetStream durable lanes: neutral project ACLs, event replay, claimable delivery groups and fenced receipts; Hive is an ordinary participant |
| `crux/api/callback`, `crux/hivecap` | the hive callback contract (capabilities hive serves the runtime: scoped tokens, agent mint, Bob credential, PRs, Linear, scanners, conditions, host policy, inference routes, effects, usage) and the runtime-side adapters `crux serve --hive-callback` installs; `api.HostSetters` is the table that accounts for every `crux.Host` setter (route / callback / config key / in-process-only) |
| `crux/runtime` | `runtime.New` (mode selection: `CRUX_MODE=inprocess` default, `sidecar`) and `runtime.Supervisor`, the child supervisor hive uses for `crux serve` when `CRUX_SUPERVISE=child` |
| `crux/taskmcp` | the read-only, task-scoped MCP handler and wire types Hive serves to its agents; Hive-coupled plumbing, not supported surface ([`task-mcp.md`](task-mcp.md)) |
| `crux/defs` | the file-based agent-definition loader the module's binary uses |
| `crux/cmd/crux` | the binary |
| the rest | observation and policy: `watchdog`, `trajectory`, `logscrub`, `proxy`, `sandbox`, `inference`, … |

The `crux/config` row's "stdlib only" is enforced, not aspirational:
`config/import_gate_test.go` fails the build when a non-test file in that
package imports any other package of this module (#550). A dependency the
leaf genuinely needs arrives as a hook the wider package installs at process
start (`config.SetSecretFileReader`, plugged in by `crux/agent`), not as an
import.

## Build

```sh
make build                 # -> bin/crux, version from `git describe`
go build ./cmd/crux        # the same, without make or a version stamp
go install github.com/hivecommons/crux/cmd/crux@latest
```

The Makefile sets `GOWORK=off`, so a `go.work` in a parent directory cannot
change what is built. `make test` runs the unit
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
a Go client (`api.NewClient`). [`crux-serve.md`](crux-serve.md)
has the routes.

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

The runtime records OpenTelemetry spans (`agent.send_kick`, …) and two kick
metrics through the OTel API. The `crux` binary exports them over OTLP/HTTP
only when the standard `OTEL_EXPORTER_OTLP_ENDPOINT` (or a per-signal
`OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` / `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT`)
is set; with none set nothing is installed and nothing is sent. There is no
`/metrics` endpoint: point crux at an OpenTelemetry Collector and export from
there. Variables and instruments are listed in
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

Nothing in this module imports the Hive module
(`github.com/hivecommons/hive`); CI fails a change that does. `crux/config`
and `crux/api` are stdlib-only. The tmux-backed tests in `crux/agent` create and kill real sessions: do not run them from
inside an agent's own tmux pane.
