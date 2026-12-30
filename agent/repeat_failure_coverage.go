package agent

import (
	"strconv"
	"strings"
)

// Repeat-failure coverage table (hivecommons/hive#14550, C4, C5, C12, C13).
//
// Every backend Hive supports (config.CLIBackends and
// config.InferenceBackends) has exactly one row. A backend is covered only
// when a committed, re-runnable harness made its real CLI produce a correct
// command record, with the CLI's own `--version` output in the evidence
// (C4). Hand-written test data does not count. Every other backend is not
// covered: its agent rows say "repeat-failure check not available for this
// backend", and the row names the reason and the follow-up issue (C5).
//
// The docs table in docs/backend-support-tiers.md ("Repeated-failure check")
// is rendered from this table; TestRepeatFailureCoverageDocsMatchCode fails
// when the two differ or a backend is missing (C13).

// repeatFailureBackendRoutesIssue is this repository's live tracker for the
// coverage debt: it sequences which backend earns coverage next and carries
// the keep/drop dates for the route-less tier (#474, re-filing the debt #471
// after the hive-tree tracker it pointed at closed as partially addressed).
const repeatFailureBackendRoutesIssue = 474

// repeatFailureSafeguardUnavailable is the shell-activity signal of a covered
// backend that has none, so the not-receiving-data safeguard cannot run (C12).
const repeatFailureSafeguardUnavailable = "safeguard unavailable"

// RepeatFailureCoverage is one backend's row of the coverage table.
type RepeatFailureCoverage struct {
	Backend string
	// Covered is true only with committed real-run evidence (C4).
	Covered bool
	// Route is the producer of the backend's records, or, for a backend that
	// is not covered, what exists today and what is planned.
	Route string
	// Evidence names the committed harness and the CLI `--version` it
	// recorded. Empty when not covered.
	Evidence string
	// EvidencePath is the committed harness evidence, relative to src/.
	// Required when Covered.
	EvidencePath string
	// ShellActivity is the signal the not-receiving-data safeguard watches
	// for this backend, or repeatFailureSafeguardUnavailable. Empty when not
	// covered.
	ShellActivity string
	// Reason says why the backend is not covered. Empty when covered.
	Reason string
	// FollowUp is the issue in this repository that tracks covering the
	// backend.
	FollowUp int
}

const (
	rfNeutralRouteNoEvidence = "BASH_ENV route installed while the check is on, but no committed real-run harness evidence yet (C4)"
	rfOwnRouteNotBuilt       = "commands never reach the BASH_ENV route and the backend-specific route is not built yet"

	rfClaudeEvidence         = "crux/agent/testdata/repeat_failure/claude/evidence.txt"
	rfClaudeFollowerRoute    = "follows `claude` (drives Claude Code)"
	rfClaudeFollowerEvidence = "`claude`'s harness, its `--bare` run, `claude --version`: 2.1.358 (Claude Code)"
)

