# `crux serve`: the runtime over a local API

`crux serve` exposes a `crux.Runtime` over HTTP+JSON so a process other than
the one that started an agent can run, observe, kick and stop it. It is the
Stage 3 process boundary of the Crux design record
([design/crux.md](https://github.com/hivecommons/hive/blob/v6/src/docs/design/crux.md),
RFC
[#13536](https://github.com/hivecommons/hive/issues/13536), stage 2/3 tracker
[#14138](https://github.com/hivecommons/hive/issues/14138)): a harness other
than hive drives agents through it, and the `crux` CLI has a remote mode that
talks to it. Hive's optional [durable lane participant](crux-lanes.md) uses
separate project-authenticated lane RPCs on this server; that does not change
its agent-control hosting mode or grant lane tokens agent-control authority.

The wire contract is the stdlib-only package `crux/api`
([`api/`](../api/) in this repository), which a client can import without
pulling in the runtime. The server is `crux/serve`; the Go client is
`api.NewClient`.

## Start a server

```sh
go build -o crux ./cmd/crux
crux serve
# serving 3 agent definition(s) on unix:///run/user/1000/crux/crux.sock
```

`serve` builds the runtime from `--config`/`--defs` (an agent-definition
file or directory; `$CRUX_DEFS`) and listens until interrupted, stopping
nothing on exit: agents it started keep running in tmux. Without `--config`
it serves an empty runtime and every agent must arrive as a definition on
`POST /v1/agents`. Hive's own build of this CLI plugs its `hive.yaml` loader
into `cli.DefinitionLoader`, so there `--config` is the enabled `agents:` of
a `hive.yaml`; the standalone module reads agent definitions directly.

| Flag / env | Meaning |
|---|---|
| `--socket PATH`, `CRUX_SOCKET` | unix socket to serve on. Default `$XDG_RUNTIME_DIR/crux/crux.sock`, else `<tmp>/crux-<uid>/crux.sock`. The directory is created `0700`, the socket `0600`, and it is never reachable at that path with wider permissions (it is bound under a temporary name, chmod'ed, then renamed). A socket somebody already answers on is refused; a stale one is replaced. |
| `--listen HOST:PORT` | also serve on TCP. **Refused without a token.** |
| `--token T`, `CRUX_TOKEN` | bearer token every request must carry. When set it gates the socket too. |
| `--operator-name NAME`, `CRUX_OPERATOR_NAME` | the name the control token's caller is recorded under on work-services routes (see [Caller principals](#caller-principals)). Default `operator`. |
| `--checkout-allow PREFIX,…`, `CRUX_CHECKOUT_ALLOWLIST` | repository URL prefixes `POST /v1/checkouts` may clone; unset means no checkout service ([design](https://github.com/hivecommons/hive/blob/v6/src/docs/design/crux-work-services.md)). |
| `--checkout-dir PATH`, `CRUX_CHECKOUT_DIR` | where pinned checkouts live. Default `<workdir>/checkouts`. |
| `--checkout-max-bytes N`, `CRUX_CHECKOUT_MAX_BYTES` | ceiling on a checkout request's `max_bytes`; asking for more is `400`, asking for nothing gets the ceiling. Default 5 GiB. |
| `CRUX_CHECKOUT_TOKEN` | HTTPS token for private repositories, passed to git via a credential helper and never logged ([design](https://github.com/hivecommons/hive/blob/v6/src/docs/design/crux-work-services.md)). |
| `--lanes-config PATH`, `CRUX_LANES_CONFIG` | opt into [durable event/work lanes](crux-lanes.md) on this same server, backed by NATS JetStream. Lane project credentials are separate from agent-control credentials. |
| `--runs-config PATH`, `CRUX_RUNS_CONFIG` | contained-run configuration file that supplies the sandbox backend for `POST /v1/runs`. Without it the server still serves saved run records under `<workdir>/runs` (`GET /v1/runs/{id}`), and `POST /v1/runs` answers `501`; runs left in flight by an earlier process are marked unfinished at startup ([design](https://github.com/hivecommons/hive/blob/v6/src/docs/design/crux-work-services.md)). |
| `--hive-callback ADDR`, `CRUX_HIVE_SOCKET` (+ `CRUX_HIVE_TOKEN`) | dial hive's callback endpoint (`crux/api/callback`) for the capabilities hive owns — scoped GitHub tokens, PR creation, Linear credentials, text/canary scanners, conditions — and feed the runtime's seams from it instead of leaving them nil. Health reports it under `hive_callback`; an unreachable endpoint raises the `hive_callback_unavailable` condition. (#14246) When the runtime is a manager it also polls hive's host policy from the same endpoint; see [Host policy from hive](#host-policy-from-hive-14138-stage-4). |

`serve` does not use the per-work-dir control socket that a foreground
`crux run` serves (`<workdir>/crux.sock`); the two are different things, see
[crux-cli.md](https://github.com/hivecommons/hive/blob/v6/src/docs/crux-cli.md#the-runtime-is-in-process).

### Fail closed

- No TCP without a token: `--listen` without `--token`/`CRUX_TOKEN` is a
  usage error. When the server has no token the handler accepts only
  requests it can see arrived over its own unix socket; anything else
  (including a `Handler()` mounted on a foreign `http.Server`) gets `401`.
- With a token, every request on every listener needs
  `Authorization: Bearer <token>`; anything else is `401` with
  `WWW-Authenticate: Bearer realm="crux"`.
- Socket mode `0600`, directory `0700`. The directory must be a real
  directory (not a symlink) owned by the serving uid with no group/other
  bits, or `Listen` refuses to place a socket in it; a pre-existing
  world-readable `<tmp>/crux-<uid>` is an error, not a trust.
- Request bodies are capped at 1 MiB and unknown JSON fields are rejected.

### Caller principals

Every request that passes the auth gate carries a *principal* in its
context, readable by a route handler with `serve.CallerFrom(ctx)`
(hivecommons/crux#114, S0). It is the identity the work services record and
enforce ownership by; nothing on the agent-RPC routes reads it.

| Credential presented | Principal | Where accepted |
|---|---|---|
| the control token (`--token`/`CRUX_TOKEN`), or no token on a token-less server's own unix socket | `{"kind":"operator","name":"<--operator-name>"}` | every route |
| a lane project credential (`--lanes-config` principals) | `{"kind":"project","name":"<project id>"}` | work-services routes only (families registered as such, e.g. `/v1/checkouts`); on every agent RPC it is still `401 unauthorized`, as before |
| anything else | — | `401 unauthorized` |

The operator may act on every record regardless of who owns it; a project
principal only on its own. Lane routes (`/v1/lanes…`) keep their separate
project-only gate and are not affected.

## The API

All routes are under `/v1`. Bodies and responses are JSON; agent-control errors are
`{"error": "...", "code": "unauthorized|bad_request|not_found|conflict|runtime_error"}`.
Opt-in lane routes require a separate project bearer credential and capability
ACLs; see the [lane routes and request types](crux-lanes.md#public-http-and-go-api)
and [lane error codes and failure behavior](crux-lanes.md#bounds-and-failure-behavior).

| Route | Body | Runtime method | Returns |
|---|---|---|---|
| `GET /v1/health` | | | the health body (see `Health` in `crux/api/api.go`): `version`, `agents`, `build`, `started_at`, `uptime_seconds`, `tmux`, plus `background`, `background_loops`, `hive_callback`, `lanes`, `audit` when applicable; a degraded server answers `503` with the same body plus `error`/`code`, naming the cause (missing session program, disconnected lane broker, stale background loop) |
| `GET /v1/agents` | | `Observer.AllStatuses` | `{"processes":[Process…]}`, sorted by name |
| `POST /v1/agents` | `{"name":…, "definition":{…}}` | `Definitions.AddAgent` (when `definition` is present), `Lifecycle.Start` | `201 {"agent":…, "process":Process}`; `400` bad name, `409` the name already has a definition, `422` the runtime refused it |
| `GET /v1/agents/{name}` | | `Observer.GetStatus` | `Process` |
| `GET /v1/agents/{name}/logs?source=pane\|buffer\|full&n=N` | | `GetOutput` / `GetBufferOutput` / `FullLogHeader`+`CaptureFullLog` | `{"agent","source","lines":[…]}` or `{"header","content"}` for `full` |
| `GET /v1/agents/{name}/logs?follow=1&n=N` | | `GetBufferOutput`, polled | `text/event-stream` of `agent.log` records `{"agent","lines":[…],"gap"?:{"cause","lines"?}}`; the first replays the last `n` buffered lines (none for `n=0`; the 200-line follow window when `n` is absent). A record that follows lost lines carries `gap`: `cause` is `ring_wrapped` (the follower fell more than the ring buffer behind; `lines` is the exact skipped count) or `window_overlap_lost` (the new window shares no line with the last; `lines` is omitted because the count is unknown, and it can fire with nothing lost when the buffer was replaced or exactly one window of lines arrived). `gap` never carries line content and is absent on a contiguous stream; see [log follow gaps](../runbooks/signals.md#user-impact-signals) |
| `POST /v1/agents/{name}/kick` | `{"message":…}` | `Kicker.SendKick` | `{"agent","process"}` |
| `POST /v1/agents/{name}/stop` | | `Lifecycle.Stop` | `{"agent","process"}` |
| `GET /v1/events` | | watcher + `Kicker.SetKickObserver` + the `crux.Host` observers | `text/event-stream` of `Event` records |
| `POST /v1/checkouts`, `GET /v1/checkouts[?owner=]`, `GET`/`DELETE /v1/checkouts/{id}` | `{"repo","commit","owner"?,"branches"?,"max_bytes"?,"ttl"?}` | `checkout.Service` | Work service (S1): a worktree pinned at a full SHA, owned by the caller principal; `501` without `--checkout-allow`; [routes, codes and semantics](https://github.com/hivecommons/hive/blob/v6/src/docs/design/crux-work-services.md) |
| `POST /v1/runs`, `GET /v1/runs[?status=&limit=]`, `GET /v1/runs/{id}`, `POST /v1/runs/{id}/cancel`, `POST /v1/runs/{id}/restart`, `GET /v1/runs/{id}/history` | contained-run request (see `ContainedRunRequest` in `crux/api/runs.go`) | `runs.Service` | Work service (S2/S7): run an untrusted command in a sandbox and read the saved record whatever the process state; cancel after completion returns the result; `501` on `POST` without `--runs-config`; listing is owner-scoped (the operator sees all), restart re-runs the saved request and is audited, refused with `409` while the run is live; [S7 routes, codes and semantics](https://github.com/hivecommons/hive/blob/v6/src/docs/design/crux-work-services.md#s7-saved-run-results) |
| `GET /v1/runs/{id}/cmdlog?since_seq=N&limit=M` | | `runs.Service` | Work service (S4): the commands a contained run dispatched, appended by the runner as `<run dir>/commands.jsonl`; paged oldest first, follow by passing the page's `next_seq` back as `since_seq` |
| `POST /v1/runs/{id}/steps`, `GET /v1/runs/{id}/steps[/{n}]` | step request (see `StepRequest` in `crux/api/steps.go`) | `runs.Service` | Work service (S6): run one schema-checked agent turn in the workspace of an agent-profile session run and read the saved record; statuses are a closed set (`succeeded`, `schema_mismatch`, `timeout`, `backend_error`, `tool_denied`, `turn_limit_exceeded`, `cancelled`, `unsupported`, `unfinished`); each step is appended to the run's command log (S4) and announced with a `step` turn signal (S5) |
| `POST /v1/gates`, `GET /v1/gates[?status=]`, `GET /v1/gates/{id}`, `POST /v1/gates/{id}/answer`, `GET /v1/gates/{id}/wait[?timeout=]` | `{"subject","context"?,"choices"?,"timeout"?,"opened_by"?,"idempotency_key"?,"run"?}`; answer `{"answer","note"?,"as_operator"?}` | `gates.Service` | Work service (S3): human gates under `<workdir>/gates`, always on; re-opening the same gate returns the same id and recorded answer; only the operator answers, the opener only with the audited `as_operator` override; a gate opened with `run` becomes that run's turn signals (S5); overdue gates expire on read and on a 30s sweep (`GateExpirySweep` in health `background_loops`), with [logs and metrics](../runbooks/signals.md); [routes, codes and semantics](https://github.com/hivecommons/hive/blob/v6/src/docs/design/crux-work-services.md#s3-human-gate) |
| `GET /v1/runs/{id}/signals[?since_seq=&limit=]`, `POST /v1/runs/{id}/signals` | `{"kind","message"?,"data"?}` | `runs.Service` + `signals.Book` | Work service (S5): a run's append-only turn signals (`started`, `thinking`, `tool`, `blocked`, `needs-input`, `input`, `done`), owner-visible; the owner posts the middle kinds, the runner writes `started` and `done`; a runner signal that cannot be saved does not stop the run and is [logged and counted](../runbooks/signals.md#user-impact-signals); [routes, codes and semantics](https://github.com/hivecommons/hive/blob/v6/src/docs/design/crux-work-services.md#s5-turn-signals) |
| `GET /v1/agents/{name}/kick-outcome` | | `signals.AgentOutcomes` + `Observer.GetStatusFast` | S5: the saved outcome of the agent's last kicked turn with `settled_for_last_kick`; [semantics](https://github.com/hivecommons/hive/blob/v6/src/docs/design/crux-work-services.md#s5-turn-signals) |
| `GET /v1/lanes` and lane/group subroutes | Publish/recovery/receipt JSON; [request shapes](crux-lanes.md#public-http-and-go-api) | `lanes.Broker` | Opt-in only; lane-project credential and capability ACLs; JSON or `204`; [full routes and responses](crux-lanes.md#public-http-and-go-api) |

### Runtime families (#14138 stage 3)

Every method of `crux.Runtime` has a route; `api.RuntimeRoutes` is the
method → route table and `crux/api/client`'s parity test fails when a method
is added to the interface without an entry. The sidecar client
(`crux/api/client.Runtime`, selected by `CRUX_MODE=sidecar`) is written
against this table. Routes marked ⚑ are new in stage 3; the rest predate
it or are the CLI routes above under another method.

| Family | Route | Runtime method(s) | Notes |
|---|---|---|---|
| Lifecycle | `POST /v1/agents/{name}/start` ⚑ | `Start` | |
| | `POST /v1/agents/{name}/restart` ⚑ | `Restart`, `RestartWithBootstrap` (`{"bootstrap":…}`), `RestartAfterModelChange` (`{"model_change":true,"by":…}`) | body selects the variant |
| | `POST /v1/agents/{name}/pause` ⚑ | `Pause`, `PauseBy`, `Supervisor.PauseByCause` | body selects the variant |
| | `POST /v1/agents/{name}/resume` ⚑ | `Resume` | |
| | `DELETE /v1/agents/{name}/restart-count` ⚑ | `ResetRestartCount` | |
| | `GET /v1/agents/{name}` | `IsPaused`, `Observer.ResolveAgent` | |
| Observer | `GET /v1/snapshots`, `GET /v1/agents/{name}/snapshot` ⚑ | `AllStatuses`, `GetStatus`, `GetStatusFast` | full `crux.Process` snapshot, not the wire projection |
| Kicker | `POST /v1/agents/{name}/kick/validate` ⚑ | `ValidateKick` | `409 kick_refused` |
| | `GET /v1/agents/{name}/kick` ⚑ | `KickDispatchState` | |
| | `GET /v1/agents/{name}/kicklogs[/{id}]` ⚑ | `ListKickLogs`, `ReadKickLog` | |
| Definitions | `POST /v1/definitions`, `POST /v1/definitions/reconcile` ⚑ | `AddAgent`, `ReconcileAgents` | |
| | `DELETE /v1/agents/{name}`, `PUT /v1/agents/{name}/definition` ⚑ | `RemoveAgent`, `UpdateConfig` | |
| | `PUT /v1/agents/{name}/overrides`, `PUT`/`DELETE /v1/agents/{name}/pins/{kind}` ⚑ | `SetModelOverride`, `SetBackendOverride`, `PinCLI`, `PinModel`, `UnpinCLI`, `UnpinModel` | |
| | `POST /v1/fleet/modes/{clear,sync}`, `POST /v1/fleet/inference/refresh` ⚑ | `ClearModeOverrides`, `SyncModeFiles`, `RefreshInferenceRoutes` | |
| Fleet | `GET /v1/fleet` ⚑ | `GetACMMLevel`, `SharedDevUID`, `Supervisor.ConsentWedgedAgents`, `CountAgentsWithModel` | one read |
| | `GET`/`PUT /v1/fleet/breaker`, `POST /v1/fleet/breaker/{engage,release}` ⚑ | `BreakerState`, `Restorer.RestoreBreaker`, `EngageBreaker`, `ReleaseBreaker` | |
| | `PUT /v1/fleet/acmm`, `POST /v1/fleet/relaunch-bob` ⚑ | `SetACMMLevel`, `RelaunchBobAgentsAwaitingKey` | |
| Credentials | `POST /v1/agents/{name}/login-code` ⚑ | `SubmitLoginCode` | |
| | `GET`/`PUT /v1/credentials/copilot` ⚑ | `CopilotToken`, `CopilotTokenSource`, `SetCopilotToken`, `ActivateCopilotToken` | |
| | `GET /v1/credentials/claude`, `POST /v1/credentials/claude/reload` ⚑ | `ClaudeCredentialCandidatePaths`, `ReloadClaudeToken` | |
| | `GET /v1/credentials/omp/homes` | `OmpAgentHomes` | `{"homes":[…]}`: the HOME of every omp agent, sorted by agent name; omp keeps its sign-ins under that HOME |
| Resumer | `GET /v1/agents/{name}/session` ⚑ | `ResumeHandle`, `SessionID`, `SessionMissing` | |
| | `POST /v1/agents/{name}/session/kick` ⚑ | `SendResumeKick` | `409 resume_busy`, `410 resume_session_gone`, `422 resume_unsupported` map back to the `crux.ErrResume*` sentinels |
| Supervisor | `GET /v1/agents/{name}/supervision` ⚑ | `GovernorMayStart`, `AgentCredentialRefreshable`, `AgentHasValidCredential`, `AgentCapabilities`, `EffectiveBackend`, `InvocationMetadata`, `RestartTelemetry`, `StartFailureState` (start-failure class, count, blocked; see [agent blocked after failed starts](../runbooks/agent-not-working.md#agent-blocked-after-failed-starts)), `ProviderErrorBackoffRemaining`, `CrashOOMSuspected`, `AgentAuthAvailable` | one read |
| | `POST /v1/fleet/{startup-queued,restart-crashed,tokens/refresh,kicklogs/archive}` ⚑ | `MarkStartupLaunchQueued`, `CheckAndRestartCrashedAgents`, `RefreshAgentTokens`, `ArchiveAllKickLogs` | |
| | `POST /v1/agents/{name}/tokens/refresh`, `POST /v1/agents/{name}/nudge` ⚑ | `RefreshAgentTokenFor`, `SendGitHubAPIBudgetNudge` | |
| | `GET /v1/backends/{backend}/auth`, `POST /v1/audit`, `GET /v1/trajectory` ⚑ | `BackendAuthAvailable`, `RecordAudit`, `TrajectoryAgents` | |
| Restorer | `POST /v1/agents/{name}/seed` ⚑ | `SeedPauseState`, `SeedRestartTelemetry`, `SeedTurnLoss`, `SeedLastKick`, `SeedKickHistory` | one body, each field optional |
| Background | `GET /v1/health` | `StartAgentTokenRefresh`, `StartCredentialWatchdog`, `StartCopilotSessionRefresh`, `StartTranscriptActivityRefresh`, `StartRepeatFailureMonitor` | the loops run server-side; the client's calls are no-ops |
| Authorizer | `POST /v1/authorize` ⚑ | `AuthorizePROpen`, `AuthorizePushBranch`, `AuthorizeIssueOpen`, `AuthorizeMerge`, `AuthorizeReviewRequest` | synchronous; `{"action","agent","file_uid","kind","repo"}`; `403 forbidden` carries the refusal, any transport error is a refusal (fail closed) |
| Watchdog | `GET /v1/watchdog/agents`, `GET /v1/agents/{name}/watchdog`, `PUT /v1/agents/{name}/watchdog/conditions` ⚑ | `watchdog.Source` (`AgentNames`, `Observe`, `LastProduction`, `SetConditions`) | `501 not_supported` when the runtime has no watchdog source; `crux/runtime.NewWatchdogFleet` builds the fleet over these in sidecar mode |

`Process` is the wire projection of `crux.Process`: `name`, `id`, `state`,
`backend`, `model`, `pid`, `paused` (+ reason, trigger, by), `started_at`,
`last_kick`, `restart_count`, `last_restart_reason`, `kick_refused`,
`kick_refusal_reason`, `kicks_undeliverable`, `busy_condition`,
`start_failure_class`. It is a subset by design: the full snapshot carries
engine-internal state that is neither stable nor meaningful off-process.

`definition` on `POST /v1/agents` is the JSON form of
`crux/config.AgentConfig`, the per-agent overlay hive reads from
`agents_dir`. The server applies the same gate and defaults the YAML loader
does: `name` must match `^[a-z0-9][a-z0-9_-]*$` (≤64 chars); `id` and
`role` default to the name, `replicas` to 1, `enabled` to true unless the
JSON says otherwise. A name the runtime already knows is a `409 conflict`
rather than a silent start of the old definition; stop and re-post. Without
`definition`, `name` may also be an agent ID. Parsing the portable
`AgentDefinition` format is the caller's job, as it is the host's job for
the CLI (the CLI does it before sending).

Agents start under the server's lifetime, not the request's: the runtime
ties an agent to the context it was started with, so a client disconnecting
does not kill what it started.

### Events

`GET /v1/events` is a server-sent-event stream; each record is
`event: <type>` then `data: <Event JSON>`, with `: keep-alive` comments
every 15 s. `Event` is `{"time","type","agent","state","detail","data"}`.

| Type | When |
|---|---|
| `agent.started`, `agent.stopped`, `agent.kicked` | the API performed the action |
| `agent.state` | the server's watcher (polls `AllStatuses` every second) saw an agent change state for any reason: crash, restart, pause; `state` is the new state, `detail` the last restart reason when there is one |
| `agent.kick` | the runtime's kick observer fired (`Kicker.SetKickObserver`); `detail` is the observer's event name |
| `gate.opened`, `gate.answered`, `gate.expired` | a human gate (S3) was opened, answered or expired; `data` is the `api.Gate` record without its `context`. An `as_operator` answer also emits `runtime.audit` with action `gate.operator_override` |
| `run.signal` | a turn signal (S5) became durable; `data` is `api.RunSignalEvent`, the `api.RunSignal` with its `run` id |
| `agent.kick_outcome`, `agent.pause_transition`, `agent.relaunch`, `agent.pause_persist`, `agent.prompt`, `agent.sandbox_audit`, `runtime.audit`, `runtime.condition` | the `crux.Host` observers, relayed when the runtime is a Host; `data` carries the typed payload (`api.KickOutcome`, `api.PauseTransition`, …). A sidecar hive demuxes these into the observers its boot sequence installs (`cmd/hive`'s `sidecarHost`) |

A subscriber that stops reading is dropped after 64 buffered events so one
slow client cannot stall the others.

### Host policy from hive (#14138 stage 4)

With `--hive-callback`, `serve` also reads the values an in-process hive
hands the manager through the `crux.Host` policy setters. They travel on
the hive callback endpoint (`crux/api/callback`, runtime → hive), not on
this API:

| Callback route | Feeds |
|---|---|
| `GET /v1/policy` | a `callback.Policy` snapshot, polled every 15 s (`hivecap.WatchPolicy`): `build` → `SetBuildInfo`, `explain_mode_default` → `SetExplainModeDefaultResolver`, `kick_log_source` → `SetKickLogSourceResolver`, `gateway_backends` → `SetGatewayBackendChecker`, `dead_session_recovery_owned_elsewhere` → `SetDeadSessionRecoveryOwner`, `sandbox` (the `agent_sandbox` block) → `SetSandboxConfig`; `repo_auto_merge: true` installs the next row |
| `POST /v1/policy/repo-auto-merge` | `{"repo"}` → `{"enabled"}` for `SetRepoAutoMergeEnabledResolver`, asked per merge authorisation |

The resolvers answer from the last snapshot (the manager reads them under
its own lock, so they never call out) and keep it through a hive outage;
the auto-merge call fails closed, refusing the merge. A value hive does not
report, or a hive without the `policy` capability (`404 not_configured`),
leaves the runtime's own default in place.

Every `crux.Host` setter has a disposition in `api.HostSetters`, and
`TestParityHostVersusSetterTable` fails when one is added without an
entry. The remaining setters, all on the same callback endpoint:

| Setter | Callback route (capability) | Fail-closed behaviour |
|---|---|---|
| `SetInferenceCallbacks` | `PUT`/`DELETE /v1/inference/routes/{agent}` (`inference_routes`): the manager pushes each agent's inference route into hive's proxy | route not installed, so hive's proxy may refuse the agent's model traffic; the push is retried, logged once per failure, shown on health as `hive_callback.failing_routes`/`route_error`, and after a minute raised as `hive_callback_unavailable` with key `inference_routes` |
| `SetSandboxMutationBoundary` | `POST /v1/effects`, `POST /v1/effects/{id}/end` (`effects`): two-phase claim/end over hive's journaling boundary | mutation refused |
| `SetAppAuth` | `POST /v1/tokens` with `{agent, tier}` and no repos (installation-wide, what `AppAuth.ScopedToken(tier)` mints in-process); `hivecap.AppTokenWriter` writes the token in place (`O_TRUNC`, `0600`) to the agent's existing cache file and nowhere else, never logging it. `HIVE_PROXY_INJECT_GH_AUTH` is refused in sidecar mode (`ErrProxyInjectionUnsupported`) rather than writing the real token | cache file untouched; the agent keeps its last token or runs read-only |
| `SetAgentMint` | `POST /v1/tokens/mint` (`agent_mint`); a hive with mint disabled answers `404 not_configured`, which the writer maps to the in-process "mint off" contract (`""`, no error) | no mint token |
| `SetBobAPIKeyResolver`, `SetBobKeySourceResolver` | `GET /v1/bob/credential` (`bob`); cached 1 min runtime-side, a failed refresh serves the stale value for at most 2 min | empty key and source |
| `SetKnowledgeAdviser` | `POST /v1/knowledge/advise` (`knowledge_advise`), served only while the hive's `knowledge.sidecar_advise` is on (default off); the runtime installs `hivecap.KnowledgeAdviser` only once the policy snapshot's `knowledge_advise` flag says so, and fetches each agent's delivery policy with a `policy_only` call (cached 30 s). The request is `{agent, kick_at, scope}` (the scope's pane tail already redacted); the answer is advice lines plus the policy. The hive checks the agent belongs to this runtime and `kick_at` is its current kick (403), allows one call in flight per agent and two evaluations per scope per kick (429), rejects a pane tail over `pane_lines` (400) and a body over 64 KiB (413). No model setting or credential crosses to the runtime | no advice, one warning per kick |
| `SetSpanStarter` | — in-process-only: a span is a Go value wrapping a call in one address space. The sidecar's manager starts spans on the OpenTelemetry global tracer (a no-op without an exporter in the runtime's process); trajectory events do not depend on it | n/a |

The proxy seams are carried the same way: `hivecap.Set.{Accounting,
Usage, Canary}` come from `GET /v1/github/rate-limit`, `POST /v1/usage`
and `POST /v1/scan/canary`, so a proxy built on them refuses writes while
hive is away and resumes on the next successful call. No setter is served
from a `runtime:` config key: every value is already resolved hive-side
from the live config, so a reload reaches the runtime on its next poll.

`GET /v1/inference/activity` (`inference_activity`) returns, per agent,
the time of its last translator-authenticated inference request. The
runtime polls it every 5 s and stall detection counts that time as
activity, so an agent whose model is still working upstream is not
restarted as busy with no activity. A failed read, or a hive without the
capability, keeps the last known value.

### Supervision and failure semantics (#14138 stage 4)

In sidecar mode hive decides who keeps `crux serve` alive:

| Env | Values | Meaning |
|---|---|---|
| `CRUX_SUPERVISE` | `child` (default), `external` | `child`: hive spawns `crux serve` itself (`crux/runtime.Supervisor`), waits for `/v1/health`, and restarts it with exponential backoff (1 s → 1 min, reset after 5 min healthy). `external`: systemd / a pod sidecar runs it; hive only reconnects. |
| `CRUX_BINARY` | path or name | the executable `child` runs; default `crux` on `$PATH`. A missing binary is logged loudly and hive behaves as `external`. |

The child inherits hive's environment plus `CRUX_TOKEN`; its listen flags
are derived from `CRUX_SERVER` (`unix://` → `--socket`, host:port →
`--listen`). `/v1/health` now carries `started_at` and `uptime_seconds`
next to `hive_callback`.

A server wired with a durable audit sink that reports failed writes
(`Server.AuditSink` implementing `crux.ErrorAuditSink`; the `crux serve` CLI
installs no sink) also carries `audit: {failing, consecutive_failures}`. It
never changes the status: audit recording does not fail an operation. See
`crux.audit.records` in the [signals runbook](../runbooks/signals.md).

When the socket is gone, whichever way it is supervised:

| Surface | Behaviour |
|---|---|
| governor loop | keeps ticking; nothing in hive blocks on the socket |
| writes with an error return (kick, stop, resume, …) | **refused** with `crux.ErrRuntimeUnavailable` (wraps `api.ErrUnreachable`). Kicks are not queued or replayed: the governor re-derives what is due on its next tick, so a replay buffer would only duplicate work after a long outage |
| observer reads | answer zero / unknown (unchanged from stage 3) |
| fleet report | `crux_runtime_unavailable` (component `agent-runtime`, severity high) raised on the first failed probe (every 15 s, or any failed call) and cleared on the first success; the dashboard renders it like every other runtime condition |
| hive `/api/health` | `crux_runtime: {mode, reachable, last_error, since, supervise, child{running, ready, pid, starts, last_exit}}`; `status` becomes `degraded` while unreachable |
| client `Status()` | `{reachable, last_error, since, failed_calls, last_success}` on `api.Client`/`client.Runtime`; a caller that cancelled its own context is not counted, an expired deadline is |

In-process mode is untouched: there is no socket, the condition never
fires, and `/api/health` carries no `crux_runtime` member.

## Drive it with curl

```sh
S=/run/user/$(id -u)/crux/crux.sock
curl -s --unix-socket $S http://crux/v1/health
curl -s --unix-socket $S http://crux/v1/agents | jq '.processes[] | {name, state}'

# run from a definition (an agents_dir-style AgentConfig document)
curl -s --unix-socket $S -X POST http://crux/v1/agents \
  -H 'Content-Type: application/json' \
  -d '{"name":"fixer","definition":{"backend":"claude","model":"claude-sonnet-4-6","role":"fixer"}}'

curl -s --unix-socket $S 'http://crux/v1/agents/fixer/logs?source=buffer&n=50' | jq -r '.lines[]'
curl -s -N --unix-socket $S 'http://crux/v1/agents/fixer/logs?follow=1'     # streams until Ctrl-C
curl -s --unix-socket $S -X POST http://crux/v1/agents/fixer/kick \
  -H 'Content-Type: application/json' -d '{"message":"look at the failing build on main"}'
curl -s -N --unix-socket $S http://crux/v1/events                            # in another terminal
curl -s --unix-socket $S -X POST http://crux/v1/agents/fixer/stop
```

Over TCP with a token:

```sh
CRUX_TOKEN=$(openssl rand -hex 16) crux serve --listen 127.0.0.1:7777
curl -s -H "Authorization: Bearer $CRUX_TOKEN" http://127.0.0.1:7777/v1/agents
```

The hostname in a unix-socket URL is ignored; `crux` is a convention.

## Drive it with the CLI

`--server ADDR` (or `CRUX_SERVER`) switches `run`, `ps`, `logs`, `kick` and
`stop` to the API; `--token` (or `CRUX_TOKEN`) carries the bearer token.
`ADDR` is a socket path, `unix:///path`, `host:port` or `http(s)://host:port`.

```sh
export CRUX_SERVER=/run/user/$(id -u)/crux/crux.sock
crux run ./defs/scout.yaml                          # definition parsed here, sent as JSON; follows output; Ctrl-C stops
crux run --detach fixer                             # a name already defined on the server
crux ps
crux logs -n 50 --buffer fixer
crux logs -f fixer                                  # follow the ring buffer over SSE
crux kick fixer "look at the failing build on main"
crux stop fixer
crux checkout add -repo https://github.com/hivecommons/hive -commit <40-hex sha>   # S1 pinned checkout, owned by the caller
crux checkout list
crux checkout rm chk_0123456789ab
```

In remote mode nothing is built in this process: no runtime, no control
socket, no `--config` (the server's definitions are what exist). `serve`
itself cannot be run remotely. A `401` is reported with a hint to set the
token.

## Drive it from Go

```go
import "github.com/hivecommons/crux/api"

c, err := api.NewClient(os.Getenv("CRUX_SERVER"), os.Getenv("CRUX_TOKEN"))
procs, err := c.List(ctx)
resp, err := c.Run(ctx, api.RunRequest{Name: "fixer", Definition: defJSON})
err = c.FollowLogs(ctx, "fixer", func(ch api.LogChunk) error { …; return nil })
err = c.Events(ctx, func(ev api.Event) error { …; return nil })
_, err = c.Stop(ctx, "fixer")
```

`crux/api` imports only the standard library, so a client binary does not
link the runtime. Errors from the server are `*api.StatusError`;
`api.IsNotFound` and `api.IsUnauthorized` classify them.
`Client.WaitReady` polls `/v1/health` for a caller that just launched
`crux serve`.

## Service level objective and example alerts

The [OpenTelemetry signals runbook](../runbooks/signals.md) lists the
instruments and states that its ratios are diagnostic, not SLOs. This section
states one objective for the serve API and example alert rules over the same
instruments. Both are starting points: tune the numbers to your deployment.

**Objective.** Over a rolling 30 days, at least 99.5% of requests counted by
`crux.serve.requests` finish with a `status_class` other than `5xx`, and 95%
of them finish within 1 second by `crux.serve.request.duration`. Exclude
streaming routes such as `GET /v1/events` from the latency objective with a
`route` filter, because their duration is the length of the stream. A `4xx` is
the caller's error and counts as good, and rejected 401s never reach the
request counter. Kick delivery has its own indicator:
`crux.agent.kick.outcomes` with `outcome=error` stays under 1% of kick
outcomes, with `cancelled` excluded from both sides because it is an operator
or restart action, not a failure.

Use counters as rates over a window; a zero denominator means no data, not a
met objective. The rules below are Prometheus syntax and assume the backend
renders `crux.serve.requests` as `crux_serve_requests_total`; adjust the names
to your backend's translation.

```yaml
groups:
  - name: crux-serve
    rules:
      # Sustained 5xx ratio: well above the 0.5% budget for 15 minutes.
      - alert: CruxServe5xxRatioHigh
        expr: |
          sum(rate(crux_serve_requests_total{status_class="5xx"}[15m]))
            / sum(rate(crux_serve_requests_total[15m])) > 0.05
        for: 15m
        annotations:
          summary: crux serve is answering more than 5% of requests with 5xx
          runbook: runbooks/agent-not-working.md#1-is-the-server-up

      # Lane unavailable burst: every lane route answers 503 while the
      # broker is disconnected (NATS down).
      - alert: CruxLaneUnavailableBurst
        expr: |
          sum(rate(crux_lanes_operations_total{outcome="unavailable"}[5m])) > 0
        for: 5m
        annotations:
          summary: lane operations are failing as unavailable; check the broker's NATS connection
          runbook: runbooks/agent-not-working.md#1-is-the-server-up

      # Background-loop staleness: GET /v1/health answers 503 when a loop
      # is stale, the lane broker is disconnected or the session program is
      # missing. Read background_loops in the body to tell which.
      - alert: CruxHealthDegraded
        expr: |
          sum(rate(crux_serve_requests_total{route="GET /v1/health",status_class="5xx"}[5m])) > 0
        for: 10m
        annotations:
          summary: GET /v1/health is answering 503; a background loop may be stale
          runbook: runbooks/agent-not-working.md#1-is-the-server-up

      # Kick delivery errors, cancelled kicks excluded.
      - alert: CruxKickErrorRatioHigh
        expr: |
          sum(rate(crux_agent_kick_outcomes_total{outcome="error"}[30m]))
            / sum(rate(crux_agent_kick_outcomes_total{outcome=~"ok|error"}[30m])) > 0.05
        for: 30m
        annotations:
          summary: more than 5% of kicks fail delivery
          runbook: runbooks/agent-not-working.md#3-why-is-one-agent-not-working
```

Staleness is carried by the status of `GET /v1/health`, not by its own
instrument, so that rule watches the request counter for the health route. It
has no data unless something probes health, so an HTTP prober on `/v1/health`
is part of the setup. Missing data is not proof of health; see the runbook.

## What this is not

For agent control it is not tenancy, quotas or hive-as-a-client: those routes
trust whoever can reach the socket or holds the token, and hive still constructs
`*agent.Manager` in-process. Those are the rest of Stage 3 in
[design/crux.md](https://github.com/hivecommons/hive/blob/v6/src/docs/design/crux.md#after-the-cut).

The opt-in [durable lanes](crux-lanes.md) are a separate project-authenticated
surface with explicit capability ACLs, configured per-lane retention/storage
bounds and per-group lease/ledger limits. Hive uses them as an ordinary lane
client. This does not provide general multi-tenant isolation, change Hive's
agent hosting model or grant lane credentials agent-control privileges.

---

This page is maintained in this repository. It moved here from Hive's
documentation tree when the module sync was retired (#192, #262); the
design records and the `crux-cli` operator page it links to remain in
Hive.
