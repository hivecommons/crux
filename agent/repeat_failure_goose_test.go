package agent

import (
	"bufio"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hivecommons/crux/config"
)

// TestRepeatFailureGooseBashEnvGolden pins the BASH_ENV script the goose
// harness (testdata/repeat_failure/goose/run.sh) loads to the one Hive
// renders, so the harness evidence is evidence for this code.
func TestRepeatFailureGooseBashEnvGolden(t *testing.T) {
	want, err := os.ReadFile("testdata/repeat_failure/goose/bash_env.sh")
	if err != nil {
		t.Fatal(err)
	}
	got := renderRepeatFailureBashEnv("rf-harness", "goose", RepeatFailureRouteBashEnv, "__RF_RECORD_PATH__", "")
	if string(got) != string(want) {
		t.Fatalf("rendered BASH_ENV script differs from the harness copy; regenerate testdata/repeat_failure/goose/bash_env.sh and rerun run.sh.\ngot:\n%s", got)
	}
}

// TestRepeatFailureGooseHarnessLaunchFlags keeps the harness on the flags
// Hive launches goose with: backendLaunchCmd renders `goose run -s` plus the
// model flag, and -s only continues in interactive mode after the input,
// which needs the tmux pane's TTY, so the headless harness drops exactly that
// flag and keeps the model flag spelling checked here.
func TestRepeatFailureGooseHarnessLaunchFlags(t *testing.T) {
	script, err := os.ReadFile("testdata/repeat_failure/goose/run.sh")
	if err != nil {
		t.Fatal(err)
	}
	launch := backendLaunchCmd("goose", "rf-stub", "goose", false, "")
	modelFlag := config.ModelFlag("rf-stub")
	if !strings.Contains(launch, "run -s"+modelFlag) {
		t.Fatalf("goose launch command is no longer %q; revisit the harness flags", launch)
	}
	if !strings.Contains(string(script), modelFlag) {
		t.Fatalf("run.sh does not launch goose with %q; update it and rerun", modelFlag)
	}
}

// gooseVersionPattern matches the bare semantic version `goose --version`
// prints with a leading space (" 1.64.0"), which carries no product name to
// anchor a prefix on.
var gooseVersionPattern = regexp.MustCompile(`^ *[0-9]+\.[0-9]+\.[0-9]+$`)

// TestRepeatFailureGooseHarnessEvidence is C-AC1 for goose: the committed
// harness run recorded `goose --version`, and the one failing record the real
// CLI produced normalizes to the command the model asked for. goose runs each
// shell tool call in one fresh `/bin/bash -c` it resolves itself (it consults
// no $SHELL) and starts no shells of its own, so the one record is the
// command itself.
func TestRepeatFailureGooseHarnessEvidence(t *testing.T) {
	f, err := os.Open("testdata/repeat_failure/goose/evidence.txt")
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
		case gooseVersionPattern.MatchString(line):
			version = strings.TrimSpace(line)
		case strings.HasPrefix(line, "{"):
			rec, ok := parseRepeatFailureRecord([]byte(line + "\n"))
			if !ok {
				t.Fatalf("collector rejects the record line: %s", line)
			}
			if rec.Route != RepeatFailureRouteBashEnv || rec.Backend != "goose" || rec.Time.IsZero() || rec.Truncated {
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
		t.Fatal("evidence lacks the `goose --version` output")
	}
	if row := rfCoverageRow(t, "goose"); !row.Covered || !strings.Contains(row.Evidence, version) {
		t.Fatalf("goose coverage row %+v does not carry the harness version %q; update repeat_failure_coverage.go and the docs table", row, version)
	}
	if records != 1 || len(failures) != 1 {
		t.Fatalf("records = %d, failing = %+v; want exactly the one failing command record", records, failures)
	}
	if got := NormalizeRepeatFailureCommand(failures[0].RawCommand); got != "ls /nonexistent" || failures[0].ExitCode == nil || *failures[0].ExitCode != 2 {
		t.Fatalf("record normalizes to %q (%+v), want `ls /nonexistent` with exit 2", got, failures[0])
	}
}
