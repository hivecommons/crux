# Runbook: OpenTelemetry signals

Use these signals to locate user impact, then follow the linked incident steps.
The `crux` binary and the `crux-session` session host export metrics (and,
with a logs endpoint, their slog records) over OTLP/HTTP when an OTLP endpoint
is configured and the signal is enabled.
Without an SDK provider, instruments are no-ops. Hive running Crux in-process installs its own telemetry provider; the
callback instruments are recorded by the process serving the callback API,
and the contained-run instruments by the process serving `/v1/runs`, and the
human-gate instruments by the process serving `/v1/gates`.
Server spans (serve, callback, inference translator, task MCP `tools/call`,
substrate broker, substrate bridge `bridge` and `kick` surfaces) continue an
inbound W3C trace context: when a caller sends `traceparent`, the span joins
the caller's trace; without it each span is its own root trace.
Missing data is not proof of health: check the exporter, collection and whether
that component receives traffic. No metrics backend or alert thresholds are
assumed here.

## Instruments and attributes

Counters count events; durations are histograms in seconds. Names below are
OpenTelemetry instrument names; a backend may translate them. Both instruments
in a row have the same attributes.

| Instrument | Type | Attributes |
| --- | --- | --- |
| `crux.serve.requests` | Counter | `method`, `route`, `status_class` |
| `crux.serve.request.duration` | Histogram | `method`, `route`, `status_class` |
| `crux.serve.auth.rejections` | Counter | `reason` |
| `crux.serve.logs.follow.gaps` | Counter | `cause` |
| `crux.serve.events.subscribers.dropped` | Counter | (none) |
| `crux.audit.records` | Counter | `outcome` |
| `crux.agent.kick.outcomes` | Counter | `agent.role`, `outcome` |
| `crux.agent.kick_queue.depth` | Gauge | `agent.role` |
| `crux.agent.kick_queue.oldest_wait` | Gauge | `agent.role` |
| `crux.agent.kick_queue.wait_time` | Histogram | `agent.role` |
| `crux.agent.kick_queue.outcomes` | Counter | `agent.role`, `outcome` |
| `crux.agent.kick.duration` | Histogram | `agent.role`, `outcome` |
| `crux.agent.shared_pool.evictions` | Counter | `cause` |
| `crux.runs.outcomes` | Counter | `outcome` |
| `crux.runs.duration` | Histogram | `outcome` |
| `crux.runs.signal_append_failures` | Counter | `kind` |
| `crux.runs.state_write_failures` | Counter | `status`, `error_class` |
| `crux.gates.outcomes` | Counter | `status` |
| `crux.gates.wait.duration` | Histogram | `status` |
| `crux.gates.waiting` | Gauge | (none) |
| `crux.gates.oldest_wait` | Gauge | (none) |
| `crux.watchdog.restarts` | Counter | `outcome` |
| `crux.watchdog.escalations` | Counter | (none) |
| `crux.watchdog.liveness.transitions` | Counter | `from`, `to` |
| `crux.sandbox.runs` | Counter | `outcome`, `timeout_phase` (timeouts), `fail_reason` (failures and timeouts, when known), `publish` (when applicable) |
| `crux.sandbox.job.node_retries` | Counter | `fail_reason` |
| `crux.sandbox.job.node_breaker.trips` | Counter | (none) |
| `crux.sandbox.job.node_breaker.avoidances` | Counter | (none) |
| `crux.callback.requests` | Counter | `capability`, `status_class`, `code` |
| `crux.callback.request.duration` | Histogram | `capability`, `status_class`, `code` |
| `crux.taskmcp.requests` | Counter | `method`; `tool` on `tools/call` points |
| `crux.taskmcp.errors` | Counter | `method`; `tool` on `tools/call` points |
| `crux.taskmcp.call.duration` | Histogram | `method`, `tool` |
| `crux.hivecap.policy.refresh` | Counter | `outcome` |
| `crux.hivecap.inference.routes.pushes` | Counter | `outcome` |
| `crux.hivecap.knowledge.advise` | Counter | `operation`, `outcome` |
| `crux.proxy.inference.requests` | Counter | `status_class`, `outcome` |
| `crux.proxy.inference.duration` | Histogram | `status_class`, `outcome` |
| `crux.proxy.inference.retries` | Counter | `route`, `status` |
| `crux.proxy.inference.timeouts` | Counter | `route`, `kind` |
| `crux.inference.gateway.errors` | Counter | `gateway`, `error_class` |
| `crux.inference.gateway.failing` | Gauge | `gateway` |
| `crux.proxy.tunnel.requests` | Counter | `kind`, `outcome`, `error_class` |
| `crux.proxy.tunnel.duration` | Histogram | `kind`, `outcome`, `error_class` |
| `crux.proxy.blocked.requests` | Counter | `reason` |
| `crux.substratebridge.requests` | Counter | `surface`, `route`, `status_class`, `code` |
| `crux.substratebridge.request.duration` | Histogram | `surface`, `route`, `status_class`, `code` |
| `crux.substratebroker.requests` | Counter | `route`, `status_class`, `code` |
| `crux.substratebroker.request.duration` | Histogram | `route`, `status_class`, `code` |
| `crux.lanes.operations` | Counter | `lane.operation`, `lane.id`, `outcome` |
| `crux.lanes.operation.duration` | Histogram | `lane.operation`, `lane.id`, `outcome` |
| `crux.lanes.pending` | Gauge | `lane.id` |
| `crux.checkout.outcomes` | Counter | `outcome` |
| `crux.checkout.duration` | Histogram | `outcome` |
| `crux.session.control.requests` | Counter | `op` |
| `crux.session.control.accept.errors` | Counter | (none) |
| `crux.tmux.sessions.created` | Counter | `backend` |
| `crux.tmux.sessions.exited` | Counter | `backend` |
| `crux.tmux.requests` | Counter | `command` |
| `crux.tmux.request.failures` | Counter | `command` |
| `crux.tmux.accept.errors` | Counter | (none) |

