package cline

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// Repeat-failure route for Cline (hivecommons/crux#474).
//
// Cline runs shell commands through its `run_commands` tool, never through
// bash's BASH_ENV, so the neutral route sees none of them. cline-turn already
// reads Cline's NDJSON stream: the tool's `content_end` agent event carries
// one result per command it ran, `{query, result, error, success}`, and a
// failed command's error says `Command exited with code N`. With
// --repeat-failure-record set, cline-turn hands each result to the recorder
// the host installed (SetCommandRecorder), which appends it to the agent's
// raw record file. Without the flag nothing is recorded and nothing is
// written into Cline's own files.

// RecordFlag is the cline-turn flag naming the repeat-failure record file.
const RecordFlag = "repeat-failure-record"

// CommandResult is one run_commands command that ended.
type CommandResult struct {
	// Command is the command line as the model asked Cline to run it.
	Command string
	// ExitCode is the exit status Cline stated, nil when it stated none
	// (a command that succeeded, or one that failed without an exit code).
	ExitCode *int
	// Failed is Cline's own verdict (`success: false`).
	Failed bool
}

// commandRecorder appends one result to the record file at path. Nil until
// a host installs one: this package cannot import the record writer, which
// lives in the agent package that imports this one.
var commandRecorder func(path string, result CommandResult) error

// SetCommandRecorder installs the function cline-turn appends each
// run_commands result with when --repeat-failure-record is set. The agent
// package installs its record writer at init, so any binary that can deliver
// a Cline kick also records it.
func SetCommandRecorder(record func(path string, result CommandResult) error) {
	commandRecorder = record
}

// commandExitCode matches the exit status Cline states for a failed command.
var commandExitCode = regexp.MustCompile(`Command exited with code (-?\d+)`)

// commandResults returns the run_commands results a `content_end` agent
// event carries, or nil for any other event.
func commandResults(event json.RawMessage) []CommandResult {
	var ended struct {
		Type        string          `json:"type"`
		ContentType string          `json:"contentType"`
		ToolName    string          `json:"toolName"`
		Output      json.RawMessage `json:"output"`
	}
	if json.Unmarshal(event, &ended) != nil || ended.Type != "content_end" ||
		ended.ContentType != "tool" || ended.ToolName != "run_commands" {
		return nil
	}
	// A call Cline rejected before running anything carries an object, not
	// the per-command array; it ran no command, so it records nothing.
	var outputs []struct {
		Query   string `json:"query"`
		Result  string `json:"result"`
		Error   string `json:"error"`
		Success *bool  `json:"success"`
	}
	if json.Unmarshal(ended.Output, &outputs) != nil {
		return nil
	}
	results := make([]CommandResult, 0, len(outputs))
	for _, out := range outputs {
		if strings.TrimSpace(out.Query) == "" || out.Success == nil {
			continue
		}
		result := CommandResult{Command: out.Query, Failed: !*out.Success}
		if result.Failed {
			m := commandExitCode.FindStringSubmatch(out.Error)
			if m == nil {
				m = commandExitCode.FindStringSubmatch(out.Result)
			}
			if m != nil {
				if code, err := strconv.Atoi(m[1]); err == nil {
					result.ExitCode = &code
				}
			}
		}
		results = append(results, result)
	}
	return results
}
