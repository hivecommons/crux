package agent

// Own-suite tests for the agent package's zero-coverage residue recorded in
// .github/function-coverage-baseline.txt (crux#595): functions the union
// profile scored 0.0% because only production callers (cmd/hive, the proxy,
// other packages) reach them. Each test gives one of those functions a call
// from this package's own suite so the per-function gate sees it.

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hivecommons/crux/config"
	"github.com/hivecommons/crux/effects"
	"github.com/hivecommons/crux/pushbroker"
)

// --- trivially delegated helpers -------------------------------------------

func TestCaptureResumeHandleNoConversations(t *testing.T) {
	// A per-UID home with no persisted conversations has no handle to name,
	// and an unknown backend never has one.
	if _, ok := CaptureResumeHandle("scanner", 60100, "codex", time.Now()); ok {
		t.Fatal("codex home with no conversations must not yield a handle")
	}
	if _, ok := CaptureResumeHandle("scanner", 60100, "not-a-backend", time.Now()); ok {
		t.Fatal("unknown backend must not yield a handle")
	}
}

func TestCavemanVerdictString(t *testing.T) {
	for v, want := range map[cavemanVerdict]string{
		cavemanVerdictHealthy:      "healthy",
		cavemanVerdictMissing:      "missing",
		cavemanVerdictAmbiguous:    "ambiguous",
		cavemanVerdictUnregistered: "unregistered",
		cavemanVerdict(42):         "unknown",
	} {
		if got := v.String(); got != want {
			t.Errorf("cavemanVerdict(%d).String() = %q, want %q", v, got, want)
		}
	}
}

func TestClaudeLongLivedToken(t *testing.T) {
	m := testManager(2)
	if m.ClaudeLongLivedToken() {
		t.Fatal("no operator token set: the mode must read false")
	}
	m.claudeOperatorToken = "operator-token"
	if !m.ClaudeLongLivedToken() {
		t.Fatal("operator token set: the mode must read true")
	}
}

func TestSanitizePaneTextTrimsAndStrips(t *testing.T) {
	if got := SanitizePaneText("\n\n  hello world  \n\n", 10); got != "hello world" {
		t.Fatalf("SanitizePaneText = %q, want %q", got, "hello world")
	}
}

func TestUIDMapHasAgents(t *testing.T) {
	u := NewUIDMap()
	if u.HasAgents() {
		t.Fatal("fresh UID map holds no agents")
	}
	u.Agents["scanner"] = 20001
	if !u.HasAgents() {
		t.Fatal("UID map with an allocated agent must report has-agents")
	}
}

func TestIsUserSessionUID(t *testing.T) {
	base, slots := userSessionUIDBase(), userSessionUIDSlots()
	if !IsUserSessionUID(base) {
		t.Errorf("IsUserSessionUID(%d) = false, want true (first session slot)", base)
	}
	if IsUserSessionUID(base - 1) {
		t.Errorf("IsUserSessionUID(%d) = true, want false (below the session range)", base-1)
	}
	if IsUserSessionUID(base + slots) {
		t.Errorf("IsUserSessionUID(%d) = true, want false (past the session range)", base+slots)
	}
}

func TestProcClientOrphanedRefusesInitAndKernel(t *testing.T) {
	for _, pid := range []int{0, 1} {
		if orphaned, known := procClientOrphaned(pid); orphaned || known {
			t.Fatalf("procClientOrphaned(%d) = (%v, %v), want (false, false)", pid, orphaned, known)
		}
	}
}

// --- setters and small exported seams --------------------------------------

func TestSetBuildInfo(t *testing.T) {
	m := testManager(2)
	old := buildCommit
	t.Cleanup(func() { buildCommit = old })

	m.SetBuildInfo(func() (string, string) { return "v6.100.0", "deadbeef" })
	if m.buildInfo == nil {
		t.Fatal("SetBuildInfo dropped the injected source")
	}
	if v, c := m.buildInfo(); v != "v6.100.0" || c != "deadbeef" {
		t.Fatalf("buildInfo() = (%q, %q)", v, c)
	}
	if buildCommit != "deadbeef" {
		t.Fatalf("buildCommit = %q, want the injected commit", buildCommit)
	}

	m.SetBuildInfo(nil)
	if m.buildInfo != nil {
		t.Fatal("SetBuildInfo(nil) must clear the source")
	}
}

type residuePassthroughBoundary struct{}

func (residuePassthroughBoundary) Execute(ctx context.Context, claim effects.Claim, effect func(context.Context) (effects.Result, error)) (effects.Result, error) {
	return effect(ctx)
}