Attribute domains:

- Serve `method` is `GET`, `HEAD`, `POST`, `PUT`, `PATCH`, `DELETE`,
  `OPTIONS`, `CONNECT`, `TRACE`, or `_OTHER`. Serve `route` is a registered
  mux pattern (such as `GET /v1/agents/{name}`), or `unmatched`, never a
  concrete agent path. Serve and inference `status_class` are `1xx`, `2xx`,
  `3xx`, `4xx`, or `5xx`; callback uses `2xx`, `4xx`, or `5xx`.
- Serve rejection `reason` is `project_forbidden`, `no_token_configured`, or
  `missing_or_invalid_token`.
- Audit `outcome` is `recorded` (handed to the sink with no failure reported —
  a sink that cannot report one always counts here), `failed` (the sink's
  `RecordErr` returned an error) or `no_sink` (no durable sink is installed,
  so the record was not kept; a plain `crux serve` publishes it on
  `/v1/events` only). No actor, action or agent name is recorded.
- Queued-kick instruments cover kicks that wait in an agent's FIFO because
  the agent is busy or the sandbox concurrency cap is reached. They reuse
  the kick `agent.role` domain, but their `outcome` is a different, disjoint
  enum: `delivered` (the prompt reached the agent), `completed` (its turn
  ended), `queue_full` (EnqueueKick refused: the FIFO is at capacity, so the
  kick was never queued), `wait_timeout` (the agent never became idle),
  `turn_timeout` (the delivered turn never ended), or `deliver_error`
  (delivery itself failed). Do not group or join these with the synchronous
  kick counter's `outcome` (`ok`, `error`, `cancelled`): the two enums share
  no values, so a join on `outcome` silently yields empty or unlabeled
  series. `delivered` and `completed` are stages of one kick, not
  alternatives — a kick that is delivered and whose turn then ends counts
  both — and a turn that ends during a failing delivery can leave the same
  kick in `completed` and `deliver_error`; how the turn itself went is
  measured by the run and kick signals, not here. `wait_time` is enqueue to
  delivery, recorded only on successful delivery. The `depth` and
  `oldest_wait` gauges are observed only for a queue holding waiting kicks:
  an empty or drained queue reports no series, not zero. Each terminal
  queued-kick failure (`wait_timeout`, `turn_timeout`, `deliver_error`) also
  logs a Warn line naming the agent and the kick ID to the server's stderr,
  so terminal loss stays visible without an OTLP endpoint.
- Kick `agent.role` is a configured agent name, or `unknown` for an unknown
  name. `outcome` is `ok`, `error`, or `cancelled`. `cancelled` means a kick
  dropped by an agent restart or by an operator pause or stop while delivery
  was in flight, not a delivery error; `ok` can include a
  deferred kick, not just immediate delivery.
