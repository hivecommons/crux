package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hivecommons/crux/sandbox"
)

// Own-suite branch tests for the agent functions whose entries
// .github/function-coverage-baseline.txt still carried verbatim from the
// gate's first scored run (crux#595, batch 5): the kick transcript's JSON
// helpers, the never-started key's fallback arms, the OpenHands event index's
// refusals, and the claude first-run seed file's read, publish, create and
// replace error paths.

// --- kick_transcript.go ------------------------------------------------------

func TestCompactTranscriptJSON(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{"empty", "", ""},
		{"whitespace only", "  \n\t ", ""},
		{"null", "null", ""},
		{"invalid JSON is returned verbatim", "{not json", "{not json"},
		{"valid JSON is compacted", `{"a": 1,  "b": [1, 2]}`, `{"a":1,"b":[1,2]}`},
	} {
		if got := compactTranscriptJSON([]byte(tc.raw)); got != tc.want {
			t.Errorf("%s: compactTranscriptJSON(%q) = %q, want %q", tc.name, tc.raw, got, tc.want)
		}
	}
}

func TestTranscriptShellCommand(t *testing.T) {
	for _, tc := range []struct {
		name string
		args string
		want string
	}{
		{"object arguments", `{"command":"git status","cwd":"/tmp"}`, "git status"},
		{"string-wrapped object arguments", `"{\"command\":\"ls -la\"}"`, "ls -la"},
		{"plain string is not an object", `"just a string"`, ""},
		{"unparseable arguments", "not json", ""},
		{"object without a command", `{"other":1}`, ""},
	} {
		if got := transcriptShellCommand([]byte(tc.args)); got != tc.want {
			t.Errorf("%s: transcriptShellCommand(%q) = %q, want %q", tc.name, tc.args, got, tc.want)
		}
	}
}

// --- manager_sandbox_job.go --------------------------------------------------

func TestNeverStartedKeyFallbacks(t *testing.T) {
	if got, want := neverStartedKey("deps", sandbox.Result{Node: "node-1", FailDetail: "detail-1"}),
		"deps|node-1|detail-1"; got != want {
		t.Errorf("full result: neverStartedKey = %q, want %q", got, want)
	}
	if got, want := neverStartedKey("deps", sandbox.Result{FailDetail: "detail-1"}),
		"deps|unknown-node|detail-1"; got != want {
		t.Errorf("no node: neverStartedKey = %q, want the unknown-node fallback %q", got, want)
	}
	if got, want := neverStartedKey("deps", sandbox.Result{Node: "node-1"}),
		"deps|node-1|unknown-detail"; got != want {
		t.Errorf("no detail: neverStartedKey = %q, want the unknown-detail fallback %q", got, want)
	}
}

// --- repeat_failure_openhands.go ----------------------------------------------

func TestOpenhandsEventIndex(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want int
		ok   bool
	}{
		{"numbered event", "event-12-action.json", 12, true},
		{"zero is a valid index", "event-0-action.json", 0, true},
		{"missing .json suffix", "event-12-action", 0, false},
		{"wrong prefix", "events-12-action.json", 0, false},
		{"no dash after the number", "event-12.json", 0, false},
		{"dash before any digits", "event--action.json", 0, false},
		{"non-numeric index", "event-x-action.json", 0, false},
	} {
		n, ok := openhandsEventIndex(tc.in)
		if n != tc.want || ok != tc.ok {
			t.Errorf("%s: openhandsEventIndex(%q) = (%d, %v), want (%d, %v)",
				tc.name, tc.in, n, ok, tc.want, tc.ok)
		}
	}
}

// --- claude_first_run_seed.go --------------------------------------------------

// TestReadClaudeFirstRunFile_NotARegularFile: a directory at the seed path
// opens read-only but is refused before anything is read from it.
func TestReadClaudeFirstRunFile_NotARegularFile(t *testing.T) {
	_, _, err := readClaudeFirstRunFile(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("readClaudeFirstRunFile on a directory = %v, want the not-a-regular-file refusal", err)
	}
}

// TestReadClaudeFirstRunFile_OverTheSizeCap: a file past the adopt cap is
// refused rather than partially merged.
func TestReadClaudeFirstRunFile_OverTheSizeCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".claude.json")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(claudeSessionAdoptMaxBytes + 1); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()
	_, _, err = readClaudeFirstRunFile(path)
	if err == nil || !strings.Contains(err.Error(), "byte cap") {
		t.Fatalf("readClaudeFirstRunFile past the cap = %v, want the over-the-cap refusal", err)
	}
}

