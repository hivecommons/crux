package agent

// Own-suite branch tests for the agent functions whose entries
// .github/function-coverage-baseline.txt still carried verbatim from the
// gate's first scored run (crux#595, batch 14): the pane poller's
// approval-denial, provider-error, rate-limit-relaunch, login-streak heal,
// bob-key-rejection, TLS-restart and model-fallback arms, and the copilot
// hang diagnostic's su-exec session failure, ENOEXEC parking, mid-loop
// cancellation and durable-token restore arms. setupCodexHome's entry is
// dropped in the same commit on the gate's own cleanup hint: its package's
// suite has since carried it over the floor (79.3%).

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux/config"
)

// b14Filtered computes the pane lines the poller keeps from a capture — the
// same split/trim/drop-blank loop pollTmuxOutputForAgent runs — so a test can
// pre-seed agent.lastPaneCapture with exactly the lines the next identical
// capture will produce.
func b14Filtered(output string) []string {
	var filtered []string
	for _, line := range strings.Split(output, "\n") {
		if trimmed := strings.TrimRight(line, " \t"); trimmed != "" {
			filtered = append(filtered, trimmed)
		}
	}
	return filtered
}

// b14QuietPane pre-seeds the agent's capture state so the poller's next
// identical capture does not move LastPaneChange: samePaneCapture matches,
// so the quiet-output windows (tokenRestartQuietWindow for the login heal,
// agentIsProducing for the TLS restart) read "this pane has been silent for
// minutes", which is the state a genuinely stuck pane is in by the time the
// detectors fire in production. Without the pre-seed the FIRST capture always
// counts as a change (lastPaneCapture starts nil), and every detector that
// trusts recent output vetoes its restart.
func b14QuietPane(t *testing.T, m *Manager, agent *AgentProcess) {
	t.Helper()
	out := m.captureTmuxPaneForAgent(agent)
	agent.paneMu.Lock()
	agent.lastPaneCapture = b14Filtered(out)
	agent.LastPaneChange = time.Now().Add(-3 * time.Minute)
	agent.paneMu.Unlock()
}

