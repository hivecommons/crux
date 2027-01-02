package agent

// Own-suite branch tests for the agent functions whose entries
// .github/function-coverage-baseline.txt still carried verbatim from the
// gate's first scored run (crux#595, batch 7): the funcTerminal nil-hook
// arms, the tmux terminal's foreground-command and context-bounded capture
// arms, the sandbox run record's load and persist failure arms, the copilot
// record reader's refusal and oversize-line arms, and the review spool's
// registration and manifest-write failure arms.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux"
)

// --- manager_terminal.go ------------------------------------------------------

func TestFuncTerminalSessionAttachedNilHookFailsOpen(t *testing.T) {
	if !(funcTerminal{}).SessionAttached(nil) {
		t.Fatal("a nil sessionAttached hook must fail open (true)")
	}
	called := false
	f := funcTerminal{sessionAttached: func(*AgentProcess) bool { called = true; return false }}
	if f.SessionAttached(nil) {
		t.Fatal("a set hook must be honoured")
	}
	if !called {
		t.Fatal("the hook was never consulted")
	}
}

func TestFuncTerminalCaptureFullLogNilHookIsZero(t *testing.T) {
	log, err := (funcTerminal{}).CaptureFullLog(nil)
	if log != "" || err != nil {
		t.Fatalf("a nil captureFullLog hook = (%q, %v), want (\"\", nil)", log, err)
	}
	f := funcTerminal{captureFullLog: func(*AgentProcess) (string, error) { return "full log", nil }}
	if log, err := f.CaptureFullLog(nil); log != "full log" || err != nil {
		t.Fatalf("a set hook = (%q, %v), want (\"full log\", nil)", log, err)
	}
}

// --- terminal.go --------------------------------------------------------------

// installResidueFakeTmux puts a fake tmux first on PATH that runs script.
// Unlike the attach fake, it writes no log, so cleanup is a plain RemoveAll.
func installResidueFakeTmux(t *testing.T, script string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "residue-fake-tmux")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// residueFakeTmuxOK answers every probe the batch's terminal tests make:
// display-message reports a foreground shell, capture-pane a visible pane.
const residueFakeTmuxOK = `#!/bin/sh
case "$*" in
  *display-message*) printf 'bash\n'; exit 0 ;;
  *capture-pane*) printf 'visible pane\n'; exit 0 ;;
esac
exit 0
`

const residueFakeTmuxFail = `#!/bin/sh
exit 1
`

func TestTmuxTerminalPaneForegroundCommandUnknownBranches(t *testing.T) {
	// nil agent and an empty session never reach tmux, so no fake is needed.
	term := tmuxTerminal{manager: NewManager(nil, discardLogger(), ProjectContext{})}
	if got := term.PaneForegroundCommand(nil); got != "" {
		t.Fatalf("nil agent = %q, want \"\"", got)
	}
	if got := term.PaneForegroundCommand(&AgentProcess{Name: "quality"}); got != "" {
		t.Fatalf("empty tmuxSession = %q, want \"\"", got)
	}
	// A failing tmux is "unknown", never "the shell".
	installResidueFakeTmux(t, residueFakeTmuxFail)
	agent := &AgentProcess{Name: "quality", tmuxSession: "hive-residue-fg"}
	if got := term.PaneForegroundCommand(agent); got != "" {
		t.Fatalf("tmux failure = %q, want \"\"", got)
	}
}

func TestTmuxTerminalPaneForegroundCommandReportsCommand(t *testing.T) {
	installResidueFakeTmux(t, residueFakeTmuxOK)
	term := tmuxTerminal{manager: NewManager(nil, discardLogger(), ProjectContext{})}
	agent := &AgentProcess{Name: "quality", tmuxSession: "hive-residue-fg-ok"}
	if got := term.PaneForegroundCommand(agent); got != "bash" {
		t.Fatalf("PaneForegroundCommand = %q, want bash", got)
	}
}

