# Runbook: reading Crux's metrics during an incident

Use this to tell, from metrics, whether `crux serve` and its agents are
serving, and which part is failing. It names the signals Crux already emits
and what each one means. It sets no targets and installs no alerts: no
metrics backend is assumed, and thresholds belong to whoever runs one.

## Turning the signals on

Crux records through the OpenTelemetry API only. With no SDK provider
registered every instrument is a no-op, so on a default install there is
nothing to read and `GET /v1/health` (see `agent-not-working.md`) is the only
signal.

- The `crux` binary registers an OTLP/HTTP meter and tracer provider when the
  standard `OTEL_EXPORTER_OTLP_ENDPOINT` (or
  `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT`) is set. Everything else about the
  export (headers, TLS, `OTEL_SERVICE_NAME`, default `crux`) comes from the
  standard `OTEL_*` variables. `OTEL_SDK_DISABLED=true` turns it off.
- Inside hive, hive's own tracing configuration (`hive.yaml`) registers the
  provider instead; the instrument names below are the same.

Before relying on a dashboard during an incident, check that the series are
still arriving: an exporter that lost its collector looks exactly like a
quiet, healthy server.

## The signals

All attributes are bounded enums. None carries an agent name (except the
configured role on kicks), a path, a token or a body.

| Instrument | Type | Attributes | What it tells you |
| --- | --- | --- | --- |
| `crux.serve.requests` | counter | `method`, `route` (mux pattern, or `unmatched`), `status_class` | Every answer `crux serve` gave on the Crux API |
| `crux.serve.request.duration` | histogram, s | same | How long those answers took |
| `crux.serve.auth.rejections` | counter | `reason`: `missing_or_invalid_token`, `no_token_configured`, `project_forbidden` | Requests refused with 401 before reaching a handler; these are not in `crux.serve.requests` |
| `crux.agent.kick.outcomes` | counter | `agent.role`, `outcome`: `ok`, `cancelled`, `error` | Whether kicks reach agents |
| `crux.agent.kick.duration` | histogram, s | same | How long delivering a kick took |
| `crux.callback.requests` | counter | `capability`, `status_class`, `code` | Calls the hive callback API answered (hive side of `--hive-callback`) |
| `crux.callback.request.duration` | histogram, s | same | How long those calls took |
| `crux.proxy.inference.requests` | counter | `status_class`, `outcome`: `ok`, `unidentified_caller`, `no_route`, `upstream_error` | Inference translator requests, when the host runs the proxy |
| `crux.proxy.inference.duration` | histogram, s | same | How long the translator took |
| `crux.proxy.inference.retries` | counter | `route` (backend), `status` | Upstream retries after a 429 or 5xx |
| `crux.proxy.inference.timeouts` | counter | `route` (backend), `kind`: `connect`, `response_header`, `idle` | Upstream timeouts, counted only when the matching timeout is configured |

## Indicators worth watching

These are the ratios that track user impact. Compute them over the window
your backend uses; the definitions are what matters here.

1. **API availability**: `crux.serve.requests` with `status_class="5xx"`
   divided by all `crux.serve.requests`. A 503 from `GET /v1/health` (tmux
   missing) is counted here, under `route="GET /v1/health"`.
2. **Kick delivery**: `crux.agent.kick.outcomes{outcome="error"}` divided by
   all kick outcomes, per `agent.role`. `cancelled` is a kick dropped because
   the agent restarted; count it separately, not as an error.
3. **Inference success**: `crux.proxy.inference.requests{outcome="upstream_error"}`
   divided by all translator requests. Read `retries` and `timeouts` by
   `route` to see which backend is failing.
4. **Auth refusals**: a sudden rise in `crux.serve.auth.rejections` is a
   client with a stale or wrong token, or `no_token_configured` on a TCP
   listener started without one. It is not a server fault, and it does not
   show up in indicator 1.

## From a signal to an action

| Signal | Likely cause | Go to |
| --- | --- | --- |
| 5xx on `GET /v1/health` | tmux missing from the server's PATH | `agent-not-working.md` section 1 |
| 5xx spread across `/v1/agents` routes | Runtime failing to start or reach agents | `agent-not-working.md` section 3 |
| Kick `error` rising for one `agent.role` | That agent is down, stuck or paused | `agent-not-working.md` section 3 |
| Kick `cancelled` rising | The watchdog or an operator is restarting agents in a loop | `agent-not-working.md` section 3 (`HIVE_WATCHDOG_PAUSE`) |
| `crux.callback.requests` 5xx, or `/v1/health` `hive_callback.reachable: false` | Hive side of the callback is failing | `agent-not-working.md` section 2 |
| `upstream_error`, `retries` or `timeouts` rising on one `route` | That inference backend is degraded | Check the provider's status; move the affected agents to another route |
| `no_route` or `unidentified_caller` rising | Agents running without an inference route, or with a token the proxy cannot attribute | Check the host's `SetInferenceRoute` wiring for those agents |
| Everything worse right after an upgrade | The release | `release-rollback.md` |

Record what you saw, and when, in `incident-template.md` as you go.
