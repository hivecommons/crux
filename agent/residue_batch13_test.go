package agent

// Own-suite branch tests for the agent functions whose entries
// .github/function-coverage-baseline.txt still carried verbatim from the
// gate's first scored run (crux#595, batch 13): the headless claude and agy
// kick deliveries' write, prompt-file and abandonment arms, the startup
// kick's readiness-timeout, drop, queued-prompt and mention-substitution
// arms, deliverQueuedKick's sandbox-refusal, sandbox-capacity and dispatch
// settle arms, the boot workspace lock's listing and per-clone failure arms,
// and the session worktree creation's hand-over, script and filesystem
// failure arms.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/config"
)

// --- claude_headless.go -----------------------------------------------------

// TestDeliverClaudeHeadlessKickLockedArms drives every failure return of the
// headless claude delivery directly: a kick racing the first launch (no
// per-kick claude line built yet), each pane write failing, the prompt file
// being unwritable, and the session being restarted under the delivery's
// unlocked pauses.
func TestDeliverClaudeHeadlessKickLockedArms(t *testing.T) {
	writeErr := errors.New("tmux transport unavailable")

	// A kick that races the first launch has no headless claude line to run;
	// it is refused rather than typed blind.
	m, a, _ := kickLogTestManager(t, "")
	m.mu.Lock()
	err := m.deliverClaudeHeadlessKickLocked(a, "task", "send-kick", false)
	m.mu.Unlock()
	if !errors.Is(err, errClaudeHeadlessNotLaunched) {
		t.Fatalf("unbuilt claude line err = %v, want errClaudeHeadlessNotLaunched", err)
	}
	if a.KicksUndeliverable != 1 || a.LastKick != nil {
		t.Fatalf("refused kick marked undeliverable=%d lastKick=%v, want 1 and none", a.KicksUndeliverable, a.LastKick)
	}

	promptFile := filepath.Join(agentStateDir, fmt.Sprintf(".hive-claude-prompt-%s.txt", "scanner"))
	for _, tc := range []struct {
		name   string
		key    string // the SendKeys call that fails
		lit    bool   // the literal send fails
		bumpAt string // the write after which the session restarts
		badDir bool   // the prompt file path is a directory
	}{
		{name: "clear input", key: "C-u"},
		{name: "abandoned at setup", bumpAt: "C-u"},
		{name: "write headless prompt", badDir: true},
		{name: "send text", lit: true},
		{name: "abandoned before submit", bumpAt: "literal"},
		{name: "submit prompt", key: "Enter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, a, _ := kickLogTestManager(t, "")
			a.claudeHeadlessTurnCmd = "'claude' '--model' 'qwen'"
			term := termSeams(m)
			if tc.key != "" {
				term.sendKeysErr = func(_ *AgentProcess, keys ...string) error {
					if len(keys) == 1 && keys[0] == tc.key {
						return writeErr
					}
					return nil
				}
			}
			if tc.lit {
				term.sendLiteralErr = func(*AgentProcess, string) error { return writeErr }
			}
			switch tc.bumpAt {
			case "C-u":
				term.sendKeys = func(_ *AgentProcess, keys ...string) {
					if len(keys) == 1 && keys[0] == "C-u" {
						a.kickEpoch++
					}
				}
			case "literal":
				term.sendLiteral = func(*AgentProcess, string) { a.kickEpoch++ }
			}
			if tc.badDir {
				_ = os.RemoveAll(promptFile)
				if err := os.Mkdir(promptFile, 0o700); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.RemoveAll(promptFile) })
			}
			m.mu.Lock()
			err := m.deliverClaudeHeadlessKickLocked(a, "task", "send-kick", false)
			m.mu.Unlock()
			switch {
			case tc.bumpAt != "":
				if !errors.Is(err, errKickCancelledByRestart) {
					t.Fatalf("err = %v, want errKickCancelledByRestart", err)
				}
			case tc.badDir:
				if err == nil || !strings.Contains(err.Error(), "write headless prompt") {
					t.Fatalf("err = %v, want the prompt write failure", err)
				}
			default:
				if !errors.Is(err, writeErr) {
					t.Fatalf("err = %v, want the transport error", err)
				}
			}
			if a.LastKick != nil || len(a.KickHistory) != 0 {
				t.Fatal("failed headless delivery recorded a successful kick")
			}
		})
	}
}

