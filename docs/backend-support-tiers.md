# Backend support tiers

This is crux's policy for what "supported" means for an agent backend: which
canonical list a backend belongs to, what launch integration it gets, and what
evidence is required before a support claim is made. It exists so a backend PR
can point at the criterion it satisfies instead of restating the argument
every time. Nothing here changes runtime behavior.

Until 2026-12-14 this policy lived in the Hive repository's tree
(`src/docs/backend-support-tiers.md`), where it stopped developing when Hive
retired its crux mirror (hivecommons/hive#23890) and made this repository the
source of truth. It moved here (#271) so the policy and the code it governs
change together. The repeated-failure table below is the rendered output of
the code table in `agent/repeat_failure_coverage.go` and is kept in agreement
with it by `TestRepeatFailureCoverageDocsMatchCode`
(`agent/repeat_failure_coverage_test.go`).

## The canonical lists

Two lists in the `config` package are the source of truth for backend names:

- `config.CLIBackends` (`config/agent_runtime.go`): the agentic CLIs —
  backends that launch a real coding-CLI binary. Twenty-four today.
- `config.InferenceBackends`: the model-gateway backends (`vllm`, `llm-d`,
  `litellm`, `watsonx`). These are not CLIs; each names a model endpoint that
  is driven through the OpenAI-compatible translator with the `claude` CLI in
  bare mode, authenticated by config-supplied keys rather than an interactive
  login.

The lists exist so the config validator and the launcher dispatch on one list
instead of drifting: the comment on `CLIBackends` records the
accepted-at-config-time, failed-at-kick-time drift they exist to prevent.
Anything that enumerates backends reads these lists rather than repeating the
members inline; the README names the backends once for readers and defers to
the lists.

## The launch tiers

The CLI backends fall into three classes, enforced in code:

| Tier | Meaning | Backends today | Enforcement point |
| --- | --- | --- | --- |
| **Dedicated launch integration** | The launcher builds a backend-specific command: model-flag shape, reasoning-effort flag, deny patterns, unattended approval posture | `claude`, `copilot`, `gemini`, `agy`, `pi`, `goose`, `bob`, `codex`, `omp`, `opencode`, `cline` | the by-name cases in `agent/backend_launch_cmd.go` |
| **Bare-binary passthrough** | Launched as the bare binary; no per-backend wiring, so a configured model or effort may not reach the CLI | `aider`, `kilo`, `muse`, `openhands`, `omnigent`, `qwen`, `crush`, `droid`, `codewhale`, `kiro`, `grok`, `hermes`, `openclaw` | the `default` branches of the same switches |
| **Model gateway** | Not a CLI at all; routes model calls for the `claude` CLI | `vllm`, `llm-d`, `litellm`, `watsonx` | `config.InferenceBackends` and the inference-route plumbing |

The launch helpers are deliberately pure — no Manager, no tmux, no process —
so each backend's flag contract can be asserted directly in tests instead of
by polling a live pane. Whether a backend is *repeat-failure covered* is a
separate, evidence-gated axis that cuts across the launch tiers; see
[Repeated-failure check](#repeated-failure-check) below.

## Adding a backend

A PR adding backend `<name>`:

1. **List parity.** Adds `<name>` to `config.CLIBackends` in the same PR as
   any launch wiring. A backend wired in the launcher but missing from the
   list (or the reverse) is a visible omission, not a silent one.
2. **Launch tier.** Either relies on the bare-binary default, or adds a
   by-name case to both switches in `agent/backend_launch_cmd.go`
   (`toolRulesToLaunchCmdWithBobSession` when a `ToolsConfig` is set,
   `backendLaunchCmdWithBobSession` on the default path), with tests
   asserting the exact command. The model flag must reach the CLI in the
   shape it accepts — the `pi` and `codex` cases record what happens when it
   does not.
3. **Coverage row.** Adds exactly one row to the coverage table in
   `agent/repeat_failure_coverage.go`.
   `TestRepeatFailureCoverageListsEveryBackend` fails for a backend without
   one, and `TestRepeatFailureCoverageRowsAreHonest` fails a row that claims
   coverage without committed real-run evidence. A new backend starts
   *not covered*, with a reason and a follow-up issue.
4. **Docs.** Updates the README's backend bullet and this page, regenerating
   the repeated-failure table below from the code table
   (`RepeatFailureCoverageMarkdownRows` renders it).
5. **Coverage is earned, not declared.** A backend moves to "Covered" only
   when a committed, re-runnable harness made its real CLI produce a correct
   command record, with the CLI's own `--version` output in the evidence.
   Hand-written test data does not count.

## Tier movement

Promotion (bare-binary to dedicated integration, not-covered to covered) is a
normal PR that supplies the missing criterion — the integration case or the
committed harness evidence — at the same bar as initial acceptance.

Demotion and removal happen when an upstream CLI breaks the contract or dies.
The standing example is `gemini`: the Gemini CLI stopped serving personal and
Google AI Pro accounts on 2026-06-18, and the entry is retained only for paid
Gemini Code Assist licence holders (the `CLIBackends` comment records this). A
backend whose CLI dies is first documented as legacy on this page and in the
README, then removed in one PR that drops it from `config.CLIBackends`, the
coverage table, the README bullet and this page together, citing the breakage
evidence and stating the replacement path for operators.

## Repeated-failure check

The repeated-failure check (hivecommons/hive#14550) records each shell
command an agent runs and surfaces when the same command keeps failing the
same way. It is monitor-only — it never pauses the agent — and off by default
(`repeat_failure.enabled`). Crux needs a way to see each backend's commands,
so support is per backend: the routes live in `agent/repeat_failure_*.go`
(the neutral BASH_ENV route in `repeat_failure_bash_env.go`, with the
per-backend readers beside it). The BASH_ENV routes record only under bash 4
or newer: on older bash (such as macOS `/bin/bash` 3.2) the script skips
its EXIT trap, because there any EXIT trap turns a `set -e` expansion-error
exit from 1 into 0 (hivecommons/crux#349). The same limit applies to
`aider`, which sources that script from `~/.bashrc`. Crux reads the version
of `/bin/bash`, the shell it sets as `SHELL` for these routes, and on such a
host the rows of every covered backend the BASH_ENV route records —
currently `claude`, `goose`, `codex`, `pi`, `opencode`, `kilo`, `gemini`,
`aider` and the inference backends that follow `claude` — report
"repeat-failure check not available on this shell" instead of on, with one
warning in the log. The Covered rows in the table below are the authority
as more backends gain coverage. Bash 4 or newer is a requirement of the
check on darwin (the keep/drop decision of
[#501](https://github.com/hivecommons/crux/issues/501), taken 2026-12-29):
building a bash-3.2-safe recording path was dropped as unsafe (#349), and
because the route pins `/bin/bash` rather than resolving a newer bash on
`PATH`, a stock darwin host cannot record; the difference is listed under
"Linux only by design" in
[platform-support-tiers.md](platform-support-tiers.md).

`aider` records commands when it has a terminal and a Hive-managed home
with the guarded `~/.bashrc` installed. With no terminal, `aider` runs
`/bin/sh -c` and skips the recorder. Shared homes and contributor local
mode also lack this route. The agent row still reads as on in these cases.

Two limits of the `claude` route, which the inference backends share. Claude
Code's own start-up shells are recorded beside the agent's commands; they exit
0 under their own command text, so they raise no note. And its wrapper takes
part of each record's size limit: a command longer than about 2,500 characters
is recorded cut to about its first 700, so longer commands that start the same
way count as the same command.

A backend is **covered** only when a committed, re-runnable harness made its
real CLI produce a correct command record, and the evidence includes the
CLI's own `--version` output. Hand-written test data does not count. Every
other backend is **not covered**: with the check on, its agent rows report
the check as not available for that backend. The shell-activity signal is
what the not-receiving-data safeguard watches for a covered backend, or
"safeguard unavailable" where the backend has none.

Every not-covered row's follow-up column points at
[#474](https://github.com/hivecommons/crux/issues/474), this repository's
live tracker for the coverage debt: it sequences which backend earns
coverage next (`claude`, whose one harness also covers the four inference
backends that follow it, went first) and carries the keep/drop dates for the
route-less tier. Until 2026-12-29 the column linked a closed issue in the
Hive repository (hivecommons/hive#14559, closed as partially addressed in
the tree this policy left), so the debt had no live home here (#471).

This table is generated from the code table in
`agent/repeat_failure_coverage.go`;
`TestRepeatFailureCoverageDocsMatchCode` fails when a backend is missing or a
row here differs from the code.

| Backend | Route | Status | Evidence | Shell-activity signal | Follow-up issue |
| --- | --- | --- | --- | --- | --- |
| `claude` | BASH_ENV (neutral), unwraps `eval '…'` | Covered | stub-provider harness `run.sh`, `claude --version`: 2.1.358 (Claude Code) | safeguard unavailable | — |
| `copilot` | Hive reads `events.jsonl`: shell `tool.execution_complete` (`shellExecution.exitCode`) | Covered | real-run `events.jsonl` (`record.sh`), `copilot --version`: GitHub Copilot CLI 1.0.91 | shell `tool.execution_start` / `tool.execution_complete` | — |
| `goose` | BASH_ENV (neutral) on `/bin/bash -c` (goose resolves `/bin/bash` itself for its shell tool, not `$SHELL`) | Covered | stub-provider harness `run.sh` (`goose run`), `goose --version`: 1.64.0 | safeguard unavailable | — |
| `codex` | BASH_ENV (neutral) on `/bin/bash -lc`, with the marker kept out of the shell-snapshot environment (`shell_environment_policy.exclude`) | Covered | stub-provider harness `run.sh` (`codex exec`), `codex --version`: codex-cli 0.180.0 | safeguard unavailable | — |
| `pi` | BASH_ENV (neutral) on `/bin/bash -c` (pi resolves `/bin/bash` itself, not `$SHELL`) | Covered | stub-provider harness `run.sh` (`pi -p`), `pi --version`: 1.12.0 | safeguard unavailable | — |
| `bob` | BASH_ENV (neutral) with `SHELL=/bin/bash` (documented shell change: dash → bash) | Not covered: BASH_ENV route installed while the check is on, but no committed real-run harness evidence yet (C4) | None | n/a | [#474](https://github.com/hivecommons/crux/issues/474) |
| `aider` | guarded `~/.bashrc` line (`aider_bashrc`) sourcing the BASH_ENV script, Hive-managed homes only, with `SHELL=/bin/bash`; the no-tty `/bin/sh -c` path reads no rc file and is not covered | Covered | interactive `/run` harness `run.py`, `aider --version`: aider 0.86.2 | safeguard unavailable | — |
| `gemini` | BASH_ENV (neutral), unwraps the status wrapper (`{ …; }; __code=$?`, or gemini 0.74's subshell form with a `_bgpids_file` preamble) on the `bash -c` of its shell tool (gemini resolves a bash itself, not `$SHELL`) | Covered | stub-provider harness `run.sh` (`gemini -p`), `gemini --version`: 0.74.1 | safeguard unavailable | — |
| `agy` | `agy-turn` `run_command` steps (headless launch only; the TUI launch has none) | Not covered: route built, but no committed real-run harness evidence yet (C4): agy 1.4.0 needs a Google login no harness can provide (tried 2026-10-27: `authentication required`) and takes no stub model provider | None | n/a | [#474](https://github.com/hivecommons/crux/issues/474) |
| `cline` | `cline-turn` `run_commands` results (`content_end`), exit status from `Command exited with code N` | Not covered: route built, but no committed real-run harness evidence yet (C4): cline-turn refuses to trust the workspace on cline 3.0.77 — its pre-launch canary turn verified Cline runs the workspace's own hooks and plugins once trusted ([#504](https://github.com/hivecommons/crux/issues/504), option B) — so no real turn can start until a Cline CLI that suppresses workspace extensions is installed | None | n/a | [#474](https://github.com/hivecommons/crux/issues/474) |
| `opencode` | BASH_ENV (neutral) with `SHELL=/bin/bash` (opencode runs each command in `$SHELL -c`, so only a bash SHELL reads BASH_ENV) | Covered | stub-provider harness `run.sh` (`opencode run`), `opencode --version`: opencode v2.5.1 | safeguard unavailable | — |
| `kilo` | BASH_ENV (neutral) with `SHELL=/bin/bash` (kilo runs each command in `$SHELL -c`, so only a bash SHELL reads BASH_ENV; with SHELL unset it resolves a bash itself) | Covered | stub-provider harness `run.sh` (`kilo run`), `kilo --version`: 7.5.6 | safeguard unavailable | — |
| `muse` | Hive reads the session logs (`$XDG_DATA_HOME/muse/sessions/*/*/*/*/session.jsonl`): `bash` call in `assistant_tool_calls_committed`, `exit_code` in its `tool_result_batch_committed` result | Covered | real-run `session.jsonl` (`run.sh`, stub provider), `muse --version`: Muse Code 1.4.1 (1.4.1-R4503.1) | `bash` `assistant_tool_calls_committed` / `tool_result_batch_committed` | — |
| `omp` | Hive-owned `tool_result` extension (`--extension`), `details.exitCode` | Covered | stub-provider harness `run.sh`, `omp --version`: omp/18.13.1 | safeguard unavailable | — |
| `openhands` | Hive reads the saved conversation events (`~/.openhands/conversations/*/events`): `terminal` `ObservationEvent` (`observation.exit_code`) | Covered | real-run saved events (`run.sh`, stub provider), `openhands --version`: OpenHands CLI 1.16.0 | `terminal` `ActionEvent` / `ObservationEvent` | — |
| `omnigent` | none yet; planned: tool-call policy checkpoint (`ALLOW`/`DENY` verdicts) or saved session events | Not covered: meta-harness driving Claude Code, Codex or Pi through its own policy engine; commands never reach the BASH_ENV route and the backend-specific route is not built yet | None | n/a | [#474](https://github.com/hivecommons/crux/issues/474) |
| `qwen` | none yet; planned: headless turn records | Not covered: headless-only backend with no committed real-run harness evidence yet (C4) | None | n/a | [#474](https://github.com/hivecommons/crux/issues/474) |
| `crush` | none yet; planned: headless turn records | Not covered: headless-only backend with no committed real-run harness evidence yet (C4) | None | n/a | [#474](https://github.com/hivecommons/crux/issues/474) |
| `droid` | none yet; planned: headless turn records | Not covered: headless-only backend with no committed real-run harness evidence yet (C4) | None | n/a | [#474](https://github.com/hivecommons/crux/issues/474) |
| `codewhale` | none yet; planned: headless turn records | Not covered: headless-only backend with no committed real-run harness evidence yet (C4) | None | n/a | [#474](https://github.com/hivecommons/crux/issues/474) |
| `kiro` | none yet; planned: headless turn records | Not covered: headless-only backend with no committed real-run harness evidence yet (C4) | None | n/a | [#474](https://github.com/hivecommons/crux/issues/474) |
| `grok` | none yet; planned: headless turn records | Not covered: headless-only backend with no committed real-run harness evidence yet (C4) | None | n/a | [#474](https://github.com/hivecommons/crux/issues/474) |
| `hermes` | none yet; planned: headless turn records | Not covered: headless-only backend with no committed real-run harness evidence yet (C4) | None | n/a | [#474](https://github.com/hivecommons/crux/issues/474) |
| `openclaw` | none yet; planned: headless turn records | Not covered: headless-only backend with no committed real-run harness evidence yet (C4) | None | n/a | [#474](https://github.com/hivecommons/crux/issues/474) |
| `vllm` | follows `claude` (drives Claude Code) | Covered | `claude`'s harness, its `--bare` run, `claude --version`: 2.1.358 (Claude Code) | safeguard unavailable | — |
| `llm-d` | follows `claude` (drives Claude Code) | Covered | `claude`'s harness, its `--bare` run, `claude --version`: 2.1.358 (Claude Code) | safeguard unavailable | — |
| `litellm` | follows `claude` (drives Claude Code) | Covered | `claude`'s harness, its `--bare` run, `claude --version`: 2.1.358 (Claude Code) | safeguard unavailable | — |
| `watsonx` | follows `claude` (drives Claude Code) | Covered | `claude`'s harness, its `--bare` run, `claude --version`: 2.1.358 (Claude Code) | safeguard unavailable | — |

A backend moves to "Covered" only together with its committed harness
evidence, under `agent/testdata/repeat_failure/<backend>/`.
