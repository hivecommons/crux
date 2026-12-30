package agent

import (
	"bufio"
	"os"
	"strings"
	"testing"
)

// TestRepeatFailureOpencodeBashEnvGolden pins the BASH_ENV script the opencode
// harness (testdata/repeat_failure/opencode/run.sh) loads to the one Hive
// renders, so the harness evidence is evidence for this code.
func TestRepeatFailureOpencodeBashEnvGolden(t *testing.T) {
	want, err := os.ReadFile("testdata/repeat_failure/opencode/bash_env.sh")
	if err != nil {
		t.Fatal(err)
	}
	got := renderRepeatFailureBashEnv("rf-harness", "opencode", RepeatFailureRouteBashEnv, "__RF_RECORD_PATH__", "")
	if string(got) != string(want) {
		t.Fatalf("rendered BASH_ENV script differs from the harness copy; regenerate testdata/repeat_failure/opencode/bash_env.sh and rerun run.sh.\ngot:\n%s", got)
	}
}

// TestRepeatFailureOpencodeHarnessLaunchFlags keeps the harness on the flags
// Hive launches opencode with: run.sh spells out opencodeLaunchCmd's flags, so
// a change there has to be re-run here.
func TestRepeatFailureOpencodeHarnessLaunchFlags(t *testing.T) {
	script, err := os.ReadFile("testdata/repeat_failure/opencode/run.sh")
	if err != nil {
		t.Fatal(err)
	}
	flags := strings.TrimPrefix(opencodeLaunchCmd("opencode run"), "opencode run ")
	if !strings.Contains(strings.ReplaceAll(string(script), "\\\n  ", ""), flags) {
		t.Fatalf("run.sh does not launch opencode with %q; update it and rerun", flags)
	}
}

// TestRepeatFailureOpencodeHarnessEvidence is C-AC1 for opencode: the
// committed harness run recorded `opencode --version`, and the one failing
// record the real CLI produced normalizes to the command the model asked for.
// opencode runs each command in one fresh `$SHELL -c` and starts no shells of
// its own, so the one record is the command itself.
func TestRepeatFailureOpencodeHarnessEvidence(t *testing.T) {
	f, err := os.Open("testdata/repeat_failure/opencode/evidence.txt")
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
		case strings.HasPrefix(line, "opencode v"):
			version = strings.TrimSpace(line)
		case strings.HasPrefix(line, "{"):
			rec, ok := parseRepeatFailureRecord([]byte(line + "\n"))
			if !ok {
				t.Fatalf("collector rejects the record line: %s", line)
			}
			if rec.Route != RepeatFailureRouteBashEnv || rec.Backend != "opencode" || rec.Time.IsZero() || rec.Truncated {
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
		t.Fatal("evidence lacks the `opencode --version` output")
	}
	if row := rfCoverageRow(t, "opencode"); !row.Covered || !strings.Contains(row.Evidence, version) {
		t.Fatalf("opencode coverage row %+v does not carry the harness version %q; update repeat_failure_coverage.go and the docs table", row, version)
	}
	if records != 1 || len(failures) != 1 {
		t.Fatalf("records = %d, failing = %+v; want exactly the one failing command record", records, failures)
	}
	if got := NormalizeRepeatFailureCommand(failures[0].RawCommand); got != "ls /nonexistent" || failures[0].ExitCode == nil || *failures[0].ExitCode != 2 {
		t.Fatalf("record normalizes to %q (%+v), want `ls /nonexistent` with exit 2", got, failures[0])
	}
}