- Shared pool eviction `cause` is `lease_lost` (the Hub answered that it no
  longer knows the lease), `renewal_failed` (renewals kept failing past the
  grace window — during a Hub outage every leased agent is evicted within
  roughly 80 seconds), `idle` (the pool reclaimed an idle agent's slot, by
  the watcher's idle path or at the end of a turn), or `operator_stopped`
  (an operator stop ended the session and returned the lease, counted
  separately so maintenance does not read as pool churn). Each eviction kills
  the agent's tmux session and marks the agent stopped; the server log's
  `shared agent pool evicted CLI session` Info line names the agent and
  cause, and the archived kick log carries the `shared-pool-eviction` marker.
  No agent name is an attribute: the log line names it. Only a runtime wired
  with `crux.WithSharedSessionPool` records these; absence elsewhere is
  expected, not a gap.
- Run `outcome` is a contained run's terminal status: `completed`, `failed`,
  `cancelled`, or `unfinished`. `completed` means the command ran to its own
  end — a non-zero exit is still `completed`; `failed` means the runtime
  ended the run around the command (worktree provisioning refused, launch
  refused, timeout, teardown); `cancelled` is the caller's own cancel;
  `unfinished` means the exit was never learned, including a run still in
  flight when the serving process stopped, which the next boot marks
  `unfinished`. A reconciled run is counted without a duration point: its
  true duration ended with the previous process and is not knowable. Each
  failed or unfinished run also writes a Warn line naming the run and the
  scrubbed reason to the serving process's log.
- Gate `status` is how a human gate closed: `answered` or `expired` (nobody
  answered within its timeout). `wait.duration` is open to close, in seconds.
  `crux serve` expires overdue gates on a 30s sweep as well as on every read,
  so an expiry is recorded within about 30s even when nobody is polling the
  gate. The same sweep sets `waiting` (gates still open) and `oldest_wait`
  (seconds the oldest of them has waited, 0 when none). Each expiry writes a
  Warn line, `crux serve: gate expired with no answer`, naming the gate; open
  and answer write Info lines. A sweep that cannot read a gate record writes a
  Warn line, `crux serve: gate expiry sweep`, once until the failure changes.
- An agent step whose record or transcript cannot be saved keeps its outcome
  and writes a Warn line, `agentstep: step record not saved` or
  `agentstep: step transcript not written`, naming the run and step. After the
  first, the saved record can still read `running`; check the free space and
  permissions of the run store.
- A sandbox run whose transcript cannot be written keeps its outcome and
  writes a Warn line, `sandbox run transcript not written`, naming the agent
  and kick. Check the free space and permissions of the sandbox workspace.
- `agent UID map not saved` names the file that could not be written after an
  agent was added. The new UID is in use but not recorded in that file, so
  whatever reads it (including the next boot) does not see the assignment.
- Watchdog restart `outcome` is `completed`, `failed`, or `wedged_timeout`
  (the reconciler detected a restart running past its hard timeout; the
  attempt itself may still return later and also count `completed` or
  `failed`, so the outcomes are signals, not a partition of attempts).
  `crux.watchdog.escalations` has no attributes: each count is one crash-loop
  pause the watchdog actually took — observe mode reports a would-be pause
  without counting it. Liveness `from` and `to` are pane classes (`ready`,
  `shell-prompt`, `auth-required`, `stuck-overlay`, `no-output`,
  `no-session`, `unknown`); an agent's first classification is a baseline,
  not a transition, so it is logged but not counted.
- Sandbox run `outcome` is `succeeded`, `timed_out`, `failed`, or `cancelled`
  (a run ended by an operator: a cancel while resuming, or a pause, stop,
  removal or relaunch that cancelled the run mid-flight — a fleet-wide
  maintenance pause therefore does not spike the `failed` rate). It is recorded
  when the run completes, not when the kick is delivered, so a kick that was
  accepted and later failed counts here, not in the kick counters. On timeouts
  only, `timeout_phase` is `running agent`, `setting up then running agent`,
  `preparing workspace`, `verifying (publish gate)`, `publishing`,
  `scheduling`, or `other`. `publish` is `pushed` (the branch or PR landed),
  `pr_withheld` (commits were left unpushed: the agent reported failure, a
  verify command failed, the kick was review-only, or the push broker
  published a different tip during the run), or `pr_refused` (the target PR
  was no longer pushable, or it could not be re-read before the push — a
  transient PR-read failure reads the same); it is absent when the run
  produced no publish signal. On `failed` and `timed_out` runs, `fail_reason`
  is the launcher's classification: `node_unhealthy`, `waiting_for_node`,
  `job_never_started`, `job_start_stalled`, `setup_failed`, or `other`; it is
  absent when the launcher reported none.
- The `crux.sandbox.job.*` counters come from the Kubernetes Job launcher,
  for agent kicks, contained runs and publish verify Jobs alike.
  `node_retries` counts launches replaced by a second Job on another node, by
  the `fail_reason` that caused it (`node_unhealthy` or `job_never_started`).
  `node_breaker.trips` counts nodes that newly tripped the never-started
  breaker, and `node_breaker.avoidances` counts the tripped nodes a launch
  steered away from, one per node per launch. No node name is an attribute: the
  launcher's Warn lines name the node.
- Callback `capability` is `tokens`, `github_rest`, `usage`, `canary`,
  `text`, `conditions`, `linear`, `pulls`, `policy`, `inference_routes`,
  `inference_activity`, `effects`, `agent_mint`, `bob`, `knowledge_advise`,
  or `unknown` (health, unmatched routes, or refusal before dispatch).
  `code` is `none`, `unauthorized`, `bad_request`, `not_configured`,
  `upstream_error`, `hive_error`, `effect_denied`, `effect_unknown`,
  `forbidden`, `rate_limited`, or `panic`. `panic` means the handler panicked:
  it is counted as `5xx`, but the caller sees a dropped connection, not a 500
  body.
- Task MCP (the contributor-facing `tools/call` endpoint) `method` is the
  fixed JSON-RPC set it answers (`initialize`, `ping`, `tools/list`,
  `tools/call`), `notification` (every `notifications/` message), or
  `other` (anything else, including a body that never parsed). `tool` is
  one of the endpoint's eight declared tools (`task_context`,
  `related_work`, `ci_health`, `context_bundle`, `repo_conventions`,
  `dependencies`, `history`, `knowledge`), or `other` — never a
  caller-supplied name outside that set, and absent on points for methods
  that run no tool. `errors` counts rpc errors and scope refusals: a
  refusal answers the client with refusal data rather than an rpc error,
  but the call still failed. Each failure also writes a Warn line naming
  the method, the tool and the scrubbed reason, but only when the serving
  host has wired the handler's optional Logger: a nil Logger discards,
  and the hive dashboard currently constructs the handler without one,
  so on that surface the failure is visible only through these
  instruments and the span status — a silent dashboard log is not
  evidence of no failures. These instruments are recorded by the process
  serving the endpoint (the hive dashboard), not the `crux` binary.
