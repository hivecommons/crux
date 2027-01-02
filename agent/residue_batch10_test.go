package agent

// Own-suite branch tests for the agent functions whose entries
// .github/function-coverage-baseline.txt still carried verbatim from the
// gate's first scored run (crux#595, batch 10): the runtime UID-isolation
// marker publisher's nil-map and write/rename-failure arms, the pane
// foreground commander's unknown-terminal arm, the OMP advisor flag
// writer's mkdir/extension/roles failure arms, the venv cache linker's
// off/failure/success arms, the worktree sweep's listing-failure and
// removal-failure arms, the resume kick's headless refusal, question-form
// dismissal re-checks and busy-delivery arms, the credential move-aside's
// missing-source and rename-refused arms, and the repeat-failure
// collector's drain-error and rename-refused arms.

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux/config"
)

// --- manager_uid_isolation.go --------------------------------------------------

// TestPublishRuntimeUIDIsolationMarkerNilMap: a manager with no UID map
// (legacy deployment wired without one) must be a no-op, not a panic.
func TestPublishRuntimeUIDIsolationMarkerNilMap(t *testing.T) {
	m := NewManager(map[string]config.AgentConfig{}, slog.Default(), ProjectContext{ACMMLevel: 6})
	m.uidMap = nil
	m.publishRuntimeUIDIsolationMarker("adjudicator")
}

