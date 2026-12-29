package cline

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// The run_commands content_end below is the shape cline 3.0.77 emitted in
// the repeat-failure harness (agent/testdata/repeat_failure/cline/run.sh).
const commandsEnd = `{"type":"agent_event","event":{"type":"content_end","contentType":"tool","toolName":"run_commands","toolCallId":"call_rf_1","output":[` +
	`{"query":"ls /nonexistent","result":"[Command exited with code 2]\n\n[stderr]\nls: cannot access '/nonexistent'\n","error":"Command exited with code 2","success":false},` +
	`{"query":"echo ok","result":"ok\n","success":true},` +
	`{"query":"sleep 999","result":"","error":"Command timed out","success":false}]}}`

func TestCommandResults(t *testing.T) {
	var got []CommandResult
	stream := strings.Join([]string{
		commandsEnd,
		// A rejected call ran nothing: its output is an object.
		`{"type":"agent_event","event":{"type":"content_end","contentType":"tool","toolName":"run_commands","output":{"error":"rejected"}}}`,
		// Other tools and the start of the call record nothing.
		`{"type":"agent_event","event":{"type":"content_end","contentType":"tool","toolName":"read_files","output":[{"query":"x","success":false}]}}`,
		`{"type":"agent_event","event":{"type":"content_start","contentType":"tool","toolName":"run_commands","input":{"commands":["ls /nonexistent"]}}}`,
		`{"type":"run_result","finishReason":"completed","text":"done"}`,
	}, "\n")
	var out bytes.Buffer
	if err := renderTurn(strings.NewReader(stream), &out, nil, func(r CommandResult) { got = append(got, r) }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("results = %+v, want 3", got)
	}
	if got[0].Command != "ls /nonexistent" || !got[0].Failed || got[0].ExitCode == nil || *got[0].ExitCode != 2 {
		t.Errorf("failed command = %+v", got[0])
	}
	if got[1].Command != "echo ok" || got[1].Failed || got[1].ExitCode != nil {
		t.Errorf("succeeded command = %+v", got[1])
	}
	if got[2].Command != "sleep 999" || !got[2].Failed || got[2].ExitCode != nil {
		t.Errorf("failed command without an exit code = %+v", got[2])
	}
	if strings.Contains(out.String(), "nonexistent") {
		t.Errorf("pane leaks the command line: %q", out.String())
	}
}

// TestCommandRecordFunc: no record file records nothing; a failing or missing
// recorder warns once and never stops the turn.
func TestCommandRecordFunc(t *testing.T) {
	var stderr bytes.Buffer
	if commandRecordFunc("", func(string, CommandResult) error { t.Fatal("recorded without a file"); return nil }, &stderr) != nil {
		t.Fatal("no record file: want no callback")
	}
	var paths []string
	ok := commandRecordFunc("/r.jsonl", func(p string, _ CommandResult) error { paths = append(paths, p); return nil }, &stderr)
	ok(CommandResult{Command: "a"})
	ok(CommandResult{Command: "b"})
	if len(paths) != 2 || paths[0] != "/r.jsonl" || stderr.Len() != 0 {
		t.Fatalf("paths = %v, stderr = %q", paths, stderr.String())
	}
	failing := commandRecordFunc("/r.jsonl", func(string, CommandResult) error { return errors.New("denied") }, &stderr)
	failing(CommandResult{Command: "a"})
	failing(CommandResult{Command: "b"})
	if n := strings.Count(stderr.String(), "repeat-failure record not written: denied"); n != 1 {
		t.Fatalf("warnings = %d, want 1: %q", n, stderr.String())
	}
	stderr.Reset()
	missing := commandRecordFunc("/r.jsonl", nil, &stderr)
	missing(CommandResult{Command: "a"})
	if !strings.Contains(stderr.String(), "no repeat-failure recorder") {
		t.Fatalf("missing recorder: stderr = %q", stderr.String())
	}
}
