# Task-scoped MCP (`taskmcp`)

The task MCP is a read-only tool surface that gives a coding agent the context
of the one task it is working on. This page is its contract record in the
repository that owns the code.

**It is Hive-coupled wiring, not supported surface.** It is outside every
stability promise; see
["The task MCP stays Hive-coupled"](../runbooks/ROADMAP.md#the-task-mcp-stays-hive-coupled)
in the roadmap.

The design comes from Hive's
[`src/docs/design/task-mcp.md`](https://github.com/hivecommons/hive/blob/deff58de468707a441f9d1bf01693c087a003444/src/docs/design/task-mcp.md)
(`v6`, at that commit). Statements about what crux does are checked against the
code here. Statements about what Hive does describe Hive `v6` at
`c92145984e6a` and can change there without a change here.

## Who does what

| Part | Owner | Where |
|---|---|---|
| Streamable-HTTP JSON-RPC handler, wire types, paging helpers | crux | [`taskmcp/`](../taskmcp/taskmcp.go) |
| Lease token mint and verify | crux | [`taskmcp/lease_token.go`](../taskmcp/lease_token.go) |
| Adding the server to an agent launch, scrubbing its token | crux | [`agent/`](../agent/manager_launch.go), [`logscrub/`](../logscrub/lease_token.go) |
| Mounting the endpoint, authentication, scope, rate limits, the data served | the host (Hive) | `taskmcp.Provider`, Hive's dashboard |

Nothing in crux mounts the handler, and the `crux` binary configures no task
MCP URL, so `crux run` and `crux serve` neither serve it nor give it to agents.

## Transport

The handler (`taskmcp.NewHandler(provider)`) speaks streamable HTTP with
JSON-RPC 2.0. Hive mounts it at `taskmcp.EndpointPath`,
`POST /api/contribute/mcp`.

- Only `POST` is accepted (405 otherwise). One request per POST; there is no
  batching, server-sent event stream or session.
- A request body over 16 KiB (`MaxTextBytes`) is a parse error.
- Methods: `initialize` (protocol `2025-03-26`, server `hive-task-mcp`
  `0.1.0`), `ping`, `tools/list` and `tools/call`. A `notifications/*` message
  without an id is answered 202 with no body.

**The handler authenticates nobody.** `initialize`, `ping` and `tools/list`
never reach the provider, and `tools/call` relies on `Provider.Scope` to decide
what the caller may see. A host must authenticate the request before it reaches
the handler.

## Tools

| Tool | `data` type | Paged | Returns |
|---|---|---|---|
| `task_context` | `TaskContextData` | no | the assignment, title, body, labels, claim, lease age, and the hold, level-gate, standby and PR-template policy |
| `related_work` | `RelatedWorkData` | yes | open or recently merged issues and pull requests related to the task |
| `ci_health` | `CIHealthData` | yes | per-check state, open-PR failure counts, last green SHA and cache staleness |
| `repo_conventions` | `RepoConventionsData` | yes | the repository's convention facts |
| `dependencies` | `DependenciesData` | yes | what blocks the task, what it blocks, and a suggested plan |
| `history` | `HistoryData` | yes | recently merged pull requests and closed issues related to the task |
| `knowledge` | `KnowledgeData` | yes | knowledge entries for the task's repository matching `query` |
| `context_bundle` | `BundleData` | yes | several of the above in one call |

Every tool advertises the same input schema: `limit`, `cursor`, `task_id`,
`repo`, `number`, `query`, `path` and `include`. All arguments are passed to
`Provider.Scope`, along with the tool name as `_tool`. The tool methods
themselves receive only the resolved `Scope`, the page and, for `knowledge`,
the query. In particular no tool method receives `path`, so it does not filter
`history`.

`context_bundle` without `include` returns `task_context`, `related_work` and
`ci_health`. `include` (an array, or a comma-separated string) selects exactly
the named tools; unknown names are dropped, and if none is left the default
three are returned.

## Responses, paging and errors

A successful call returns one MCP text item holding JSON:
`{"data": …, "page": {"next_cursor": "…", "limit": 20, "more": true}}`.
`page` is absent for `task_context`.

- `limit` is 1 to 20. Any other value means 20. `cursor` is a numeric offset;
  an invalid one means 0.
- The handler normalizes the page request, but the provider applies it, with
  the `Paginate*` helpers or its own code.
- `context_bundle` passes one `limit` and `cursor` to every included list, and
  its `page` reports the first non-empty `next_cursor` and whether any list has
  more.

| Failure | Result |
|---|---|
| `Provider.Scope` returns a `RefusalError` | a **successful** result whose `data` is `{type, code, reason, lease_id, tool, repo}` |
| the error wraps `ErrForbidden` | JSON-RPC error `-32003` |
| any other provider error, or no provider | `-32000` |
| bad params or an unknown tool | `-32602` |
| unknown method, invalid request, parse error | `-32601`, `-32600`, `-32700` |

A `RefusalError` returned by a tool method, not by `Scope`, is a JSON-RPC
error. Provider error strings reach the agent as they are, so they must not
carry secrets or issue and pull-request text.

## What a provider owes

The handler cannot enforce these; a host implementing `taskmcp.Provider` has to:

- resolve the scope from the caller's credential and answer only for that task
  and repository (`RequireRepo` helps with the latter);
- answer from its own state and caches, never by calling the forge while
  handling a request;
- cap and paginate what it returns.

### Untrusted text

Issue, pull-request and knowledge titles and bodies are served in a nested
`data` object (`ServedText`), and tool descriptions are static, so served text
is never interpolated into them. That is structure, not sanitization. Other
strings that people can influence sit outside the nested object, including
labels, hold reason, claim and item authors, file paths, check names and
dependency titles. A consumer must treat the whole payload as data, never as
instructions.

## Lease tokens

`MintLeaseToken` returns `hive_mcp_v1.<payload>.<signature>`: a base64url JSON
payload signed with HMAC-SHA256. The claims are `jti`, `task_id`, `identity`,
`repo`, `number`, `stage`, `issued_at`, `expires_at` and `contributor`.

`VerifyLeaseToken` checks the signature, the required claims and the expiry,
and nothing else. Revocation, matching the request to the claims
(`Matches`, where a zero `number` on either side matches any), the run stage and
rate limits belong to the host. `HashLeaseToken` gives the value a host can
store instead of the token.

## Agents the manager launches

A Go host opts in through `crux.ProjectContext`: `TaskMCPURL` is the endpoint,
with no credential in it, and `TaskMCPLaunchToken` mints one token per launch.

- The manager adds an MCP connection named `hive-task` and appends `token`,
  `task_id`, `repo` and `number` to its URL. An agent definition that already
  declares a `hive-task` connection to another endpoint is left alone.
- Only the `claude` backend, which inference routes also launch through, is
  given the server. Bob is deliberately excluded, because the URL carries a
  token that must not reach disk.
- A launch is scoped to the agent's primary repository. The task id is
  `<agent>:<repo>#0:<generation>`; the launch has no issue number.
- `Manager.ActiveLaunches` lets the host refuse a token once its launch has
  ended or been replaced.
- The token is part of the launch command typed into the pane, so
  `logscrub.RedactLeaseTokens` masks it, including a token wrapped across
  rows. Anything that copies pane text out of the session must keep doing so.

## How Hive runs it

Hive tries, in order, a remote contributor's lease bearer, a launch token, and
the dashboard token, which is for the dashboard UI only and is never given to an
agent.

**Hub-launched agents.** Hive passes the local dashboard address as
`TaskMCPURL`. A launch token expires after `task_mcp.launch_token_ttl` (24
hours by default) and is accepted only while that launch is active. Minting one
needs a dashboard token; without it agent calls are refused. The task id can
also be sent in the `X-Hive-Task-ID` header.

**Remote contributors** (opt in with `task_mcp.remote_enabled: true`).

- On assignment the hub mints a bearer bound to the task id, contributor
  session, repository, issue or PR number and run stage, and stores its hash
  with the task lease.
- The bearer works only while that lease record is unexpired and still holds
  the token's id and hash. The lease window is 15 minutes and each accepted
  `task_progress` renews it; releasing, completing or failing the task revokes
  access. The token's own expiry is a hard upper bound of 24 hours after
  assignment.
- `task_assign` carries an `mcp` block (`url`, `token`, `expires_at`). `url` is
  the assigning hive's own address (`dashboard.public_url`, else
  `hub.dashboard_url` when the hub link is on), never `hub.url`. With no such
  address no token is minted and no block is sent.
- The relay writes the block as an `mcpServers` entry `hive_task`, in its config
  directory and as `.mcp.json` in the agent's working directory.

**Refusals.** A call outside the lease is `outside_lease_scope`, a token minted
for an earlier run stage is `stage_mismatch`, and calls over
`task_mcp.lease_rate_limit_per_minute` (60 by default) are `rate_limited`.

This surface is for agents. Operators use Hive's separate
[admin MCP](https://github.com/hivecommons/hive/blob/v6/src/docs/design/admin-mcp.md),
which has the opposite scope and credential; do not extend this endpoint to
serve operators.

## Kick prompts and `drop_stuffed_context`

Hive adds a short pointer to the kick prompt of an agent that has the server,
telling it to call `context_bundle` first instead of re-reading the issue and CI
state. The pointer adds to the prompt; it saves tokens only if the work lists
it replaces are dropped.

`agents.<name>.task_mcp.drop_stuffed_context: true`
([`config/task_mcp.go`](../config/task_mcp.go)) drops them: the issue, PR and
merge-eligible lists keep their caps but render as `repo#N` references, and the
agent reads titles and context through the tools. Hive ignores the flag for an
agent without the server, which would have nowhere to read the missing context.
Crux only carries the setting; Hive's scheduler acts on it.

It is off by default, to be turned on per lane once the token saving is measured
there. Hive's first measurement (2026-09-22, one quiet hive) found the pointer
and one bundle call cost more than the lists they would replace, with break-even
estimated at roughly six to nine queue lines. The figures are in the design
record linked above.
