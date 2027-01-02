# Runbook: `crux serve` is unhealthy or an agent is not doing work

Use this when `GET /v1/health` fails or reports a problem, `crux ps` shows an
agent that is not making progress, or a harness reports
`hive_callback_unavailable`. For a bad release, use `release-rollback.md`.
For metrics that help locate impact, see [OpenTelemetry signals](signals.md).

Clients below reach the server with `--server ADDR` or `CRUX_SERVER`
(`unix:///path`, a socket path, or `host:port`). Add `--token`/`CRUX_TOKEN`
for a TCP listener.

## 1. Is the server up?

```sh
crux --server "$CRUX_SERVER" ps
curl --unix-socket "$CRUX_SOCKET" http://localhost/v1/health
```

`/v1/health` returns `version`, `build` (the server's build version, what
`crux --version` prints in the serving process; the wire API is
same-version only), `agents`, `started_at` and `uptime_seconds`,
plus `background` (the in-process loops the server runs), `background_loops`
(per loop: `name`, `last_tick`, `age_seconds`, `interval_seconds`, `stale`; this
includes `GateExpirySweep`, the server's own human-gate expiry sweep, which is
not listed in `background`) and
`hive_callback` when configured, and `tmux` (where the program that hosts agent sessions
resolves on PATH: `tmux`, or `crux-tmux` when `CRUX_SESSION_BACKEND` selects
the libghostty backend, see `docs/crux-tmux.md`). When that program cannot be
found, or `CRUX_SESSION_BACKEND` names a backend the server does not know, the
endpoint answers 503 with `error` and `code` set, so a failing health check
can mean agents cannot start. When the server serves the lane
routes it also carries `lanes` (`connected`), and answers 503 while the lane
broker's NATS connection is down. A `background_loops` entry that has gone
stale (a loop with a known `interval_seconds` that has not ticked in over 3×
it) also turns the answer 503, with `error` `background loop <name> stale`.

| Observation | Meaning | Action |
| --- | --- | --- |
| Connection refused / no socket | `crux serve` is not running | Restart it; check its stderr for a config load error (`crux: ...`) |
| `uptime_seconds` keeps resetting | The supervisor is restart-looping the server | Read the server's stderr; fix the config it reports; do not just keep restarting |
| `agents` lower than expected | The `--config` file defines fewer agents than you think | Check the file and `CRUX_SOCKET`: you may be talking to a different server |
| `background` missing or empty on a server meant to run it | None of the server's five background loops are running: the credential and session refresh loops (`StartAgentTokenRefresh`, `StartCredentialWatchdog`, `StartCopilotSessionRefresh`, `StartTranscriptActivityRefresh`), so agent credentials will not be refreshed, and `StartRepeatFailureMonitor`, which refreshes the repeat-failure check status each agent's dashboard row shows (a monitor only; it touches no credential, so its loss leaves those rows stale rather than expiring anything) | The host embedding the server must set `Server.Background`; a 200 alone is not proof they are running; check `background_loops[].stale` |
| a `background_loops` entry has `stale: true` (health answers 503 with `error` `background loop <name> stale` and `code` `unavailable`) | That loop has not completed a tick in over 3× its `interval_seconds`: it is wedged or dead, and the route no longer answers 200, so an HTTP prober that reads only the status code sees the degradation too | Read the server log for that loop's last lines, then restart `crux serve`; `interval_seconds: 0` is never marked stale and does not turn the answer 503 |
| `/v1/health` returns 503 with an `error` starting with `tmux not found on PATH:` or `crux-tmux not found on PATH:` and an empty `tmux` field | The program that hosts agent sessions (`tmux`, or `crux-tmux` under `CRUX_SESSION_BACKEND=libghostty`) is missing from the server's PATH, so no agent can start | Install the program the error names, or fix the PATH the server runs with, then restart it; for the libghostty backend see `docs/crux-tmux.md` |
| `/v1/health` returns 503 with an `error` naming `CRUX_SESSION_BACKEND` | `CRUX_SESSION_BACKEND` is set to a value other than `tmux` or `libghostty`, so the server cannot tell what to run sessions on | Fix or unset `CRUX_SESSION_BACKEND` in the server's environment, then restart it |
| `/v1/health` returns 503 with `error` `lane broker unavailable` and `lanes.connected` false (only on a server configured for lanes) | The NATS server behind the lane broker is unreachable, so every lane route (publish, claim, ack/nack/renew, replay, recover) answers 503 | Restore the NATS server the broker URL points at; the connection retries forever and health returns to 200 on its own once NATS answers. The server log shows when it dropped (`lanes: broker connection lost; reconnecting`) and when it came back (`lanes: broker connection restored`) |
| `crux --server` prints a version warning (`crux client and server builds differ`) | The CLI and the server were built from different releases or commits; the wire API is same-version only, so a route may exist on one side only | Rebuild or reinstall one side from the other's version; the warning alone is not fatal, but a route failing right after it is the skew |
| 401 / 403 | Missing or wrong bearer token | Pass the token the server was started with |

