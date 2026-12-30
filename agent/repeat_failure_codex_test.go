package agent

import (
	"bufio"
	"os"
	"strings"
	"testing"
)

// TestRepeatFailureCodexBashEnvGolden pins the BASH_ENV script the codex
// harness (testdata/repeat_failure/codex/run.sh) loads to the one Hive
// renders, so the harness evidence is evidence for this code.
func TestRepeatFailureCodexBashEnvGolden(t *testing.T) {
	want, err := os.ReadFile("testdata/repeat_failure/codex/bash_env.sh")
	if err != nil {
		t.Fatal(err)
	}
	got := renderRepeatFailureBashEnv("rf-harness", codexBackend, RepeatFailureRouteBashEnv, "__RF_RECORD_PATH__", "")
	if string(got) != string(want) {
		t.Fatalf("rendered BASH_ENV script differs from the harness copy; regenerate testdata/repeat_failure/codex/bash_env.sh and rerun run.sh.\ngot:\n%s", got)
	}
}

// TestRepeatFailureCodexHarnessLaunchFlags keeps the harness on the flags Hive
// launches codex with: run.sh spells out codexUnattendedLaunchCmd's flags, the
// marker exclude among them, so a change there has to be re-run here.
func TestRepeatFailureCodexHarnessLaunchFlags(t *testing.T) {
	script, err := os.ReadFile("testdata/repeat_failure/codex/run.sh")
	if err != nil {
		t.Fatal(err)
	}
	flags := strings.TrimPrefix(codexUnattendedLaunchCmd("codex exec"), "codex exec ")
	if !strings.Contains(strings.ReplaceAll(string(script), "\\\n  ", ""), flags) {
		t.Fatalf("run.sh does not launch codex with %q; update it and rerun", flags)
	}
}

// TestRepeatFailureCodexHarnessEvidence is C-AC1 for codex: the committed
// harness run recorded `codex --version`, and the one failing record the real
// CLI produced normalizes to the command the model asked for. Codex's own
// shell-snapshot shells are recorded too and must all have succeeded.
func TestRepeatFailureCodexHarnessEvidence(t *testing.T) {
	f, err := os.Open("testdata/repeat_failure/codex/evidence.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var version string
	var failures []RepeatFailureRecord
	records := 0
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, RepeatFailureRecordMaxLine+1)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "codex-cli "):
			version = strings.TrimSpace(line)
		case strings.HasPrefix(line, "{"):
			rec, ok := parseRepeatFailureRecord([]byte(line + "\n"))
			if !ok {
				t.Fatalf("collector rejects the record line: %s", line)
			}
			if rec.Route != RepeatFailureRouteBashEnv || rec.Backend != codexBackend || rec.Time.IsZero() || rec.Truncated {
				t.Fatalf("evidence record = %+v", rec)
			}
			records++
			if rec.Failed {
				failures = append(failures, rec)
			}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if version == "" {
		t.Fatal("evidence lacks the `codex --version` output")
	}
	if row := rfCoverageRow(t, codexBackend); !row.Covered || !strings.Contains(row.Evidence, version) {
		t.Fatalf("codex coverage row %+v does not carry the harness version %q; update repeat_failure_coverage.go and the docs table", row, version)
	}
	if records < 2 || len(failures) != 1 {
		t.Fatalf("records = %d, failing = %+v; want the snapshot shells plus exactly one failing record", records, failures)
	}
	if got := NormalizeRepeatFailureCommand(failures[0].RawCommand); got != "ls /nonexistent" || failures[0].ExitCode == nil || *failures[0].ExitCode != 2 {
		t.Fatalf("record normalizes to %q (%+v), want `ls /nonexistent` with exit 2", got, failures[0])
	}
}