- Hive policy refresh `outcome` is `ok`, `not_configured` (hive has no policy
  capability and no snapshot was ever fetched; the runtime is on its own
  configuration and no condition is raised), or `error` (any other failure,
  including `not_configured` after a snapshot was fetched).
- Inference route push `outcome` is `delivered`, `refused` (hive answered with
  any other refusal), `not_configured` (hive has no inference route
  capability), or `unavailable` (transport failure or 5xx). One count per
  attempt, retries and the one-minute resync included.
- Knowledge advise `operation` is `policy` (a background per-agent policy
  fetch) or `advise` (a per-kick advise call); `outcome` is `ok`,
  `not_configured` (hive answered that it has no knowledge advise route
  before any policy was learned — the same nil seam as the policy refresh),
  or `error` (any other failure, including the route dropped after a policy
  was learned, and any failed per-kick call). One count per call the adviser
  actually makes; while the hive does not advertise the route no call is
  made and the counter stays flat. These, not `crux.callback.requests` with
  `capability=knowledge_advise`, are the knowledge-advise signal a crux-side
  operator sees when the calls themselves fail: the callback counter is
  recorded by the server the failing call never reaches.
- Inference translator `outcome` is `ok`, `unidentified_caller`, `no_route`,
  or `upstream_error`. Resilience `route` is the configured backend name,
  not the serve route pattern; retry `status` is the upstream HTTP status
  triggering the retry (429 or a retriable 5xx). Timeout `kind` is `connect`,
  `response_header`, or `idle`. Retry and timeout settings are opt-in, so
  absence of those events does not rule out an upstream problem.
- Gateway `gateway` is the configured backend name, or `unknown`; `error_class`
  is `dns`, `connect`, `5xx`, `auth` (401 or 403), `budget` (any 429,
  including an ordinary throttle) or `other` (every other failure; a spend
  refusal sent as a 400 lands here). `errors` counts a forwarded inference
  call that ends in a transport error or a non-2xx response, after any
  retries. `failing` is 1 after such a fault and 0 after the next 2xx from
  that gateway. It changes only when a call reaches the gateway, so a gateway
  with no traffic keeps its last value and a missing point is not recovery.
- Proxy egress `kind` is `connect` (one leg per explicit HTTP CONNECT
  connection: tunnel, intercepted relay or refusal), `transparent` (one leg
  per iptables-redirected TLS connection), `mitm` (one leg per request
  relayed on an intercepted connection), or `plain_forward` (one per
  forwarded plain HTTP request). `outcome` is `established`, `ok`, `blocked`,
  `refused`, `upstream_dial_failed`, `tls_handshake_failed`, `forge_failed`,
  `client_error`, `upstream_error`, or `rate_limited`; `error_class` appears
  only on dial and client-TLS failures and carries the same bounded enums as
  the `error_class` log field. A `blocked` or `refused` leg is the policy
  working as configured, not a proxy failure. Blocked-request `reason` is a
  denial-reason code (`repo_paused`, `mode_denied`, `loopback`,
  `egress_policy`, `sni_refused`, `unspecified`, and the rest of the fixed
  denial-code set), never an agent name, host or path.