func TestSetSandboxMutationBoundary(t *testing.T) {
	m := testManager(1)
	m.SetSandboxMutationBoundary(residuePassthroughBoundary{})
	if m.sandboxMutation == nil {
		t.Fatal("SetSandboxMutationBoundary dropped the boundary")
	}
	m.SetSandboxMutationBoundary(nil)
	if m.sandboxMutation != nil {
		t.Fatal("SetSandboxMutationBoundary(nil) must clear the boundary")
	}
}

func TestSandboxAuditForTestFiresCallback(t *testing.T) {
	m := testManager(1)
	var gotAgent, gotAction, gotDetail string
	m.SetSandboxAuditCallback(func(agent, action, detail string) {
		gotAgent, gotAction, gotDetail = agent, action, detail
	})
	m.SandboxAuditForTest("scanner", "agent.pr_created", "via=sandbox")
	if gotAgent != "scanner" || gotAction != "agent.pr_created" || gotDetail != "via=sandbox" {
		t.Fatalf("callback saw (%q, %q, %q)", gotAgent, gotAction, gotDetail)
	}
}

type residueStubMinter struct{}

var _ pushbroker.TokenMinter = residueStubMinter{}

func (residueStubMinter) MintPushToken(ctx context.Context, repo string) (string, error) {
	return "tok", nil
}

func TestSetCloneMinter(t *testing.T) {
	r := &UserSessionRuntime{}
	r.SetCloneMinter(residueStubMinter{})
	if r.cloneMinter == nil {
		t.Fatal("SetCloneMinter dropped the minter")
	}
	r.SetCloneMinter(nil)
	if r.cloneMinter != nil {
		t.Fatal("SetCloneMinter(nil) must clear the minter")
	}
}

func TestWatchdogFleetKickPeriod(t *testing.T) {
	var f WatchdogFleet
	if _, ok := f.KickPeriod("scanner"); ok {
		t.Fatal("no cadence reporter: KickPeriod must report unknown")
	}
	f.CadencePeriod = func(name string) (time.Duration, bool) { return time.Minute, true }
	d, ok := f.KickPeriod("scanner")
	if !ok || d != time.Minute {
		t.Fatalf("KickPeriod = (%v, %v), want (1m, true)", d, ok)
	}
}

func TestManagerWatchdogSource(t *testing.T) {
	m := testManager(1)
	f, ok := m.WatchdogSource().(WatchdogFleet)
	if !ok {
		t.Fatalf("WatchdogSource returned %T, want WatchdogFleet", m.WatchdogSource())
	}
	if f.M != m {
		t.Fatal("WatchdogSource must wrap this manager")
	}
}

func TestSendKickWrapperReportsUnknownAgent(t *testing.T) {
	m := testManager(1)
	if err := m.sendKick("missing", "hello", "test"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("sendKick error = %v, want a not-found failure", err)
	}
}

// --- kick delivery through the terminal seam --------------------------------

