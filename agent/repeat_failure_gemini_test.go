package agent

import (
	"bufio"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestRepeatFailureGeminiBashEnvGolden pins the BASH_ENV script the gemini
// harness (testdata/repeat_failure/gemini/run.sh) loads to the one Hive
// renders, so the harness evidence is evidence for this code.
func TestRepeatFailureGeminiBashEnvGolden(t *testing.T) {
	want, err := os.ReadFile("testdata/repeat_failure/gemini/bash_env.sh")
	if err != nil {
		t.Fatal(err)
	}
	got := renderRepeatFailureBashEnv("rf-harness", "gemini", RepeatFailureRouteBashEnv, "__RF_RECORD_PATH__", "")
	if string(got) != string(want) {
		t.Fatalf("rendered BASH_ENV script differs from the harness copy; regenerate testdata/repeat_failure/gemini/bash_env.sh and rerun run.sh.\ngot:\n%s", got)
	}
}

// TestRepeatFailureGeminiHarnessLaunch keeps the harness on the launch Hive
// renders: backendLaunchCmd's gemini case starts the CLI as
// `gemini --model <model>`, so the harness's `gemini --model rf-stub -p …` is
// the headless form of that TUI launch (the model flag is the rendered one;
// `-p`, `-y` and `--skip-trust` are the unattended harness's additions, the
// TUI's human in the pane answers the approval).
func TestRepeatFailureGeminiHarnessLaunch(t *testing.T) {
	script, err := os.ReadFile("testdata/repeat_failure/gemini/run.sh")
	if err != nil {
		t.Fatal(err)
	}
	launch := backendLaunchCmd("gemini", "rf-stub", "gemini", false, "")
	if launch != "gemini --model rf-stub" {
		t.Fatalf("gemini launch command is no longer %q; revisit the harness launch", "gemini --model rf-stub")
	}
	for _, want := range []string{"--model", "-p "} {
		if !strings.Contains(string(script), want) {
			t.Fatalf("run.sh does not launch `gemini … %s`; update it and rerun", want)
		}
	}
}

// geminiVersionPattern matches the bare semantic version `gemini --version`
// prints ("0.74.1"), which carries no product name to anchor a prefix on.
var geminiVersionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// TestRepeatFailureGeminiHarnessEvidence is C-AC1 for gemini: the committed
// harness run recorded `gemini --version`, and the one failing record the real
// CLI produced normalizes to the command the model asked for. gemini runs each
// `run_shell_command` as `bash -c` inside its own status wrapper and starts no
// shells of its own, so the one record is the command itself; the wrapper's
// 0.74 subshell form is what geminiSubshellWrapperRe unwraps.
func TestRepeatFailureGeminiHarnessEvidence(t *testing.T) {
	f, err := os.Open("testdata/repeat_failure/gemini/evidence.txt")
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
		case geminiVersionPattern.MatchString(line):
			version = strings.TrimSpace(line)
		case strings.HasPrefix(line, "{"):
			rec, ok := parseRepeatFailureRecord([]byte(line + "\n"))
			if !ok {
				t.Fatalf("collector rejects the record line: %s", line)
			}
			if rec.Route != RepeatFailureRouteBashEnv || rec.Backend != "gemini" || rec.Time.IsZero() || rec.Truncated {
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
		t.Fatal("evidence lacks the `gemini --version` output")
	}
	if row := rfCoverageRow(t, "gemini"); !row.Covered || !strings.Contains(row.Evidence, version) {
		t.Fatalf("gemini coverage row %+v does not carry the harness version %q; update repeat_failure_coverage.go and the docs table", row, version)
	}
	if records != 1 || len(failures) != 1 {
		t.Fatalf("records = %d, failing = %+v; want exactly the one failing command record", records, failures)
	}
	if got := NormalizeRepeatFailureCommand(failures[0].RawCommand); got != "ls /nonexistent" || failures[0].ExitCode == nil || *failures[0].ExitCode != 2 {
		t.Fatalf("record normalizes to %q (%+v), want `ls /nonexistent` with exit 2", got, failures[0])
	}
}