- Substrate bridge (the server inside a Substrate actor that hive drives a
  kick through) `surface` is `bridge` or `kick`; `route` is `health`,
  `workspace_put`, `workspace_get`, `run`, `stop`, `done`, or `unknown`.
  Substrate broker (hive's endpoint that does an actor's GitHub writes)
  `route` is `push`, `pulls`, or `unknown`. Both use `status_class` `2xx`,
  `4xx`, or `5xx` and derive `code` from the HTTP status: `none` below 400,
  otherwise bridge `bad_request`, `unauthorized`, `not_found`, `conflict`,
  `internal` (500 only), or `other`; broker `bad_request`, `unauthorized`,
  `forbidden`, `not_found`, `method_not_allowed`, `too_large`,
  `unprocessable`, `unavailable` (503), or `other`. Each is recorded by the
  process serving it, so only a Substrate deployment emits them.
- Lane broker `lane.operation` is `publish`, `replay`, `claim`, `ack`,
  `nack`, `renew`, or `recover`; group inspection is not recorded.
  `lane.id` is a lane configured on the broker, or `unknown` for any other
  lane ID a caller sends, so caller input never adds a series; no project,
  group, receipt or message ID is recorded. `outcome` is `ok`, `empty` (a
  claim found no claimable work), `invalid`, `forbidden`, `conflict`,
  `cursor` (invalid or expired replay cursor), `stale` (stale receipt),
  `capacity`, `unavailable` (NATS unreachable), `cancelled`, `timeout`, or
  `error`. Only a server configured for lanes emits them. The broker also
  logs one `lanes: broker connection lost; reconnecting` warning when its
  NATS connection drops and one `lanes: broker connection restored` line
  when it comes back; neither line includes the server URL. The
  `crux.lanes.pending` gauge counts, per configured lane, the leases Claim
  counts against `max_pending` — held, unacknowledged and inside their lease
  term — summed over the lane's delivery groups. Its callback reads the
  durable group state at each collection, so the value is correct across
  broker restarts and replicas. A lane whose group state cannot be read is
  omitted for that collection: a missing point means the lane's total is
  unknown (during a NATS outage, look for the disconnect log line), never
  that the queue is empty.
- Checkout `outcome` is `created`, `bad_request`, `above_ceiling`,
  `repo_refused`, `git_error`, `sha_mismatch`, `too_large`, `unsupported`,
  or `error`. A `too_large` checkout (over `max_bytes`) or an
  `unsupported` one (size could not be measured) was cloned and then
  deleted; each is also a `Warn` line `checkout: evicted checkout during
  size-cap enforcement`. No repo URL, owner or commit id is recorded.