// TestPublishRuntimeUIDIsolationMarkerWriteFailures pins both failure arms:
// a marker that cannot be written and one that cannot be renamed into place
// are logged (launch holds until the next boot's walk) and leave no partial
// marker behind.
func TestPublishRuntimeUIDIsolationMarkerWriteFailures(t *testing.T) {
	m := NewManager(map[string]config.AgentConfig{}, slog.Default(), ProjectContext{ACMMLevel: 6})
	var logs bytes.Buffer
	m.logger = slog.New(slog.NewTextHandler(&logs, nil))
	u, markerDir := isolationTestUIDMap(t, "1")
	m.uidMap = u
	uid := u.AllocateUID("adjudicator")
	marker := filepath.Join(markerDir, "agent-"+strconv.Itoa(uid)+".ready")

	// The tmp path is a directory, so the write fails.
	if err := os.Mkdir(marker+".tmp", 0o755); err != nil {
		t.Fatal(err)
	}
	m.publishRuntimeUIDIsolationMarker("adjudicator")
	if _, err := os.Lstat(marker); !os.IsNotExist(err) {
		t.Fatalf("marker published despite the write failure: %v", err)
	}
	if !strings.Contains(logs.String(), "could not publish runtime UID-isolation marker") {
		t.Fatalf("write failure not logged: %s", logs.String())
	}
	if err := os.Remove(marker + ".tmp"); err != nil {
		t.Fatal(err)
	}

	// The marker path itself is a directory, so the rename fails after a
	// successful write; the tmp file is cleaned up.
	if err := os.Mkdir(marker, 0o755); err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	m.publishRuntimeUIDIsolationMarker("adjudicator")
	if _, err := os.Lstat(marker + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("tmp marker survived the failed rename: %v", err)
	}
	if !strings.Contains(logs.String(), "could not publish runtime UID-isolation marker") {
		t.Fatalf("rename failure not logged: %s", logs.String())
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
}

// --- manager_tmux.go -----------------------------------------------------------

// terminalWithoutForeground is a TerminalSession that cannot name the pane's
// foreground process: it carries exactly the exported interface and none of
// the optional extensions, the shape a terminal without #26528 support has.
type terminalWithoutForeground struct{ TerminalSession }

// TestPaneForegroundCommandForAgentUnknownTerminal: a terminal that does not
// implement the optional paneForegroundCommander answers "" (unknown), and
// one that does answers its command.
func TestPaneForegroundCommandForAgentUnknownTerminal(t *testing.T) {
	m, agent, _ := kickLogTestManager(t, "")

	m.terminal = terminalWithoutForeground{}
	if got := m.paneForegroundCommandForAgent(agent); got != "" {
		t.Fatalf("a terminal without the commander reported %q, want \"\"", got)
	}

	m.terminal = &funcTerminal{paneForegroundCommand: func(*AgentProcess) string { return "bash" }}
	if got := m.paneForegroundCommandForAgent(agent); got != "bash" {
		t.Fatalf("a commanding terminal reported %q, want bash", got)
	}
}

// --- advisor_omp.go ------------------------------------------------------------

// TestOMPAdvisorLaunchFlagFailureArms: every write failure degrades to
// launching without the advisor (or without its roles overlay) and logs why.
func TestOMPAdvisorLaunchFlagFailureArms(t *testing.T) {
	root := withOMPAdvisorDir(t)
	var logs bytes.Buffer
	m := &Manager{logger: slog.New(slog.NewTextHandler(&logs, nil))}
	m.SetAdvisorEnabledResolver(func(name string) bool { return name == "scout" })
	m.SetAdvisorRolesResolver(func() map[string]config.ModelRole {
		return map[string]config.ModelRole{"advisor": {Model: "openai/gpt-5.2"}}
	})
	agent := &AgentProcess{Name: "scout"}
	dir := filepath.Join(root, "scout", ompAdvisorDirName)

	// The advisor dir's parent is a file: MkdirAll fails.
	if err := os.WriteFile(filepath.Join(root, "scout"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := m.ompAdvisorLaunchFlag(agent); got != "" {
		t.Fatalf("a failed mkdir must launch without the advisor: %q", got)
	}
	if !strings.Contains(logs.String(), "cannot create OMP advisor dir") {
		t.Fatalf("mkdir failure not logged: %s", logs.String())
	}
	if err := os.Remove(filepath.Join(root, "scout")); err != nil {
		t.Fatal(err)
	}

	// A read-only advisor dir: the extension file cannot be created.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	requireUnprivileged(t)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	restoreMode(t, dir)
	logs.Reset()
	if got := m.ompAdvisorLaunchFlag(agent); got != "" {
		t.Fatalf("a failed extension write must launch without the advisor: %q", got)
	}
	if !strings.Contains(logs.String(), "cannot write OMP extension") {
		t.Fatalf("extension failure not logged: %s", logs.String())
	}

	// The extension itself is rewritten (the file exists and is ours, so the
	// write needs no directory permission) but the roles overlay cannot be
	// created in the read-only dir: the flag keeps the extension, drops
	// --config, and the kick is not failed.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := m.ompAdvisorLaunchFlag(agent); got == "" {
		t.Fatal("a writable dir must project the full advisor flag")
	}
	roles := filepath.Join(dir, ompAdvisorRolesFile)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(roles); err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	want := " --extension '" + filepath.Join(dir, ompAdvisorExtensionFile) + "'"
	if got := m.ompAdvisorLaunchFlag(agent); got != want {
		t.Fatalf("a failed roles write must keep the extension flag only: %q, want %q", got, want)
	}
	if !strings.Contains(logs.String(), "cannot write OMP roles overlay") {
		t.Fatalf("roles failure not logged: %s", logs.String())
	}
}

// --- sandbox_workspace.go ------------------------------------------------------

// TestPrepareVenvForKickArms: no cache root is a no-op, a broken cache root
// warns and leaves the kick without a shared venv, and a healthy one links
// the workspace's .venv and records the entry.
func TestPrepareVenvForKickArms(t *testing.T) {
	var logs bytes.Buffer
	e := &SandboxExecutor{Logger: slog.New(slog.NewTextHandler(&logs, nil))}
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "uv.lock"), []byte("v=1\n"), 0o660); err != nil {
		t.Fatal(err)
	}

	// No cache root configured: nothing happens.
	spec := SandboxKickSpec{Agent: "scanner", Org: "acme", Repo: "widgets"}
	e.prepareVenvForKick(&spec, workspace)
	if spec.venvDir != "" {
		t.Fatalf("no cache root must not set a venv dir: %q", spec.venvDir)
	}

	// The cache root is a regular file: the entry cannot be created, the
	// miss is logged, and the kick keeps building its own .venv.
	cacheFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(cacheFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	spec = SandboxKickSpec{Agent: "scanner", Org: "acme", Repo: "widgets", VenvCacheDir: cacheFile}
	e.prepareVenvForKick(&spec, workspace)
	if spec.venvDir != "" {
		t.Fatalf("a broken cache root must not set a venv dir: %q", spec.venvDir)
	}
	if !strings.Contains(logs.String(), "sandbox venv cache unavailable") {
		t.Fatalf("cache miss not logged: %s", logs.String())
	}

	// A healthy cache links .venv and records the entry for the kick.
	cache := filepath.Join(t.TempDir(), "venvs")
	spec = SandboxKickSpec{Agent: "scanner", Org: "acme", Repo: "widgets", VenvCacheDir: cache}
	e.prepareVenvForKick(&spec, workspace)
	if spec.venvDir == "" || !strings.HasPrefix(spec.venvDir, cache) {
		t.Fatalf("venv dir = %q, want an entry under %s", spec.venvDir, cache)
	}
	target, err := os.Readlink(filepath.Join(workspace, ".venv"))
	if err != nil || filepath.Clean(target) != spec.venvDir {
		t.Fatalf(".venv link = %q, %v; want %q", target, err, spec.venvDir)
	}
}

// --- usersession_worktree.go ---------------------------------------------------

// TestUserSessionSweepWorktreesListingFailureWarns: a worktrees dir that
// cannot be listed for a reason other than absence is logged, not silent.
func TestUserSessionSweepWorktreesListingFailureWarns(t *testing.T) {
	var logs bytes.Buffer
	r := &UserSessionRuntime{logger: slog.New(slog.NewTextHandler(&logs, nil))}
	root := t.TempDir()
	t.Setenv(userSessionWorkspaceDirEnv, root)
	// The worktrees dir exists as a regular file: ReadDir fails with
	// ENOTDIR, which is not ErrNotExist.
	if err := os.WriteFile(filepath.Join(root, userSessionWorktreeDirName), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.SweepWorktrees(func(string) bool { return false })
	if !strings.Contains(logs.String(), "session worktree sweep: listing worktrees failed") {
		t.Fatalf("listing failure not logged: %s", logs.String())
	}
}

// TestUserSessionSweepWorktreesRetriesFailedRemoval: a worktree whose
// removal fails is left for the next sweep, and the sweep continues to the
// sessions after it.
func TestUserSessionSweepWorktreesRetriesFailedRemoval(t *testing.T) {
	r, _, p, _ := workspaceRuntime(t)
	ws1, ws2 := startTwoWorkspaceSessions(t, r)
	inner := p.handler
	p.handler = func(c fakePrivCall) (bool, []byte, error) {
		if len(c.argv) > 5 && c.argv[2] == userSessionWorktreeRemoveScript && strings.Contains(c.argv[5], testSessionID) {
			return true, []byte("fatal: unable to write new index file"), errors.New("exit 128")
		}
		return inner(c)
	}
	r.SweepWorktrees(func(string) bool { return false })
	// The first session's removal failed: its worktree survives for the
	// next sweep.
	if _, err := os.Lstat(filepath.Join(ws1, ".git")); err != nil {
		t.Errorf("a failed removal must leave the worktree: %v", err)
	}
	// The sweep continued past the failure and removed the second session's
	// worktree.
	if _, err := os.Lstat(ws2); err == nil {
		t.Error("the sweep stopped at the first failed removal")
	}
}

// --- pr_session_resume.go ------------------------------------------------------

// TestSendResumeKickRefusesHeadlessPane: a pane launched as a headless_turns
// shell has no interactive conversation to append to.
func TestSendResumeKickRefusesHeadlessPane(t *testing.T) {
	m, agent, typed := resumeTestManager(t)
	id, _ := m.SessionID("scanner")
	agent.claudeHeadlessTurnCmd = "claude -p --input-format stream-json"
	if err := m.SendResumeKick("scanner", "follow up", id); !errors.Is(err, ErrResumeUnsupported) {
		t.Fatalf("err = %v, want ErrResumeUnsupported", err)
	}
	if len(*typed) != 0 {
		t.Fatalf("a refused resume must type nothing, typed %q", *typed)
	}
}

// resumeQuestionFormManager is resumeTestManager with a pane that shows a
// Copilot question form until two Escapes have been sent, then the given
// settled pane. It returns the escape counter for the test to drive
// side effects off.
func resumeQuestionFormManager(t *testing.T, settled func() string) (*Manager, *AgentProcess, *[]string, *int) {
	t.Helper()
	origTimeout, origPoll := inputPromptTimeout, inputPromptPollInterval
	inputPromptTimeout = 2 * time.Second
	inputPromptPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { inputPromptTimeout, inputPromptPollInterval = origTimeout, origPoll })

	m, agent, typed := resumeTestManager(t)
	escapes := 0
	term := termSeams(m)
	term.sleepDuringPromptDismiss = func(time.Duration) {}
	term.sendKeys = func(_ *AgentProcess, keys ...string) {
		for _, k := range keys {
			if k == "Escape" {
				escapes++
			}
		}
	}
	term.captureVisiblePane = func(*AgentProcess) string {
		if escapes < 2 {
			return "❯\nCopilot needs information."
		}
		return settled()
	}
	return m, agent, typed, &escapes
}

// TestSendResumeKickDismissesQuestionForm: a resume kick waits out the
// question form (Escape, never Enter) and then delivers the follow-up.
func TestSendResumeKickDismissesQuestionForm(t *testing.T) {
	m, _, typed, escapes := resumeQuestionFormManager(t, func() string { return "❯" })
	id, _ := m.SessionID("scanner")
	if err := m.SendResumeKick("scanner", "follow up on PR 7", id); err != nil {
		t.Fatalf("SendResumeKick: %v", err)
	}
	if *escapes == 0 {
		t.Error("the question form was never dismissed")
	}
	if !strings.Contains(strings.Join(*typed, ""), "follow up on PR 7") {
		t.Fatalf("follow-up not delivered after dismissal: %q", *typed)
	}
}

// TestSendResumeKickQuestionFormAgentVanishes: the agent disappearing while
// the form is being dismissed refuses the resume rather than typing into a
// pane nobody owns.
func TestSendResumeKickQuestionFormAgentVanishes(t *testing.T) {
	m, _, typed, escapes := resumeQuestionFormManager(t, func() string { return "❯" })
	id, _ := m.SessionID("scanner")
	term := termSeams(m)
	inner := term.sendKeys
	term.sendKeys = func(a *AgentProcess, keys ...string) {
		if *escapes == 0 {
			m.mu.Lock()
			delete(m.agents, "scanner")
			m.mu.Unlock()
		}
		inner(a, keys...)
	}
	if err := m.SendResumeKick("scanner", "follow up", id); !errors.Is(err, ErrResumeSessionGone) {
		t.Fatalf("err = %v, want ErrResumeSessionGone", err)
	}
	if len(*typed) != 0 {
		t.Fatalf("a refused resume must type nothing, typed %q", *typed)
	}
}

// TestSendResumeKickQuestionFormSessionMovedOn: a session replaced while the
// form is being dismissed refuses the resume — the new conversation is not
// the one the follow-up was written for.
func TestSendResumeKickQuestionFormSessionMovedOn(t *testing.T) {
	m, agent, typed, escapes := resumeQuestionFormManager(t, func() string { return "❯" })
	id, _ := m.SessionID("scanner")
	term := termSeams(m)
	inner := term.sendKeys
	term.sendKeys = func(a *AgentProcess, keys ...string) {
		if *escapes == 0 {
			m.mu.Lock()
			agent.kickEpoch++
			m.mu.Unlock()
		}
		inner(a, keys...)
	}
	if err := m.SendResumeKick("scanner", "follow up", id); !errors.Is(err, ErrResumeSessionGone) {
		t.Fatalf("err = %v, want ErrResumeSessionGone", err)
	}
	if len(*typed) != 0 {
		t.Fatalf("a refused resume must type nothing, typed %q", *typed)
	}
}

// TestSendResumeKickQuestionFormStillWorking: a form that gives way to a
// turn still in flight is busy, not resumable.
func TestSendResumeKickQuestionFormStillWorking(t *testing.T) {
	origTimeout, origPoll := inputPromptTimeout, inputPromptPollInterval
	inputPromptTimeout = 300 * time.Millisecond
	inputPromptPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { inputPromptTimeout, inputPromptPollInterval = origTimeout, origPoll })

	m, _, typed, _ := resumeQuestionFormManager(t, func() string { return "❯\n◉ Working" })
	id, _ := m.SessionID("scanner")
	if err := m.SendResumeKick("scanner", "follow up", id); !errors.Is(err, ErrResumeBusy) {
		t.Fatalf("err = %v, want ErrResumeBusy", err)
	}
	if len(*typed) != 0 {
		t.Fatalf("a refused resume must type nothing, typed %q", *typed)
	}
}