### The audit journal is not recording

Every `crux.audit.records` increment with `outcome=failed` (and
`audit.failing` on `/v1/health`) is one audit record the durable sink did
not write; the operation it describes still went ahead. The sink's error is
in the server log's rate-limited `audit record not written` `Warn` lines.
The journal is the JSON-lines file the host wired as its audit sink
(`audit.Open`; the `crux serve` CLI installs no sink).

A crash or a full disk in the middle of one append leaves the journal with
a torn tail — a final line with no newline of its own. Before crux#761 that
tail failed every later record permanently, with nothing but the error to
tell an operator the fix was "truncate the torn last line". Since crux#761
the sink repairs the tail on its next read or append: a torn write was
never acknowledged, so it is truncated; a complete record whose newline was
lost keeps the record and has the separator restored. Restarting the server
on a build with that fix clears the failure on its own.

On a build from before the fix, or to repair a journal by hand, first
recognise the tail (the last line has no trailing newline):

```sh
tail -c 120 /path/to/audit.jsonl
```

Then stop the writer, keep a copy, and drop the torn line — it was never
acknowledged, so no record is lost (`sed -i '$d' /path/to/audit.jsonl` on
Linux, `sed -i '' '$d' /path/to/audit.jsonl` on macOS). If the final line
is instead a complete record that only lost its newline, keep it and
restore the separator: `printf '\n' >> /path/to/audit.jsonl`. Either way
`audit.Verify` on the repaired journal distinguishes the recovered tail
from tampering: it reports a torn tail as "torn tail: the last line was
never newline-terminated", not as a bare malformed record.

## 2. Is the hive callback reachable?

Only when the server was started with `--hive-callback` (or the callback
socket env var). `/v1/health` then carries a `hive_callback` object.

- `reachable: false`: calls that need hive **fail closed** during the outage;
  `failed_calls` counts them. `last_error` and `since` say what and when.
- A `hive_callback_unavailable` condition with key `policy` (not `endpoint`):
  `GET /v1/policy` keeps failing while the endpoint itself may still answer
  (a 401/403/429, or the policy capability gone after a snapshot was
  fetched; a hive that never had it answers `not_configured` and raises no
  condition), so the runtime keeps
  enforcing the last-good policy snapshot — `snapshot_age` in the
  diagnostics says how old it is, `snapshot=none` that there never was one.
  Fix what the diagnostics' `error` names; the condition clears on the next
  successful refresh. The `crux.hivecap.policy.refresh` metric counts the
  attempts by `outcome` (`ok`, `not_configured`, `error`).
- `failing_routes` above zero, or a `hive_callback_unavailable` condition with
  key `inference_routes`: hive does not have those agents' inference routes,
  so its proxy may refuse their model traffic. This can show while
  `reachable` is true, because a refusal is hive answering. `route_error`
  says why (`not_configured` means this hive has no inference route
  capability), and the server log names each agent as `hive inference route
  push failed`. The runtime keeps retrying; the fields and condition clear
  once every route is delivered.
- Fix the hive side or the socket path/token, not the agents. Once hive
  answers, `reachable` returns to true and `last_success` moves.

## 3. Why is one agent not working?

```sh
crux --server "$CRUX_SERVER" ps
crux --server "$CRUX_SERVER" logs NAME
```

