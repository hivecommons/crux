# Work-services integration guide

This is the one document a driver wires up from. A **driver** is any
program that runs work *through* crux instead of inside it: a session
backend, an experiment engine, a survey runner. The work services
([RFC #114](https://github.com/hivecommons/crux/issues/114)) are the seven
things every such driver needs — caller principals, pinned checkouts,
contained runs, human gates, a command log, turn signals, schema-checked
agent steps and saved run results — exposed three ways each: an HTTP route
on `crux serve`, a CLI verb, and a Go package.

The floor release is **v0.4.0**, the first tagged release that carries the
work-services routes; build against a tag, never a moving branch or a
pseudo-version pin. That is the RFC's own pin rule. The release decision
([#256](https://github.com/hivecommons/crux/issues/256)) is settled —
tagged releases are the vehicle consumers build against — and the current
release is **v0.7.0**, so a new driver pins v0.7.0 or later
(`go get github.com/hivecommons/crux@v0.7.0`) and its operator runs the
`crux serve` from that release. The README's Status section is the single
source for which release is current; a release is named there only once
its tag has been pushed.

Everything a request or response block below shows was produced against a
scratch project on a live `crux serve` unless the surrounding text says it
is a wire shape (ids and timestamps elided).

## 1. What you are wiring to

| # | Service | One-line contract | Routes |
|---|---|---|---|
| S0 | Caller principals | "I am this project; here is my credential." | every work-services route |
| S1 | Pinned checkout | "A working copy of this repo at this commit, owned by this caller, capped, deletable." | `/v1/checkouts` |
| S2 | Contained run | "Run this command I don't trust, safely; give me the real exit code and output." | `/v1/runs` |
| S3 | Human gate | "I need a person to decide before I continue; here is the recorded answer." | `/v1/gates` |
| S4 | Command log | "An append-only record of the shell commands the runtime saw the run dispatch." | `/v1/runs/{id}/cmdlog` |
| S5 | Turn signals | "Where the run's turn is, and how it ended." | `/v1/runs/{id}/signals` |
| S6 | Schema-checked step | "Run this agent step; the answer comes back validated against this shape." | `/v1/runs/{id}/steps` |
| S7 | Saved run results | "After a disconnect or restart, tell me what happened to this run." | `GET /v1/runs/{id}` |

Three boundary rules hold everywhere, and the drills in section 6 exist
to prove your wiring respects them:

- **A receipt is not a completion.** An accepted run, an acked lane
  message and a saved record say the work was *taken on*; only the saved
  terminal status says what happened. Two records, two services.
- **Unfinished is unfinished.** When an exit is not knowable, the record
  says `unfinished`. Nothing guesses an exit code, and a timeout never
  promotes an in-flight command to succeeded.
- **Refuse instead of weaken.** A limit the configured backend cannot
  enforce (a network mode, a tool allowlist, a turn limit) fails the call
  with `unsupported` (501). The work never runs with the limit dropped.

What crux does **not** have, deliberately: method text, experiment
formats, phase state machines, stop rules, or the meanings of the messages
it carries. The work-card contracts — which fields a card carries, who may
send which message type — are a parked companion spec, not API surface; a
driver fetches its own inputs and passes them into steps until that lands.

## 2. Get a serve running

Install a tagged crux (brew, `go install github.com/hivecommons/crux/cmd/crux@vX.Y.Z`,
or the container image — see the README's Install section), then start a
serve. The work services are opt-in per service; a server without a
service configured answers its routes with a clear refusal instead of a
404, so you can probe what you have:

```sh
mkdir -p -m 700 /run/crux
crux serve \
  --socket /run/crux/crux.sock \
  --token "$CRUX_TOKEN" \
  --checkout-allow "https://github.com/myorg/" \
  --runs-config /etc/crux/runs.json
# serving 0 agent definition(s) on unix:///run/crux/crux.sock
```

What each flag does:

- `--socket PATH` — where the unix socket lives (default `$CRUX_SOCKET`,
  then a per-user runtime directory). The socket directory must be `0700`
  and owned by the service user; a token-less unix-socket caller **is**
  the operator, authenticated by filesystem permissions.
- `--listen 127.0.0.1:PORT` — adds a loopback TCP listener. Refused
  without `--token`, and refused off loopback: plain HTTP would carry the
  bearer token in the clear. Remote access goes through a TLS proxy.
- `--token T` (or `CRUX_TOKEN`) — the bearer token every TCP request must
  carry. See section 3.
- `--checkout-allow PREFIXES` (or `$CRUX_CHECKOUT_ALLOWLIST`) — the
  repo-URL prefixes S1 may clone. **Without it the checkout service is
  off** and `POST /v1/checkouts` answers 501. A prefix ending in `/`
  admits everything beneath it; any other prefix must end on a segment
  boundary, so `https://github.com/myorg` admits `myorg/x` but not
  `myorg-evil/x`.
- `--runs-config PATH` (or `$CRUX_RUNS_CONFIG`) — the contained-run
  backend. Without it, saved run records are still served (S7), but
  `POST /v1/runs` answers 501 `not_supported`. The file is JSON:

```json
{
  "backend": "podman",
  "image": "docker.io/library/golang:1.24",
  "repo_allowlist": ["https://github.com/myorg/"],
  "workspace_roots": ["/srv/workspaces"]
}
```

  `backend` is `podman` (default, rootless Podman on the host) or `job`
  (a Kubernetes Job; see `runs.Config` for its block). `image` is
  required — it is the image every contained run executes in, so put the
  dependencies your runs need (compilers, toolchains) in it. The two
  allowlists matter: `repo_allowlist` gates the ad-hoc worktree form of
  S2 (independent of the checkout service's own prefix list), and
  `workspace_roots` gates plain `workspace_path` requests. Empty refuses
  everything of that form. `network_restricted: true` is the operator's
  assertion that a podman network named `restricted` exists; without it a
  run that asks for `network: "restricted"` is refused.

  The load is strict — an unknown key is a configuration error, so the
  table below is the whole schema (CI re-derives it from `runs.Config`;
  every top-level key the file accepts is a row here, and the `job`
  block's own keys are delegated below):

| Key | Default | Meaning |
|---|---|---|
| `backend` | `podman` | Rootless Podman on the host, or `job` for a Kubernetes Job. |
| `image` | — (required) | The container image every contained run executes in. |
| `podman_binary` | `podman` | Overrides the podman executable (for tests). |
| `job` | — | Kubernetes Job settings when `backend` is `job` (required then). The same block as the agent sandbox's `sandbox.job`; every key it accepts is in the Nested key index of [`agent-definitions.md`](agent-definitions.md). |
| `job_network` | `none` | How a `job` pod reaches the network: `none` has the launcher create a per-run deny-all NetworkPolicy before the Job and refuse the run if it cannot; `host` runs the pod with hostNetwork; `default` leaves the pod on the cluster network. Only `none` lets the backend claim the network `none` capability on its own — and only as far as the cluster's CNI enforces NetworkPolicy. |
| `job_network_policy` | `false` | The operator's assertion that a NetworkPolicy of their own in the Job namespace already denies egress for pods labelled `app.kubernetes.io/managed-by=hive-kubejob`. It lets a `job_network` of `host` or `default` still claim network `none`. |
| `network_restricted` | `false` | The operator's assertion that a podman network named `restricted` exists; without it a run that asks for `network: "restricted"` is refused. |
| `repo_allowlist` | `[]` | Repository URL prefixes the ad-hoc worktree form of S2 may clone. Empty refuses every worktree request. |
| `workspace_roots` | `[]` | Host directories a plain `workspace_path` request may lie under. Empty refuses every `workspace_path` request. |
| `default_timeout_ms` | `600000` (10 minutes) | The timeout a request's `timeout_ms` of zero takes. |
| `max_timeout_ms` | `7200000` (2 hours) | The ceiling on a request's `timeout_ms`; a larger ask is refused with 400 naming the cap. |
| `default_max_output_bytes` | `1048576` (1 MiB) | The per-stream output bound a request's `max_output_bytes` of zero takes. |
| `max_output_bytes_cap` | `67108864` (64 MiB) | The ceiling on a request's `max_output_bytes`; a larger ask is refused with 400 naming the cap. The full output is kept as an artifact regardless. |

  Validation on load: `image` must be set; `default_timeout_ms` must not
  exceed `max_timeout_ms`; `default_max_output_bytes` must not exceed
  `max_output_bytes_cap`; `job_network` must be `none`, `host` or
  `default` (and a `job` backend needs a `job` block);
  `workspace_roots` entries must be absolute; `repo_allowlist` entries
  must be canonical repository URLs.
- `--lanes-config PATH` — the durable lane broker and, with it, project
  principal credentials (section 3). Needs a NATS JetStream endpoint.
- `--operator-name NAME` — the principal name the control token maps to
  (default `operator`).

From another shell, point the CLI at the serve; every work-services verb
but `checkout` needs it:

```sh
export CRUX_SERVER=/run/crux/crux.sock
export CRUX_TOKEN=...
crux ps
```

### The scratch project

For a first wiring, use a throwaway repository you control. Any git URL
crux can clone works — `https://` for real ones, and `file:///` for a
local scratch repo, which the allowlist treats identically:

```sh
mkdir -p /tmp/scratch && cd /tmp/scratch
git init proj && cd proj
echo "# scratch" > README.md && git add -A && git commit -m "scratch"
git rev-parse HEAD   # this is the SHA you pin
```

Point `--checkout-allow` at `file:///tmp/scratch/` for the trial.

## 3. Authenticate — both flavors

There are exactly two credentials, both `Authorization: Bearer <token>`
headers.

**The control token** is the serve's `--token`. Whoever holds it is the
operator principal (`operator` by default, or `--operator-name`): it may
do anything, on any record, including answering gates it opened itself
(with the audited override below). On the unix socket with no token
configured, socket ownership plays this role.

**A project principal** is a per-project token bound from the lanes
config. In `/etc/crux/lanes.json`:

```json
{
  "url": "nats://broker:4222",
  "namespace": "crux",
  "principals": [
    { "project": "nous-v2", "token_env": "NOUS_V2_CRUX_TOKEN" }
  ],
  "lanes": []
}
```

The token value never enters the config; `crux serve` reads it from the
named environment variable at startup (32–4096 bytes, no whitespace, and
it must differ from the control token). A caller presenting it is the
principal `nous-v2`:

- It may use the **work-services routes only** — `/v1/checkouts`,
  `/v1/runs` (with `/cmdlog`, `/signals`, `/steps`) and `/v1/gates`.
  Anything else (agent lifecycle, `/v1/events`, `/v1/health`) answers 401.
- Every record it creates is owned by `nous-v2`, and it sees and touches
  only its own: another project's checkout, run or gate is a 403, not
  hidden.
- It cannot answer a gate it opened without the explicit, audited
  `as_operator` override — that is the point of a human gate.

| Route family | Control token | Project token |
|---|---|---|
| `/v1/checkouts`, `/v1/runs*`, `/v1/gates` | yes, any record | own records only |
| `/v1/agents/*` (incl. `/kick-outcome`), `/v1/events`, `/v1/health` | yes | 401 |
| `/v1/lanes/*` | 401 (needs a project credential) | yes |

Drive as a project principal, not with the control token: ownership is
what keeps two drivers from deleting each other's work, and the self-answer
guard is what keeps a gate human. The control token is for the operator's
own shell and for answering gates.

## 4. The verbs

`curl` examples use a unix socket; drop `--unix-socket …` and use the
TCP listener's `http://127.0.0.1:PORT` base for loopback TCP. The same
requests work from any HTTP client, and `api.NewClient` (section 8) wraps
them all with typed methods.

### S1 — pin a checkout

```sh
curl -s --unix-socket /run/crux/crux.sock -H "Authorization: Bearer $T" \
  -X POST http://localhost/v1/checkouts \
  -d '{"repo":"file:///tmp/scratch/proj",
       "commit":"64b3cf9c8ee0084ce355270ebbf03e7f18986e42",
       "owner":"nous-v2","ttl":"72h"}'
```

```json
{"id":"chk_0c5d9fcb7246","path":"/var/lib/crux/checkouts/runs/chk-0c5d9fcb7246/pin-1",
 "repo":"file:///tmp/scratch/proj","commit":"64b3cf9c…","owner":"nous-v2",
 "branches":true,"max_bytes":5368709120,"bytes":27284,"created_at":"…"}
```

- `commit` must be a full 40-hex SHA that exists in the clone; a tag or
  branch name is refused (`bad_request`) so the pin cannot move.
- `repo` must match the server's `--checkout-allow` prefixes. An off-list
  repo is a 403 naming the rule that denied it, never a clone attempt:

```json
{"error":"checkout: forbidden: repository \"https://github.com/octocat/Hello-World.git\" matches none of the allowed prefixes file:///tmp/scratch/","code":"forbidden"}
```

- `owner` defaults to the caller; a project principal may only name
  itself. Only the owner (or the operator) may delete the checkout or run
  S2 against it.
- `max_bytes` caps clone plus worktree (default 5 GiB) and is *measured*:
  a checkout that outgrows it is removed and reported `too_large` (413).
- `GET /v1/checkouts?owner=…` lists (a project always sees only its own),
  `GET /v1/checkouts/{id}` fetches, `DELETE /v1/checkouts/{id}` removes.
  Deleting a checkout with a live run is a 409 `conflict`.

CLI: `crux checkout add -repo R -commit SHA [-owner O] [-ttl 72h]
[-max-bytes N] [-no-branches]`, `crux checkout rm ID`, `crux checkout
list [-owner O]`. `checkout` also works without a serve, against a local
workdir (`-allow`, `-dir`).

### S2 — run a command contained

```sh
curl -s -H "Authorization: Bearer $T" -X POST http://localhost/v1/runs \
  -d '{"checkout":"chk_0c5d9fcb7246",
       "command":["bash","-c","make test"],
       "network":"none","timeout_ms":600000,"idempotency_key":"exp-42-baseline"}'
```

Response (wire shape; the synchronous call returns the finished record,
`"detach": true` returns the accepted record and you poll S7):

```json
{"id":"run_…","status":"completed","owner":"nous-v2",
 "created_at":"…","started_at":"…","finished_at":"…",
 "profile":"experiment","network":"none","backend":"podman",
 "command":["bash","-c","make test"],"checkout":"chk_0c5d9fcb7246",
 "exit_code":0,"stdout":"ok\n","stderr":""}
```

- The default profile `experiment` runs with network `none`, no
  credentials (names like `GITHUB_TOKEN` are refused in `env_allowlist`
  outright) and time/output bounds. Required dependencies must already be
  in the configured image; the profile fetches nothing.
- `timeout_ms` and `max_output_bytes` are bounded server-side, and zero
  is a real choice: it takes the runs config's `default_timeout_ms`
  (10 minutes) and `default_max_output_bytes` (1 MiB per stream). A value
  over the server's caps — `max_timeout_ms` (2 hours) and
  `max_output_bytes_cap` (64 MiB) — is refused with 400 naming the cap,
  not run weakened. The example request's `timeout_ms: 600000` is the
  default, spelled out; omitting it does the same.
- `worktree: {"repo": "...", "commit": "..."}` is the one-shot form: the
  service clones into a fresh workspace under the run's directory, runs,
  and leaves it to the TTL. It is gated by the runs config's
  `repo_allowlist`, a separate list from the checkout service's.
- `workspace_path` runs in a server-side directory, gated by
  `workspace_roots`.
- `POST /v1/runs/{id}/cancel` cancels: the whole process group is torn
  down, the record says `cancelled`. A cancel after completion returns
  the finished record unchanged with `already_finished: true`.
- A limit the backend cannot enforce is refused before anything runs —
  501 `unsupported` naming the limit. A server with no runs backend at
  all answers 501 `not_supported`:

```json
{"error":"runs: no contained-run backend is configured on this server","code":"not_supported"}
```

CLI: `crux runs start --checkout chk_… -- bash -c 'make test'` (also
`--repo/--commit`, `--workspace`, `--env`, `--network`, `--timeout`,
`--max-output`, `--idempotency-key`, `--detach`), `crux runs status ID`,
`crux runs cancel ID`, `crux runs list [--status S]`.

### S7 — ask for the saved result, always

The create response carries the run's stable id even if the connection
drops mid-request; with `idempotency_key` set, sending the same create
twice returns the same run instead of starting a second one. After a
disconnect, a timeout, or a serve restart: **ask before re-running.**

```sh
curl -s -H "Authorization: Bearer $T" http://localhost/v1/runs/run_…
```

- Statuses are the closed set `accepted | running | waiting | completed |
  failed | cancelled | unfinished | unsupported`. `unfinished` means the
  serving process stopped while the run was in flight — the exit is not
  knowable, and the record says so instead of guessing. On startup the
  serve reconciles in-flight runs to `unfinished` and logs one line per
  record.
- `GET /v1/runs/{id}/history` returns every status the record passed
  through, in order, with reasons — the proof of what happened to the run.
- `POST /v1/runs/{id}/restart` re-runs a *finished* run as a new record
  linked to the old (`restarted_from` / `restarted_by`), with a recorded
  reason. It is a 409 while the saved state is still live, so two drivers
  cannot both resume the same task.

CLI: `crux runs status ID`, `crux runs history ID`, `crux runs restart ID
--reason "…"`.

### S3 — hold a decision at a human

```sh
curl -s -H "Authorization: Bearer $T" -X POST http://localhost/v1/gates \
  -d '{"subject":"Approve the scratch walkthrough",
       "choices":["approve","deny"],"opened_by":"nous-v2"}'
```

```json
{"id":"gate_9a3a21cedb98c40f","status":"waiting","subject":"Approve the scratch walkthrough",
 "choices":["approve","deny"],"timeout":"0","opened_by":"nous-v2",
 "opened_by_principal":"nous-v2","opened_at":"…"}
```

- Opening is idempotent per request contents (and per `idempotency_key`
  when you set one): the same gate sent twice yields one record and the
  same id.
- Answers come from a **different** principal than the opener — the
  operator from their shell — and must be one of `choices`; free text is
  a `note`, never the choice:

```json
{"error":"gates: answer is not one of the offered choices: \"maybe\" is not one of approve, deny","code":"gate_invalid_choice"}
```

- The opener answering its own gate is refused — `gate_self_answer` (403)
  — unless it passes the explicit, audited `as_operator: true`, which
  records `operator_override: true` on the gate:

```sh
curl -s -H "Authorization: Bearer $T" -X POST \
  http://localhost/v1/gates/gate_9a3a21cedb98c40f/answer \
  -d '{"answer":"deny","note":"not yet"}'
# {"error":"gates: the opener may not answer its own gate: …","code":"gate_self_answer"} [403]
```

- `timeout` (a Go duration, `"0"` = wait forever) expires the gate with
  `status: "expired"` and **no answer** — expiry is neither approval nor
  denial; your driver decides what it means (usually: stop). `crux serve`
  sweeps every 30s, so a gate expires even when nothing polls it, and logs a
  warning naming it.
- `GET /v1/gates/{id}/wait?timeout=30s` long-polls; the event stream
  carries `gate.opened`, `gate.answered`, `gate.expired`.
- Records are durable files under `<workdir>/gates/`; a gate opened
  before a serve restart is answerable after it (drill 6.1).
- `run` (optional) ties the gate to a contained run you own: opening
  appends a `needs-input` turn signal to the run, an answer appends
  `input`, expiry appends `blocked`.

CLI: `crux gate open --subject S [--choice c]… [--timeout 24h]
[--context JSON] [--run ID]`, `crux gate list [--status waiting]`,
`crux gate answer ID --choice approve [--note …]`, `crux gate wait ID`
(exit 0 on an answer, 1 on expiry).

### S4 — read the command log

The runtime — not the agent — appends one record per dispatched command to
`<run-dir>/commands.jsonl`, in files the run's user cannot rewrite.

```sh
curl -s -H "Authorization: Bearer $T" \
  "http://localhost/v1/runs/run_…/cmdlog?since_seq=0&limit=100"
```

```json
{"run":"run_…","commands":[
  {"seq":1,"command":["bash","-c","make test"],"cwd":"/workspace",
   "capture":"runner","status":"completed","started_at":"…",
   "ended_at":"…","duration_ms":8123,"exit_code":0,
   "stdout":{"bytes":3,"head":"ok\n"},"stderr":{"bytes":0}}],
 "next_seq":2}
```

- `capture: "runner"` is honest scope: it records the command the runtime
  handed the sandbox launcher. Whatever that command spawned inside the
  sandbox is not observed separately (`"hook"` capture is reserved for a
  future in-sandbox shell hook).
- Follow the log by passing `next_seq` back as `since_seq`. `next_seq`
  never advances past a command with no `ended_at`, so an in-flight
  command is re-received until it ends — idempotent by seq.
- An unfinished command stays `unfinished`; a timeout never marks it
  succeeded. Output is scrubbed of credential-shaped strings.

CLI: `crux cmdlog list <run> [--since N] [--all]`, `crux cmdlog show
<run> <seq>` (with the kept stdout/stderr head and tail).

### S5 — follow the turn

```sh
curl -s -H "Authorization: Bearer $T" \
  "http://localhost/v1/runs/run_…/signals?since_seq=0"
```

Signals are the run's turn boundaries: `started`, `thinking`, `tool`,
`needs-input`, `input`, `blocked`, `step` and — always last — `done`,
whose data carries the terminal status, the exit code when one was read,
and whether it timed out. The runner appends its own; the run's owner may
`POST /v1/runs/{id}/signals` with `kind` one of `thinking | tool |
blocked | needs-input | input` (a project reports where its turn is); a
gate tied to the run appends `needs-input` / `input` / `blocked` itself.
Posting to a run whose `done` is recorded is a 409 `signals_closed`.

A **live event is a notification, not proof** — the saved record is the
proof. A driver that kicks an agent rather than posting steps reads
`GET /v1/agents/{name}/kick-outcome` (operator route): the saved outcome
of the agent's last kicked turn plus `settled_for_last_kick`, which is
true only when that outcome belongs to the kick you sent, judged by
`Settled` semantics rather than timestamps.

CLI: `crux signal list <run> [--since N] [--all]`, `crux signal emit
<run> --kind thinking --message "…"`.

### S6 — run a schema-checked step

A step runs inside a **session**: a run created with `profile: "agent"`
and *no command* of its own. The session provisions its workspace,
reports `waiting`, and stays open until cancelled — that is how a driver
closes it.

```sh
# 1. open the session (the run's owner may post steps to it)
curl -s -H "Authorization: Bearer $T" -X POST http://localhost/v1/runs \
  -d '{"checkout":"chk_0c5d9fcb7246","profile":"agent","network":"restricted"}'
# {"id":"run_ses…","status":"waiting",…}

# 2. post a step
curl -s -H "Authorization: Bearer $T" -X POST http://localhost/v1/runs/run_ses…/steps \
  -d '{"backend":"claude","model":"claude-…","prompt":"Survey the cache package and list every exported function with its signature.",
       "output_schema":{"type":"object","properties":{"functions":{"type":"array","items":{"type":"string"}}},"required":["functions"]},
       "tools":["read","bash"],"turn_limit":1,"retry_on_mismatch":2}'
```

Response (wire shape):

```json
{"run":"run_ses…","n":1,"status":"succeeded","backend":"claude",
 "created_at":"…","finished_at":"…","attempts":1,
 "answer":{"functions":["Get(ctx, key) (string, bool)","…"]},
 "usage":{"input_tokens":0,"output_tokens":0},"transcript_path":"…"}
```

- The answer is validated against your JSON Schema *by crux*, whatever
  the CLI's native flag support; on a mismatch crux re-asks with a
  corrective prompt up to `retry_on_mismatch` times. Exhausting them is
  `status: "schema_mismatch"` with each violation on the record — never
  a partial answer.
- Statuses are the closed set `succeeded | schema_mismatch | timeout |
  backend_error | tool_denied | turn_limit_exceeded | cancelled |
  unsupported | unfinished`. Every terminal one carries attempts, usage
  and the transcript path, so you budget and debug from failures too.
- `tools` is an allowlist: a tool outside the list is not offered, and a
  backend that cannot restrict tools refuses a non-empty list
  (`unsupported`) rather than running with "the usual set". Same for
  `turn_limit`.
- Backends: `claude`, `codex`, and `process` — the generic adapter where
  you name the command, crux feeds the prompt on stdin and reads the
  answer from stdout. `process` enforces neither tools nor turn limits
  and says so with `unsupported`.
- A session runs one step at a time (409 `step_busy` otherwise); posting
  to a non-session or ended run is 409 `not_session`. Each step is
  appended to the session's command log and announced with a `step`
  signal.

CLI: `crux runs start --profile agent --checkout chk_…` (no command),
then `crux step run <run> --backend claude --schema schema.json
--prompt-file p.md [--model M] [--tool read]… [--turn-limit 1]
[--retry 2]`, `crux step list <run>`, `crux step show <run> <n>`. For the
`process` backend the command follows `--`: `crux step run <run>
--backend process --schema s.json --prompt-file p.md -- jq -s .`.

## 5. The composition a driver performs

The loop the services are shaped for — claim work, checkout its commit,
run its steps, gate its findings, read the evidence, publish the result:

1. **Authenticate** as your project principal (S0).
2. **Pin the work's commit**: `POST /v1/checkouts` with the repo and full
   SHA (S1). Reuse the checkout across runs of the same work; the ttl and
   the sweeper reclaim it.
3. **Open a session** for agent turns (`POST /v1/runs` with
   `profile: "agent"`) or **run contained commands** directly (S2), with
   an `idempotency_key` per logical step so a retry after a disconnect
   cannot double-run.
4. **Post steps** with the output schema each step's consumer needs (S6),
   or run the model-produced commands contained (S2).
5. **Gate what needs a person** — spend, design, believing a finding —
   with `run` set so the gate's answer lands in the run's signals (S3).
6. **Read the evidence, not the narration**: the command log for "did
   this really run?", the signals for "how did the turn end?", the saved
   record for "what happened to this run?" (S4, S5, S7).
7. **Publish your result** through whatever channel you own. A lane ack
   says *saved and accepted*; your saved run records say *what happened
   to the work*. Neither stands in for the other.

## 6. Failure drills

Run all seven against a scratch project before trusting your wiring.
Each drill's point is that afterwards **the records explain what happened
and no state claims more than was observed**.

### 6.1 Restart the serving process between accept and answer

Open a gate, kill `crux serve` (not the machine), start it again:

```sh
curl -s -H "Authorization: Bearer $T" -X POST http://localhost/v1/gates \
  -d '{"subject":"Survives restart","opened_by":"nous-v2"}'
# {"id":"gate_f88f7922c4cc328a","status":"waiting",…}
#   … kill the serve, start it again …
curl -s -H "Authorization: Bearer $T" http://localhost/v1/gates/gate_f88f7922c4cc328a
# {"id":"gate_f88f7922c4cc328a","status":"waiting","subject":"Survives restart",…}
```

The gate is still waiting and answerable: gate records are durable files,
not process memory. A run in flight when the process died is the
asymmetric case — on startup it is reconciled to `unfinished` (never
restarted, never guessed); `GET /v1/runs/{id}/history` shows the
reconciliation, and re-running is the driver's explicit `restart` with a
recorded reason.

### 6.2 Lose the connection after a turn ends

Start a run with `detach: true` (or kill your client mid-request), then
re-ask by id: `GET /v1/runs/{id}` returns the saved terminal record; the
`done` signal (S5) carries the same status. Do not re-POST the create —
with `idempotency_key` set (drill 6.3) a re-POST returns the existing run
anyway.

### 6.3 Send the same create twice

```sh
curl -s -H "Authorization: Bearer $T" -X POST http://localhost/v1/runs \
  -d '{"checkout":"chk_…","command":["make","test"],"idempotency_key":"exp-42-baseline"}'
curl -s -H "Authorization: Bearer $T" -X POST http://localhost/v1/runs \
  -d '{"checkout":"chk_…","command":["make","test"],"idempotency_key":"exp-42-baseline"}'
```

One run, both responses the same record. Gates are idempotent the same
way, keyed on the request contents (or your `idempotency_key`):

```sh
# open the same gate twice → one record, one id
# {"id":"gate_9a3a21cedb98c40f","status":"waiting",…}
# {"id":"gate_9a3a21cedb98c40f","status":"waiting",…}
```

### 6.4 Request a limit the backend cannot enforce

Ask a podman server with no `restricted` network for
`"network": "restricted"`, or a `process` step for
`"tools": ["read"]`: the call fails 501 `unsupported` **naming the
limit**, the run never starts, and nothing runs with the limit dropped.
The server-wide case is the same refusal: a serve without `--runs-config`
answers every `POST /v1/runs` with `not_supported` (501) while still
serving the saved records.

### 6.5 Cancel a run

`POST /v1/runs/{id}/cancel` on an in-flight run tears down the whole
process group (no orphaned children) and records `cancelled`. Cancel
after completion returns the finished record unchanged with
`already_finished: true` — a late cancel rewrites nothing.

### 6.6 Deny a gate

Open a gate, have the operator answer `deny` with a note. The record
shows `answer: "deny"`, who answered, and the note; a re-open of the same
gate returns the same record with the denial, not a fresh question, and a
second, different answer is a 409 `gate_closed`.

### 6.7 Let a gate expire

Open a gate with `"timeout": "2s"` and wait:

```sh
curl -s -H "Authorization: Bearer $T" "http://localhost/v1/gates/$GID/wait"
# blocks ~2s, then:
# {"id":"gate_79cb60a0dddaec42","status":"expired","expired_at":"…"}
```

`expired` with no answer — distinguishable from `deny` in the record, and
from `waiting` in your polling loop. If the gate was tied to a run, the
run's signals end in `blocked`.

## 7. Symptom → record troubleshooting map

| Symptom | Where to look | What it means |
|---|---|---|
| `POST /v1/checkouts` → 501 | serve startup flags | checkout service is off; start serve with `--checkout-allow` |
| checkout → 403 `forbidden` | the error names the allowed prefixes | repo is off the allowlist; the operator widens `--checkout-allow`, never the driver |
| checkout → 400 `bad_request` | the error names what you sent | commit was not a full 40-hex SHA (a tag or branch moves; pins do not) |
| checkout → 413 `too_large` | the record is already removed | clone outgrew `max_bytes`; the cap was enforced, not skipped |
| `POST /v1/runs` → 501 `not_supported` | serve startup flags | no `--runs-config`; saved records still served |
| run or step → 501 `unsupported` | the error names the limit | the configured backend cannot enforce that limit; refused, not weakened |
| run reads `unfinished` | `GET /v1/runs/{id}/history` | the serving process stopped mid-run; the exit is not knowable. Re-run explicitly with `restart --reason`, never by blind re-POST |
| cancel answered `already_finished` | the returned record | the run had already reached a terminal status; nothing changed |
| gate answer → 403 `gate_self_answer` | the gate record's `opened_by_principal` | the opener tried to answer its own gate; needs a human, or the audited `as_operator` override |
| gate answer → 422 `gate_invalid_choice` | the gate record's `choices` | free text belongs in `note` |
| gate reads `expired` | `expired_at` on the record | nobody answered in time; it is neither approval nor denial |
| step → `schema_mismatch` | `violations` on the step record, `transcript_path` for raw attempts | every attempt (including corrective retries) missed the schema; no partial answer exists |
| step → `unsupported` | the error names tools or turn limit | that backend cannot restrict what you asked; pick another backend or drop the restriction knowingly |
| step → 409 `step_busy` | the session's step list | one step at a time per session; poll `GET /v1/runs/{id}/steps` |
| signals → 409 `signals_closed` | the run's last signal | the run already has its `done`; nothing more may be appended |
| project token → 401 on `/v1/agents`, `/v1/events` | section 3's table | project credentials are work-services-only; use the control token for operator routes |
| everything → 401 `missing or invalid bearer token` | serve flags | TCP listener requires `--token`; the unix socket authenticates by filesystem permissions |

Where the durable state lives, all under the serve's `--workdir`
(default `~/.crux`): `checkouts/<id>.json` plus `checkouts/index.jsonl`
(create/delete history) and the clones/worktrees beneath
`checkouts/src/` and `checkouts/runs/`; `gates/pending/`,
`gates/resolved/` and the `gates.jsonl` journal; `runs/<id>/` per run —
`record.json`, `stdout.txt` / `stderr.txt` artifacts (full, scrubbed
output; the response carries only the bounded part), `commands.jsonl`,
`signals.jsonl`; `signals/agents/` for saved kick outcomes. These files
are the records' backing store, written by the serve's user; read them
through the API, not by hand, and never write them.

## 8. The Go client

Everything above is wrapped with typed methods in
`github.com/hivecommons/crux/api`:

```go
c := api.NewClient("unix:///run/crux/crux.sock", projectToken) // or "http://127.0.0.1:PORT"

chk, err := c.CreateCheckout(ctx, api.CheckoutRequest{
    Repo: "https://github.com/myorg/proj", Commit: sha, Owner: "nous-v2",
})
run, err := c.CreateRun(ctx, api.ContainedRunRequest{ /* see api/runs_client.go */ })
gate, err := c.OpenGate(ctx, api.GateRequest{Subject: "Approve the budget", Run: run.ID})
page, err := c.RunCmdlog(ctx, run.ID, 0, 100)
signals, err := c.RunSignals(ctx, run.ID, 0, 100)
```

`api.NewClient(server, token)` dials a unix socket from a `unix://` or
bare path and TCP from a `host:port` or `http://` URL, and sends the
token as the bearer credential. Construct it with the **project token**
to drive as your principal. Errors are the typed `api` error codes you
saw in the drills, so `errors.Is`-style matching on `api.Code*` values
routes your retry logic: idempotent recreate on connection loss,
`unsupported` is permanent for that backend, `unfinished` wants an
explicit restart decision.

The CLI verbs are the same client: `CRUX_SERVER` + `CRUX_TOKEN` with any
`crux runs|gate|cmdlog|signal|step` command is exactly what your program
would do.

## 9. What is deliberately not here

- **Work-card contracts.** Which fields a work card carries, which
  product may send which message type, and what a receiver does about
  duplicates and conflicts are a companion spec parked until the first
  product-to-product handoff ([RFC #114](https://github.com/hivecommons/crux/issues/114)).
  Until then a driver fetches its approved data provider-side and passes
  it into S6 steps.
- **Meaning.** A failed `make test` and a completed experiment that
  disproves a hypothesis are different things; crux reports only the
  former kind of state. Phases, stop rules, promotion and merge policy
  are yours.
- **A lane ack as a result.** An ack says saved and accepted; S7 says
  what happened. Two records, two services, neither standing in for the
  other.