func TestTmuxTerminalCaptureVisiblePaneContextTmuxFailureIsUnobservable(t *testing.T) {
	// A tmux that fails while ctx is alive is an empty pane, not an error:
	// only ctx ending the capture reports an error (#16097).
	installResidueFakeTmux(t, residueFakeTmuxFail)
	term := tmuxTerminal{manager: NewManager(nil, discardLogger(), ProjectContext{})}
	agent := &AgentProcess{Name: "quality", tmuxSession: "hive-residue-ctx"}
	pane, err := term.CaptureVisiblePaneContext(context.Background(), agent)
	if pane != "" || err != nil {
		t.Fatalf("tmux failure without cancel = (%q, %v), want (\"\", nil)", pane, err)
	}
}

func TestTmuxTerminalCaptureVisiblePaneContextReturnsPane(t *testing.T) {
	installResidueFakeTmux(t, residueFakeTmuxOK)
	term := tmuxTerminal{manager: NewManager(nil, discardLogger(), ProjectContext{})}
	agent := &AgentProcess{Name: "quality", tmuxSession: "hive-residue-ctx-ok"}
	pane, err := term.CaptureVisiblePaneContext(context.Background(), agent)
	if pane != "visible pane\n" || err != nil {
		t.Fatalf("successful capture = (%q, %v), want the captured pane", pane, err)
	}
}

// --- sandbox_run.go -----------------------------------------------------------