// TestSendResumeKickReportsBusyDelivery: a pane already claimed by another
// delivery reports the resume as busy and types nothing.
func TestSendResumeKickReportsBusyDelivery(t *testing.T) {
	m, agent, typed := resumeTestManager(t)
	id, _ := m.SessionID("scanner")
	agent.kickDelivering.Store(true)
	if err := m.SendResumeKick("scanner", "follow up", id); !errors.Is(err, ErrResumeBusy) {
		t.Fatalf("err = %v, want ErrResumeBusy", err)
	}
	if len(*typed) != 0 {
		t.Fatalf("a busy delivery must type nothing, typed %q", *typed)
	}
	if agent.resumeSkipClear {
		t.Error("the one-shot skip-clear flag must be consumed by the refused delivery")
	}
}

// --- claude_credential_bridge.go -----------------------------------------------

// TestMoveAsideClaudeCredentialMissingSource: a private file that vanished
// before the move reports the underlying error and creates nothing.
func TestMoveAsideClaudeCredentialMissingSource(t *testing.T) {
	dir := t.TempDir()
	absent := filepath.Join(dir, ".credentials.json")
	_, err := moveAsideClaudeCredential(absent, time.Now())
	if err == nil || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v, want not-exist", err)
	}
	if got := staleFilesBeside(t, absent); len(got) != 0 {
		t.Errorf("stale files created for a missing source: %v", got)
	}
}

