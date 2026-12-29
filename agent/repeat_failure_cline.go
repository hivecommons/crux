package agent

import (
	"os"
	"strings"
	"time"

	"github.com/hivecommons/crux/cline"
)

// Cline route for the repeat-failure check (#474, C1, C3, C14).
//
// Cline runs commands through its `run_commands` tool, which never reaches
// the neutral BASH_ENV route. Every Cline kick runs one `cline-turn`, which
// already parses Cline's NDJSON stream; while the check is on the kick passes
// `--repeat-failure-record <file>` and the runner appends one record per
// command that ends, with the exit status Cline states for a failed command
// (package cline, commands.go). Nothing is written into Cline's own files;
// with the check off the kick passes no flag and the runner writes nothing
// (C14).

// RepeatFailureRouteClineTurn names the cline-turn runner in a record's Route.
const RepeatFailureRouteClineTurn = "cline_turn"

func init() { cline.SetCommandRecorder(appendClineRepeatFailureRecord) }

// appendClineRepeatFailureRecord is the recorder cline-turn appends each
// run_commands result with.
func appendClineRepeatFailureRecord(path string, result cline.CommandResult) error {
	return AppendRepeatFailureRecord(path, clineRepeatFailureRecord(result, time.Now()))
}

func clineRepeatFailureRecord(result cline.CommandResult, now time.Time) RepeatFailureRecord {
	rec := RepeatFailureRecord{Agent: os.Getenv("HIVE_AGENT"), Backend: "cline", Time: now,
		RawCommand: result.Command, ExitCode: result.ExitCode, Failed: result.Failed, Route: RepeatFailureRouteClineTurn}
	if rec.ExitCode != nil {
		rec.Failed = *rec.ExitCode != 0
	}
	return rec
}

// repeatFailureClineRecordFile is the record file a Cline kick passes to the
// runner, or "" when the check is off (C14). Lock-free.
func (m *Manager) repeatFailureClineRecordFile(agent *AgentProcess) string {
	if agent == nil || !m.repeatFailureEnabled() {
		return ""
	}
	home := AgentHome(agent.Name, agent.UID, "cline")
	if home == "" {
		return ""
	}
	return RepeatFailureRecordPath(home)
}

// provisionRepeatFailureClineRecordDir creates the agent's 0700 record
// directory at a Cline launch while the check is on, so the runner, which
// runs as the agent, can append to the record file. Best-effort: a failure is
// logged and the runner's appends then fail open.
func (m *Manager) provisionRepeatFailureClineRecordDir(agent *AgentProcess, backend string) {
	if !strings.EqualFold(strings.TrimSpace(backend), "cline") {
		return
	}
	recordPath := m.repeatFailureClineRecordFile(agent)
	if recordPath == "" {
		return
	}
	if err := ensureRepeatFailureRecordDirAs(m.agentExecUserSpec(agent), recordPath); err != nil {
		m.logger.Warn("repeat-failure: creating the cline record dir failed; agent launches without the route",
			"agent", agent.Name, "path", recordPath, "error", err)
	}
}
