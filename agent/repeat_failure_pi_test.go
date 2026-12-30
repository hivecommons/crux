package agent

import (
	"bufio"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestRepeatFailurePiBashEnvGolden pins the BASH_ENV script the pi harness
// (testdata/repeat_failure/pi/run.sh) loads to the one Hive renders, so the
// harness evidence is evidence for this code.
func TestRepeatFailurePiBashEnvGolden(t *testing.T) {
	want, err := os.ReadFile("testdata/repeat_failure/pi/bash_env.sh")
	if err != nil {
		t.Fatal(err)
	}
	got := renderRepeatFailureBashEnv("rf-harness", "pi", RepeatFailureRouteBashEnv, "__RF_RECORD_PATH__", "")
	if string(got) != string(want) {
		t.Fatalf("rendered BASH_ENV script differs from the harness copy; regenerate testdata/repeat_failure/pi/bash_env.sh and rerun run.sh.\ngot:\n%s", got)
	}
}

// TestRepeatFailurePiHarnessLaunchFlags keeps the harness on the flags Hive
// launches pi with: run.sh spells out piLaunchCmd's model flag, so a change
// there has to be re-run here. The image-level pi-kiro-api provider is
// pointed at an empty directory, so the -e extension flag stays out of the
// comparison; the harness needs no Kiro models.
func TestRepeatFailurePiHarnessLaunchFlags(t *testing.T) {
	script, err := os.ReadFile("testdata/repeat_failure/pi/run.sh")
	if err != nil {
		t.Fatal(err)
	}
	prev := piKiroExtensionDir
	piKiroExtensionDir = t.TempDir()
	t.Cleanup(func() { piKiroExtensionDir = prev })
	flags := piLaunchCmd("pi", "rfstub/rf-stub")
	if !strings.Contains(string(script), flags) {
		t.Fatalf("run.sh does not launch pi with %q; update it and rerun", flags)
	}
}

// piVersionPattern matches the bare semantic version `pi --version` prints
// ("1.12.0"), which carries no product name to anchor a prefix on.
var piVersionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// TestRepeatFailurePiHarnessEvidence is C-AC1 for pi: the committed harness
// run recorded `pi --version`, and the one failing record the real CLI
// produced normalizes to the command the model asked for. pi runs each bash
// tool call in one fresh `/bin/bash -c` and starts no shells of its own, so
// the one record is the command itself.
func TestRepeatFailurePiHarnessEvidence(t *testing.T) {
	f, err := os.Open("testdata/repeat_failure/pi/evidence.txt")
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
		case piVersionPattern.MatchString(line):
			version = strings.TrimSpace(line)
		case strings.HasPrefix(line, "{"):
			rec, ok := parseRepeatFailureRecord([]byte(line + "\n"))
			if !ok {
				t.Fatalf("collector rejects the record line: %s", line)
			}
			if rec.Route != RepeatFailureRouteBashEnv || rec.Backend != "pi" || rec.Time.IsZero() || rec.Truncated {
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
		t.Fatal("evidence lacks the `pi --version` output")
	}
	if row := rfCoverageRow(t, "pi"); !row.Covered || !strings.Contains(row.Evidence, version) {
		t.Fatalf("pi coverage row %+v does not carry the harness version %q; update repeat_failure_coverage.go and the docs table", row, version)
	}
	if records != 1 || len(failures) != 1 {
		t.Fatalf("records = %d, failing = %+v; want exactly the one failing command record", records, failures)
	}
	if got := NormalizeRepeatFailureCommand(failures[0].RawCommand); got != "ls /nonexistent" || failures[0].ExitCode == nil || *failures[0].ExitCode != 2 {
		t.Fatalf("record normalizes to %q (%+v), want `ls /nonexistent` with exit 2", got, failures[0])
	}
}