// TestMoveAsideClaudeCredentialRenameRefused: a directory that refuses the
// rename reports the error, keeps the private file in place and leaves no
// half-moved stale copy beside it.
func TestMoveAsideClaudeCredentialRenameRefused(t *testing.T) {
	requireUnprivileged(t)
	dir := t.TempDir()
	src := filepath.Join(dir, ".credentials.json")
	if err := os.WriteFile(src, bridgeTestCreds(t, "v", time.Now().Add(time.Hour).UnixMilli()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	restoreMode(t, dir)
	_, err := moveAsideClaudeCredential(src, time.Now())
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("err = %v, want permission refused", err)
	}
	if _, lerr := os.Lstat(src); lerr != nil {
		t.Fatalf("the private file must stay in place: %v", lerr)
	}
	if got := staleFilesBeside(t, src); len(got) != 0 {
		t.Errorf("stale files created despite the refused rename: %v", got)
	}
}

// --- repeat_failure_record.go --------------------------------------------------

// TestRepeatFailureCollectorDrainErrorIsReported: a collecting file that
// cannot be opened (a symlink, refused by O_NOFOLLOW) fails the collection
// loudly instead of being swallowed as an empty drain.
func TestRepeatFailureCollectorDrainErrorIsReported(t *testing.T) {
	dir := t.TempDir()
	path := RepeatFailureRecordPath(filepath.Join(dir, "home"))
	if err := EnsureRepeatFailureRecordDir(path, -1); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(target, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path+repeatFailureCollectingSuffix); err != nil {
		t.Fatal(err)
	}
	var sink repeatFailureSink
	var logs bytes.Buffer
	c := newRepeatFailureTestCollector(t, map[string]string{"worker": path}, &sink, &logs)
	if n := c.Collect(); n != 0 {
		t.Fatalf("Collect = %d, want nothing read through the symlink", n)
	}
	if !strings.Contains(logs.String(), "repeat-failure: collecting command records failed") {
		t.Fatalf("drain failure not logged: %s", logs.String())
	}
}

// TestRepeatFailureCollectorRenameRefused: a record directory that refuses
// the rename fails the collection and keeps the live file for the next
// attempt.
func TestRepeatFailureCollectorRenameRefused(t *testing.T) {
	requireUnprivileged(t)
	dir := t.TempDir()
	path := RepeatFailureRecordPath(filepath.Join(dir, "home"))
	if err := EnsureRepeatFailureRecordDir(path, -1); err != nil {
		t.Fatal(err)
	}
	if err := AppendRepeatFailureRecord(path, RepeatFailureRecord{RawCommand: "make test", Failed: true}); err != nil {
		t.Fatal(err)
	}
	recordDir := filepath.Dir(path)
	if err := os.Chmod(recordDir, 0o555); err != nil {
		t.Fatal(err)
	}
	restoreMode(t, recordDir)
	var sink repeatFailureSink
	var logs bytes.Buffer
	c := newRepeatFailureTestCollector(t, map[string]string{"worker": path}, &sink, &logs)
	if n := c.Collect(); n != 0 {
		t.Fatalf("Collect = %d, want nothing collected through the refused rename", n)
	}
	if !strings.Contains(logs.String(), "repeat-failure: collecting command records failed") {
		t.Fatalf("rename failure not logged: %s", logs.String())
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("the live record must survive for the next attempt: %v", err)
	}
}
