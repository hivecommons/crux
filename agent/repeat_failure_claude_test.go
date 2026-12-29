package agent

import (
	"bufio"
	"os"
	"strings"
	"testing"
)

// TestRepeatFailureClaudeBashEnvGolden pins the BASH_ENV script the claude
// harness (testdata/repeat_failure/claude/run.sh) loads to the one Hive
// renders, so the harness evidence is evidence for this code.
func TestRepeatFailureClaudeBashEnvGolden(t *testing.T) {
	want, err := os.ReadFile("testdata/repeat_failure/claude/bash_env.sh")
	if err != nil {
		t.Fatal(err)
	}
	got := renderRepeatFailureBashEnv("rf-harness", "claude", RepeatFailureRouteBashEnv, "__RF_RECORD_PATH__", "")
	if string(got) != string(want) {
		t.Fatalf("rendered BASH_ENV script differs from the harness copy; regenerate testdata/repeat_failure/claude/bash_env.sh and rerun run.sh.\ngot:\n%s", got)
	}
}

// TestRepeatFailureClaudeHarnessEvidence is C-AC1 for claude and the inference
// backends that drive it: the committed harness run recorded
// `claude --version`, and in each launch shape the one failing record the real
// CLI produced normalizes to the command the model asked for. Claude Code's
// own start-up shells are recorded too and must all have succeeded.
func TestRepeatFailureClaudeHarnessEvidence(t *testing.T) {
	f, err := os.Open("testdata/repeat_failure/claude/evidence.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var version, shape string
	failures := map[string][]RepeatFailureRecord{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasSuffix(line, "(Claude Code)"):
			version = strings.TrimSpace(line)
		case strings.HasPrefix(line, "# records.jsonl"):
			_, shape, _ = strings.Cut(line, "route: ")
		case strings.HasPrefix(line, "{"):
			rec, ok := parseRepeatFailureRecord([]byte(line + "\n"))
			if !ok {
				t.Fatalf("collector rejects the record line: %s", line)
			}
			if rec.Route != RepeatFailureRouteBashEnv || rec.Backend != "claude" || rec.Time.IsZero() || rec.Truncated {
				t.Fatalf("evidence record = %+v", rec)
			}
			if rec.Failed {
				failures[shape] = append(failures[shape], rec)
			}
		}
	}
	if version == "" {
		t.Fatal("evidence lacks the `claude --version` output")
	}
	for _, backend := range []string{"claude", "vllm", "llm-d", "litellm", "watsonx"} {
		if row := rfCoverageRow(t, backend); !strings.Contains(row.Evidence, version) {
			t.Fatalf("%s coverage evidence %q does not carry the harness version %q; update repeat_failure_coverage.go and the docs table", backend, row.Evidence, version)
		}
	}
	for _, shape := range []string{"claude", "claude --bare (inference backends)"} {
		recs := failures[shape]
		if len(recs) != 1 {
			t.Fatalf("%s: failing records = %+v, want exactly one", shape, recs)
		}
		if got := NormalizeRepeatFailureCommand(recs[0].RawCommand); got != "ls /nonexistent" || recs[0].ExitCode == nil || *recs[0].ExitCode != 2 {
			t.Fatalf("%s: record normalizes to %q (%+v), want `ls /nonexistent` with exit 2", shape, got, recs[0])
		}
	}
}

// Claude Code 2.1.358's wrapper also has to unwrap when the command holds
// quotes, when there is no shell snapshot, and when the record was cut to fit
// one line and lost its tail.
func TestNormalizeRepeatFailureCommandClaudePreamble(t *testing.T) {
	const preamble = `\builtin shopt -u extglob failglob 2>/dev/null || true && { 'eval' 'case x in y) ;; esac' 2>/dev/null || :; } && eval `
	const snapshot = `source /home/u/.claude/shell-snapshots/snapshot-bash-abc.sh 2>/dev/null || true && ` + preamble
	const noSnapshot = `${BASH_VERSINFO+false}${ZSH_VERSION+false} || { \builtin unset -v V; }; ` + preamble
	const tail = ` < /dev/null && pwd -P >| /tmp/claude-1a2b-cwd`
	for name, tc := range map[string]struct{ raw, want string }{
		"quotes":      {snapshot + `'grep '"'"'a b'"'"' f'` + tail, "grep 'a b' f"},
		"heredoc":     {snapshot + "'cat <<EOF\nx\nEOF' && pwd -P >| /tmp/claude-1a2b-cwd", "cat <<EOF x EOF"},
		"no snapshot": {noSnapshot + `'false'` + tail, "false"},
		"cut":         {snapshot + `'make test && echo '"'"'do`, "make test && echo 'do"},
	} {
		if got := NormalizeRepeatFailureCommand(tc.raw); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}