func TestDeliverClineKickLocked(t *testing.T) {
	newClineManager := func() (*Manager, *AgentProcess) {
		a := &AgentProcess{
			Name:   "scanner",
			Config: config.AgentConfig{Backend: "cline"},
			State:  StateRunning,
		}
		return &Manager{
			agents:   map[string]*AgentProcess{"scanner": a},
			idToName: map[string]string{"scanner": "scanner"},
			logger:   discardLogger(),
		}, a
	}
	deliver := func(m *Manager, a *AgentProcess) error {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.deliverClineKickLocked(a, "do the thing", "test")
	}

	t.Run("prompt write failure", func(t *testing.T) {
		m, a := newClineManager()
		notDir := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(notDir, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		old := agentStateDir
		agentStateDir = notDir // a regular file: every state path under it fails
		t.Cleanup(func() { agentStateDir = old })
		if err := deliver(m, a); err == nil || !strings.Contains(err.Error(), "write Cline prompt") {
			t.Fatalf("err = %v, want a write Cline prompt failure", err)
		}
	})
	t.Run("clear input failure", func(t *testing.T) {
		m, a := newClineManager()
		termSeams(m).sendKeysErr = func(*AgentProcess, ...string) error { return errors.New("tmux refused") }
		if err := deliver(m, a); err == nil || !strings.Contains(err.Error(), "clear input") {
			t.Fatalf("err = %v, want a clear input failure", err)
		}
	})
	t.Run("send turn failure", func(t *testing.T) {
		m, a := newClineManager()
		termSeams(m).sendLiteralErr = func(*AgentProcess, string) error { return errors.New("tmux refused") }
		if err := deliver(m, a); err == nil || !strings.Contains(err.Error(), "send Cline turn") {
			t.Fatalf("err = %v, want a send Cline turn failure", err)
		}
	})
	t.Run("submit turn failure", func(t *testing.T) {
		m, a := newClineManager()
		termSeams(m).sendKeysErr = func(_ *AgentProcess, keys ...string) error {
			if len(keys) > 0 && keys[0] == "Enter" {
				return errors.New("tmux refused")
			}
			return nil
		}
		if err := deliver(m, a); err == nil || !strings.Contains(err.Error(), "submit Cline turn") {
			t.Fatalf("err = %v, want a submit Cline turn failure", err)
		}
	})
	t.Run("delivery", func(t *testing.T) {
		m, a := newClineManager()
		if err := deliver(m, a); err != nil {
			t.Fatalf("delivery failed: %v", err)
		}
		if a.LastKick == nil {
			t.Fatal("delivered kick must stamp LastKick")
		}
		if !strings.Contains(a.LastKickMessage, "do the thing") {
			t.Fatalf("LastKickMessage = %q, want the kick text", a.LastKickMessage)
		}
		if a.LastKickSource != "test" {
			t.Fatalf("LastKickSource = %q, want the trigger", a.LastKickSource)
		}
	})
}

func TestSendGitHubAPIBudgetNudge(t *testing.T) {
	a := &AgentProcess{Name: "scanner", Config: config.AgentConfig{Backend: "claude"}}
	m := &Manager{
		agents:   map[string]*AgentProcess{"scanner": a},
		idToName: map[string]string{"scanner": "scanner"},
		logger:   discardLogger(),
	}
	var typed []string
	termSeams(m).sendLiteral = func(_ *AgentProcess, text string) { typed = append(typed, text) }

	// Unknown agent and empty message: nothing to send.
	m.SendGitHubAPIBudgetNudge("missing", "stop polling")
	m.SendGitHubAPIBudgetNudge("scanner", "")
	// A human is attached to the pane: the nudge must not be typed.
	termSeams(m).sessionAttached = func(*AgentProcess) bool { return true }
	m.SendGitHubAPIBudgetNudge("scanner", "stop polling")
	if len(typed) != 0 {
		t.Fatalf("nudge typed %d times before the unattended case, want 0", len(typed))
	}
	// Unattended pane: the nudge is typed once and submitted.
	termSeams(m).sessionAttached = func(*AgentProcess) bool { return false }
	m.SendGitHubAPIBudgetNudge("scanner", "stop polling")
	if len(typed) != 1 || typed[0] != "stop polling" {
		t.Fatalf("typed = %q, want one stop-polling nudge", typed)
	}
}

// --- boot-time helpers ------------------------------------------------------

func TestLogBackendBinaryPreflight(t *testing.T) {
	dir := t.TempDir()
	// An ELF header with an impossible class byte: the kernel refuses it
	// before any loader runs (same recipe as TestPreflightOneBinaryClassifiesENOEXEC).
	garbage := filepath.Join(dir, "codewhale")
	if err := os.WriteFile(garbage, append([]byte{0x7f, 'E', 'L', 'F', 0x09}, make([]byte, 64)...), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	findings := LogBackendBinaryPreflight(context.Background(), discardLogger(), []string{"codewhale"})
	if len(findings) != 1 {
		t.Fatalf("findings = %+v, want one ENOEXEC finding", findings)
	}
	if findings[0].Backend != "codewhale" || !findings[0].ExecFormat {
		t.Fatalf("finding = %+v, want an exec-format finding for codewhale", findings[0])
	}

	// A backend name that resolves to no binary yields no findings and no logs.
	if got := LogBackendBinaryPreflight(context.Background(), discardLogger(), []string{"not-a-backend"}); len(got) != 0 {
		t.Fatalf("findings = %+v, want none for an unknown backend", got)
	}
}

func TestOpenShellPreflightWarningsDedupsGateways(t *testing.T) {
	gw := "preflight-not-a-gateway-595a"
	blocks := []config.SandboxOpenShellConfig{
		{GatewayURL: gw},
		{GatewayURL: gw}, // same gateway twice: warned once
	}
	got := openShellPreflightWarnings(blocks)
	if len(got) != 1 || !strings.Contains(got[0], "unreachable") {
		t.Fatalf("warnings = %q, want one unreachable-gateway warning", got)
	}
	// A second distinct gateway is warned separately.
	got = openShellPreflightWarnings([]config.SandboxOpenShellConfig{{GatewayURL: gw + "b"}})
	if len(got) != 1 || !strings.Contains(got[0], "unreachable") {
		t.Fatalf("warnings = %q, want one unreachable-gateway warning", got)
	}
}

// residueLogRecorder captures slog records so a log arm can be asserted.
type residueLogRecorder struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *residueLogRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (h *residueLogRecorder) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r)
	return nil
}
func (h *residueLogRecorder) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *residueLogRecorder) WithGroup(string) slog.Handler      { return h }

func (h *residueLogRecorder) levels() []slog.Level {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]slog.Level, len(h.records))
	for i, r := range h.records {
		out[i] = r.Level
	}
	return out
}