If `crux logs -f` or `crux run` prints `crux: output NAME: log stream skipped
N lines (CAUSE)` (or `skipped an unknown number of lines`) on stderr, the
stream lost lines at that point: stdout has a hole there, not a quiet agent.
The causes and the matching `crux.serve.logs.follow.gaps` counter are
described in the [log follow gaps signal](signals.md#user-impact-signals).

The watchdog classifies each agent pane. `crux ps` does not print the pane
class, the busy condition or the start failure class. It shows name, id,
state (with ` (paused)` appended when paused), backend, model, uptime, last
kick and restart count. `--json` emits the same fields with raw timestamps
(`started_at`, `last_kick`) and a separate `paused` boolean. Read the pane
class from the server log line
`watchdog: liveness transition` (`agent`, `from`, `to`, `reason`) or from the
published watchdog condition events. `unknown` is "cannot tell yet": it
never restarts and never reports healthy.

The busy condition (`busy_condition`) and start failure class
(`start_failure_class`) are fields of `GET /v1/agents/NAME` on the server.
`GET /v1/agents/NAME/supervision` returns the full `start_failure` state.
These server APIs exist only under `crux serve`; a standalone `crux run`
serves none of them. A state of `failed` in `crux ps` can mean the agent is
[blocked after repeated failed starts](#agent-blocked-after-failed-starts),
or that its launch was [parked as failed](#a-launch-parked-as-failed).

| Pane class | Meaning | Action |
| --- | --- | --- |
| `ready` | CLI at its ready prompt | Agent is fine; check whether it is paused or busy |
| `auth-required` | Login or credential screen | Re-authenticate the backend. Restarting does not help and is deliberately not done. When the agent's snapshot carries a `BackendAuth` status, pick the remedy by it: [backend-auth-recovery.md](backend-auth-recovery.md) |
| `shell-prompt` | The CLI exited; the pane is a bare shell | Restart the agent; if it repeats, read `logs` for the crash |
| `stuck-overlay` | A modal (onboarding, update prompt) sat unanswered | Dismiss it in the pane, or restart |
| `no-output` | Pane silent past the threshold | Restart; if it repeats, suspect the backend or network |
| `no-session` | The tmux session is gone | Restart the agent |

`watchdog.mode` is `off`, `observe` or `heal`. Only `heal` restarts or
pauses; `observe` raises conditions and alerts only. If a restart loop is
making things worse, set `HIVE_WATCHDOG_PAUSE=1` (also `true`, `yes`, `on`)
on the deployment: heal drops to observe at the next config resolve, with no
redeploy. It can only reduce authority and never turns the watchdog on.

### Watchdog dashboard alerts

The watchdog raises one dashboard system alert per agent per fault. Each id is
the prefix below followed by the agent name, for example
`watchdog-crashloop-scout`. The reconciler clears each one itself when its
condition ends. Clearing it by hand does not fix the agent, and the next
transition raises it again.

| Alert id prefix | Meaning | Read first | How it clears |
| --- | --- | --- | --- |
| `watchdog-crashloop-` | Error. In `heal` mode the agent failed `crash_loop_after` (default 5) restarts in a row, climbing the backoff ladder (default 1m, 2m, 4m, 8m, 16m). The watchdog paused it (trigger `watchdog-crashloop`) and stopped restarting it. | `watchdog: crash loop, escalating to pause` (`failures`, `class`), then the `watchdog: liveness transition` lines before it, which give the pane class and its `reason`. Look the class up in the pane class table above. Read `crux logs NAME` for the crash. | Fix the cause, then resume the agent from the dashboard or with `POST /v1/agents/NAME/resume`. The alert and the crash-loop latch clear only after the agent has been `ready` without a break for `healthy_reset` (default 30m). Until then the watchdog does not restart the agent again. If it dies after the resume, it stays down and the alert stays raised, so watch the agent through that window. `HIVE_WATCHDOG_PAUSE` or a move to `observe` resets the counter but leaves the alert raised. |
| `watchdog-wedged-restart-` | Error. A watchdog restart has run longer than the restart timeout (90s) and has not returned. No other restart is started on top of it. | `watchdog: restart wedged` (`timeout`), and `crux.watchdog.restarts` with `outcome=wedged_timeout` ([signals](signals.md)). If several agents show it, the restart path is at fault, not the agents. | Clears when that restart returns, whether it worked (`watchdog: restart completed`) or failed (`watchdog: restart failed`). If it never returns, stop and start the agent by hand ([Nudge or restart one agent](#nudge-or-restart-one-agent)). If restarts are making things worse, set `HIVE_WATCHDOG_PAUSE=1`. |
| `watchdog-auth-` | Error. The Authenticated condition went False: the pane shows a login screen (`PaneShowsLogin`), the agent's credential probe found no credential (`CredentialMissing`), or the provider probe failed (`ProbeFailed`). The reason is in brackets in the message. The watchdog never restarts an agent for this. | `watchdog: agent credential failure` (`backend`, `reason`, `detail`), then the `auth-required` row of the pane class table. To pick the fix by the snapshot's `BackendAuth` status, see [backend-auth-recovery.md](backend-auth-recovery.md). | Re-authenticate the backend. The alert clears as soon as the condition leaves False, including when the login screen is still showing but the credential works again. |
| `watchdog-producing-` | Warning. The agent is up but has shown no production for longer than `no_production_for` (default 6h, longer for an agent with a long cadence) while at least one item is queued for it. The message names the age, the threshold and the queued items. | `watchdog: agent not producing` (`detail`), the agent's last kick in `crux ps`, and `crux logs NAME` for what it is doing with the work. | Clears when Producing goes back to True: the agent produces something, its queue empties, or the governor stops kicking it. A queue that cannot be read gives Unknown, which leaves the alert raised. |

### A shared-pool agent was evicted

On a runtime wired with a shared agent session pool
(`crux.WithSharedSessionPool`), each agent's CLI session rides a Hub lease
the runtime renews every 20s. When the Hub stops answering renewals for 60s,
answers that it no longer knows the lease, or the agent sits idle, the
runtime evicts the session: it kills the tmux session and marks the agent
stopped, mid-turn included. This is not a crash. The
`crux.agent.shared_pool.evictions` counter counts each eviction by `cause`
(`lease_lost`, `renewal_failed`, `idle`, `operator_stopped`; see
[OpenTelemetry signals](signals.md)), the server log carries one
`shared agent pool evicted CLI session` line naming the agent and cause, and
the agent's archived kick log carries the `shared-pool-eviction` marker. An
evicted agent restarts on its next kick once the Hub answers, so fix the Hub
or the network to it, then kick the agent; nothing is lost except the
in-flight turn, which surfaces as a kick error attributed to the agent. A
cluster of `renewal_failed` or `lease_lost` evictions across every leased
agent means the Hub was unreachable fleet-wide — look at the Hub, not at the
agents.

### A launch parked as failed

When crux refuses to launch an agent — an unknown backend name, a backend CLI
that is not installed, bob without an API key, an inference endpoint that is
missing — it marks the agent `failed` and parks it without starting the
output poller, so `crux logs` and `crux logs -buffer` (the pane and
ring-buffer sources) and `crux run`'s stream print nothing for it, and
`crux ps` shows `failed` with no reason. `crux run` prints `started NAME`
before the launch outcome is known, so that line does not mean the CLI came
up. The reason and remedy live in:

- the `WARN` line on the runtime's stderr (the `crux run` terminal, or the
  `crux serve` log), which names the backend and the error, for example
  `msg="backend binary not found" name=NAME backend=... error="unknown backend: ..."`;
- the `HIVE LAUNCH FAILED: <reason and remedy>` line typed into the agent's
  tmux session `hive-NAME`. For a standalone `crux run`, read it with
  `tmux attach -t hive-NAME` (detach with `Ctrl-b d`) or
  `tmux capture-pane -p -t hive-NAME`. `crux logs -full` captures that same
  scrollback, so it is the one `crux logs` source that shows the banner.
  Under `crux serve` the same line shows in the pane an operator attaches
  to, and the failure is also recorded as an `agent_start_failed` audit
  event and in `GET /v1/agents/NAME/supervision`.

Fix the agent definition (backend name, installed CLI, key or endpoint) and
start the agent again.

### Agent blocked after failed starts

A start that fails is classified into one of seven classes. After 3
consecutive failures of the same class the agent is marked blocked
(`blocked` in the `start_failure` state). A `kick` to a blocked agent in
state `failed` is refused with
`it is blocked after repeated failed starts: <reason> (N consecutive failed starts)`.
That refusal is the block's only enforcement, and it reaches only agents in
state `failed`: an agent that is still running when it records failures (a
bob session whose key was refused) keeps accepting kicks — the poller stops
restarting it instead. Nothing else reads the block or the backoff deadline:
the crash-restart tick and the watchdog supervise only `running` agents, so
a failed agent is not relaunched automatically at any count, from the first
failure on. A bob agent parked for a missing key is the one exception —
saving a key in the dashboard relaunches it, and that relaunch clears the
record.

Not every class has a production call site yet. Recorded today:
`credential-rejected` (bob key refused), `credential-missing` (bob and kiro
with no API key), `binary-missing` (CLI not found on PATH, or an
unknown/unsupported `backend` value at launch) and
`endpoint-missing` (an inference-routable backend whose upstream endpoint
cannot be resolved: a model gateway with no endpoint saved, or `vllm`/`llm-d`
with `HIVE_VLLM_ENDPOINT`/`HIVE_LLMD_ENDPOINT` unset on the hive pod — the
launch refusal records it once the embedding hive wires the endpoint
checker). `login-required`, `backend-mismatch` and `no-output` are defined,
with wording and tests, but nothing in the launch path classifies into them
yet, so do not expect to see them on a live agent; the Action column is what
to do if one is reported.

| Start failure class | Meaning | Action |
| --- | --- | --- |
| `login-required` | The CLI is up but has no interactive session (a `/login` or device-code prompt) | Authenticate the backend as a human, then restart |
| `credential-rejected` | A credential was presented and refused (invalid or expired key, 401) | Replace the credential, then restart |
| `credential-missing` | No credential is configured | Configure one, then restart |
| `backend-mismatch` | `backend` and `launch_cmd` disagree, so the readiness probe watches for a prompt the launched binary never prints | Make them agree in the definition, then restart |
| `binary-missing` | The backend's CLI is not on PATH, or the definition's `backend` value is not a supported CLI, built-in inference backend, or configured model gateway (the reason/log detail says `unknown backend: <name>` instead of `not found in PATH`) | If `not found in PATH`: install the CLI or fix the server's PATH, then restart. If `unknown backend: <name>`: check `backend` against `docs/agent-definitions.md` (`config.CLIBackends`) or configure a matching model gateway, fix the definition, then restart |
| `endpoint-missing` | The backend is inference-routable by name but no upstream endpoint resolves for it: a model gateway with no endpoint saved, or `vllm`/`llm-d` with `HIVE_VLLM_ENDPOINT`/`HIVE_LLMD_ENDPOINT` unset on the hive pod | Configure the endpoint (the dashboard's Model Gateways tab, or the env var on the hive pod — an env-var endpoint also needs a pod restart), then restart |
| `no-output` | No readiness marker and no diagnosis: not known why it did not start | Read `logs NAME`, then restart |

Each failure records a backoff deadline from a ladder of 1m, 5m, 15m, 30m
(capped at 30m), applied from the first failure. The ladder is recorded but
not yet consulted by any relaunch path (see above). Tune it with
`HIVE_START_FAILURE_BACKOFF_LADDER` (comma-separated positive Go durations,
for example `30s,2m,10m`) and the block threshold with
`HIVE_START_FAILURE_BLOCK_THRESHOLD` (default 3) on the deployment. An
invalid value does not take effect: the process keeps the default and logs a
WARN naming the variable and the rejected value, so a typo shows up in the
log rather than silently arming the default.

To clear it, fix the named cause, then restart the agent through the restart
route (`POST /v1/agents/NAME/restart` — the dashboard's restart button):
that path clears the failure record and the backoff outright. The CLI has no
`restart` subcommand; `stop` then `run` relaunches the agent but does not
clear the record, so `start_failure_class`, the count and `blocked` still
show the old failure on the fields above, and a later failure of the same
class resumes at the old count. A bob agent parked for a missing key clears
its record when the key save relaunches it. Waiting clears nothing: no loop
re-probes a failed agent on its own.

### An agent's GitHub requests are refused

This applies where the host runs crux's proxy (`proxy` package); its log lines
are in that process's log. A refusal is usually policy working as configured,
so restarting the agent does not clear it.

A refused GitHub or Linear request normally carries its reason code in the
`X-Hive-Proxy-Reason` header, so check `crux logs NAME` for what the agent
received. Refusals of a destination or connection (`egress_policy`,
`sni_refused`, `relay_target` and the destination classes `link-local`,
`private`, `carrier-grade NAT`, `multicast`, `unspecified`, `benchmark`,
`broadcast`, `reserved`, `documentation`) send no such header:
read the response body if there is one, and the proxy log. A refused transparent
TLS connection, or one refused after its `CONNECT` was accepted, is only closed.
Most refusals with the header are 403s
whose one-line body ends in a trailing `reason=<code>`. Two are not:
`repo_auto_merge_disabled` answers with a JSON body whose `reason` field holds
the refusal text, not the code, and `review_thread_retry` is a retryable 503
with `Retry-After` — the gate's own GitHub lookup failed, so nothing was
decided about the write. Read the header for the code in both cases. The
`proxy request blocked` log line carries the agent, method
and the refusal text or path, but not the code. It is written at Warn only the
first time for that combination; repeats are Debug. `crux.proxy.blocked.requests`
counts every one by `reason`.

| Reason | What refused it | Action |
| --- | --- | --- |
| `mode_denied` | The agent's mode does not allow the request | Change the mode only if the agent should have it. If a log line says the agent could not be identified, [fix UID attribution](#when-the-proxy-cannot-identify-the-agent) instead |
| `hard_deny` | A route no agent may call directly, such as creating or merging a PR | The agent uses the alternative named in the message |
| `repo_not_in_config` | The repository is not in the host's configured list | Add it to the config if the agent should work there |
| `reference_repo` | A write to a reference repository (`project.reference_repos`) beyond what its tier allows; reads always pass | This is the operator's scoping, not an outage: put findings in the authorized repo, or widen the entry's tier if the write is intended |
| `repo_paused` | Writes to a paused repository | Unpause it when the pause is no longer needed |
| `agent_repo_scope` | A write outside the repositories this agent serves | Fix the agent's repository list, or leave it |
| `repo_auto_merge_disabled` | A merge in a repository with auto-merge off | A person merges, or the operator enables auto-merge |
| `review_thread` | A review-thread reply, PR review comment or comment delete the agent may not make: not on a PR it opened, or not the hive's own recent comment | Only the agent that opened the PR (or the one the sweep handed its review to) answers its reviews; the rest is a person's |
| `review_thread`, body starting `review-thread quarantine:` | Any other REST write to a PR by an agent whose review-thread write there was refused within the last hour, such as an ordinary comment or a label. Reads, other agents and other PRs are not affected | Nothing to fix: the hold ends an hour after the last refused review-thread write, or as soon as the review-thread gate allows that agent on the PR. Do not restart the agent to clear it; the hold is in the proxy |
| `review_thread_retry` | The review-thread gate's own GitHub lookup failed transiently (rate limit or outage); a retryable 503, not a policy refusal | Retry after `Retry-After`; the draft was still handed on, marked transient, in case the retry never lands |
| `write_surface_enforce` | `write_surface.enforce` holds this agent's writes | Change the setting only if the hold is not intended |
| `issue_listing` | `read_surface.block_issue_listing` refuses enumerating open issues | Give the agent its work list in the kick |
| `pr_listing` | `read_surface.block_pr_listing` refuses enumerating open pull requests for this lane; if the setting could not be evaluated, the listing is refused too | Give the agent its work list in the kick. One pull request by number (`gh pr view <n>`), closed pull requests over REST, a lookup by head ref and `gh search prs` with key terms still work |
| `unlisted_repo_read` | `read_surface.block_unlisted_repos` refuses this lane's reads of a repository in neither `project.repos` nor `project.reference_repos`: REST, `git fetch` and clone, a `repo:` search qualifier or GraphQL. It also refuses a GraphQL search that is not confined to named repositories and selects more than basic metadata; if the setting could not be evaluated or the request could not be read, the read is refused too | List the repository under `project.reference_repos` if the lane should read it. For a refused search, the agent selects only the metadata the message names, or confines the search to listed repositories |
| `linear_policy` | The Linear rules refused the request | Read the refusal text |
| `graphql_mutation` | A GraphQL mutation the mode does not allow | The agent uses the route in the message, or check its mode. If the mode is correct, the proxy may [not be identifying the agent](#when-the-proxy-cannot-identify-the-agent) |
| `graphql_denied` | A GraphQL request that is ambiguous or not allowed | Send one unambiguous document, or use REST |
| `issue_shape` | An issue or comment body or title failed the shape check | The agent fixes the text the message names |
| `canary_egress` | A canary leaked into a write, or the body could not be scanned | Treat a leak as a security incident; for an unreadable or oversized body, send a smaller one |
| `credential_shape` | A write body looks like it holds a secret | Remove it, and rotate it if it was real |
| `push_signoff` | A pushed commit fails the sign-off rules | Fix the sign-off the message names |
| `push_person_pr` | A push or ref write onto a person's PR branch, or a check for that failed. Also a write that would create or write a branch in the reserved merge-train namespace `hive-train-pr/…` in any `refs/heads/` spelling: a push, REST `POST /git/refs`, GraphQL `createRef`, the head of a GraphQL `createPullRequest`, the branch-creation endpoints of Gitea, Forgejo and GitLab, or GitLab's commits endpoint. If the name cannot be read, the write is refused too | Push to the agent's own branch; for a failed lookup, check GitHub access. Only the merge engine writes a train's branch: push the fix to the branch of the pull request that causes the failure, and name new branches outside `hive-train-pr/` |
| `push_guard` | The metric's code for `push_person_pr` on a lane's relayed push | As for `push_person_pr` |
| `merge_method_label` | An agent tried to set or remove a `merge-method/*` label | A maintainer sets it |
| `relay_target` | The request named another host or an ambiguous path (answered 400) | Fix the client's URL |
| `egress_policy` | The destination is barred by the egress lists; the log line names `policy` and `pattern` | Change the list only if the destination is needed |
| `sni_refused` | The TLS server name was refused; the log line gives `reason` | Fix the client or its proxy settings |
| `link-local`, `private`, `carrier-grade NAT`, `multicast` | A plain HTTP forward or uninspected tunnel to an address that is not globally routable (link-local includes cloud instance metadata) | Change the client if it should not be calling that address. For a deliberate private egress, the operator can set `HIVE_PROXY_ALLOW_PRIVATE_FORWARD=true` and restart the proxy; this lifts the guard for every such address, metadata included |
| `benchmark`, `broadcast`, `reserved`, `documentation` | The destination guard refused a plain HTTP forward or uninspected tunnel to a special-purpose address: `benchmark` is the RFC 2544 space (`198.18.0.0/15`), `broadcast` the limited broadcast address (`255.255.255.255`), `reserved` the rest of `240.0.0.0/4` plus the IETF protocol assignments (`192.0.0.0/24`), and `documentation` the doc ranges (`192.0.2.0/24`, `198.51.100.0/24`, `203.0.113.0/24`, `2001:db8::/32`) | As for the classes above: fix the client if it should not be calling that address; `HIVE_PROXY_ALLOW_PRIVATE_FORWARD=true` lifts this guard too |
| `loopback` | The destination guard refused a plain forward or `CONNECT` to the proxy's own loopback — almost always a client that ignored `NO_PROXY` (agents are handed `NO_PROXY=127.0.0.1,localhost,::1`). It is logged at Debug and is the one destination class not counted in `crux.proxy.blocked.requests` | Fix the client's proxy settings so loopback bypasses the proxy |
| `denied`, `unspecified` | No more specific code; `unspecified` is also the destination guard refusing an unspecified or unreadable address, or the IPv4 "this network" range (`0.0.0.0/8`) | Read the refusal text in the log |

Requests can also be forwarded without credentials, so GitHub answers them 401
and writes fail upstream. Two Warn lines name the cause:

| Log line | Cause | Action |
| --- | --- | --- |
| `proxy auth injection enabled but no token source wired — forwarding without credentials` | Misconfiguration: auth injection is on but the proxy was given no per-agent token source | Wire the token source; restarting does not clear it |
| `proxy auth injection: no hub-held token for identified agent — forwarding without credentials (check the per-agent mint lane)` | The agent is identified but the hub holds no token for it: the per-agent mint lane has not delivered | Expected for a while after every hive restart, because the in-memory registry is empty until the next launch or refresh mint; it clears on its own. If it persists, check the per-agent mint lane |

Each line is written at Warn at most once per agent and cause in a 5-minute
window; repeats inside the window are Debug. Silence after one Warn does not
mean recovery, because repeats are invisible at the default
`CRUX_LOG_LEVEL=warn`. A successful injection re-arms that agent's entries, so
a later failure logs at Warn at once. To check whether it still fails, run at
Debug or look at the agent's upstream 401s.

The sandbox read relay refuses separately and is not in that counter. Look for
`sandbox read relay: refused Job request`, which carries `status`, `reason` and
running `total_407`, `total_403` and `total_503`, at most once per status every
10 seconds. A 503 with `credential_mint_error` means the read credential could
not be minted. A scoped sandbox Job gets no GraphQL, so `gh pr view` and
`gh pr list` are refused there by design; it reads GitHub over REST.

A Job that gets HTTP 429 with `this Job used its GitHub read budget` has spent
its per-kick budget of requests to `api.github.com`. This is not in the totals
above and writes no `refused Job request` line, only the Info line
`sandbox read relay: per-kick budget exhausted`, naming the agent. The Job can
retry after `Retry-After`. The default budget is 600 requests an hour with a
burst of 200. An answer served straight from the relay's cache does not spend
it, but one the relay first revalidates with GitHub does, which for a scoped
Job includes every cached read of a repository not known to be public. If the
agent needs more, raise
`agent_sandbox.job.github_read_proxy.requests_per_hour`, remembering that all
Jobs share one read token. The setting is hive-wide and does not change the
burst.

Other Info lines name the agent and host behind a refusal:

| Log line | Meaning |
| --- | --- |
| `sandbox read relay: tunnel refused` | With an upstream proxy, the destination guard refused a non-GitHub host; `error` says why. Without one, a refused or failed connection answers 502 and this line is only at Debug |
| `sandbox read relay: request refused` | Not an allowed read (including a GraphQL document that is not a single read-only query), a path with a dot segment, or a request that does not match its `CONNECT` host |
| `sandbox read relay: request refused, key released` | The kick is over and its relay key no longer works |
| `sandbox read relay: listing refused` | `read_surface.block_issue_listing` or `read_surface.block_pr_listing` covers this agent, so give it its work list in the kick; a setting that could not be evaluated also refuses |
| `sandbox read relay: request outside repository scope` | A scoped Job asked for a private repository outside its scope, or sent GraphQL or a request that names no single repository, such as a search |

#### When the proxy cannot identify the agent

The proxy names an agent by the UID that owns its socket, using
`/var/run/hive/uid-map.json`. A caller it cannot name is treated as ADVISORY,
so its writes are refused while its agent mode is correct, and changing the mode
does not help. REST writes are refused as `mode_denied` and can log
`proxy: agent could not be identified` with `reason` and `peer_uid` (`-1` when
no UID was resolved). GraphQL mutations are refused as `graphql_mutation`
without that line, so look for it on a REST write from the same caller.

| `reason` | Cause | Action |
| --- | --- | --- |
| `no_uid_map` | The proxy had no readable map when it started, and logged `proxy: no UID map` then. It does not pick one up later | Make `/var/run/hive/uid-map.json` exist and parse (normally the entrypoint's root phase writes it), then restart the proxy |
| `shared_uid_mode` | The map gives no agent its own UID and forced egress is off, so every process shares one UID | Run agents under their own UIDs. See `HIVE_PROXY_ADVISORY_OK` below if the platform cannot |
| `uid_not_in_map` | `peer_uid` belongs to no agent in the map | Check which process runs as `peer_uid`. For an agent added at runtime, look for `agent UID map not saved` (the manager could not write the map) or `proxy: UID map changed but could not be reloaded` (the proxy kept the old one), fix the file they name, then restore the map as described below |
| `port_not_in_socket_table` | The connection was not in `/proc/net/tcp` or `tcp6`: it had already closed, or the proxy cannot see the caller's sockets | A single occurrence can be a closed connection. If it repeats, check that the agent and the proxy share a network namespace |
| `no_peer_port` | The connection's peer address had no usable port | Not expected over TCP; report it with the log line |

Fixing the file named by either `uid_not_in_map` warning does not by itself
restore attribution. The manager saves the map only when it adds an agent, and
the proxy does not re-read a file whose modification time and size are
unchanged, as after a permissions fix. Get the map rewritten with the agent in
it (normally by restarting the hive, so the entrypoint's root phase writes it),
restart the proxy, then confirm the agent and its UID are listed in
`/var/run/hive/uid-map.json`.

The agent runtime, which may log to a different place from the proxy, warns
`UID map unusable`, with `path` and `error`, when a map exists but cannot be
loaded. It tries `/data/.hive/uid-map.json` first, then
`/var/run/hive/uid-map.json`; if neither loads, agents share one UID. Repair the
file named, then restart.

`HIVE_PROXY_ADVISORY_OK=true` makes the proxy, after a restart, take the name
the caller sends when UID attribution fails on a request sent to the proxy
explicitly. Iptables-redirected connections (forced egress) carry no such name
and ignore the variable. Any process that can reach the proxy can then claim to
be any agent, so use it only where that is accepted, such as local development.

### Nudge or restart one agent

```sh
crux --server "$CRUX_SERVER" logs -n 200 NAME   # -f follows the ring buffer
crux --server "$CRUX_SERVER" kick NAME "message"
crux --server "$CRUX_SERVER" stop NAME
crux --server "$CRUX_SERVER" run -detach NAME
```

`kick` sends a message to an agent that is up but idle; `-` reads the message
from stdin. "Restart the agent" in the table above is `stop` then `run`;
`run` also takes a definition file path instead of a name. `-f` on `logs` is
only available with `--server`.

## 4. Stop an agent that is doing harm

```sh
crux --server "$CRUX_SERVER" stop NAME
```

Do not clear a pause or breaker you did not set: a pause that is still
attributed to the fleet breaker is released only by releasing the breaker.

## 5. Verify recovery

- `/v1/health` answers 200 (not 503 naming a cause) and `uptime_seconds`
  grows across two checks.
- `crux ps` shows the agent running and not paused, and the latest
  `watchdog: liveness transition` log line for it has `to=ready`.
- With a hive callback, `hive_callback.reachable` is true.

If users were affected, write the postmortem with
`runbooks/postmortem-template.md`.

## Contained runs left behind by a serve crash

On startup with the Podman backend, Crux removes containers for recorded
in-flight Podman experiment runs before marking their exits `unfinished`.
If removal fails, startup reports the run ID and retries on the next start.
Podman also enforces a container runtime limit independently of `crux serve`
for new experiment runs.

To check for leftovers, including runs launched before this behavior was
available, use the same OS user and Podman connection as the affected
serve process:

```sh
podman ps -a --filter name=crux-run-
```

Match the container to its run ID and confirm that the serve process that
launched it is gone and the container is orphaned. Remove that exact
container before reusing or deleting its mounted workspace:

```sh
podman rm --force --ignore "crux-run-<run-id>"
```
