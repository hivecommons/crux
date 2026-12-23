# Runbook: OpenTelemetry signals

Use these signals to locate user impact, then follow the linked incident steps.
The `crux` binary exports metrics over OTLP/HTTP when an OTLP endpoint is
configured and metrics are enabled. Without an SDK provider, instruments are
no-ops. Hive running Crux in-process installs its own telemetry provider; the
callback instruments are recorded by the process serving the callback API,
and the contained-run instruments by the process serving `/v1/runs`.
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
| `crux.agent.kick.outcomes` | Counter | `agent.role`, `outcome` |
| `crux.agent.kick.duration` | Histogram | `agent.role`, `outcome` |
| `crux.runs.outcomes` | Counter | `outcome` |
| `crux.runs.duration` | Histogram | `outcome` |
| `crux.callback.requests` | Counter | `capability`, `status_class`, `code` |
| `crux.callback.request.duration` | Histogram | `capability`, `status_class`, `code` |
| `crux.proxy.inference.requests` | Counter | `status_class`, `outcome` |
| `crux.proxy.inference.duration` | Histogram | `status_class`, `outcome` |
| `crux.proxy.inference.retries` | Counter | `route`, `status` |
| `crux.proxy.inference.timeouts` | Counter | `route`, `kind` |
| `crux.substratebridge.requests` | Counter | `surface`, `route`, `status_class`, `code` |
| `crux.substratebridge.request.duration` | Histogram | `surface`, `route`, `status_class`, `code` |
| `crux.substratebroker.requests` | Counter | `route`, `status_class`, `code` |
| `crux.substratebroker.request.duration` | Histogram | `route`, `status_class`, `code` |

Attribute domains:

- Serve `method` is `GET`, `HEAD`, `POST`, `PUT`, `PATCH`, `DELETE`,
  `OPTIONS`, `CONNECT`, `TRACE`, or `_OTHER`. Serve `route` is a registered
  mux pattern (such as `GET /v1/agents/{name}`), or `unmatched`, never a
  concrete agent path. Serve and inference `status_class` are `1xx`, `2xx`,
  `3xx`, `4xx`, or `5xx`; callback uses `2xx`, `4xx`, or `5xx`.
- Serve rejection `reason` is `project_forbidden`, `no_token_configured`, or
  `missing_or_invalid_token`.
- Kick `agent.role` is a configured agent name, or `unknown` for an unknown
  name. `outcome` is `ok`, `error`, or `cancelled`. `cancelled` means a kick
  dropped by an agent restart or by an operator pause or stop while delivery
  was in flight, not a delivery error; `ok` can include a
  deferred kick, not just immediate delivery.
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
- Callback `capability` is `tokens`, `github_rest`, `usage`, `canary`,
  `text`, `conditions`, `linear`, `pulls`, `policy`, `inference_routes`,
  `inference_activity`, `effects`, `agent_mint`, `bob`, `knowledge_advise`,
  or `unknown` (health, unmatched routes, or refusal before dispatch).
  `code` is `none`, `unauthorized`, `bad_request`, `not_configured`,
  `upstream_error`, `hive_error`, `effect_denied`, `effect_unknown`,
  `forbidden`, `rate_limited`, or `panic`. `panic` means the handler panicked:
  it is counted as `5xx`, but the caller sees a dropped connection, not a 500
  body.
- Inference translator `outcome` is `ok`, `unidentified_caller`, `no_route`,
  or `upstream_error`. Resilience `route` is the configured backend name,
  not the serve route pattern; retry `status` is the upstream HTTP status
  triggering the retry (429 or a retriable 5xx). Timeout `kind` is `connect`,
  `response_header`, or `idle`. Retry and timeout settings are opt-in, so
  absence of those events does not rule out an upstream problem.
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
| Kick errors | `crux.agent.kick.outcomes` with `outcome=error` / all kick outcomes; group by `agent.role`. Track `cancelled` separately: it is work dropped by an agent restart or an operator pause or stop, not a delivery error. | [Why is one agent not working?](agent-not-working.md#3-why-is-one-agent-not-working) |
| Run failures | `crux.runs.outcomes` with `outcome=failed` or `outcome=unfinished` / all run outcomes. `failed` covers provisioning, launch, timeout and teardown failures; `unfinished` means the exit was never learned, so a spike usually coincides with `crux serve` restarts — check `uptime_seconds`. Each failed or unfinished run also logs a Warn line naming the run and the scrubbed reason to the server's stderr. | [Is the server up?](agent-not-working.md#1-is-the-server-up) |
| Callback failures | `crux.callback.requests` with `status_class=5xx` / all callback requests; inspect `capability` and `code`, and review 4xx refusals separately. Requests that never reach the callback server are not counted. | [Is the hive callback reachable?](agent-not-working.md#2-is-the-hive-callback-reachable) |
| Substrate kick failures | `crux.substratebridge.requests` with `status_class=5xx` / all bridge requests, and the same ratio for `crux.substratebroker.requests`; group by `route` and `code`. Review broker `forbidden` and `unprocessable` separately: they are usually writes the broker refused, but a sudden rise in `forbidden` across all routes can mean the egress gateway path is broken. | [Why is one agent not working?](agent-not-working.md#3-why-is-one-agent-not-working) |
| Inference failures | `crux.proxy.inference.requests` with `status_class=5xx` / all inference requests; inspect `outcome` and 4xx separately. | [Why is one agent not working?](agent-not-working.md#3-why-is-one-agent-not-working) |

For slow serve, kick, contained-run, callback, substrate or inference operations, inspect
the matching `duration` histogram by its attributes and follow the same investigation link.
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