func TestLogPlukAttached(t *testing.T) {
	t.Run("patterns present", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "pluk"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(dir, "patterns"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "patterns", "claude.patterns"), []byte("raw_output"), 0o644); err != nil {
			t.Fatal(err)
		}
		rec := &residueLogRecorder{}
		m := testManager(1)
		m.logger = slog.New(rec)
		m.logPlukAttached(filepath.Join(dir, "pluk"), "claude", "scanner", "log.txt")
		levels := rec.levels()
		if len(levels) != 1 || levels[0] != slog.LevelInfo {
			t.Fatalf("levels = %v, want one Info record", levels)
		}
	})
	t.Run("no patterns warns once then debugs", func(t *testing.T) {
		rec := &residueLogRecorder{}
		m := testManager(1)
		m.logger = slog.New(rec)
		pluk := filepath.Join(t.TempDir(), "absent")
		m.logPlukAttached(pluk, "nopatterns-595", "scanner", "log.txt")
		m.logPlukAttached(pluk, "nopatterns-595", "scanner", "log.txt")
		levels := rec.levels()
		if len(levels) != 2 || levels[0] != slog.LevelWarn || levels[1] != slog.LevelDebug {
			t.Fatalf("levels = %v, want Warn then Debug", levels)
		}
	})
}

// --- background-loop wrappers ----------------------------------------------

func TestStartInferenceActivityRefreshReturnsOnCancel(t *testing.T) {
	m := testManager(1)
	a := &AgentProcess{Name: "scanner", Config: config.AgentConfig{Backend: "claude"}}
	m.agents["scanner"] = a
	at := time.Now().Add(time.Hour)
	readCalled := make(chan struct{}, 4)
	read := func(context.Context) (map[string]time.Time, error) {
		readCalled <- struct{}{}
		return map[string]time.Time{"scanner": at}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { m.StartInferenceActivityRefresh(ctx, read); close(done) }()

	<-readCalled
	deadline := time.Now().Add(2 * time.Second)
	for {
		m.mu.RLock()
		got := a.LastInferenceActivity
		m.mu.RUnlock()
		if got.Equal(at) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("LastInferenceActivity = %v, want the reader's timestamp", got)
		}
		time.Sleep(5 * time.Millisecond)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("StartInferenceActivityRefresh did not return after cancel")
	}
}

func TestStartRepeatFailureMonitorReturnsOnCancel(t *testing.T) {
	m := testManager(1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.StartRepeatFailureMonitor(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("StartRepeatFailureMonitor did not return after cancel")
	}
}

func TestStartTranscriptActivityRefreshReturnsOnCancel(t *testing.T) {
	m := testManager(1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.StartTranscriptActivityRefresh(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("StartTranscriptActivityRefresh did not return after cancel")
	}
}

// --- privileged-session helpers ---------------------------------------------

func TestKillUserSessionRootGroup(t *testing.T) {
	dir := t.TempDir()
	happy := filepath.Join(dir, "su-exec")
	if err := os.WriteFile(happy, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if err := killUserSessionRootGroup(4242, nil); err != nil {
		t.Fatalf("killUserSessionRootGroup = %v, want success through the stub", err)
	}
	sad := filepath.Join(dir, "su-exec")
	if err := os.WriteFile(sad, []byte("#!/bin/sh\necho boom >&2\nexit 9\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := killUserSessionRootGroup(4242, nil)
	if err == nil || !strings.Contains(err.Error(), "killing privileged child") {
		t.Fatalf("err = %v, want a killing-privileged-child failure", err)
	}
}

func TestUserSessionPublishWriters(t *testing.T) {
	t.Run("capped writer fails past its cap", func(t *testing.T) {
		var buf strings.Builder
		c := &userSessionCappedWriter{w: &buf, left: 5}
		if n, err := c.Write([]byte("hello")); err != nil || n != 5 {
			t.Fatalf("Write(hello) = (%d, %v)", n, err)
		}
		if _, err := c.Write([]byte("x")); !errors.Is(err, errUserSessionBundleTooLarge) {
			t.Fatalf("Write past cap = %v, want errUserSessionBundleTooLarge", err)
		}
		if buf.String() != "hello" {
			t.Fatalf("buffer = %q, want only the capped bytes", buf.String())
		}
	})
	t.Run("tail buffer keeps the first max bytes", func(t *testing.T) {
		b := &userSessionTailBuffer{max: 3}
		if n, err := b.Write([]byte("hello")); err != nil || n != 5 {
			t.Fatalf("Write(hello) = (%d, %v)", n, err)
		}
		if n, err := b.Write([]byte("!!")); err != nil || n != 2 {
			t.Fatalf("Write(!!) = (%d, %v)", n, err)
		}
		if string(b.buf) != "hel" {
			t.Fatalf("tail = %q, want the first 3 bytes", b.buf)
		}
	})
}