// TestPublishClaudeFirstRunFile_FailingPrepare: a prepare failure publishes
// nothing and leaves no staging file behind.
func TestPublishClaudeFirstRunFile_FailingPrepare(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude.json")
	boom := errors.New("boom")
	err := publishClaudeFirstRunFile(path, []byte(`{}`),
		func(*os.File) error { return boom },
		func() error { return nil })
	if !errors.Is(err, boom) {
		t.Fatalf("publishClaudeFirstRunFile = %v, want the prepare failure", err)
	}
	if _, serr := os.Lstat(path); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("a failed publish created the target: %v", serr)
	}
	assertNoSeedLeftovers(t, home)
}

// TestPublishClaudeFirstRunFile_TargetMovedUnderneath: a stillCurrent refusal
// publishes nothing and leaves no staging file behind.
func TestPublishClaudeFirstRunFile_TargetMovedUnderneath(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude.json")
	boom := errors.New("stale")
	err := publishClaudeFirstRunFile(path, []byte(`{}`),
		func(*os.File) error { return nil },
		func() error { return boom })
	if !errors.Is(err, boom) {
		t.Fatalf("publishClaudeFirstRunFile = %v, want the stillCurrent failure", err)
	}
	if _, serr := os.Lstat(path); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("a failed publish created the target: %v", serr)
	}
	assertNoSeedLeftovers(t, home)
}

// TestPublishClaudeFirstRunFile_RenameOntoADirectoryFails: a directory at the
// target path makes the final rename fail; the directory survives and no
// staging file is left behind.
func TestPublishClaudeFirstRunFile_RenameOntoADirectoryFails(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "target")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	err := publishClaudeFirstRunFile(path, []byte(`{}`),
		func(*os.File) error { return nil },
		func() error { return nil })
	if err == nil || !strings.Contains(err.Error(), "rename") {
		t.Fatalf("publishClaudeFirstRunFile onto a directory = %v, want the rename failure", err)
	}
	if info, serr := os.Lstat(path); serr != nil || !info.IsDir() {
		t.Errorf("the directory target did not survive: %v, %v", info, serr)
	}
	assertNoSeedLeftovers(t, home)
}

// TestCreateClaudeFirstRunFile_TargetAppearedMeanwhile: a file that appeared
// after the missing-file decision is not overwritten.
func TestCreateClaudeFirstRunFile_TargetAppearedMeanwhile(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude.json")
	const existing = `{"agent":"already here"}`
	if err := os.WriteFile(path, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	err := createClaudeFirstRunFile(path, []byte(`{}`), os.Getuid())
	if !errors.Is(err, errClaudeFirstRunChanged) {
		t.Fatalf("createClaudeFirstRunFile over an existing file = %v, want errClaudeFirstRunChanged", err)
	}
	if got, rerr := os.ReadFile(path); rerr != nil || string(got) != existing {
		t.Errorf("the existing file was replaced: %q, %v", got, rerr)
	}
	assertNoSeedLeftovers(t, home)
}

// TestReplaceClaudeFirstRunFile_ForeignOwnerIsRefused: a staging file the
// process cannot chown to the original owner is abandoned, never published.
func TestReplaceClaudeFirstRunFile_ForeignOwnerIsRefused(t *testing.T) {
	requireUnprivileged(t)
	home := t.TempDir()
	path := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	orig := claudeFirstRunFileState{uid: mismatchUID, gid: mismatchUID, perm: 0o600, info: info}
	err = replaceClaudeFirstRunFile(path, []byte(`{"seeded":true}`), orig)
	if err == nil || !strings.Contains(err.Error(), "cannot keep owner") {
		t.Fatalf("replaceClaudeFirstRunFile to a foreign owner = %v, want the keep-owner refusal", err)
	}
	if got, rerr := os.ReadFile(path); rerr != nil || string(got) != `{}` {
		t.Errorf("the file was replaced despite the refusal: %q, %v", got, rerr)
	}
	assertNoSeedLeftovers(t, home)
}

// TestReplaceClaudeFirstRunFile_ChangedMeanwhileIsRefused: a file that changed
// between the read and the rename is left for the next launch.
func TestReplaceClaudeFirstRunFile_ChangedMeanwhileIsRefused(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	data, orig, err := readClaudeFirstRunFile(path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(" "); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	err = replaceClaudeFirstRunFile(path, []byte(`{"seeded":true}`), orig)
	if !errors.Is(err, errClaudeFirstRunChanged) {
		t.Fatalf("replaceClaudeFirstRunFile after the file changed = %v, want errClaudeFirstRunChanged", err)
	}
	if got, rerr := os.ReadFile(path); rerr != nil || string(got) != string(data)+" " {
		t.Errorf("the changed file was replaced: %q, %v", got, rerr)
	}
	assertNoSeedLeftovers(t, home)
}