func TestLoadSandboxRunFailureBranches(t *testing.T) {
	workDir := t.TempDir()
	dir := crux.SandboxRunsDir(workDir)
	if err := os.MkdirAll(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dir, "deps.json")

	// A directory at the record path fails the read with something other
	// than not-exist, which must surface as an error, not an empty record.
	if err := os.Mkdir(record, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := loadSandboxRun(workDir, "deps"); got != nil || err == nil {
		t.Fatalf("unreadable record = (%v, %v), want (nil, error)", got, err)
	}
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}

	// Corrupt JSON is an error, never a half-parsed record.
	if err := os.WriteFile(record, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := loadSandboxRun(workDir, "deps"); got != nil || err == nil {
		t.Fatalf("corrupt record = (%v, %v), want (nil, error)", got, err)
	}

	// A record whose run never started is no record at all.
	if err := os.WriteFile(record, []byte(`{"agent":"deps","run":{"runtime":"job"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := loadSandboxRun(workDir, "deps"); got != nil || err != nil {
		t.Fatalf("zero StartedAt = (%v, %v), want (nil, nil)", got, err)
	}
}

func TestPersistSandboxRunFailureBranches(t *testing.T) {
	entry := SandboxRunHistoryEntry{Agent: "deps", Run: crux.SandboxRun{Runtime: "job", StartedAt: time.Now()}}

	// The runs dir cannot be created: a file sits where it would go.
	blocked := t.TempDir()
	if err := os.WriteFile(crux.SandboxRunsDir(blocked), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := persistSandboxRun(blocked, entry); err == nil {
		t.Fatal("an uncreatable runs dir must fail the persist")
	}

	// The temp write fails: a directory sits at the .tmp path.
	writeBlocked := t.TempDir()
	if err := os.MkdirAll(crux.SandboxRunsDir(writeBlocked), 0o775); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(crux.SandboxRunsDir(writeBlocked), "deps.json.tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := persistSandboxRun(writeBlocked, entry); err == nil {
		t.Fatal("an unwritable temp path must fail the persist")
	}

	// The rename fails: a directory sits at the record path.
	renameBlocked := t.TempDir()
	if err := os.MkdirAll(crux.SandboxRunsDir(renameBlocked), 0o775); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(crux.SandboxRunsDir(renameBlocked), "deps.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := persistSandboxRun(renameBlocked, entry); err == nil {
		t.Fatal("an unbeatable rename target must fail the persist")
	}

	// The history append fails: a directory sits at runs.jsonl.
	appendBlocked := t.TempDir()
	if err := os.MkdirAll(crux.SandboxRunsDir(appendBlocked), 0o775); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(crux.SandboxRunHistoryPath(appendBlocked), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := persistSandboxRun(appendBlocked, entry); err == nil {
		t.Fatal("an unopenable history must fail the persist")
	}
}

// --- repeat_failure_copilot.go ------------------------------------------------

func TestReadAppendedLinesRefusesIrregularFiles(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "session.log")
	if err := os.WriteFile(target, []byte("line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.log")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	sess := &copilotRecordSession{}
	handled := 0
	handle := func([]byte) { handled++ }

	// A symlinked session log is refused (O_NOFOLLOW, ELOOP).
	readAppendedLines(link, sess, 4, handle)
	if handled != 0 {
		t.Fatal("a symlinked session log must be refused")
	}
	// A directory is not a regular file either.
	readAppendedLines(dir, sess, 0, handle)
	if handled != 0 {
		t.Fatal("a directory must be refused")
	}
}

func TestReadAppendedLinesSkipsOversizeLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.log")
	// One line larger than a whole read: the reader skips it and moves on.
	big := make([]byte, copilotRecordReadMax+64)
	for i := range big {
		big[i] = 'x'
	}
	if err := os.WriteFile(path, big, 0o644); err != nil {
		t.Fatal(err)
	}
	sess := &copilotRecordSession{}
	handled := 0
	readAppendedLines(path, sess, int64(len(big)), func([]byte) { handled++ })
	if handled != 0 {
		t.Fatalf("an oversize line must be skipped, not handled (%d lines)", handled)
	}
	if sess.offset != copilotRecordReadMax {
		t.Fatalf("offset = %d, want %d", sess.offset, copilotRecordReadMax)
	}
}

// --- sandbox_review_spool.go --------------------------------------------------

func TestOpenReviewSpoolFailureBranches(t *testing.T) {
	exec := &SandboxExecutor{}

	// The workspace spool cannot be created: the workspace is a file.
	workspace := filepath.Join(t.TempDir(), "workspace")
	if err := os.WriteFile(workspace, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	manifests := filepath.Join(t.TempDir(), "manifests")
	if h, err := exec.openReviewSpool(manifests, "quality", workspace, spoolKickTarget{}); h != nil || err == nil {
		t.Fatalf("an uncreatable spool = (%v, %v), want (nil, error)", h, err)
	}

	// The manifest dir cannot be created: a file sits where it would go.
	blockedManifests := filepath.Join(t.TempDir(), "manifests")
	if err := os.WriteFile(blockedManifests, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if h, err := exec.openReviewSpool(blockedManifests, "quality", t.TempDir(), spoolKickTarget{}); h != nil || err == nil {
		t.Fatalf("an uncreatable manifest dir = (%v, %v), want (nil, error)", h, err)
	}

	// The manifest cannot be written: the agent's name makes the manifest
	// filename longer than the filesystem's NAME_MAX, so the temp file
	// behind the atomic write cannot be created. (A read-only manifest dir
	// cannot test this: openReviewSpool re-chmods it to 0700 first.)
	manifestDir := filepath.Join(t.TempDir(), "manifests")
	if err := os.MkdirAll(manifestDir, 0o700); err != nil {
		t.Fatal(err)
	}
	longName := strings.Repeat("a", 240)
	if h, err := exec.openReviewSpool(manifestDir, longName, t.TempDir(), spoolKickTarget{}); h != nil || err == nil {
		t.Fatalf("an uncreatable manifest = (%v, %v), want (nil, error)", h, err)
	}
}

func TestReviewSpoolHandleWriteFailureBranches(t *testing.T) {
	dir := t.TempDir()

	// The temp file cannot be created: the manifest dir does not exist.
	h := &reviewSpoolHandle{
		manifest: filepath.Join(dir, "missing", "agent-1.json"),
		entry:    crux.SandboxReviewSpool{Agent: "quality", Spool: dir, Key: "k"},
	}
	if err := h.write(); err == nil {
		t.Fatal("a missing manifest dir must fail the write")
	}

	// The rename fails: a directory sits at the manifest path.
	manifest := filepath.Join(dir, "agent-2.json")
	if err := os.Mkdir(manifest, 0o755); err != nil {
		t.Fatal(err)
	}
	h = &reviewSpoolHandle{manifest: manifest, entry: crux.SandboxReviewSpool{Agent: "quality", Spool: dir, Key: "k"}}
	if err := h.write(); err == nil {
		t.Fatal("an unbeatable manifest target must fail the write")
	}
}
