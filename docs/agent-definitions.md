# Agent definitions

An agent definition is the YAML file that tells Crux what to run: which
agent CLI (`backend`), which model, and the per-agent settings that shape
its lifecycle, tools and triggering. This page is the field reference for
both definition formats the `crux` binary reads. The schema is
`config.AgentConfig` in [`config/agent_config.go`](../config/agent_config.go)
plus the types it embeds across `config/`; this page documents every YAML
key of it, with its default and who honors it.

Two quick orientations before the tables:

- **Which file shape am I writing?** A definition file is either a
  portable `AgentDefinition` document (what Hive's dashboard imports and
  exports) or a bare per-agent file (the `config.AgentConfig` YAML itself).
  See [the two file shapes](#the-two-file-shapes).
- **Who honors this key?** Crux is the runtime; Hive is the host that
  schedules and governs it. Some keys (continuous mode, cadences, channels)
  are read by Hive's governor, not by a standalone `crux run` — they parse
  and round-trip in a bare file, but nothing drives them without a host.
  In the Honored-by columns, each row names its consumer: the runtime itself
  (the launcher, the CLI, kick delivery), the Hive host (its governor), or
  "Recorded" (parsed, kept, and shown back by the API, but no consumer in
  this module).

## The two file shapes

`--defs` (or `$CRUX_DEFS`) points at a directory — every `.yaml` directly
inside it is a definition — or at a single file. The loader probes each
file for `kind: AgentDefinition`:

- **Portable document** (`kind: AgentDefinition`, camelCase keys): the
  dashboard's import/export schema, restricted to an allow-list of fields
  (see [below](#the-portable-agentdefinition-document)). The agent's name
  is `metadata.name`, lower-cased with spaces turned into hyphens.
- **Bare per-agent file** (no `kind`): the `config.AgentConfig` YAML
  itself, with snake_case keys. The agent's name is the file's base name
  (`defs/scout.yaml` defines `scout`).

Both shapes must yield a name matching `^[a-z0-9][a-z0-9_-]*$` (at most 64
characters); two files defining the same name in one directory are an
error, not a silent last-wins.

Both shapes get the same defaults applied after loading
(`defs.ApplyDefaults`): `id` and `role` default to the agent name,
`replicas` to 1, and `enabled` to true unless the YAML explicitly wrote
`enabled: false`. The two shapes differ on `clear_on_kick` and
`include_repos`, because the portable merge treats them as authoritative
at their zero value:

| Key | Bare file default | Portable document default |
|---|---|---|
| `clear_on_kick` | true | the `spec.clearOnKick` value, so omitted = false |
| `include_repos` | true | the `spec.includeRepos` value, so omitted = false |

## The portable AgentDefinition document

```yaml
apiVersion: hive.kubestellar.io/v1
kind: AgentDefinition
metadata:
  name: scout            # required
spec:
  backend: copilot
  model: claude-sonnet-4-6
```

Only the fields below can be set by a portable document — anything else in
`spec` is not part of the format. Empty values leave the base config
alone; `clearOnKick` and `includeRepos` carry meaning at their zero value,
so the document's value is always authoritative (see the table above).

### `metadata`

| Key | Type | Default | Notes |
|---|---|---|---|
| `name` | string | required | Agent name; lower-cased, spaces to hyphens. |
| `displayName` | string | "" | Presentation name. |
| `description` | string | "" | One-line description. |
| `emoji` | string | "" | Dashboard icon. |
| `color` | string | "" | Dashboard color. |
| `specVersion` | int | 0 | Format version marker for round-trips. |

### `spec`

| Key | Type | Default | Notes |
|---|---|---|---|
| `backend` | string | copilot | Which CLI or gateway runs the agent; see `backend` in the bare-file tables. |
| `model` | string | "" | Model id for the backend. |
| `role` | string | agent name | The agent's role. |
| `mode` | string | "" | GitHub permission tier: `ADVISORY`, `ISSUES_ONLY`, `ISSUES_AND_PRS` or `ISSUES_PRS_MERGE`. Recorded; Hive's proxy and authorization ladder read it. |
| `sortOrder` | int | 100 (0 for `beadRole: supervisor`) | Dashboard sort position. |
| `beadRole` | string | worker | `worker` or `supervisor` in Hive's bead ledger. |
| `staleTimeout` | int | 0 | Recorded for Hive's watchdog. |
| `restartStrategy` | string | immediate | Recorded; the restart policy itself is the runtime's. |
| `clearOnKick` | bool | false (authoritative) | Reset the CLI conversation before each kick. |
| `includeRepos` | bool | false (authoritative) | Whether Hive appends the repos section to kicks. |
| `laneKeywords` | []string | — | Hive dashboard routing hints. |
| `detectKeywords` | []string | — | Hive dashboard routing hints. |
| `aliases` | []string | — | Alternate names the agent answers to in Hive. |
| `cadences` | map | — | Parsed so a Hive export round-trips; the crux loader ignores it (governor scheduling is Hive's). |
| `promptTemplate` | string | — | Parsed so a Hive export round-trips; the crux loader does not apply it. |
| `channels` | []ChannelConfig | implicit `kick` | See `channels` in the bare-file tables. |
| `tools` | *ToolsConfig | Mode field governs | See `tools`. |
| `connections` | []ConnectionConfig | — | See `connections`. |

## The bare per-agent file

```yaml
# defs/scout.yaml — the file name is the agent name
backend: copilot
model: claude-sonnet-4-6
reasoning_effort: high
```

Every key below is a YAML tag on `config.AgentConfig` or one of its
nested types. Durations are Go `time.Duration` strings (`30m`, `1h`).

### Backend and model

| Key | Type | Default | Honored by |
|---|---|---|---|
| `backend` | string | none — required in practice | The launcher. Agentic CLIs: `claude`, `copilot`, `goose`, `codex`, `pi`, `bob`, `aider`, `gemini`, `agy`, `opencode`, `kilo`, `muse`, `omp`, `openhands`, `omnigent`, `cline`, `qwen`, `crush`, `droid`, `codewhale`, `kiro`, `grok`, `hermes`, `openclaw`. Model gateways: `vllm`, `llm-d`, `litellm`, `watsonx`. A Hive may also define named gateways whose names are valid backends there. |
| `model` | string | backend's own default | The backend CLI. |
| `reasoning_effort` | string | backend default | Backends with an effort control: `cline` (`none\|low\|medium\|high\|xhigh`), `codex` (`minimal\|low\|medium\|high\|xhigh`), `agy` (`low\|medium\|high\|xhigh\|max`), `claude` (`low\|medium\|high\|xhigh\|max`), `copilot` (per-model levels from the model catalog, within `none\|minimal\|low\|medium\|high\|xhigh\|max`; Auto never carries one), `omp` (passed as `--thinking`: `off\|minimal\|low\|medium\|high\|xhigh\|max\|auto`). On `litellm` the accepted values are the ones the gateway advertises for the selected model (fallback set `low\|medium\|high`). Backends with no effort control ignore it. |
| `max_context_tokens` | int | 0 = discover | The Claude CLI on inference-routed models (`CLAUDE_CODE_MAX_CONTEXT_TOKENS`). |
| `auto_compact_window_tokens` | int | 0 = unset | The Claude CLI's auto-compaction window; values below 100000 are ignored. |
| `cli_pinned` | bool | false | Recorded for Hive's CLI version pinning (the runtime's `PinCLI`/`UnpinCLI` paths). |
| `launch_cmd` | string | backend's built-in command | The launcher — replaces the whole launch command. Usually set indirectly via `agent_spec`. |
| `agent_spec` | string | "" | Path to an agent spec file (see `skillreg.LoadAgentSpec`) that can supply the launch command, skills and mode. |

### Lifecycle and supervision

| Key | Type | Default | Honored by |
|---|---|---|---|
| `enabled` | bool | true | The loader; `enabled: false` (explicit) keeps the agent defined but inert. |
| `paused` | bool | false | Kick delivery — a paused agent refuses kicks; persists an operator pause across restarts. |
| `replicas` | int | 1 | The Hive host materializes `<name>-2`…`<name>-N` copies; a standalone crux runs the single definition. |
| `clear_on_kick` | bool | true | Kick delivery — `/clear` (or a fresh session on headless turns) before each kick. |
| `busy_no_activity_threshold` | duration | 30m | Busy-visibility: how long a Working pane may stay silent before it is surfaced as possibly stuck (restarted at twice the threshold). |
| `max_turn_duration` | duration | 0 = none | Busy-visibility: a visibility-only ceiling for a Working turn. |
| `restart_strategy` | string | "" (portable: `immediate`) | Recorded; the manager's own restart policy decides. |
| `stale_timeout` | int | 0 | Recorded for Hive's watchdog. |
| `session_recycle` | block | on; 1536 MiB RSS, 6h age, 2m min idle | The recycle loop that ends an idle, oversized CLI session and relaunches it. `enabled: false` opts out; fields: `max_rss_mb`, `max_age`, `min_idle`. |
| `cli_memory` | block | off | The CLI's own persistent memory (Claude auto-memory, Codex memories, …). Fields: `auto_memory` (*bool, default off), `clear_on_kick` (bool), `drain_to_knowledge` (bool), `drain_on_write` (bool, needs `drain_to_knowledge`). |
| `beads_dir` | string | "" | Exposed to the agent as `BD_DIR` (the bead ledger location). |

### Triggering and cadence

These keys are read by **Hive's governor**, which schedules kicks. In a
standalone `crux run` they parse and round-trip, but nothing drives them:
you send work yourself with `crux kick`.

| Key | Type | Default | Honored by |
|---|---|---|---|
| `channels` | []block | implicit `kick` | Hive's trigger runtime. Entries `{type: kick\|mention, enabled}`; `mention` is valid only alongside `kick`. Hive's config loader rejects the former webhook/discord/schedule/bead types. |
| `continuous` | bool | false | Hive's governor: re-enter work promptly after a kicked turn ends, driven by the turn-end signal instead of a timer. |
| `continuous_cooldown` | duration | 1m | Minimum delay between a turn end and the next continuous kick. |
| `continuous_budget_pct` | int | 80 | Token-budget percentage at which continuous mode stops re-kicking. |
| `continuous_turn_ceiling` | duration | 45m | How long continuous mode waits for the turn-end signal before presuming the turn over; negative disables the ceiling. |
| `on_demand` | bool | false | Hive's governor: wake only when something asks for the agent, not on cadence. |
| `cadence_scope` | string | aggregate | Hive's governor: `aggregate` (one hive-wide cadence entry) or `per_repo`. |
| `include_repos` | *bool | true (portable: authoritative false) | Whether Hive appends the repos section to kicks. |
| `repos` | []string | whole hive | Hive: scopes the agent to the repositories it serves; entries as `project.repos` spells them. |
| `converse` | *bool | false | The capability ladder in Hive: posting comments and PR reviews independently of `mode`. Unset is distinguishable from explicit false. |
| `mode` | string | "" | Hive's proxy and authorization ladder: `ADVISORY`, `ISSUES_ONLY`, `ISSUES_AND_PRS`, `ISSUES_PRS_MERGE` (legacy alias `NO_GITHUB` for `ADVISORY`). |
| `queue_effect` | string | inherited | Hive's governor queue category (produces/resolves/gates). |
| `engine` | string | nous (experimenter role) | Hive: the experimentation engine for a `role: experimenter` agent; rejected on other roles. |
| `headless_turns` | *bool | false | The runtime: one `claude -p` per kick on inference-translator routes (see `crux claude-turn`). |
| `reentrant_turn` | *bool | false | The RFC #4002 envelope runner, when the host's global `turn.reentrant.enabled` gate is also on. |
| `sandbox` | block | off | Per-agent opt-in to sandbox execution under the host's global `agent_sandbox.enabled` gate. A subset of the global block's fields (fleet-level `workspace_dir`, `pids_limit`, `max_concurrent`, `failed_workspace_retention_s` and `protected_paths` are not accepted per agent): `enabled`, `image`, `env_allowlist`, `network_mode`, `timeout_s`, `runtime`, `job`, `openshell`, `substrate`, `publish`, `preflight`, `setup`, `venv_cache`. |
| `caveman_mode` | string | "" | Exposed to the agent as `HIVE_CAVEMAN_MODE`. |
| `jev_mode` | string | "" | `""`/`off` = no Jev tool; `assist` installs the typed-decision skill (Hive). Exposed as the Jev mode env var. |
| `explain_mode` | string | inherit `HIVE_EXPLAIN_MODE` | Kick prompts: `""` (inherit), `off` (explicit opt-out), `brief` or `full` EXPLAIN-prefixed reasoning lines. |
| `contributor_first` | bool | false | Hive: a connected contributor relay becomes the lane's primary worker and kicks are withheld. |
| `contributor_first_grace` | duration | 10m | How long kicks stay withheld after the covering relay disappears; negative rejected at load. |
| `standby` | block | off | Hive RFC #7629: offer the lane's paused queue to standby contributors. Fields: `enabled`, `auto_dispatch`, `min_model_capability` (read-only, floor T1), `daily_cap_per_contributor` (0 = dispatch nothing), `failover_on_degraded` (default off; also donate while the lane is degraded — provider guards fired — not just paused), `parity` (default off; also share the queue while the lane is healthy — clankers as equals of native agents, load-balanced across the combined pool so neither class is the default), `kick_failover` (default off; also hand the work behind a withheld or undeliverable kick to qualified standby contributors of the lane's role — the kick's issue refs are matched against the admission queue and the first honestly dispatchable one is assigned through the ordinary standby path; the governor cycle is the trigger, so it needs no `auto_dispatch`). |

### Review

| Key | Type | Default | Honored by |
|---|---|---|---|
| `review_heads` | []block | — | Hive's review swarm: derives one reviewer agent per entry and replica, named `<base>-<alias>-<n>`. Fields: `backend`, `model`, `alias` (default `<backend>-<model>` slug), `replicas` (0 = 1). |
| `review_models` | block | — | Hive's review swarm: which models may review. Fields: `pool` ([] of `{backend, model, effort}`), `exclude_author_model` (*bool, default true), `exclude_author_family` (bool), `fallback` (`pinned` default, `skip`, `requires_human`). |

### Tools and connections

| Key | Type | Default | Honored by |
|---|---|---|---|
| `tools` | block | `mode` governs | The launcher and proxy: `preset` (`advisory`, `issues-only`, `issues-prs`, `full` — each maps to a mode and a default deny set) plus `rules` ([] of `{pattern, action: allow\|deny, reason}`); an explicit `allow` overrides a preset `deny` for the same pattern. A pattern is a plain case-insensitive substring, a `*` wildcard, or a `/regex/`. Also `allow` ([]string): see [the built-in tool allowlist](#the-built-in-tool-allowlist-toolsallow). |
| `connections` | []block | — | The launcher: external service integrations, MCP servers chief among them. Fields: `name`, `type`, `uri`, `auth` (`{type, env_var, file}`), `env_name`, `options` (map). |
| `task_mcp` | block | — | Hive's [task MCP](task-mcp.md): `drop_stuffed_context` (bool) renders stuffed work lists as refs only. |

#### The built-in tool allowlist (`tools.allow`)

`allow` names the built-in tools a session gets, for example
`allow: [Read, Grep, Bash]`. The `claude` CLI is launched with
`--tools <names>`, so every built-in tool not listed is absent. Empty (the
default) keeps the CLI's own tool set.

- Only the `claude` CLI launch applies it, which includes model gateways
  served through that CLI. Other backends ignore it.
- Sandbox runs (`sandbox`) build their own command and do not apply it.
- MCP tools are not affected; restrict them with `rules` and `connections`.
- A `launch_cmd` replaces the whole command, so the list is not applied.
- Entries are plain tool names. At launch, anything else (an `mcp__` name, a
  `Bash(...)` pattern, `default`) is dropped, and if no entry is left the
  session gets the CLI's **full** default set. An `agent_spec` with such an
  entry fails to load instead.

### Presentation

| Key | Type | Default | Honored by |
|---|---|---|---|
| `id` | string | agent name | Internal identifier. |
| `display_name` | string | "" | Presentation. |
| `description` | string | "" | Presentation. |
| `role` | string | agent name | Defaults and role-keyed behavior. |
| `emoji` | string | "" | Dashboard. |
| `color` | string | "" | Dashboard. |
| `sort_order` | int | 100 (0 for supervisor bead role) | Dashboard. |
| `aliases` | []string | — | Hive dashboard routing. |
| `lane_keywords` | []string | — | Hive dashboard routing. |
| `detect_keywords` | []string | — | Hive dashboard routing. |
| `bead_role` | string | worker | Hive's bead ledger. |
| `stats_display` | []block | — | Hive dashboard: metrics shown on the agent card. Fields: `key`, `label`, `source`, `field`, `style`, `icon`, `trend_field`, `target`, `desc`. |
| `metrics_collector` | string | "" | Hive: names a metrics collector for the agent. |
| `acmm_levels` | []int | — | Hive: the ACMM trust levels the agent appears at. |

### Sources, prompts and budget

| Key | Type | Default | Honored by |
|---|---|---|---|
| `kick_template` | string | "" | Hive: the prompt template a kick renders. A standalone `crux kick` sends the message you type. |
| `prompt_source` | block | — | Hive: pulls the kick prompt from a GitHub repo (gated to a seed-only allowlist). Fields: `type` (github), `owner`, `repo`, `path`, `ref`. |
| `definition_source` | block | — | Hive: keeps the whole agent linked to a portable definition in a GitHub repo; operator-safe fields re-merge on reload. Same fields as `prompt_source` plus `url`, `discovered`. |
| `skills` | []string | — | Hive's kick assembly: named skills resolved from the host-local registry at kick time; unknown names are skipped, not fatal. An `agent_spec` replaces the list with its own. |
| `variables` | map | — | Hive: per-agent `${NAME}` substitutions for the kick prompt. Each value: `type` (`env\|static\|script\|http`), `scope` (`config\|template\|both`, default template), `default`, and the source field (`value`, `env`, `command`, `url` + `headers`). Only safe static/env resolvers are honored from user-writable overlays. |
| `github_api_hourly_cap` | *int | fleet default (300); 0 disables | Hive's GitHub proxy: per-agent hourly cap on API reads. |
| `bob` | block | — | The bob backend only: `session_label` overrides the `--instance-id` label. |
| `bob_display_name` | string | — | Legacy flat spelling of `bob.session_label`; use the block in new configs. |
| `advisor` | block | inherit fleet | Hive's advisor lane: any of `enabled`, `model`, `instructions`, `daily_budget_tokens`, `timeout_s`, `max_consecutive_blocks`, `backend`. |

### Nested key index

Every nested key, listed under the block that holds it. A block that is a
list or a map takes these keys in each entry. The index records what the
schema accepts; the linked source says how each value is merged with the
host's global settings and validated.

| Block | Keys | What it holds |
|---|---|---|
| `review_models` | `pool`, `exclude_author_model`, `exclude_author_family`, `fallback` | Which models may review. [`config/agent_runtime.go`](../config/agent_runtime.go) |
| `review_models.pool` | `backend`, `model`, `effort` | One permitted reviewer model. [`config/agent_runtime.go`](../config/agent_runtime.go) |
| `review_heads` | `backend`, `model`, `alias`, `replicas` | One reviewer head. [`config/review_heads.go`](../config/review_heads.go) |
| `session_recycle` | `enabled`, `max_rss_mb`, `max_age`, `min_idle` | Idle-session recycling policy. [`config/session_recycle.go`](../config/session_recycle.go) |
| `cli_memory` | `auto_memory`, `clear_on_kick`, `drain_to_knowledge`, `drain_on_write` | The CLI's persistent memory. [`config/cli_memory.go`](../config/cli_memory.go) |
| `bob` | `session_label` | bob-only options. [`config/agent_config.go`](../config/agent_config.go) |
| `task_mcp` | `drop_stuffed_context` | Task MCP options. [`config/task_mcp.go`](../config/task_mcp.go) |
| `prompt_source` | `type`, `owner`, `repo`, `path`, `ref` | Kick prompt pulled from GitHub. [`config/agent_runtime.go`](../config/agent_runtime.go) |
| `definition_source` | `type`, `owner`, `repo`, `path`, `ref`, `url`, `discovered` | Live-linked portable definition. [`config/agent_runtime.go`](../config/agent_runtime.go) |
| `stats_display` | `key`, `label`, `source`, `field`, `style`, `icon`, `trend_field`, `target`, `desc` | One metric on the agent card. [`config/agent_runtime.go`](../config/agent_runtime.go) |
| `advisor` | `enabled`, `model`, `instructions`, `daily_budget_tokens`, `timeout_s`, `max_consecutive_blocks`, `backend` | Advisor lane override. [`config/advisor_override.go`](../config/advisor_override.go) |
| `sandbox` | `enabled`, `image`, `env_allowlist`, `network_mode`, `timeout_s`, `runtime`, `job`, `openshell`, `substrate`, `publish`, `preflight`, `setup`, `venv_cache` | Per-agent sandbox opt-in. [`config/agent_config.go`](../config/agent_config.go) |
| `sandbox.job` | `workspace_claim`, `workspace_claim_mount`, `node_selector`, `pod_labels`, `pod_annotations`, `affinity`, `tolerations`, `resources`, `service_account`, `scheduler_name`, `env_from_secrets`, `volumes`, `ttl_seconds`, `schedule_timeout_s`, `start_grace_s`, `relay_image`, `relay_run_as_user`, `image_pull_secrets`, `github_read_proxy`, `inference_proxy`, `workspace_transport`, `workspace_size_limit`, `runtime_class_name`, `admission_policy`, `namespace` | Kubernetes Job runtime settings. [`config/agent_sandbox_job.go`](../config/agent_sandbox_job.go) |
| `sandbox.job.affinity` | `nodeAffinity` | Node affinity, in Kubernetes spelling. [`config/job_affinity.go`](../config/job_affinity.go) |
| `sandbox.job.affinity.nodeAffinity` | `requiredDuringSchedulingIgnoredDuringExecution`, `preferredDuringSchedulingIgnoredDuringExecution` | Required and preferred node rules. [`config/job_affinity.go`](../config/job_affinity.go) |
| `sandbox.job.affinity.nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution` | `nodeSelectorTerms` | Terms a node must match. [`config/job_affinity.go`](../config/job_affinity.go) |
| `sandbox.job.affinity.nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution.nodeSelectorTerms` | `matchExpressions` | One required term. [`config/job_affinity.go`](../config/job_affinity.go) |
| `sandbox.job.affinity.nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution.nodeSelectorTerms.matchExpressions` | `key`, `operator`, `values` | One node label requirement. [`config/job_affinity.go`](../config/job_affinity.go) |
| `sandbox.job.affinity.nodeAffinity.preferredDuringSchedulingIgnoredDuringExecution` | `weight`, `preference` | Weighted node preference. [`config/job_affinity.go`](../config/job_affinity.go) |
| `sandbox.job.affinity.nodeAffinity.preferredDuringSchedulingIgnoredDuringExecution.preference` | `matchExpressions` | The preferred term. [`config/job_affinity.go`](../config/job_affinity.go) |
| `sandbox.job.affinity.nodeAffinity.preferredDuringSchedulingIgnoredDuringExecution.preference.matchExpressions` | `key`, `operator`, `values` | One node label requirement. [`config/job_affinity.go`](../config/job_affinity.go) |
| `sandbox.job.tolerations` | `key`, `operator`, `value`, `effect` | One pod toleration. [`config/sandbox_job_types.go`](../config/sandbox_job_types.go) |
| `sandbox.job.resources` | `limits`, `requests` | Kubernetes resource limits and requests. [`config/sandbox_job_types.go`](../config/sandbox_job_types.go) |
| `sandbox.job.volumes` | `name`, `claim`, `mount_path`, `read_only` | One extra PVC mounted into the Job. [`config/sandbox_job_types.go`](../config/sandbox_job_types.go) |
| `sandbox.job.github_read_proxy` | `enabled`, `listen_addr`, `endpoint`, `no_proxy`, `requests_per_hour` | Read-only GitHub relay for Job kicks. [`config/sandbox_job_types.go`](../config/sandbox_job_types.go) |
| `sandbox.job.inference_proxy` | `enabled`, `listen_addr`, `endpoint` | Inference listener for Job kicks. [`config/sandbox_job_types.go`](../config/sandbox_job_types.go) |
| `sandbox.openshell` | `gateway_url`, `namespace`, `policy_profile`, `timeout_s`, `token_env`, `insecure_tls`, `workspace_claim`, `workspace_claim_mount`, `allow_hosts`, `binaries`, `runtime_class_name`, `node_selector`, `tolerations` | OpenShell runtime settings. [`config/agent_config_openshell.go`](../config/agent_config_openshell.go) |
| `sandbox.openshell.tolerations` | `key`, `operator`, `value`, `effect` | One pod toleration. [`config/sandbox_job_types.go`](../config/sandbox_job_types.go) |
| `sandbox.substrate` | `endpoint`, `atespace`, `token_env`, `token_file`, `ca_file`, `insecure_tls`, `timeout_s`, `router_url`, `router_client_bundle`, `router_ca_file`, `bridge_port`, `image`, `bridge_command`, `cpu_millicores`, `memory_bytes`, `worker_selector`, `snapshot_on_idle`, `allow_hosts`, `policy_profile`, `broker` | Substrate runtime settings. [`config/agent_config_substrate.go`](../config/agent_config_substrate.go) |
| `sandbox.substrate.broker` | `enabled`, `host`, `port`, `listen`, `tls_cert_file`, `tls_key_file`, `issuer`, `issuer_ca_file`, `audience`, `token_lifetime_s`, `require_gateway_svid`, `gateway_client_ca_file`, `gateway_spiffe_id`, `max_bundle_bytes` | Substrate credential broker; only `enabled` is read per agent. [`config/agent_config_substrate.go`](../config/agent_config_substrate.go) |
| `sandbox.publish` | `verify`, `verify_timeout_s` | Verify commands run before publishing. [`config/agent_config.go`](../config/agent_config.go) |
| `sandbox.preflight` | `commands`, `timeout_s`, `total_timeout_s`, `retry_delay_s` | Commands run in the Job before the agent. [`config/sandbox_preflight.go`](../config/sandbox_preflight.go) |
| `sandbox.setup` | `commands`, `health_commands`, `timeout_s`, `total_timeout_s` | Workspace setup and health commands. [`config/sandbox_setup.go`](../config/sandbox_setup.go) |
| `sandbox.venv_cache` | `extra_key_files` | Extra cache-key files for the shared venv cache. [`config/agent_sandbox_venv_cache.go`](../config/agent_sandbox_venv_cache.go) |
| `standby` | `enabled`, `auto_dispatch`, `min_model_capability`, `daily_cap_per_contributor`, `failover_on_degraded`, `parity`, `kick_failover` | Standby-contributor block. [`config/standby.go`](../config/standby.go) |
| `channels` | `type`, `enabled` | One trigger channel. [`config/agent_runtime.go`](../config/agent_runtime.go) |
| `tools` | `preset`, `allow`, `rules` | Tool preset, allowlist and rules. [`config/agent_runtime.go`](../config/agent_runtime.go) |
| `tools.rules` | `pattern`, `action`, `reason` | One allow or deny rule. [`config/agent_runtime.go`](../config/agent_runtime.go) |
| `connections` | `name`, `type`, `uri`, `auth`, `env_name`, `options` | One external integration. [`config/agent_runtime.go`](../config/agent_runtime.go) |
| `connections.auth` | `type`, `env_var`, `file` | How the connection authenticates. [`config/agent_runtime.go`](../config/agent_runtime.go) |
| `variables` | `type`, `scope`, `default`, `value`, `env`, `command`, `url`, `headers` | One `${NAME}` substitution. [`config/agent_runtime.go`](../config/agent_runtime.go) |

### Ownership markers (do not write by hand)

`model_owner`, `backend_owner`, `mode_owner`, `pause_owner`,
`repos_owner` and `on_demand_owner` record **who** last set the
corresponding field (`pack`, `operator` or `spec`) so a Hive pack re-apply
cannot revert an operator's choice. They are written by Hive's dashboard
and pack apply; a hand-written value will be overwritten by the next
ownership stamp.

## Related configuration that is not a definition key

Fleet-wide defaults for some of these keys live in Hive's `hive.yaml`
under `agents.` (`github_api_hourly_cap`, `session_recycle`, `cli_memory`)
or as global gates (`agent_sandbox`, `turn`), and the model gateways a
`backend` can name are configured under `governor.gateways` there. Those
belong to the host's configuration, not to an agent definition file.

`agent_sandbox.protected_paths` lists the host's own repository paths that a
sandboxed agent may not push (a trailing `/` protects a directory, any other
entry is one exact file). It adds to the built-in list, which always applies:
CI workflows, `OWNERS` and agent configuration such as `AGENTS.md` and
`.claude/` (`DefaultProtectedPaths` in
[`pushbroker/pushbroker.go`](../pushbroker/pushbroker.go)).

| `protected_paths` | Protected |
|---|---|
| unset | built-in list, plus the Hive repository's `bin/gh-wrapper.sh`, `deploy/bin/gh-wrapper.sh`, `policies/` and `hive.yaml.dashboard` |
| `[]` | built-in list only |
| a list | built-in list, plus that list |