// repeatFailureCoverageTable lists every backend in config.CLIBackends order,
// then config.InferenceBackends.
var repeatFailureCoverageTable = []RepeatFailureCoverage{
	{Backend: "claude", Covered: true, Route: "BASH_ENV (neutral), unwraps `eval '…'`", Evidence: "stub-provider harness `run.sh`, `claude --version`: 2.1.358 (Claude Code)", EvidencePath: rfClaudeEvidence, ShellActivity: repeatFailureSafeguardUnavailable},
	{Backend: "copilot", Covered: true, Route: "Hive reads `events.jsonl`: shell `tool.execution_complete` (`shellExecution.exitCode`)", Evidence: "real-run `events.jsonl` (`record.sh`), `copilot --version`: GitHub Copilot CLI 1.0.91", EvidencePath: "crux/agent/testdata/repeat_failure/copilot/events.jsonl", ShellActivity: "shell `tool.execution_start` / `tool.execution_complete`"},
	{Backend: "goose", Covered: true, Route: "BASH_ENV (neutral) on `/bin/bash -c` (goose resolves `/bin/bash` itself for its shell tool, not `$SHELL`)", Evidence: "stub-provider harness `run.sh` (`goose run`), `goose --version`: 1.64.0", EvidencePath: "crux/agent/testdata/repeat_failure/goose/evidence.txt", ShellActivity: repeatFailureSafeguardUnavailable},
	{Backend: "codex", Covered: true, Route: "BASH_ENV (neutral) on `/bin/bash -lc`, with the marker kept out of the shell-snapshot environment (`shell_environment_policy.exclude`)", Evidence: "stub-provider harness `run.sh` (`codex exec`), `codex --version`: codex-cli 0.180.0", EvidencePath: "crux/agent/testdata/repeat_failure/codex/evidence.txt", ShellActivity: repeatFailureSafeguardUnavailable},
	{Backend: "pi", Covered: true, Route: "BASH_ENV (neutral) on `/bin/bash -c` (pi resolves `/bin/bash` itself, not `$SHELL`)", Evidence: "stub-provider harness `run.sh` (`pi -p`), `pi --version`: 1.12.0", EvidencePath: "crux/agent/testdata/repeat_failure/pi/evidence.txt", ShellActivity: repeatFailureSafeguardUnavailable},
	{Backend: "bob", Route: "BASH_ENV (neutral) with `SHELL=/bin/bash` (documented shell change: dash → bash)", FollowUp: repeatFailureBackendRoutesIssue, Reason: rfNeutralRouteNoEvidence},
	{Backend: "aider", Covered: true, Route: "guarded `~/.bashrc` line (`aider_bashrc`) sourcing the BASH_ENV script, Hive-managed homes only, with `SHELL=/bin/bash`; the no-tty `/bin/sh -c` path reads no rc file and is not covered", Evidence: "interactive `/run` harness `run.py`, `aider --version`: aider 0.86.2", EvidencePath: "crux/agent/testdata/repeat_failure/aider/evidence.txt", ShellActivity: repeatFailureSafeguardUnavailable},
	{Backend: "gemini", Covered: true, Route: "BASH_ENV (neutral), unwraps the status wrapper (`{ …; }; __code=$?`, or gemini 0.74's subshell form with a `_bgpids_file` preamble) on the `bash -c` of its shell tool (gemini resolves a bash itself, not `$SHELL`)", Evidence: "stub-provider harness `run.sh` (`gemini -p`), `gemini --version`: 0.74.1", EvidencePath: "crux/agent/testdata/repeat_failure/gemini/evidence.txt", ShellActivity: repeatFailureSafeguardUnavailable},
	{Backend: "agy", Route: "`agy-turn` `run_command` steps (headless launch only; the TUI launch has none)", FollowUp: repeatFailureBackendRoutesIssue, Reason: "route built, but no committed real-run harness evidence yet (C4): agy 1.4.0 needs a Google login no harness can provide (tried 2026-10-27: `authentication required`) and takes no stub model provider"},
	{Backend: "cline", Route: "`cline-turn` `run_commands` results (`content_end`), exit status from `Command exited with code N`", FollowUp: repeatFailureBackendRoutesIssue, Reason: "route built, but no committed real-run harness evidence yet (C4): cline-turn refuses to trust the workspace on cline 3.0.77 — its pre-launch canary turn verified Cline runs the workspace's own hooks and plugins once trusted ([#504](https://github.com/hivecommons/crux/issues/504), option B) — so no real turn can start until a Cline CLI that suppresses workspace extensions is installed"},
	{Backend: "opencode", Covered: true, Route: "BASH_ENV (neutral) with `SHELL=/bin/bash` (opencode runs each command in `$SHELL -c`, so only a bash SHELL reads BASH_ENV)", Evidence: "stub-provider harness `run.sh` (`opencode run`), `opencode --version`: opencode v2.5.1", EvidencePath: "crux/agent/testdata/repeat_failure/opencode/evidence.txt", ShellActivity: repeatFailureSafeguardUnavailable},
	{Backend: "kilo", Covered: true, Route: "BASH_ENV (neutral) with `SHELL=/bin/bash` (kilo runs each command in `$SHELL -c`, so only a bash SHELL reads BASH_ENV; with SHELL unset it resolves a bash itself)", Evidence: "stub-provider harness `run.sh` (`kilo run`), `kilo --version`: 7.5.6", EvidencePath: "crux/agent/testdata/repeat_failure/kilo/evidence.txt", ShellActivity: repeatFailureSafeguardUnavailable},
	{Backend: "muse", Covered: true, Route: "Hive reads the session logs (`$XDG_DATA_HOME/muse/sessions/*/*/*/*/session.jsonl`): `bash` call in `assistant_tool_calls_committed`, `exit_code` in its `tool_result_batch_committed` result", Evidence: "real-run `session.jsonl` (`run.sh`, stub provider), `muse --version`: Muse Code 1.4.1 (1.4.1-R4503.1)", EvidencePath: "crux/agent/testdata/repeat_failure/muse/session.jsonl", ShellActivity: "`bash` `assistant_tool_calls_committed` / `tool_result_batch_committed`"},
	{Backend: "omp", Covered: true, Route: "Hive-owned `tool_result` extension (`--extension`), `details.exitCode`", Evidence: "stub-provider harness `run.sh`, `omp --version`: omp/18.13.1", EvidencePath: "crux/agent/testdata/repeat_failure/omp/evidence.txt", ShellActivity: repeatFailureSafeguardUnavailable},
	{Backend: "openhands", Covered: true, Route: "Hive reads the saved conversation events (`~/.openhands/conversations/*/events`): `terminal` `ObservationEvent` (`observation.exit_code`)", Evidence: "real-run saved events (`run.sh`, stub provider), `openhands --version`: OpenHands CLI 1.16.0", EvidencePath: "crux/agent/testdata/repeat_failure/openhands/events", ShellActivity: "`terminal` `ActionEvent` / `ObservationEvent`"},
	{Backend: "omnigent", Route: "none yet; planned: tool-call policy checkpoint (`ALLOW`/`DENY` verdicts) or saved session events", FollowUp: repeatFailureBackendRoutesIssue, Reason: "meta-harness driving Claude Code, Codex or Pi through its own policy engine; " + rfOwnRouteNotBuilt},
	{Backend: "qwen", Route: "none yet; planned: headless turn records", FollowUp: repeatFailureBackendRoutesIssue, Reason: "headless-only backend with no committed real-run harness evidence yet (C4)"},
	{Backend: "crush", Route: "none yet; planned: headless turn records", FollowUp: repeatFailureBackendRoutesIssue, Reason: "headless-only backend with no committed real-run harness evidence yet (C4)"},
	{Backend: "droid", Route: "none yet; planned: headless turn records", FollowUp: repeatFailureBackendRoutesIssue, Reason: "headless-only backend with no committed real-run harness evidence yet (C4)"},
	{Backend: "codewhale", Route: "none yet; planned: headless turn records", FollowUp: repeatFailureBackendRoutesIssue, Reason: "headless-only backend with no committed real-run harness evidence yet (C4)"},
	{Backend: "kiro", Route: "none yet; planned: headless turn records", FollowUp: repeatFailureBackendRoutesIssue, Reason: "headless-only backend with no committed real-run harness evidence yet (C4)"},
	{Backend: "grok", Route: "none yet; planned: headless turn records", FollowUp: repeatFailureBackendRoutesIssue, Reason: "headless-only backend with no committed real-run harness evidence yet (C4)"},
	{Backend: "hermes", Route: "none yet; planned: headless turn records", FollowUp: repeatFailureBackendRoutesIssue, Reason: "headless-only backend with no committed real-run harness evidence yet (C4)"},
	{Backend: "openclaw", Route: "none yet; planned: headless turn records", FollowUp: repeatFailureBackendRoutesIssue, Reason: "headless-only backend with no committed real-run harness evidence yet (C4)"},
	{Backend: "vllm", Covered: true, Route: rfClaudeFollowerRoute, Evidence: rfClaudeFollowerEvidence, EvidencePath: rfClaudeEvidence, ShellActivity: repeatFailureSafeguardUnavailable},
	{Backend: "llm-d", Covered: true, Route: rfClaudeFollowerRoute, Evidence: rfClaudeFollowerEvidence, EvidencePath: rfClaudeEvidence, ShellActivity: repeatFailureSafeguardUnavailable},
	{Backend: "litellm", Covered: true, Route: rfClaudeFollowerRoute, Evidence: rfClaudeFollowerEvidence, EvidencePath: rfClaudeEvidence, ShellActivity: repeatFailureSafeguardUnavailable},
	{Backend: "watsonx", Covered: true, Route: rfClaudeFollowerRoute, Evidence: rfClaudeFollowerEvidence, EvidencePath: rfClaudeEvidence, ShellActivity: repeatFailureSafeguardUnavailable},
}

