package cline

// Own-suite calls for the functions the per-function coverage gate scored
// 0% because only their callers' suites exercised them (crux#595, residue
// recorded by crux#594's first run).

import (
	"bytes"
	"path/filepath"
	"reflect"
	"testing"
)

// SetCommandRecorder is what the agent package calls at init to install the
// record writer cline-turn appends run_commands results with. Pin that the
// installed function is the one the turn machinery reads from the package
// variable, so a binary that can deliver a Cline kick also records it.
func TestSetCommandRecorderInstallsTheRecordWriter(t *testing.T) {
	var gotPath string
	var gotResult CommandResult
	SetCommandRecorder(func(path string, result CommandResult) error {
		gotPath, gotResult = path, result
		return nil
	})
	t.Cleanup(func() { SetCommandRecorder(nil) })
	var stderr bytes.Buffer
	record := commandRecordFunc("records.jsonl", commandRecorder, &stderr)
	if record == nil {
		t.Fatal("commandRecordFunc returned nil for a named record file")
	}
	record(CommandResult{Command: "go build ./...", Failed: true})
	if gotPath != "records.jsonl" {
		t.Errorf("record path = %q, want the path the turn named", gotPath)
	}
	if gotResult.Command != "go build ./..." || !gotResult.Failed {
		t.Errorf("recorded result = %+v, want the result handed to the callback", gotResult)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want nothing: the recorder succeeded", stderr.String())
	}
}

// Model, ID and SanitizeEnv are the capability's accessors; the crux/agent
// suite reads them, this package's own suite never did.
func TestProviderFileAccessors(t *testing.T) {
	p := &ProviderFile{dir: filepath.Join("stage", "provider-a1b2c3"), model: "openrouter/test"}
	if got := p.Model(); got != "openrouter/test" {
		t.Errorf("Model() = %q, want the model the stage was built for", got)
	}
	if got := p.ID(); got != "provider-a1b2c3" {
		t.Errorf("ID() = %q, want the stage directory's base name", got)
	}
	env := p.SanitizeEnv([]string{"HOME=/home/u", "CLINE_API_KEY=x", "AWS_SECRET=y", "KEEP=1"})
	if want := []string{"HOME=/home/u", "KEEP=1"}; !reflect.DeepEqual(env, want) {
		t.Errorf("SanitizeEnv = %q, want the worker env %q", env, want)
	}
}