// TestDeliverClaudeHeadlessKickLockedDelivers covers the success path: the
// turn command is typed, submitted, and the kick bookkeeping records it.
func TestDeliverClaudeHeadlessKickLockedDelivers(t *testing.T) {
	m, a, _ := kickLogTestManager(t, "")
	a.claudeHeadlessTurnCmd = "'claude' '--model' 'qwen'"
	a.Config.ClearOnKick = true
	t.Cleanup(func() { _ = os.Remove(filepath.Join(agentStateDir, fmt.Sprintf(".hive-claude-prompt-%s.txt", a.Name))) })
	var typed []string
	term := termSeams(m)
	term.sendLiteral = func(_ *AgentProcess, text string) { typed = append(typed, text) }
	term.sendKeys = func(_ *AgentProcess, keys ...string) {
		if len(keys) == 1 && keys[0] == "Enter" {
			typed = append(typed, "Enter")
		}
	}
	m.mu.Lock()
	err := m.deliverClaudeHeadlessKickLocked(a, "do the work", "send-kick", false)
	m.mu.Unlock()
	if err != nil {
		t.Fatalf("delivery err = %v", err)
	}
	// The headless claude CLI talks to an inference route, so the recorded
	// message carries the action-forcing suffix; the prompt itself went to
	// the prompt file, not the pane.
	if a.LastKick == nil || !strings.HasPrefix(a.LastKickMessage, "do the work") || len(a.KickHistory) != 1 {
		t.Fatalf("bookkeeping: lastKick=%v message=%q history=%d", a.LastKick, a.LastKickMessage, len(a.KickHistory))
	}
	if a.KicksUndeliverable != 0 || a.kickDelivering.Load() {
		t.Fatalf("undeliverable=%d delivering=%v after success", a.KicksUndeliverable, a.kickDelivering.Load())
	}
	// ClearOnKick maps to a new session: the typed turn command carries
	// --new-session, and the prompt reached the pane through the literal send.
	joined := strings.Join(typed, "\n")
	if !strings.Contains(joined, "--new-session") {
		t.Errorf("typed command lacks --new-session for ClearOnKick:\n%s", joined)
	}
	if !strings.Contains(joined, "claude-turn") {
		t.Errorf("typed command lacks the claude-turn runner:\n%s", joined)
	}
	if !strings.Contains(joined, "Enter") {
		t.Errorf("the turn was never submitted:\n%s", joined)
	}
}

// --- manager_kick.go --------------------------------------------------------

// TestDeliverAgyHeadlessKickLockedArms drives every failure return of the
// headless agy delivery: each pane write failing, the prompt file being
// unwritable, and the session being restarted under the delivery's unlocked
// pauses.
func TestDeliverAgyHeadlessKickLockedArms(t *testing.T) {
	writeErr := errors.New("tmux transport unavailable")
	promptFile := filepath.Join(agentStateDir, fmt.Sprintf(".hive-agy-prompt-%s.txt", "scanner"))
	for _, tc := range []struct {
		name   string
		key    string
		lit    bool
		bumpAt string
		badDir bool
	}{
		{name: "clear input", key: "C-u"},
		{name: "abandoned at setup", bumpAt: "C-u"},
		{name: "write headless prompt", badDir: true},
		{name: "send text", lit: true},
		{name: "abandoned before submit", bumpAt: "literal"},
		{name: "submit prompt", key: "Enter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, a, _ := kickLogTestManager(t, "")
			term := termSeams(m)
			if tc.key != "" {
				term.sendKeysErr = func(_ *AgentProcess, keys ...string) error {
					if len(keys) == 1 && keys[0] == tc.key {
						return writeErr
					}
					return nil
				}
			}
			if tc.lit {
				term.sendLiteralErr = func(*AgentProcess, string) error { return writeErr }
			}
			switch tc.bumpAt {
			case "C-u":
				term.sendKeys = func(_ *AgentProcess, keys ...string) {
					if len(keys) == 1 && keys[0] == "C-u" {
						a.kickEpoch++
					}
				}
			case "literal":
				term.sendLiteral = func(*AgentProcess, string) { a.kickEpoch++ }
			}
			if tc.badDir {
				_ = os.RemoveAll(promptFile)
				if err := os.Mkdir(promptFile, 0o700); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.RemoveAll(promptFile) })
			}
			m.mu.Lock()
			err := m.deliverAgyHeadlessKickLocked(a, "task", "send-kick")
			m.mu.Unlock()
			switch {
			case tc.bumpAt != "":
				if !errors.Is(err, errKickCancelledByRestart) {
					t.Fatalf("err = %v, want errKickCancelledByRestart", err)
				}
			case tc.badDir:
				if err == nil || !strings.Contains(err.Error(), "write headless prompt") {
					t.Fatalf("err = %v, want the prompt write failure", err)
				}
			default:
				if !errors.Is(err, writeErr) {
					t.Fatalf("err = %v, want the transport error", err)
				}
			}
			if a.LastKick != nil || len(a.KickHistory) != 0 {
				t.Fatal("failed headless delivery recorded a successful kick")
			}
		})
	}
}