// RepeatFailureCoverageTable returns a copy of the coverage table.
func RepeatFailureCoverageTable() []RepeatFailureCoverage {
	return append([]RepeatFailureCoverage(nil), repeatFailureCoverageTable...)
}

// RepeatFailureBackendCovered reports whether the check covers backend. An
// unknown backend is not covered.
func RepeatFailureBackendCovered(backend string) bool {
	backend = strings.ToLower(strings.TrimSpace(backend))
	for _, row := range repeatFailureCoverageTable {
		if row.Backend == backend {
			return row.Covered
		}
	}
	return false
}

// RepeatFailureCoverageMarkdownRows renders the docs table rows, one per
// backend, in table order. The docs carry exactly these lines.
func RepeatFailureCoverageMarkdownRows() []string {
	rows := make([]string, 0, len(repeatFailureCoverageTable))
	for _, row := range repeatFailureCoverageTable {
		status := "Not covered: " + row.Reason
		evidence := "None"
		signal := "n/a"
		if row.Covered {
			status = "Covered"
			evidence = row.Evidence
			signal = row.ShellActivity
		}
		followUp := "—"
		if row.FollowUp > 0 {
			n := strconv.Itoa(row.FollowUp)
			followUp = "[#" + n + "](https://github.com/hivecommons/crux/issues/" + n + ")"
		}
		rows = append(rows, "| `"+row.Backend+"` | "+row.Route+" | "+status+" | "+evidence+" | "+signal+" | "+followUp+" |")
	}
	return rows
}
