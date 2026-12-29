package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux/cline"
	"github.com/hivecommons/crux/config"
)

// TestRepeatFailureClineRecord: the record cline-turn appends for a
// run_commands result is one the collector parses, with Cline's exit status
// deciding failed when it stated one.
func TestRepeatFailureClineRecord(t *testing.T) {
	t.Setenv("HIVE_AGENT", "scanner")
	path := filepath.Join(t.TempDir(), "records.jsonl")
	two := 2
	for _, result := range []cline.CommandResult{
		{Command: "ls /nonexistent", ExitCode: &two, Failed: true},
		{Command: "echo ok"},
		{Command: "sleep 999", Failed: true},
	} {
		if err := appendClineRepeatFailureRecord(path, result); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var recs []RepeatFailureRecord
	for _, line := range strings.SplitAfter(strings.TrimSpace(string(raw)), "\n") {
		rec, ok := parseRepeatFailureRecord([]byte(strings.TrimSuffix(line, "\n") + "\n"))
		if !ok {
			t.Fatalf("collector rejects the cline-turn record: %s", line)
		}
		recs = append(recs, rec)
	}
	if len(recs) != 3 {
		t.Fatalf("records = %+v, want 3", recs)
	}
	for _, rec := range recs {
		if rec.Agent != "scanner" || rec.Backend != "cline" || rec.Route != RepeatFailureRouteClineTurn || rec.Time.IsZero() {
			t.Errorf("record = %+v", rec)
		}
	}
	if recs[0].RawCommand != "ls /nonexistent" || recs[0].ExitCode == nil || *recs[0].ExitCode != 2 || !recs[0].Failed {
		t.Errorf("failed command = %+v", recs[0])
	}
	if recs[1].RawCommand != "echo ok" || recs[1].Failed || recs[1].ExitCode != nil {
		t.Errorf("succeeded command = %+v", recs[1])
	}
	if recs[2].RawCommand != "sleep 999" || !recs[2].Failed || recs[2].ExitCode != nil {
		t.Errorf("failed command without an exit status = %+v", recs[2])
	}

	zero := 0
	if rec := clineRepeatFailureRecord(cline.CommandResult{Command: "x", ExitCode: &zero, Failed: true}, time.Now()); rec.Failed {
		t.Errorf("exit 0 recorded as failed: %+v", rec)
	}
}

// TestRepeatFailureClineKickPassesRecordFile: a Cline kick passes the record
// file only while the check is on, read at each kick, and the launch creates
// the record dir only then.
func TestRepeatFailureClineKickPassesRecordFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	m := NewManager(map[string]config.AgentConfig{"scanner": {Backend: "cline", Model: "openrouter/m"}}, discardLogger(), ProjectContext{})
	ap := &AgentProcess{Name: "scanner", Config: config.AgentConfig{Backend: "cline", Model: "openrouter/m"}}
	on := false
	m.SetRepeatFailureEnabledResolver(func() bool { return on })
	if got := m.repeatFailureClineRecordFile(ap); got != "" {
		t.Fatalf("check off: record file = %q, want none", got)
	}
	if cmd := clineTurnCommand("hive", "openrouter/m", "", "/p", m.repeatFailureClineRecordFile(ap)); strings.Contains(cmd, "--"+cline.RecordFlag) {
		t.Fatalf("check off: kick passes the record flag: %q", cmd)
	}
	want := RepeatFailureRecordPath(home)
	m.provisionRepeatFailureClineRecordDir(ap, "cline")
	if _, err := os.Stat(filepath.Dir(want)); !os.IsNotExist(err) {
		t.Fatalf("check off: record dir created (%v)", err)
	}

	on = true
	if got := m.repeatFailureClineRecordFile(ap); got != want {
		t.Fatalf("check on: record file = %q, want %q", got, want)
	}
	cmd := clineTurnCommand("hive", "openrouter/m", "", "/p", m.repeatFailureClineRecordFile(ap))
	if !strings.Contains(cmd, "--"+cline.RecordFlag+" "+shellQuote(want)) {
		t.Fatalf("check on: kick lacks the record flag: %q", cmd)
	}
	m.provisionRepeatFailureClineRecordDir(ap, "agy")
	if _, err := os.Stat(filepath.Dir(want)); !os.IsNotExist(err) {
		t.Fatalf("another backend: record dir created (%v)", err)
	}
	m.provisionRepeatFailureClineRecordDir(ap, "cline")
	info, err := os.Stat(filepath.Dir(want))
	if err != nil || info.Mode().Perm() != repeatFailureRecordDirMode {
		t.Fatalf("record dir = %v, %v; want mode %o", info, err, repeatFailureRecordDirMode)
	}
}
