package agent

// Own-suite branch tests for the second slice of agent functions the
// per-function coverage gate's next-floor report lists at exactly 75.0%
// (crux#595, the floor-raise backlog, continuing agent/next_floor_test.go):
// the shared settings path that cannot even be inspected is logged and left
// alone, the bob node stop without a Cancel hook still kills the child, the
// pending-advice lookup matches by slug, the secret-env push never reaches
// tmux for an agent without a session, the kick readiness refusal names a
// TUI menu footer or a permission dialog instead of the generic reason, the
// refused prompt-timeout dump names the dialog it is stuck on, and the
// headless agy launch line passes through unchanged without an env prefix.

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/config"
)

// rejectUntrustedSharedClaudeSettings logs and leaves everything alone when
// the settings path cannot even be inspected: with a regular file standing
// where the settings directory should be, Lstat fails with ENOTDIR (not
// IsNotExist), so the ownership check is skipped rather than the file moved
// aside.
func TestRejectUntrustedSharedClaudeSettingsUninspectablePath(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	m := &Manager{logger: slog.New(slog.NewTextHandler(&logBuf, nil))}
	path := filepath.Join(blocker, "settings.json")
	m.rejectUntrustedSharedClaudeSettings("scanner", path)
	if !strings.Contains(logBuf.String(), "failed to inspect shared claude settings.json") {
		t.Errorf("log = %q, want the Lstat failure logged and swallowed", logBuf.String())
	}
	if data, err := os.ReadFile(blocker); err != nil || string(data) != "{}" {
		t.Errorf("blocker = %q, %v; want it untouched (nothing was moved onto it)", data, err)
	}
}

// stopBobNode falls back to a direct kill when the command carries no Cancel
// hook (a plain exec.Command, not an exec.CommandContext): the bob
// transcript reader's node child is still stopped, only without the
// context's cleanup path.
func TestStopBobNodeKillsWithoutCancelHook(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatalf("cannot start child: %v", err)
	}
	defer func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() }()
	stopBobNode(cmd)
	err := cmd.Wait()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.Success() {
		t.Errorf("Wait() = %v, want the child killed without a Cancel hook", err)
	}
}

// knowledgeAdvicePending answers whether a slug's advice is still pending:
// true for one on the list, false for an absent slug or an empty list.
func TestKnowledgeAdvicePendingMatchesSlug(t *testing.T) {
	pending := []crux.KnowledgeAdvice{{Slug: "repo-layout"}, {Slug: "release-process"}}
	if !knowledgeAdvicePending(pending, "release-process") {
		t.Error("knowledgeAdvicePending(pending, release-process) = false, want true for a slug on the list")
	}
	if knowledgeAdvicePending(pending, "missing") {
		t.Error("knowledgeAdvicePending(pending, missing) = true, want false for an absent slug")
	}
	if knowledgeAdvicePending(nil, "repo-layout") {
		t.Error("knowledgeAdvicePending(nil, repo-layout) = true, want false for an empty list")
	}
}

// applySecretEnv skips agents without a tmux session (and nil agents):
// without the guard a nil agent panics in tmuxBaseArgs, and a sessionless
// one would push secrets at an empty `-t` target.
func TestApplySecretEnvSkipsNilAndSessionlessAgents(t *testing.T) {
	m := busyVisibilityTestManager()
	agent := m.agents["scanner"]
	agent.tmuxSession = ""
	m.applySecretEnv(nil)
	m.applySecretEnv(agent)
}

// checkKickPromptReadyLocked refuses a kick whose pane is parked in a TUI
// menu, naming the menu footer, and one parked on a permission dialog,
// naming the dialog — not the generic no-prompt reason.
func TestCheckKickPromptReadyLockedNamesMenuAndDialog(t *testing.T) {
	m := NewManager(map[string]config.AgentConfig{
		"codex":  {Backend: "codex"},
		"claude": {Backend: "claude"},
	}, discardLogger(), ProjectContext{})
	codex := m.agents["codex"]
	claudeAgent := m.agents["claude"]

	err := m.checkKickPromptReadyLocked(codex, codexHooksMenuPane, "kick test")
	if err == nil || !strings.Contains(err.Error(), `prompt-not-ready: menu footer "esc back"`) {
		t.Errorf("menu pane: err = %v, want the menu-footer refusal", err)
	}
	err = m.checkKickPromptReadyLocked(claudeAgent, claudeReadOutsideDialogPane, "kick test")
	if err == nil || !strings.Contains(err.Error(), "CLI blocked on permission dialog: Read outside the working directories?") {
		t.Errorf("dialog pane: err = %v, want the permission-dialog refusal", err)
	}
}

// promptTimeoutAlreadyDumped reports the not-ready reason for a refused
// prompt-timeout dump: the permission dialog's reason when one owns the
// pane, the generic prompt reason otherwise.
func TestPromptTimeoutAlreadyDumpedNamesDialog(t *testing.T) {
	m := busyVisibilityTestManager()
	agent := m.agents["scanner"]
	if got, want := m.promptTimeoutAlreadyDumped(agent, "Read outside the working directories?", true),
		"CLI blocked on permission dialog: Read outside the working directories?"; got != want {
		t.Errorf("dialog reason = %q, want %q", got, want)
	}
	if got := m.promptTimeoutAlreadyDumped(agent, "", false); got != kickPromptNotReadyReason {
		t.Errorf("plain reason = %q, want %q", got, kickPromptNotReadyReason)
	}
}

// agyHeadlessFullLaunchCmd passes the launch line through unchanged when
// there is no env prefix to export into the pane shell.
func TestAgyHeadlessFullLaunchCmdWithoutPrefix(t *testing.T) {
	if got := agyHeadlessFullLaunchCmd("", "agy --headless"); got != "agy --headless" {
		t.Errorf("empty prefix: got %q, want the launch command unchanged", got)
	}
	if got := agyHeadlessFullLaunchCmd("  \t", "agy --headless"); got != "agy --headless" {
		t.Errorf("blank prefix: got %q, want the launch command unchanged", got)
	}
	if got, want := agyHeadlessFullLaunchCmd("KEY='v'", "agy --headless"), "export KEY='v'; agy --headless"; got != want {
		t.Errorf("prefix: got %q, want %q", got, want)
	}
}