// b14RestartReason polls for the agent's restart to settle and returns the
// recorded reason. The poller fires its restarts from their own goroutine, so
// the test must wait for the relaunch the way the diagnostic tests do rather
// than assert immediately.
func b14RestartReason(t *testing.T, m *Manager, agent *AgentProcess, wantCount int, logs *syncBuffer) string {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		m.mu.RLock()
		count, reason := agent.RestartCount, agent.LastRestartReason
		m.mu.RUnlock()
		if count == wantCount {
			return reason
		}
		if time.Now().After(deadline) {
			t.Fatalf("restart never settled (RestartCount=%d, want %d); log:\n%s", count, wantCount, logs.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// TestPollTmuxOutputForAgent_ApprovalDenied pins the poller's
// assisted-approval branch: a pane tail carrying the judge's refusal (and the
// Feedback: line below it) must surface as the agent's LastError, so a kick
// that was denied by the approval judge is visible as a blocked outcome
// rather than silently producing nothing.
func TestPollTmuxOutputForAgent_ApprovalDenied(t *testing.T) {
	if !tmuxAvailable() {
		t.Skip("tmux not available")
	}
	session := "hive-b14deny"
	logs := &syncBuffer{}
	m := NewManager(map[string]config.AgentConfig{"b14deny": {Backend: "copilot"}},
		slog.New(slog.NewTextHandler(logs, nil)), ProjectContext{})
	forceSharedUID(t, m, "b14deny")
	m.mu.RLock()
	agent := m.agents["b14deny"]
	m.mu.RUnlock()
	agent.tmuxSession = session
	// The refusal and its Feedback line are static fixture content, so the
	// pane is printed by the session's own shell command rather than typed
	// through paneInject: the typed echo paneInject relies on is host- and
	// shell-dependent, and the macOS lane's first run of this batch saw the
	// refusal line reach the pane while the Feedback line never did — the
	// denial surfaced as LastError without the judge's explanation, and the
	// test (plus the darwin coverage step reading its log) went red. Same
	// printf shape as the codex model-access case in
	// TestPollTmuxOutputForAgent_ProviderErrorMarks below, which is green on
	// both lanes: printf paints the pane verbatim and sleep holds it open.
	if err := testTmuxCommand("new-session", "-d",
		"-x", strconv.Itoa(defaultTmuxPaneWidth), "-y", strconv.Itoa(defaultTmuxPaneHeight),
		"-s", session,
		"printf '%s\\n' 'permission denied because the assisted approval check did not approve this request' 'Feedback: the request was too risky'; sleep 60").Run(); err != nil {
		t.Skipf("cannot create tmux session: %v", err)
	}
	t.Cleanup(func() { _ = testTmuxCommand("kill-session", "-t", session).Run() })

	ctx, cancel := context.WithTimeout(context.Background(), 4500*time.Millisecond)
	defer cancel()
	m.pollTmuxOutputForAgent(agent, ctx)

	if !strings.Contains(agent.LastError, "blocked/approval_denied") || !strings.Contains(agent.LastError, "the request was too risky") {
		t.Fatalf("assisted-approval denial did not surface as LastError: %q", agent.LastError)
	}
	if !strings.Contains(logs.String(), "copilot assisted-approval denial detected") {
		t.Fatalf("denial not logged; log:\n%s", logs.String())
	}
}

// TestPollTmuxOutputForAgent_ProviderErrorMarks pins the poller's
// provider-error marks: a pane whose tail classifies as an inference-backend
// 401 (backend_auth_error) or a codex model-access denial (model_access) must
// reach markProviderErrorLocked, which books the class on the agent so the
// dashboard and hub heartbeat report the provider verdict rather than a
// silent dead agent.
func TestPollTmuxOutputForAgent_ProviderErrorMarks(t *testing.T) {
	if !tmuxAvailable() {
		t.Skip("tmux not available")
	}
	cases := []struct {
		name      string
		backend   string
		pane      string
		wantClass string
	}{
		{
			// lineShowsInferenceBackend401's shape: the API 401 plus the
			// inference backend's own "returned 401" text.
			name:      "inference backend 401",
			backend:   "copilot",
			pane:      "API Error: 401 inference backend returned 401: credential rejected",
			wantClass: "backend_auth_error",
		},
		{
			// The codex glyph must start the line (codex echoes kick text
			// verbatim, so an unanchored phrase would false-positive), which
			// paneInject's ": " prefix would break: the session command
			// prints the line directly instead.
			name:      "codex model access denied",
			backend:   "codex",
			pane:      "",
			wantClass: "model_access",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := NewManager(map[string]config.AgentConfig{"b14prov": {Backend: tc.backend}},
				discardLogger(), ProjectContext{})
			forceSharedUID(t, m, "b14prov")
			m.mu.RLock()
			agent := m.agents["b14prov"]
			m.mu.RUnlock()
			session := "hive-b14prov"
			if tc.pane != "" {
				newRawTmuxSession(t, session)
				agent.tmuxSession = session
				paneInject(t, session, tc.pane)
			} else {
				// A pane whose only content is the codex error line itself.
				if err := testTmuxCommand("new-session", "-d",
					"-x", strconv.Itoa(defaultTmuxPaneWidth), "-y", strconv.Itoa(defaultTmuxPaneHeight),
					"-s", session,
					"printf '\\342\\226\\240 Codex project does not have access to model gpt-6\\n'; sleep 60").Run(); err != nil {
					t.Skipf("cannot create tmux session: %v", err)
				}
				t.Cleanup(func() { _ = testTmuxCommand("kill-session", "-t", session).Run() })
				agent.tmuxSession = session
			}

			ctx, cancel := context.WithTimeout(context.Background(), 4500*time.Millisecond)
			defer cancel()
			m.pollTmuxOutputForAgent(agent, ctx)

			m.mu.RLock()
			class, lastErr := agent.ProviderErrorClass, agent.LastError
			m.mu.RUnlock()
			if class != tc.wantClass {
				t.Fatalf("provider error class = %q, want %q (LastError=%q)", class, tc.wantClass, lastErr)
			}
			if lastErr == "" {
				t.Fatal("provider error mark did not surface as LastError")
			}
		})
	}
}

// TestPollTmuxOutputForAgent_RateLimitRelaunch pins the poller's
// rate-limit-relaunch lane: a pane showing GitHub rate-limited the token
// VALIDATION call (the token itself is intact) must relaunch the agent after
// the fleet-spaced cooldown and set the operator-facing LastError, not burn
// the token-restart budget on a credential that was never rejected.
func TestPollTmuxOutputForAgent_RateLimitRelaunch(t *testing.T) {
	if !tmuxAvailable() {
		t.Skip("tmux not available")
	}
	overrideStub(t, "copilot", "Copilot v1.0.78")
	t.Setenv("HIVE_WORK_DIR", t.TempDir())
	session := "hive-b14rate"
	newRawTmuxSession(t, session)
	logs := &syncBuffer{}
	m := NewManager(map[string]config.AgentConfig{"b14rate": {Backend: "copilot"}},
		slog.New(slog.NewTextHandler(logs, nil)), ProjectContext{})
	forceSharedUID(t, m, "b14rate")
	m.mu.RLock()
	agent := m.agents["b14rate"]
	before := agent.RestartCount
	m.mu.RUnlock()
	agent.tmuxSession = session
	paneInject(t, session, "GitHub returned: API rate limit exceeded for user ID 407614")

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	m.pollTmuxOutputForAgent(agent, ctx)

	if !strings.Contains(agent.LastError, "rate-limited the token validation call") {
		t.Fatalf("rate-limited validation did not set the operator-facing LastError: %q", agent.LastError)
	}
	if reason := b14RestartReason(t, m, agent, before+1, logs); reason != "github rate limit on token validation" {
		t.Fatalf("rate-limit relaunch reason = %q, want %q", reason, "github rate limit on token validation")
	}
	cleanupAgent(t, m, "b14rate")
}

// TestPollTmuxOutputForAgent_TokenRestartFires pins the whole login-streak
// heal through the poller: a login prompt that persists across
// loginStreakRestartMin polls on an agent whose shared credential is valid
// must fire exactly one token restart ("login token refreshed") — the wiring
// #4596 fixed — with the streak, credential gate, kick grace, quiet-output
// veto and attempt cap all consulted in between.
func TestPollTmuxOutputForAgent_TokenRestartFires(t *testing.T) {
	if !tmuxAvailable() {
		t.Skip("tmux not available")
	}
	overrideStub(t, "copilot", "Copilot v1.0.78")
	t.Setenv("HIVE_WORK_DIR", t.TempDir())
	session := "hive-b14fire"
	newRawTmuxSession(t, session)
	logs := &syncBuffer{}
	m := NewManager(map[string]config.AgentConfig{"b14fire": {Backend: "copilot"}},
		slog.New(slog.NewTextHandler(logs, nil)), ProjectContext{})
	forceSharedUID(t, m, "b14fire")
	m.mu.RLock()
	agent := m.agents["b14fire"]
	before := agent.RestartCount
	m.mu.RUnlock()
	agent.tmuxSession = session
	// The credential gate: a durable in-memory token proves a fresh process
	// can start signed-in, so the restart is a heal rather than a loop.
	m.mu.Lock()
	m.copilotAuthToken = "ghp_b14fire"
	m.mu.Unlock()
	paneInject(t, session, "Please sign in to use Copilot")
	b14QuietPane(t, m, agent)

	// Three consecutive polls see the prompt (loginStreakRestartMin), so the
	// poller needs ~9s of ticks before the heal engages.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	m.pollTmuxOutputForAgent(agent, ctx)

	if reason := b14RestartReason(t, m, agent, before+1, logs); reason != "login token refreshed" {
		t.Fatalf("token-restart reason = %q, want %q", reason, "login token refreshed")
	}
	if !strings.Contains(logs.String(), "auto-restarting agent after token detected in shared config") {
		t.Fatalf("the heal fired without its log line; log:\n%s", logs.String())
	}
	cleanupAgent(t, m, "b14fire")
}

// TestPollTmuxOutputForAgent_TokenRestartGivesUp pins the cap's far end
// through the poller: when the attempt counter is already at
// tokenRestartMaxAttempts, the same persisting login prompt must log the
// give-up diagnosis ONCE and restart nothing — the bound #4596 added, whose
// absence restart-looped healthy agents forever.
func TestPollTmuxOutputForAgent_TokenRestartGivesUp(t *testing.T) {
	if !tmuxAvailable() {
		t.Skip("tmux not available")
	}
	session := "hive-b14giveup"
	newRawTmuxSession(t, session)
	logs := &syncBuffer{}
	m := NewManager(map[string]config.AgentConfig{"b14giveup": {Backend: "copilot"}},
		slog.New(slog.NewTextHandler(logs, nil)), ProjectContext{})
	forceSharedUID(t, m, "b14giveup")
	m.mu.RLock()
	agent := m.agents["b14giveup"]
	before := agent.RestartCount
	m.mu.RUnlock()
	agent.tmuxSession = session
	m.mu.Lock()
	m.copilotAuthToken = "ghp_b14giveup"
	m.mu.Unlock()
	agent.tokenRestartAttempts = tokenRestartMaxAttempts
	agent.tokenRestartGaveUp = false
	paneInject(t, session, "Please sign in to use Copilot")
	b14QuietPane(t, m, agent)

	ctx, cancel := context.WithTimeout(context.Background(), 11*time.Second)
	defer cancel()
	m.pollTmuxOutputForAgent(agent, ctx)

	if !strings.Contains(logs.String(), "giving up on token-triggered restart") {
		t.Fatalf("a capped agent at a login prompt never logged the give-up diagnosis; log:\n%s", logs.String())
	}
	m.mu.RLock()
	count, gaveUp := agent.RestartCount, agent.tokenRestartGaveUp
	m.mu.RUnlock()
	if count != before {
		t.Fatalf("give-up arm restarted the agent anyway: RestartCount=%d, want %d", count, before)
	}
	if !gaveUp {
		t.Fatal("give-up arm did not latch tokenRestartGaveUp")
	}
}

// TestPollTmuxOutputForAgent_BobKeyRejected pins the bob credential branch:
// a bob pane reporting the API key was rejected (401 + verification failed)
// must record the start failure with its remedy and stop polling, so a bad
// key parks the agent on an actionable error instead of a restart loop the
// start-failure backoff would only slow down.
func TestPollTmuxOutputForAgent_BobKeyRejected(t *testing.T) {
	if !tmuxAvailable() {
		t.Skip("tmux not available")
	}
	session := "hive-b14bob"
	newRawTmuxSession(t, session)
	logs := &syncBuffer{}
	m := NewManager(map[string]config.AgentConfig{"b14bob": {Backend: "bob"}},
		slog.New(slog.NewTextHandler(logs, nil)), ProjectContext{})
	forceSharedUID(t, m, "b14bob")
	m.mu.RLock()
	agent := m.agents["b14bob"]
	before := agent.RestartCount
	m.mu.RUnlock()
	agent.tmuxSession = session
	paneInject(t, session, "API key verification failed: 401 Unauthorized")

	ctx, cancel := context.WithTimeout(context.Background(), 4500*time.Millisecond)
	defer cancel()
	m.pollTmuxOutputForAgent(agent, ctx)

	if !strings.Contains(agent.LastError, "bob API key invalid or expired") {
		t.Fatalf("rejected bob key did not set the remedy as LastError: %q", agent.LastError)
	}
	if !strings.Contains(logs.String(), "bob API key rejected") {
		t.Fatalf("rejected bob key not logged; log:\n%s", logs.String())
	}
	m.mu.RLock()
	count := agent.RestartCount
	m.mu.RUnlock()
	if count != before {
		t.Fatalf("bob key rejection restarted the agent: RestartCount=%d, want %d", count, before)
	}
}

// TestPollTmuxOutputForAgent_TLSRestart pins the fatal-network lane: a
// copilot pane carrying a fatal TLS/network pattern on a pane that has been
// silent (the detector's own premise — the CLI looks ready but is dead) must
// restart the agent as "transient network error".
func TestPollTmuxOutputForAgent_TLSRestart(t *testing.T) {
	if !tmuxAvailable() {
		t.Skip("tmux not available")
	}
	overrideStub(t, "copilot", "Copilot v1.0.78")
	t.Setenv("HIVE_WORK_DIR", t.TempDir())
	session := "hive-b14tls"
	newRawTmuxSession(t, session)
	logs := &syncBuffer{}
	m := NewManager(map[string]config.AgentConfig{"b14tls": {Backend: "copilot"}},
		slog.New(slog.NewTextHandler(logs, nil)), ProjectContext{})
	forceSharedUID(t, m, "b14tls")
	m.mu.RLock()
	agent := m.agents["b14tls"]
	before := agent.RestartCount
	m.mu.RUnlock()
	agent.tmuxSession = session
	paneInject(t, session, "fetch failed")
	// The pane must be silent for the restart to fire: a producing agent
	// refutes the detector's premise (agentIsProducing veto).
	b14QuietPane(t, m, agent)

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	m.pollTmuxOutputForAgent(agent, ctx)

	if !strings.Contains(logs.String(), "fatal network/TLS error detected, restarting agent") {
		t.Fatalf("fatal network error did not trigger the TLS restart; log:\n%s", logs.String())
	}
	if reason := b14RestartReason(t, m, agent, before+1, logs); reason != "transient network error" {
		t.Fatalf("TLS restart reason = %q, want %q", reason, "transient network error")
	}
	cleanupAgent(t, m, "b14tls")
}

// TestPollTmuxOutputForAgent_CopilotModelFallback pins the #9927 catch: the
// CLI's startup banner saying it substituted the configured --model id must
// surface as LastError naming both ids, once per distinct requested id, so
// the operator sees the silent substitution the CLI itself never repeats.
func TestPollTmuxOutputForAgent_CopilotModelFallback(t *testing.T) {
	if !tmuxAvailable() {
		t.Skip("tmux not available")
	}
	session := "hive-b14model"
	newRawTmuxSession(t, session)
	logs := &syncBuffer{}
	m := NewManager(map[string]config.AgentConfig{"b14model": {Backend: "copilot", Model: "auto"}},
		slog.New(slog.NewTextHandler(logs, nil)), ProjectContext{})
	forceSharedUID(t, m, "b14model")
	m.mu.RLock()
	agent := m.agents["b14model"]
	m.mu.RUnlock()
	agent.tmuxSession = session
	paneInject(t, session, `Model "claude-sonnet-5-5" from --model flag is not available. Using "claude-sonnet-5" instead.`)

	ctx, cancel := context.WithTimeout(context.Background(), 4500*time.Millisecond)
	defer cancel()
	m.pollTmuxOutputForAgent(agent, ctx)

	if !strings.Contains(agent.LastError, `rejected model "claude-sonnet-5-5"`) || !strings.Contains(agent.LastError, `"claude-sonnet-5" instead`) {
		t.Fatalf("model substitution banner did not surface as LastError: %q", agent.LastError)
	}
	if agent.copilotModelFallbackRequested != "claude-sonnet-5-5" {
		t.Fatalf("fallback re-arm id = %q, want %q", agent.copilotModelFallbackRequested, "claude-sonnet-5-5")
	}
	if !strings.Contains(logs.String(), "copilot CLI substituted the configured model") {
		t.Fatalf("model substitution not logged; log:\n%s", logs.String())
	}
}

// TestRunCopilotDiagnostic_SessionCreateFailure pins the diagnostic's
// session-recreate failure arm: when the pane cannot be recreated (here: a
// per-agent UID routes every tmux call through su-exec, which the host does
// not have), the diagnostic must give up with a warning and — critically —
// release the manager lock it holds, rather than wedging every other
// manager operation behind it.
func TestRunCopilotDiagnostic_SessionCreateFailure(t *testing.T) {
	if !tmuxAvailable() {
		t.Skip("tmux not available")
	}
	logs := &syncBuffer{}
	m := NewManager(map[string]config.AgentConfig{"b14su": {Backend: "copilot"}},
		slog.New(slog.NewTextHandler(logs, nil)), ProjectContext{})
	forceSharedUID(t, m, "b14su")
	m.mu.RLock()
	agent := m.agents["b14su"]
	m.mu.RUnlock()
	agent.UID = 2005
	agent.tmuxSession = "hive-b14su"
	// killAgentProcesses runs for this UID before the session recreate; the
	// empty temp proc root keeps the sweep hermetic (it finds no processes,
	// so nothing is signalled).
	withProcRoot(t, t.TempDir())

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m.runCopilotDiagnostic(ctx, agent)

	if !strings.Contains(logs.String(), "diagnostic: failed to create tmux session") {
		t.Fatalf("session-recreate failure not logged; log:\n%s", logs.String())
	}
	m.mu.RLock()
	count, reason := agent.RestartCount, agent.LastRestartReason
	m.mu.RUnlock()
	if count != 0 || reason != "" {
		t.Fatalf("failed session recreate restarted the agent: count=%d reason=%q", count, reason)
	}
	// The failure path must have released the manager lock (it returns while
	// holding it on the happy path); TryLock reports a still-held lock
	// immediately instead of deadlocking the suite until it times out.
	if !m.mu.TryLock() {
		t.Fatal("m.mu still held after a failed session recreate")
	}
	m.mu.Unlock()
}

// TestRunCopilotDiagnostic_ExecFormatErrorParks pins the ENOEXEC arm
// (hivecommons/hive#17729): a diagnostic pane showing the kernel refused the
// CLI binary must park the agent in StateFailed with the loader remedy as
// LastError and restart nothing — every relaunch would reproduce the same
// refusal, and the restart-storm breaker would only stretch the outages.
func TestRunCopilotDiagnostic_ExecFormatErrorParks(t *testing.T) {
	if !tmuxAvailable() {
		t.Skip("tmux not available")
	}
	overrideStub(t, "copilot", "cannot execute binary file: Exec format error")
	t.Setenv("HIVE_WORK_DIR", t.TempDir())
	logs := &syncBuffer{}
	m := NewManager(map[string]config.AgentConfig{"b14exec": {Backend: "copilot"}},
		slog.New(slog.NewTextHandler(logs, nil)), ProjectContext{})
	forceSharedUID(t, m, "b14exec")
	m.mu.RLock()
	agent := m.agents["b14exec"]
	m.mu.RUnlock()
	agent.tmuxSession = "hive-b14exec"
	agent.State = StateRunning

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	m.runCopilotDiagnostic(ctx, agent)

	m.mu.RLock()
	state, count, lastErr := agent.State, agent.RestartCount, agent.LastError
	m.mu.RUnlock()
	if state != StateFailed {
		t.Fatalf("ENOEXEC diagnostic left the agent in state %q, want StateFailed", state)
	}
	if !strings.Contains(lastErr, "cannot be executed on this kernel") {
		t.Fatalf("ENOEXEC remedy missing from LastError: %q", lastErr)
	}
	if !strings.Contains(logs.String(), "ENOEXEC") {
		t.Fatalf("ENOEXEC diagnosis not logged; log:\n%s", logs.String())
	}
	if count != 0 {
		t.Fatalf("ENOEXEC diagnostic relaunched the agent anyway: RestartCount=%d", count)
	}
	cleanupAgent(t, m, "b14exec")
}

// TestRunCopilotDiagnostic_CancelledMidLoop pins the diagnostic loop's own
// cancellation arm: a launch context that ends while the bare copilot is
// still silent must return through the loop's ctx.Done case — no restart, no
// StateFailed — because the session it was diagnosing was replaced mid-flight
// and the relaunch that follows belongs to the new poller, not this one
// (the #18732 class: typing into a session the diagnostic no longer owns).
func TestRunCopilotDiagnostic_CancelledMidLoop(t *testing.T) {
	if !tmuxAvailable() {
		t.Skip("tmux not available")
	}
	// Silent for far past both the (test-shrunk) diagnostic deadline and this
	// test's own shorter context, so the loop's only exit is ctx.Done.
	p := filepath.Join(stubBinDir, "copilot")
	orig, err := os.ReadFile(p)
	if err != nil {
		t.Skipf("copilot stub not present: %v", err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.WriteFile(p, orig, 0o755) })
	t.Setenv("HIVE_WORK_DIR", t.TempDir())

	logs := &syncBuffer{}
	m := NewManager(map[string]config.AgentConfig{"b14ctx": {Backend: "copilot"}},
		slog.New(slog.NewTextHandler(logs, nil)), ProjectContext{})
	forceSharedUID(t, m, "b14ctx")
	m.mu.RLock()
	agent := m.agents["b14ctx"]
	m.mu.RUnlock()
	agent.tmuxSession = "hive-b14ctx"
	agent.State = StateRunning

	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	m.runCopilotDiagnostic(ctx, agent)

	m.mu.RLock()
	state, count, reason, lastErr := agent.State, agent.RestartCount, agent.LastRestartReason, agent.LastError
	m.mu.RUnlock()
	if state == StateFailed {
		t.Fatalf("cancelled diagnostic parked the agent in StateFailed (LastError=%q)", lastErr)
	}
	if count != 0 || reason != "" {
		t.Fatalf("cancelled diagnostic restarted the agent: count=%d reason=%q", count, reason)
	}
	if strings.Contains(logs.String(), "timed out waiting for copilot error output") {
		t.Fatalf("the deadline arm fired before ctx.Done; log:\n%s", logs.String())
	}
	cleanupAgent(t, m, "b14ctx")
}

// TestRunCopilotDiagnostic_AuthErrorDurableToken pins the restore-first half
// of the auth-error remedy: when the manager holds a durable user token, the
// diagnostic must try to RESTORE the shared config from it (an empty
// copilotTokens leaves CLI 1.0.78 stuck at /login) and fall back to the
// historical clear only when the restore itself fails.
func TestRunCopilotDiagnostic_AuthErrorDurableToken(t *testing.T) {
	if !tmuxAvailable() {
		t.Skip("tmux not available")
	}
	overrideStub(t, "copilot", "Bad credentials")
	t.Setenv("HIVE_WORK_DIR", t.TempDir())
	// The shared config path is redirected under a regular file, so the
	// restore fails deterministically and the clear fallback runs — both
	// without touching a real /data volume.
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	origPath := sharedCopilotConfigPath
	sharedCopilotConfigPath = filepath.Join(blocker, "config.json")
	t.Cleanup(func() { sharedCopilotConfigPath = origPath })

	logs := &syncBuffer{}
	m := NewManager(map[string]config.AgentConfig{"b14tok": {Backend: "copilot"}},
		slog.New(slog.NewTextHandler(logs, nil)), ProjectContext{})
	forceSharedUID(t, m, "b14tok")
	m.mu.Lock()
	m.copilotAuthToken = "ghp_b14durable"
	m.mu.Unlock()
	m.mu.RLock()
	agent := m.agents["b14tok"]
	before := agent.RestartCount
	m.mu.RUnlock()
	agent.tmuxSession = "hive-b14tok"
	agent.State = StateRunning

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	m.runCopilotDiagnostic(ctx, agent)

	if !strings.Contains(logs.String(), "restoring token from durable user token") {
		t.Fatalf("durable token was not tried first; log:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "failed to restore tokens, clearing instead") {
		t.Fatalf("failed restore did not fall back to clearing; log:\n%s", logs.String())
	}
	m.mu.RLock()
	count, reason := agent.RestartCount, agent.LastRestartReason
	m.mu.RUnlock()
	if count != before+1 {
		t.Fatalf("RestartCount = %d, want %d (relaunch after the auth-error remedy)", count, before+1)
	}
	if reason != "copilot diagnostic recovered" {
		t.Fatalf("LastRestartReason = %q, want %q", reason, "copilot diagnostic recovered")
	}
	cleanupAgent(t, m, "b14tok")
}