// TestDeliverAgyHeadlessKickLockedDelivers covers the agy success path: the
// turn command is typed and submitted, and the kick is recorded.
func TestDeliverAgyHeadlessKickLockedDelivers(t *testing.T) {
	m, a, _ := kickLogTestManager(t, "")
	t.Cleanup(func() { _ = os.Remove(filepath.Join(agentStateDir, fmt.Sprintf(".hive-agy-prompt-%s.txt", a.Name))) })
	var typed []string
	term := termSeams(m)
	term.sendLiteral = func(_ *AgentProcess, text string) { typed = append(typed, text) }
	term.sendKeys = func(_ *AgentProcess, keys ...string) {
		if len(keys) == 1 && keys[0] == "Enter" {
			typed = append(typed, "Enter")
		}
	}
	m.mu.Lock()
	err := m.deliverAgyHeadlessKickLocked(a, "do the work", "send-kick")
	m.mu.Unlock()
	if err != nil {
		t.Fatalf("delivery err = %v", err)
	}
	if a.LastKick == nil || !strings.HasPrefix(a.LastKickMessage, "do the work") || len(a.KickHistory) != 1 {
		t.Fatalf("bookkeeping: lastKick=%v message=%q history=%d", a.LastKick, a.LastKickMessage, len(a.KickHistory))
	}
	joined := strings.Join(typed, "\n")
	if !strings.Contains(joined, "agy-turn") {
		t.Errorf("typed command lacks the agy-turn runner:\n%s", joined)
	}
	if !strings.Contains(joined, "Enter") {
		t.Errorf("the turn was never submitted:\n%s", joined)
	}
}

// startupKickTestManager is kickLogTestManager with the readiness deadlines
// shrunk: these tests drive the drops and the deliveries, not the waits.
func startupKickTestManager(t *testing.T, pane string) (*Manager, *AgentProcess) {
	t.Helper()
	origReady, origReadyPoll := cliReadyTimeout, cliReadyPollInterval
	origPrompt, origPromptPoll := inputPromptTimeout, inputPromptPollInterval
	cliReadyTimeout, cliReadyPollInterval = 300*time.Millisecond, 20*time.Millisecond
	inputPromptTimeout, inputPromptPollInterval = 300*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() {
		cliReadyTimeout, cliReadyPollInterval = origReady, origReadyPoll
		inputPromptTimeout, inputPromptPollInterval = origPrompt, origPromptPoll
	})
	m, a, _ := kickLogTestManager(t, "")
	termSeams(m).captureVisiblePane = func(*AgentProcess) string { return pane }
	return m, a
}

