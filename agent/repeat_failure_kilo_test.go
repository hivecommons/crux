package agent

import (
	"bufio"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestRepeatFailureKiloBashEnvGolden pins the BASH_ENV script the kilo harness
// (testdata/repeat_failure/kilo/run.sh) loads to the one Hive renders, so the
// harness evidence is evidence for this code.
func TestRepeatFailureKiloBashEnvGolden(t *testing.T) {
	want, err := os.ReadFile("testdata/repeat_failure/kilo/bash_env.sh")
	if err != nil {
		t.Fatal(err)
	}
	got := renderRepeatFailureBashEnv("rf-harness", "kilo", RepeatFailureRouteBashEnv, "__RF_RECORD_PATH__", "")
	if string(got) != string(want) {
		t.Fatalf("rendered BASH_ENV script differs from the harness copy; regenerate testdata/repeat_failure/kilo/bash_env.sh and rerun run.sh.\ngot:\n%s", got)
	}
}

// TestRepeatFailureKiloHarnessLaunch keeps the harness on the launch Hive
// renders: backendLaunchCmd's default branch starts kilo as the bare binary
// (no model flag reaches the CLI — bare-binary passthrough), so the harness's
// `kilo run` is the headless form of that TUI and the model rides in
// KILO_CONFIG_CONTENT, the env the CLI reads its config from. A dedicated
// kilo launch command that renders flags must revisit the harness.
func TestRepeatFailureKiloHarnessLaunch(t *testing.T) {
	script, err := os.ReadFile("testdata/repeat_failure/kilo/run.sh")
	if err != nil {
		t.Fatal(err)
	}
	launch := backendLaunchCmd("kilo", "rf-stub", "kilo", false, "")
	if launch != "kilo" {
		t.Fatalf("kilo launch command is no longer the bare binary %q; revisit the harness launch", launch)
	}
	if !strings.Contains(string(script), "kilo run") {
		t.Fatal("run.sh does not launch `kilo run`; update it and rerun")
	}
	if !strings.Contains(string(script), "KILO_CONFIG_CONTENT") {
		t.Fatal("run.sh does not select the model through KILO_CONFIG_CONTENT; update it and rerun")
	}
}

// kiloVersionPattern matches the bare semantic version `kilo --version`
// prints ("7.5.6"), which carries no product name to anchor a prefix on.
var kiloVersionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// TestRepeatFailureKiloHarnessEvidence is C-AC1 for kilo: the committed
// harness run recorded `kilo --version`, and the one failing record the real
// CLI produced normalizes to the command the model asked for. kilo runs each
// command in one fresh `$SHELL -c` (the harness sets SHELL=/bin/bash, which
// alone reads BASH_ENV) and starts no shells of its own, so the one record is
// the command itself.
func TestRepeatFailureKiloHarnessEvidence(t *testing.T) {
	f, err := os.Open("testdata/repeat_failure/kilo/evidence.txt")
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
		case kiloVersionPattern.MatchString(line):
			version = strings.TrimSpace(line)
		case strings.HasPrefix(line, "{"):
			rec, ok := parseRepeatFailureRecord([]byte(line + "\n"))
			if !ok {
				t.Fatalf("collector rejects the record line: %s", line)
			}
			if rec.Route != RepeatFailureRouteBashEnv || rec.Backend != "kilo" || rec.Time.IsZero() || rec.Truncated {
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
		t.Fatal("evidence lacks the `kilo --version` output")
	}
	if row := rfCoverageRow(t, "kilo"); !row.Covered || !strings.Contains(row.Evidence, version) {
		t.Fatalf("kilo coverage row %+v does not carry the harness version %q; update repeat_failure_coverage.go and the docs table", row, version)
	}
	if records != 1 || len(failures) != 1 {
		t.Fatalf("records = %d, failing = %+v; want exactly the one failing command record", records, failures)
	}
	if got := NormalizeRepeatFailureCommand(failures[0].RawCommand); got != "ls /nonexistent" || failures[0].ExitCode == nil || *failures[0].ExitCode != 2 {
		t.Fatalf("record normalizes to %q (%+v), want `ls /nonexistent` with exit 2", got, failures[0])
	}
}