- Session-control `op` is the bounded protocol enum `info`, `type`, `keys`,
  `capture`, `pipe`, `attach`, or `other` (anything a client sends that is
  not one of the protocol's ops), so client input never adds a series; no
  session id, socket path or request text is recorded.
  `crux.session.control.accept.errors` has no attributes: it counts retried
  Accept failures on a served control socket, which have no bounded
  identity to attach. Only the `crux-session` host exports these — it is
  the one socket-serving process that registers an OTel meter provider —
  so absence on a host with no session running is expected, not a gap. The
  `crux-tmux` server serves control sockets too and counts on the same
  instruments, but it registers no provider, so nothing leaves it.
- tmux-server `command` is a command name from the fixed table `crux-tmux`
  accepts, resolved through its aliases and unambiguous prefixes onto the
  canonical name, or `other` for anything a client sends the table does not
  resolve, so client input never adds a series; no session id, socket path
  or request payload is recorded. `backend` is the session backend kind the
  server itself picked (`libghostty` or `tmux`), never a client value. The
  `crux.tmux.*` instruments cover the `crux-tmux` session server's own
  command socket and lifecycle — sessions created and ended, commands
  attempted and failed, retried Accept failures — which until crux#469 left
  no server-side trace at all. Like the control-socket counters they sit on
  the global providers and the `crux-tmux` server registers none, so they
  export only from a host that embeds `Serve` with a provider of its own.
  The server's `slog` records, rate-limited on repeated accept failures to
  one `Warn` record per 10 seconds per cause, are discarded in the server
  `crux-tmux` spawns, whose stderr is `/dev/null`; see
  [Records](../docs/crux-tmux.md#records).

## User-impact signals

Calculate each ratio over the same time window and population, using counter
increments or rates rather than raw cumulative values. Sum over attributes
not used for grouping; when the denominator is zero, the ratio is undefined,
not zero. Compare like-for-like windows and inspect duration distributions
alongside counts; a histogram is not a request counter. These are diagnostic
ratios, not SLOs or alert thresholds.

| Signal | Calculation and interpretation | Investigate |
| --- | --- | --- |
| Serve errors | `crux.serve.requests` with `status_class=5xx` / all `crux.serve.requests`; group by `route` or `method` to localize. | [Is the server up?](agent-not-working.md#1-is-the-server-up) |
| Serve authentication rejections | `crux.serve.auth.rejections` / (all `crux.serve.requests` + all `crux.serve.auth.rejections`); inspect `reason`. Rejected 401s never reach the request counter, so the 5xx ratio excludes them. | [Is the server up?](agent-not-working.md#1-is-the-server-up) |
| Log follow gaps | `crux.serve.logs.follow.gaps` increments; inspect `cause`. `ring_wrapped` means a follower fell more than the agent's ring buffer behind the writer; `window_overlap_lost` means a runtime without by-position reads produced more than one polled window between polls, or the agent's output was replaced (an agent restart, or a switch from its pane to its ring buffer), so the new window shares no line with the last; in the replaced case nothing was lost and there is no slow consumer to chase. It can also fire once with nothing lost when exactly one window's worth of new lines arrives between polls. Each gap is also a `Warn` log naming the agent and the skipped line count, and the next `agent.log` chunk carries a `gap` field; `crux logs -f` and `crux run` print it on stderr as `crux: output NAME: log stream skipped …`. | [Why is one agent not working?](agent-not-working.md#3-why-is-one-agent-not-working) |
| Event stream drops | `crux.serve.events.subscribers.dropped` increments. Each is one `/v1/events` subscriber that fell more than 64 events behind and had its stream ended; the request counter still records it as `2xx`. Each drop is also a `Warn` line `crux serve: dropping slow events subscriber`. A consumer whose stream ended must re-derive state from `GET /v1/agents`. | [Is the server up?](agent-not-working.md#1-is-the-server-up) |
| Audit records lost | `crux.audit.records` with `outcome=failed`: any increment is an audit record (a tool-approval verdict, a missing-credential signal, a lifecycle event) that the durable sink did not write; the operation it describes went ahead. The first failure logs a `Warn` line `audit record not written` with the sink's error, then at most one a minute. A `crux serve` with such a sink also reports `audit.failing` on `/v1/health`, without changing the status. `no_sink` on a host that expects a durable trail means none is installed. A crash or a full disk mid-append leaves a torn journal tail (a final line with no newline); since crux#761 the sink repairs it on its next use, so a failure that persists across a restart is not a torn tail. While the sink is failing, do not read an absent record as an event that did not happen. | [The audit journal is not recording](agent-not-working.md#the-audit-journal-is-not-recording) |
| Kick errors | `crux.agent.kick.outcomes` with `outcome=error` / all kick outcomes; group by `agent.role`. Track `cancelled` separately: it is work dropped by an agent restart or an operator pause or stop, not a delivery error. | [Why is one agent not working?](agent-not-working.md#3-why-is-one-agent-not-working) |
| Run failures | `crux.runs.outcomes` with `outcome=failed` or `outcome=unfinished` / all run outcomes. `failed` covers provisioning, launch, timeout and teardown failures; `unfinished` means the exit was never learned, so a spike usually coincides with `crux serve` restarts — check `uptime_seconds`. Each failed or unfinished run also logs a Warn line naming the run and the scrubbed reason to the server's stderr. | [Is the server up?](agent-not-working.md#1-is-the-server-up) |
| Run signals lost | `crux.runs.signal_append_failures`: any increment is a `started`, `step` or `done` turn signal that was not saved; the run went ahead. Each also logs a `Warn` line `crux runs: turn signal not recorded` with the run, `kind` and `error_class` (`corrupt`, `permission`, `no_space`, `other`). A lost `done` leaves a follower of `/v1/runs/{id}/signals` seeing the run as still in flight, so read `GET /v1/runs/{id}` for its status. `corrupt` means a line of that run's `signals.jsonl` no longer parses, and a server that has to resume the log (after a restart, or for a run with nothing appended yet) can append nothing more to it. `no_space` or `permission` points at the work directory. | [Is the server up?](agent-not-working.md#1-is-the-server-up) |
| Run state not saved | `crux.runs.state_write_failures`: any increment is a run record status write that failed; the write is fail-open, so the run went ahead. Each also logs a `Warn` line `crux runs: run state not saved` with the run, the `status` it meant to record (`running` or `waiting` for a step session, `restarted_by` for a restart's link-back to the run it re-runs) and an `error_class` (`corrupt`, `permission`, `no_space`, `other`). A dropped `waiting` write leaves the saved record looking in flight, so `Restart` refuses it with `ErrLive` until the next boot's `Reconcile` marks it `unfinished`; `GET /v1/runs/{id}/history` shows which statuses did land. A dropped `restarted_by` loses only the old record's back-reference — the new run keeps its `restarted_from` link and its own status either way. `no_space` or `permission` points at the work directory. | [Is the server up?](agent-not-working.md#1-is-the-server-up) |
| Watchdog actions | `crux.watchdog.restarts` by `outcome` and `crux.watchdog.escalations` are event counts, not failure ratios: a restart is the watchdog already reacting, and any escalation means an agent hit the crash-loop cap and is paused until an operator resumes it. A rising `wedged_timeout` or `failed` rate means the restart path itself is suspect. `crux.watchdog.liveness.transitions` shows which classes agents are falling from and to; flapping (repeated transitions on one agent) shows as a high transition rate. | [Why is one agent not working?](agent-not-working.md#3-why-is-one-agent-not-working) |
| Sandbox run failures | `crux.sandbox.runs` with `outcome=failed` / all sandbox runs; track `timed_out` separately and group by `timeout_phase`, group both by `fail_reason` to separate infrastructure faults from the agent's own failures, and inspect `publish=pr_withheld` and `publish=pr_refused` rates: a withheld publish is the agent's own verdict or a failed verify command, not a sandbox fault. Operator pauses and stops of mid-flight runs count as `cancelled`, not `failed`, so a maintenance window does not read as a failure spike. | [Why is one agent not working?](agent-not-working.md#3-why-is-one-agent-not-working) |
| Sandbox node faults | `crux.sandbox.job.node_retries` by `fail_reason`, and `crux.sandbox.job.node_breaker.trips`, are event counts, not failure ratios: a retried launch can still succeed. A trip, or a sustained retry rate, points at a sick node; the launcher's Warn lines name it. | [Why is one agent not working?](agent-not-working.md#3-why-is-one-agent-not-working) |
| Callback failures | `crux.callback.requests` with `status_class=5xx` / all callback requests; inspect `capability` and `code`, and review 4xx refusals separately. Requests that never reach the callback server are not counted. | [Is the hive callback reachable?](agent-not-working.md#2-is-the-hive-callback-reachable) |
| Stale hive policy | `crux.hivecap.policy.refresh` with `outcome=error` / all refreshes. Sustained `error` means the runtime is enforcing an old snapshot; the `hive_callback_unavailable` condition with key `policy` carries `error` and `snapshot_age`. A steady `not_configured` with no condition is a hive without the policy capability, not an outage. | [Is the hive callback reachable?](agent-not-working.md#2-is-the-hive-callback-reachable) |
| Knowledge adviser off | `crux.hivecap.knowledge.advise` with `outcome=error` sustained: the mid-task knowledge adviser has failed closed — agents run their kicks without advice while every other signal stays green, because the failing call happens on the crux client and never reaches the hive-side `capability=knowledge_advise` counters. Each failure is also one `Warn` line per agent outage (`hive knowledge advise policy unavailable…`) or per kick (`hive knowledge advise failed…`). A steady `not_configured` is a hive that has not turned the route on, not an outage; while the route is not advertised at all the counter stays flat. | [Is the hive callback reachable?](agent-not-working.md#2-is-the-hive-callback-reachable) |
| Undelivered inference routes | `crux.hivecap.inference.routes.pushes` with `outcome` in `refused`/`unavailable` / all pushes. A route that has failed for a minute raises `hive_callback_unavailable` with key `inference_routes`, and `/v1/health` carries `failing_routes` and `route_error`. `not_configured` counts include the clears sent for agents that need no route, so read the health field rather than that rate. | [Is the hive callback reachable?](agent-not-working.md#2-is-the-hive-callback-reachable) |
| Substrate kick failures | `crux.substratebridge.requests` with `status_class=5xx` / all bridge requests, and the same ratio for `crux.substratebroker.requests`; group by `route` and `code`. Review broker `forbidden` and `unprocessable` separately: they are usually writes the broker refused, but a sudden rise in `forbidden` across all routes can mean the egress gateway path is broken. | [Why is one agent not working?](agent-not-working.md#3-why-is-one-agent-not-working) |
| Gates expiring unanswered | `crux.gates.outcomes` with `status=expired` / all gate outcomes; read with `crux.gates.waiting` and `crux.gates.oldest_wait`. An expiry means a run asked for a person and none answered in time. `crux gate list --status waiting` shows what is waiting now; the server log names each expired gate. | [Why is one agent not working?](agent-not-working.md#3-why-is-one-agent-not-working) |
| Lane broker failures | `crux.lanes.operations` with `outcome` in `unavailable`, `timeout` or `error` / all lane operations; group by `lane.operation` and `lane.id`. `empty` is an idle claim, not a failure; review `invalid`, `forbidden`, `conflict`, `cursor`, `stale` and `capacity` separately as caller-side refusals. A burst of `unavailable` across every operation means the NATS connection is down: look for the broker's disconnect log line. | [Is the server up?](agent-not-working.md#1-is-the-server-up) |
| Lane backlog | `crux.lanes.pending` by `lane.id`: leases held but not acknowledged, summed over the lane's delivery groups. A value that stays pinned while claims return `capacity` means every group is at its `max_pending` ceiling: work is arriving faster than consumers ack. A value that stays nonzero while claims return `empty` means leases are held but idle (consumers stalled mid-lease). A lane whose point disappears is unreadable, not empty — check the broker's disconnect log line. | [Is the server up?](agent-not-working.md#1-is-the-server-up) |
| Inference failures | `crux.proxy.inference.requests` with `status_class=5xx` / all inference requests; inspect `outcome` and 4xx separately. | [Why is one agent not working?](agent-not-working.md#3-why-is-one-agent-not-working) |
| Inference gateway faults | `crux.inference.gateway.failing` at 1 names a gateway whose last recorded result was a fault; `crux.inference.gateway.errors` increments by `gateway` and `error_class` show what kind and how often. For `dns` or `connect` check the configured endpoint and network path, for `budget` the rate or spend limit, and for `5xx` the provider. `auth` covers both 401 and 403: a 401 is a rejected gateway key (log line `inference backend auth failure` fires on 401 only), while a 403 is either the gateway's own entitlement or policy refusal or a proxy in front of the gateway — WAF, ELB, ingress — refusing the call (a non-JSON 403 body, log line `inference request refused in front of the gateway`); check the key for a 401, and the model's entitlement or the fronting proxy's access policy for a 403. `other` includes spend refusals that arrive as a 400 (`inference backend refused on a spending limit`; the same refusal on a 429 is counted under `budget`). | [Why is one agent not working?](agent-not-working.md#3-why-is-one-agent-not-working) |
| Proxy egress failures | `crux.proxy.tunnel.requests` with `outcome` in `upstream_dial_failed`/`tls_handshake_failed`/`upstream_error` / all tunnel requests; group by `kind` and `error_class`. `blocked` and `refused` are policy decisions: read their rate via `crux.proxy.blocked.requests` by `reason` instead and look the code up in [refused requests](agent-not-working.md#an-agents-github-requests-are-refused). | [Why is one agent not working?](agent-not-working.md#3-why-is-one-agent-not-working) |
| Session control socket refusing | `crux.session.control.accept.errors` increments while `crux.session.control.requests` stays flat: the control socket is still bound — so an existence probe sees it and the host looks alive — but its serving loop is refusing every connection, typically fd exhaustion. Each persistent cause also logs one `Warn` record per 10 seconds on the host's stderr with the cause attached; the host's other records (session start, exit, stop-on-signal) are on the same stream. Both signals cover sockets served by the `crux-session` host. The `crux-tmux` server's sockets (a libghostty deployment where the Manager runs `crux-tmux` in place of tmux) count on the same instruments — and its command socket on `crux.tmux.accept.errors` — but it registers no provider, so nothing leaves it, and `crux-tmux` starts it with stderr on `/dev/null`, so there a refusing socket shows only as clients failing to attach or capture. Its [records](../docs/crux-tmux.md#records), including one `Warn` per 10 seconds per cause for retried accept failures, surface only where a host runs `Serve` itself with a `WithLogger` logger. | [Why is one agent not working?](agent-not-working.md#3-why-is-one-agent-not-working) |

For slow serve, kick, callback, substrate, lane, checkout or inference operations, inspect the matching
`duration` histogram by its attributes and follow the same investigation link.
For kicks that waited in a queue, inspect `crux.agent.kick_queue.wait_time` by
`agent.role` the same way. A rising `wait_timeout`, `turn_timeout` or
`deliver_error` rate in `crux.agent.kick_queue.outcomes`, or a sustained
non-zero `crux.agent.kick_queue.depth` with a rising `oldest_wait`, means
kicks arrive faster than the agent finishes turns: read it alongside the
kick error ratio above, not as part of it — the queued `outcome` enum is
disjoint, `queue_full` counts rejections at capacity, and `delivered` and
`completed` are stages of one kick, not alternatives.
Inference retries and timeouts are event counts, not necessarily failed
requests: several retries can belong to one request, and an idle timeout can
occur after streaming starts. Inspect their rates by backend and status or
kind together with inference outcomes and agent logs; do not treat their ratio
to requests as a failure percentage.

If a regression coincides with a release, first [confirm the release is the
cause](release-rollback.md#1-confirm-the-release-is-the-cause) before using
the rollback steps. After mitigation, [verify recovery](agent-not-working.md#5-verify-recovery)
and compare the same signals over a new window; for a release rollback also
[verify release recovery](release-rollback.md#5-verify-recovery).