// TestDeliverStartupKickDropArms covers every way a startup kick is dropped:
// the launch context cancelled while waiting, the CLI never becoming ready,
// the input prompt never appearing, the agent restarted or stopped while
// waiting, and an empty prompt with nothing queued to substitute.
func TestDeliverStartupKickDropArms(t *testing.T) {
	// A cancelled launch context drops the kick at once, without charging a
	// failure to the next launch.
	m, a := startupKickTestManager(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.deliverStartupKick(ctx, a, "bootstrap", a.launchGen)
	if a.LastKick != nil || a.ConsecutiveKickFailures != 0 {
		t.Fatalf("cancelled launch: lastKick=%v failures=%d, want none", a.LastKick, a.ConsecutiveKickFailures)
	}

	// The CLI never shows a marker: the drop is recorded as a failure.
	m, a = startupKickTestManager(t, "")
	m.deliverStartupKick(context.Background(), a, "bootstrap", a.launchGen)
	if a.ConsecutiveKickFailures != 1 || a.LastKick != nil {
		t.Fatalf("CLI never ready: failures=%d lastKick=%v, want 1 and none", a.ConsecutiveKickFailures, a.LastKick)
	}

	// The CLI shows a marker but never an input prompt.
	m, a = startupKickTestManager(t, "Copilot is starting up")
	m.deliverStartupKick(context.Background(), a, "bootstrap", a.launchGen)
	if a.ConsecutiveKickFailures != 1 || a.LastKick != nil {
		t.Fatalf("prompt never reached: failures=%d lastKick=%v, want 1 and none", a.ConsecutiveKickFailures, a.LastKick)
	}

	// A relaunch while waiting makes this kick stale: dropped, not failed.
	m, a = startupKickTestManager(t, "❯")
	m.deliverStartupKick(context.Background(), a, "bootstrap", a.launchGen+1)
	if a.LastKick != nil || a.ConsecutiveKickFailures != 0 {
		t.Fatalf("stale generation: lastKick=%v failures=%d, want none", a.LastKick, a.ConsecutiveKickFailures)
	}

	// The agent vanishing while waiting drops the kick the same way.
	m, a = startupKickTestManager(t, "❯")
	m.mu.Lock()
	delete(m.agents, a.Name)
	m.mu.Unlock()
	m.deliverStartupKick(context.Background(), a, "bootstrap", a.launchGen)
	if a.LastKick != nil || a.ConsecutiveKickFailures != 0 {
		t.Fatalf("agent gone: lastKick=%v failures=%d, want none", a.LastKick, a.ConsecutiveKickFailures)
	}

	// An agent stopped while waiting is not kicked either.
	m, a = startupKickTestManager(t, "❯")
	m.mu.Lock()
	a.State = StateStopped
	m.mu.Unlock()
	m.deliverStartupKick(context.Background(), a, "bootstrap", a.launchGen)
	if a.LastKick != nil || a.ConsecutiveKickFailures != 0 {
		t.Fatalf("agent stopped: lastKick=%v failures=%d, want none", a.LastKick, a.ConsecutiveKickFailures)
	}

	// An empty prompt with nothing queued delivers nothing.
	m, a = startupKickTestManager(t, "❯")
	m.deliverStartupKick(context.Background(), a, "", a.launchGen)
	if a.LastKick != nil || a.ConsecutiveKickFailures != 0 {
		t.Fatalf("empty prompt: lastKick=%v failures=%d, want none", a.LastKick, a.ConsecutiveKickFailures)
	}
}

// TestDeliverStartupKickDelivers covers the delivery arms: the bootstrap
// prompt itself, a kick queued while startup owned delivery (with and without
// its own source), the oldest mention kick substituting the bootstrap, a
// failed delivery charging a failure, and bob's extra settle window.
func TestDeliverStartupKickDelivers(t *testing.T) {
	// The bootstrap prompt is delivered once the pane is ready.
	m, a := startupKickTestManager(t, "❯")
	m.deliverStartupKick(context.Background(), a, "bootstrap prompt", a.launchGen)
	if a.LastKick == nil || !strings.HasPrefix(a.LastKickMessage, "bootstrap prompt") || a.LastKickSource != startupKickTrigger {
		t.Fatalf("bookkeeping: lastKick=%v message=%q source=%q", a.LastKick, a.LastKickMessage, a.LastKickSource)
	}

	// A kick queued while startup owned delivery replaces the bootstrap and
	// keeps its own source.
	m, a = startupKickTestManager(t, "❯")
	a.pendingStartupKick = "queued task"
	a.pendingStartupSource = "send-kick"
	m.deliverStartupKick(context.Background(), a, "bootstrap prompt", a.launchGen)
	if !strings.HasPrefix(a.LastKickMessage, "queued task") || a.LastKickSource != "send-kick" || a.pendingStartupKick != "" {
		t.Fatalf("queued kick: message=%q source=%q pending=%q", a.LastKickMessage, a.LastKickSource, a.pendingStartupKick)
	}

	// A queued kick without a source falls back to the send-kick trigger.
	m, a = startupKickTestManager(t, "❯")
	a.pendingStartupKick = "queued task"
	m.deliverStartupKick(context.Background(), a, "bootstrap prompt", a.launchGen)
	if !strings.HasPrefix(a.LastKickMessage, "queued task") || a.LastKickSource != "send-kick" {
		t.Fatalf("sourceless queued kick: message=%q source=%q", a.LastKickMessage, a.LastKickSource)
	}

	// The oldest mention kick supersedes the bootstrap and leaves the queue.
	m, a = startupKickTestManager(t, "❯")
	a.deferredMentionKicks = []deferredKick{
		{message: "first mention", source: "mention:7"},
		{message: "second mention", source: "mention:8"},
	}
	m.deliverStartupKick(context.Background(), a, "bootstrap prompt", a.launchGen)
	if !strings.HasPrefix(a.LastKickMessage, "first mention") || a.LastKickSource != "mention:7" {
		t.Fatalf("mention substitution: message=%q source=%q", a.LastKickMessage, a.LastKickSource)
	}
	if len(a.deferredMentionKicks) != 1 || a.deferredMentionKicks[0].message != "second mention" {
		t.Fatalf("delivered mention not removed from the queue: %+v", a.deferredMentionKicks)
	}

	// A delivery that fails charges a kick failure and leaves the queue
	// intact for the next cadence kick.
	m, a = startupKickTestManager(t, "❯")
	termSeams(m).sendLiteralErr = func(*AgentProcess, string) error { return errors.New("send failed") }
	m.deliverStartupKick(context.Background(), a, "bootstrap prompt", a.launchGen)
	if a.LastKick != nil || a.ConsecutiveKickFailures != 1 || a.LastKickError == "" {
		t.Fatalf("failed delivery: lastKick=%v failures=%d lastErr=%q", a.LastKick, a.ConsecutiveKickFailures, a.LastKickError)
	}

	// bob waits out its input-handler settle window before the delivery.
	m, a = startupKickTestManager(t, "❯")
	a.Config.Backend = "bob"
	m.deliverStartupKick(context.Background(), a, "bootstrap prompt", a.launchGen)
	if a.LastKick == nil || !strings.HasPrefix(a.LastKickMessage, "bootstrap prompt") {
		t.Fatalf("bob delivery: lastKick=%v message=%q", a.LastKick, a.LastKickMessage)
	}
}

// --- kick_queue.go ----------------------------------------------------------

// TestDeliverQueuedKickSandboxArms covers the sandbox half of the queue's
// synchronous SendKickAsync twin: an unconfigured sandbox refuses the kick
// with the validation error, and a sandbox at its concurrency cap reports the
// requeue sentinel (ErrAgentBusy) rather than failing the kick.
func TestDeliverQueuedKickSandboxArms(t *testing.T) {
	yes := true
	sbxConfig := config.AgentConfig{Backend: "claude", Sandbox: &config.AgentSandboxOverride{Enabled: &yes}}
	project := ProjectContext{Org: "acme", PrimaryRepoName: "acme/widgets"}

	// No image configured: the kick is refused with the validation error.
	m := NewManager(map[string]config.AgentConfig{"sbx": sbxConfig}, discardLogger(), project)
	m.SetSandboxConfig(config.AgentSandboxConfig{Enabled: true})
	m.mu.Lock()
	m.agents["sbx"].State = StateIdle
	m.mu.Unlock()
	err := m.deliverQueuedKick("sbx", "hi")
	if err == nil || !strings.Contains(err.Error(), "sandbox image is not configured") {
		t.Fatalf("unconfigured sandbox err = %v, want the image validation failure", err)
	}
	if errors.Is(err, crux.ErrAgentBusy) {
		t.Fatalf("a validation refusal must not read as busy: %v", err)
	}

	// Every workspace slot taken between the idle check and delivery: the
	// kick is requeued, not failed.
	m = NewManager(map[string]config.AgentConfig{"sbx": sbxConfig}, discardLogger(), project)
	m.SetSandboxConfig(config.AgentSandboxConfig{Enabled: true, Image: "localhost/sbx:dev", MaxConcurrent: 1})
	m.mu.Lock()
	m.agents["sbx"].State = StateIdle
	m.sandboxActive = 1
	m.mu.Unlock()
	err = m.deliverQueuedKick("sbx", "hi")
	if !errors.Is(err, crux.ErrAgentBusy) || !strings.Contains(err.Error(), "sandbox concurrency cap reached") {
		t.Fatalf("sandbox at capacity err = %v, want ErrAgentBusy naming the cap", err)
	}
}

// TestDeliverQueuedKickSettlesDispatch covers the pane half: a delivery that
// succeeds settles the dispatch slot as delivered, and a failed pane write
// settles it as failed with the error, so the pump records the outcome
// instead of leaving the slot pending.
func TestDeliverQueuedKickSettlesDispatch(t *testing.T) {
	origExists := tmuxSessionExists
	tmuxSessionExists = func(*Manager, *AgentProcess) (bool, error) { return true, nil }
	t.Cleanup(func() { tmuxSessionExists = origExists })

	newRunning := func(t *testing.T) (*Manager, *AgentProcess) {
		t.Helper()
		m := NewManager(map[string]config.AgentConfig{kqTestAgent: {Backend: "claude"}}, discardLogger(), ProjectContext{})
		m.mu.Lock()
		defer m.mu.Unlock()
		a := m.agents[kqTestAgent]
		a.State = StateRunning
		a.tmuxSession = kqTestSession
		return m, a
	}

	// Delivered: the slot settles delivered and the kick is recorded.
	m, a := newRunning(t)
	termSeams(m).captureVisiblePane = func(*AgentProcess) string { return "❯" }
	if err := m.deliverQueuedKick(kqTestAgent, "task"); err != nil {
		t.Fatalf("deliverQueuedKick: %v", err)
	}
	d, ok := m.KickDispatchState(kqTestAgent)
	if !ok || d.Phase != KickPhaseDelivered || d.Error != "" {
		t.Fatalf("dispatch = %+v ok=%v, want delivered", d, ok)
	}
	m.mu.RLock()
	msg, failures := a.LastKickMessage, a.ConsecutiveKickFailures
	m.mu.RUnlock()
	if !strings.HasPrefix(msg, "task") || failures != 0 {
		t.Fatalf("message=%q failures=%d, want the delivered task and no failures", msg, failures)
	}

	// Failed: the pane write fails, the slot settles failed with the error,
	// and the failure is charged to the agent.
	m, a = newRunning(t)
	term := termSeams(m)
	term.captureVisiblePane = func(*AgentProcess) string { return "❯" }
	term.sendLiteralErr = func(*AgentProcess, string) error { return errors.New("send failed") }
	if err := m.deliverQueuedKick(kqTestAgent, "task"); err == nil {
		t.Fatal("a failed pane write reported success")
	}
	d, ok = m.KickDispatchState(kqTestAgent)
	if !ok || d.Phase != KickPhaseFailed || d.Error == "" {
		t.Fatalf("dispatch = %+v ok=%v, want failed with the error", d, ok)
	}
	m.mu.RLock()
	failures := a.ConsecutiveKickFailures
	m.mu.RUnlock()
	if failures != 1 {
		t.Fatalf("failures = %d, want 1", failures)
	}
}

// --- usersession_worktree.go ------------------------------------------------

// TestSecureWorkspacesFailureArms covers the boot lock's failure arms: a
// workspace root that cannot be listed, an org directory that cannot be read,
// and a clone whose lock fails — each reported and skipped without stopping
// the sweep, and a failed lock is not recorded as secured.
func TestSecureWorkspacesFailureArms(t *testing.T) {
	// A missing root is the fresh-install case: nothing to lock, no report.
	r, _, p, _ := workspaceRuntime(t)
	t.Setenv(userSessionWorkspaceDirEnv, filepath.Join(t.TempDir(), "absent"))
	r.SecureWorkspaces()
	if n := len(privCallsWithScript(p, userSessionWorkspaceSecureScript)); n != 0 {
		t.Fatalf("lock ran %d times with no workspace root, want 0", n)
	}

	// A root that is not a directory at all is reported.
	r, _, p, _ = workspaceRuntime(t)
	fileRoot := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(fileRoot, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(userSessionWorkspaceDirEnv, fileRoot)
	logs := &syncBuffer{}
	r.logger = slog.New(slog.NewTextHandler(logs, nil))
	r.SecureWorkspaces()
	if !strings.Contains(logs.String(), "listing shared clones to lock failed") {
		t.Fatalf("an unlistable root was not reported; log:\n%s", logs.String())
	}
	if n := len(privCallsWithScript(p, userSessionWorkspaceSecureScript)); n != 0 {
		t.Fatalf("lock ran %d times against a file root, want 0", n)
	}

	// An org directory that cannot be read is reported and skipped.
	r, _, p, _ = workspaceRuntime(t)
	dirRoot := t.TempDir()
	t.Setenv(userSessionWorkspaceDirEnv, dirRoot)
	if err := os.MkdirAll(filepath.Join(dirRoot, "acme"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dirRoot, "other", "thing"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dirRoot, "acme"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(dirRoot, "acme"), 0o700) })
	logs = &syncBuffer{}
	r.logger = slog.New(slog.NewTextHandler(logs, nil))
	r.SecureWorkspaces()
	if !strings.Contains(logs.String(), filepath.Join(dirRoot, "acme")) {
		t.Fatalf("the unreadable org was not reported; log:\n%s", logs.String())
	}
	if n := len(privCallsWithScript(p, userSessionWorkspaceSecureScript)); n != 1 {
		t.Fatalf("lock ran %d times, want only the readable org's clone", n)
	}

	// A clone whose lock fails is reported and skipped, and the next clone
	// still locks; the failed one is not recorded as secured.
	r, _, p, _ = workspaceRuntime(t)
	dirRoot = t.TempDir()
	t.Setenv(userSessionWorkspaceDirEnv, dirRoot)
	for _, repo := range []string{"widgets", "gadgets"} {
		if err := os.MkdirAll(filepath.Join(dirRoot, "acme", repo), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	inner := p.handler
	p.handler = func(c fakePrivCall) (bool, []byte, error) {
		if len(c.argv) > 4 && c.argv[2] == userSessionWorkspaceSecureScript && strings.HasSuffix(c.argv[4], "widgets") {
			return true, []byte("chmod: Operation not permitted"), errors.New("exit 1")
		}
		return inner(c)
	}
	logs = &syncBuffer{}
	r.logger = slog.New(slog.NewTextHandler(logs, nil))
	r.SecureWorkspaces()
	if !strings.Contains(logs.String(), "locking a shared clone's git config failed") {
		t.Fatalf("the failed lock was not reported; log:\n%s", logs.String())
	}
	r.workspaceMu.Lock()
	_, widgetsSecured := r.securedClones[filepath.Join(dirRoot, "acme", "widgets")]
	_, gadgetsSecured := r.securedClones[filepath.Join(dirRoot, "acme", "gadgets")]
	r.workspaceMu.Unlock()
	if widgetsSecured || !gadgetsSecured {
		t.Fatalf("secured = widgets:%v gadgets:%v, want only the clone whose lock succeeded", widgetsSecured, gadgetsSecured)
	}
}

// TestEnsureWorktreeArms covers the session worktree creation's failure and
// resume arms: parents that cannot be created, a worktree path that cannot
// exist, the root hand-over and the worktree add script failing, the shared
// clone gone, a resume of an existing worktree, and the fresh add.
func TestEnsureWorktreeArms(t *testing.T) {
	const org = "acme"
	clone := func(root string) string { return filepath.Join(root, org, "widgets") }

	// Fresh add: root hands the directory over, the session uid adds the
	// worktree, and the spek markers are cleared for the new tree.
	r, _, _, _ := workspaceRuntime(t)
	root := userSessionWorkspaceRoot()
	ws, err := r.ensureWorktree(testSessionID, testSessionUID, org, "widgets", clone(root))
	if err != nil {
		t.Fatalf("ensureWorktree: %v", err)
	}
	if want := userSessionWorktreeDir(testSessionID, org, "widgets"); ws != want {
		t.Fatalf("ws = %q, want %q", ws, want)
	}
	if _, err := os.Lstat(filepath.Join(ws, ".git")); err != nil {
		t.Fatalf("the added worktree has no .git: %v", err)
	}

	// Resume: the add script reports the worktree was already there, so no
	// new one is made and the same path is returned.
	ws, err = r.ensureWorktree(testSessionID, testSessionUID, org, "widgets", clone(root))
	if err != nil {
		t.Fatalf("resume ensureWorktree: %v", err)
	}
	if want := userSessionWorktreeDir(testSessionID, org, "widgets"); ws != want {
		t.Fatalf("resume ws = %q, want %q", ws, want)
	}

	// The shared clone is gone: the start fails naming the clone.
	r, _, p, _ := workspaceRuntime(t)
	root = userSessionWorkspaceRoot()
	inner := p.handler
	p.handler = func(c fakePrivCall) (bool, []byte, error) {
		if len(c.argv) > 2 && c.argv[2] == userSessionWorktreeAddScript {
			return true, []byte(userSessionWorktreeCloneGoneLine + "\n"), nil
		}
		return inner(c)
	}
	if _, err := r.ensureWorktree(testSecondSessionID, testSessionUID, org, "widgets", clone(root)); err == nil || !strings.Contains(err.Error(), "has no .git") {
		t.Fatalf("gone clone err = %v, want the clone-gone failure", err)
	}

	// The worktree add script fails: the start fails naming git worktree add.
	r, _, p, _ = workspaceRuntime(t)
	root = userSessionWorkspaceRoot()
	inner = p.handler
	p.handler = func(c fakePrivCall) (bool, []byte, error) {
		if len(c.argv) > 2 && c.argv[2] == userSessionWorktreeAddScript {
			return true, []byte("fatal: not a git repository"), errors.New("exit 128")
		}
		return inner(c)
	}
	if _, err := r.ensureWorktree(testSecondSessionID, testSessionUID, org, "widgets", clone(root)); err == nil || !strings.Contains(err.Error(), "git worktree add") {
		t.Fatalf("add failure err = %v, want the git worktree add failure", err)
	}

	// The root hand-over fails: the start fails naming the hand-over.
	r, _, p, _ = workspaceRuntime(t)
	root = userSessionWorkspaceRoot()
	inner = p.handler
	p.handler = func(c fakePrivCall) (bool, []byte, error) {
		if len(c.argv) > 2 && c.argv[2] == userSessionWorktreeOwnScript {
			return true, nil, errors.New("exit 1")
		}
		return inner(c)
	}
	if _, err := r.ensureWorktree(testSecondSessionID, testSessionUID, org, "widgets", clone(root)); err == nil || !strings.Contains(err.Error(), "handing the worktree to the session") {
		t.Fatalf("hand-over failure err = %v, want the hand-over failure", err)
	}

	// A worktrees directory that cannot be created fails the start.
	r, _, _, _ = workspaceRuntime(t)
	root = userSessionWorkspaceRoot()
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, userSessionWorktreeDirName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ensureWorktree(testSecondSessionID, testSessionUID, org, "widgets", clone(root)); err == nil || !strings.Contains(err.Error(), "creating") {
		t.Fatalf("unwritable worktrees dir err = %v, want the creating failure", err)
	}

	// A worktree path the filesystem refuses (a name past the component
	// limit) fails the start rather than hanging the session.
	r, _, _, _ = workspaceRuntime(t)
	root = userSessionWorkspaceRoot()
	if _, err := r.ensureWorktree(testSecondSessionID, testSessionUID, org, strings.Repeat("a", 300), clone(root)); err == nil || !strings.Contains(err.Error(), "creating") {
		t.Fatalf("overlong name err = %v, want the creating failure", err)
	}
}
