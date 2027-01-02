package agent

// Own-suite branch tests for the agent functions whose entries
// .github/function-coverage-baseline.txt still carried verbatim from the
// gate's first scored run (crux#595, batch 9): the in-flight kick ledger's
// dispatch arm, the tmux session creator's per-UID/codex/pluk and
// respawn-failure arms, the leased relauncher's fresh-lease release on a
// failed launch, the advisor hook writer's copilot/removal/failure arms, the
// launch repo chooser's layering, the Claude onboarding seeder's refusal
// arms, the Copilot token propagator's relaunch arm, and the no-follow route
// writer's write-failure arm (RLIMIT_FSIZE, the hermetic stand-in for a full
// volume).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/advisorhook"
	"github.com/hivecommons/crux/agentlimits"
	"github.com/hivecommons/crux/config"
)

// --- session_recycle.go --------------------------------------------------------

// TestKickInFlightLockedSources pins every source kickInFlightLocked consults:
// a kick being typed, a startup kick in flight or queued, and a pending
// asynchronous dispatch each count; a settled dispatch does not.
func TestKickInFlightLockedSources(t *testing.T) {
	m := testManager(0)
	agent := &AgentProcess{Name: "scanner"}
	m.agents["scanner"] = agent

	m.mu.Lock()
	if m.kickInFlightLocked(agent) {
		t.Error("an agent with nothing pending must not report a kick in flight")
	}
	agent.startupKickInFlight = true
	if !m.kickInFlightLocked(agent) {
		t.Error("a startup kick in flight must count as in flight")
	}
	agent.startupKickInFlight = false
	agent.pendingStartupKick = "queued prompt"
	if !m.kickInFlightLocked(agent) {
		t.Error("a queued startup kick must count as in flight")
	}
	agent.pendingStartupKick = ""
	agent.kickDelivering.Store(true)
	if !m.kickInFlightLocked(agent) {
		t.Error("a kick being typed must count as in flight")
	}
	agent.kickDelivering.Store(false)
	m.mu.Unlock()

	m.RecordKickDispatchForTest(crux.KickDispatch{Agent: "scanner", Phase: crux.KickPhasePending})
	m.mu.Lock()
	pending := m.kickInFlightLocked(agent)
	m.mu.Unlock()
	if !pending {
		t.Error("a pending async dispatch must count as a kick in flight")
	}

	m.RecordKickDispatchForTest(crux.KickDispatch{Agent: "scanner", Phase: crux.KickPhaseDelivered})
	m.mu.Lock()
	settled := m.kickInFlightLocked(agent)
	m.mu.Unlock()
	if settled {
		t.Error("a settled async dispatch must not count as a kick in flight")
	}
}

// --- shared_pool.go ------------------------------------------------------------

// TestLaunchInTmuxLeasedLockedReleasesFreshLeaseOnFailure pins the failure
// half of the leased relaunch: a launch that fails must hand a FRESH lease
// back to the pool, clear it from the agent, and leave m.mu balanced for the
// caller's deferred Unlock. The cline launch_cmd refusal is the deterministic
// launch failure: it is refused before any tmux or process work.
func TestLaunchInTmuxLeasedLockedReleasesFreshLeaseOnFailure(t *testing.T) {
	t.Setenv("HIVE_WORK_DIR", t.TempDir())
	pool := &recordingSharedSessionPool{}
	m := NewManager(map[string]config.AgentConfig{
		"clineagent": {Backend: "cline", LaunchCmd: "/nonexistent/cline-wrapper"},
	}, discardLogger(), ProjectContext{})
	m.sharedPool = pool
	defer cleanupAgent(t, m, "clineagent")

	m.mu.Lock()
	agent := m.agents["clineagent"]
	err := m.launchInTmuxLeasedLocked(context.Background(), agent, "clineagent", "lease-fresh", true)
	m.mu.Unlock()
	if err == nil {
		t.Fatal("a cline launch_cmd override must be refused, so the launch fails")
	}
	if !m.mu.TryLock() {
		t.Fatal("m.mu still held after a failed leased launch")
	}
	m.mu.Unlock()

	pool.mu.Lock()
	released := append([]string(nil), pool.released...)
	pool.mu.Unlock()
	if len(released) != 1 || released[0] != "lease-fresh" {
		t.Fatalf("fresh lease released = %v, want exactly [lease-fresh]", released)
	}
	m.mu.RLock()
	lease := agent.poolLeaseID
	m.mu.RUnlock()
	if lease != "" {
		t.Fatalf("agent still holds lease %q after the failed launch returned it", lease)
	}
}

// TestLaunchInTmuxLeasedLockedKeepsHeldLeaseOnFailure pins the other failure
// arm: a lease the agent already held (fresh=false) is the caller's to keep,
// so a failed relaunch must not release it.
func TestLaunchInTmuxLeasedLockedKeepsHeldLeaseOnFailure(t *testing.T) {
	t.Setenv("HIVE_WORK_DIR", t.TempDir())
	pool := &recordingSharedSessionPool{}
	m := NewManager(map[string]config.AgentConfig{
		"clineagent": {Backend: "cline", LaunchCmd: "/nonexistent/cline-wrapper"},
	}, discardLogger(), ProjectContext{})
	m.sharedPool = pool
	defer cleanupAgent(t, m, "clineagent")

	m.mu.Lock()
	agent := m.agents["clineagent"]
	err := m.launchInTmuxLeasedLocked(context.Background(), agent, "clineagent", "lease-held", false)
	m.mu.Unlock()
	if err == nil {
		t.Fatal("a cline launch_cmd override must be refused, so the launch fails")
	}
	pool.mu.Lock()
	released := append([]string(nil), pool.released...)
	pool.mu.Unlock()
	if len(released) != 0 {
		t.Fatalf("a held lease must not be released on failure, saw %v", released)
	}
	m.mu.RLock()
	lease := agent.poolLeaseID
	m.mu.RUnlock()
	if lease != "lease-held" {
		t.Fatalf("agent lease = %q, want the held lease kept", lease)
	}
}

// --- advisor_hook.go -----------------------------------------------------------

// TestProvisionAdvisorHooksCopilotWritesHookFile pins the copilot half of the
// projection: a copilot agent with the advisor on gets the COPILOT_HOME hook
// file (agentStop, copilot dialect), not the codex one.
func TestProvisionAdvisorHooksCopilotWritesHookFile(t *testing.T) {
	withFakeSuExec(t)
	shared := withSharedAgentHome(t)
	m := advisorTestManager()
	m.SetAdvisorEnabledResolver(func(name string) bool { return name == "scout" })
	agent := &AgentProcess{Name: "scout", UID: 2001}

	m.provisionAdvisorHooks(agent, config.AdvisorCopilotBackend)

	path := filepath.Join(shared, "agents", "scout", ".copilot", "hooks", copilotAdvisorHooksFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("copilot hook file not written: %v", err)
	}
	var doc struct {
		Hooks struct {
			AgentStop []struct {
				Type    string `json:"type"`
				Bash    string `json:"bash"`
				Timeout int    `json:"timeoutSec"`
			} `json:"agentStop"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("copilot hook file is not JSON: %v (%s)", err, data)
	}
	if len(doc.Hooks.AgentStop) != 1 {
		t.Fatalf("want exactly one agentStop hook: %s", data)
	}
	h := doc.Hooks.AgentStop[0]
	if h.Type != "command" || !strings.Contains(h.Bash, advisorhook.HookSubcommand+" --format copilot") || h.Timeout <= 0 {
		t.Errorf("agentStop hook = %+v, want the copilot advisor command", h)
	}
}

// TestProvisionAdvisorHooksRemovesStaleFileWhenAdvisorOff pins the removal
// half: with the advisor off, a hook file Hive wrote earlier (recognised by
// the hook subcommand in it) is removed on the next launch, so disabling
// needs nothing but a relaunch.
func TestProvisionAdvisorHooksRemovesStaleFileWhenAdvisorOff(t *testing.T) {
	withFakeSuExec(t)
	shared := withSharedAgentHome(t)
	path := filepath.Join(shared, "agents", "scout", ".copilot", "hooks", copilotAdvisorHooksFileName)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	stale := `{"hooks":{"agentStop":[{"type":"command","bash":"hive advisor-hook --format copilot","timeoutSec":90}]}}`
	if err := os.WriteFile(path, []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}

	m := advisorTestManager() // no resolver: the advisor is off
	agent := &AgentProcess{Name: "scout", UID: 2001}
	m.provisionAdvisorHooks(agent, config.AdvisorCopilotBackend)

	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale advisor hook file not removed: %v", err)
	}
}

// TestProvisionAdvisorHooksFailuresWarnAndLaunchAnyway pins both
// best-effort failure arms: a hook directory that cannot be created, and a
// hook file that cannot be written, each log a warning and return rather
// than fail the launch. The log buffer pins both warn sites so neither arm
// can silently take another branch (the write-failure agent must keep the
// advisor ON, or the call would fall into the advisor-off removal path and
// never attempt the write).
func TestProvisionAdvisorHooksFailuresWarnAndLaunchAnyway(t *testing.T) {
	withFakeSuExec(t)
	shared := withSharedAgentHome(t)
	var logs bytes.Buffer
	m := &Manager{logger: slog.New(slog.NewTextHandler(&logs, nil))}
	m.SetAdvisorEnabledResolver(func(name string) bool { return strings.HasPrefix(name, "scout") })
	agent := &AgentProcess{Name: "scout", UID: 2001}

	// Directory failure: a regular file where the hooks directory's parent
	// component must be. withSharedAgentHome hands back an empty tree, so
	// the parent directory exists only because the test creates it.
	blocked := filepath.Join(shared, "agents", "scout", ".copilot")
	if err := os.MkdirAll(filepath.Dir(blocked), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blocked, []byte("blocked"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.provisionAdvisorHooks(agent, config.AdvisorCopilotBackend)
	path := filepath.Join(blocked, "hooks", copilotAdvisorHooksFileName)
	if _, err := os.Stat(path); err == nil {
		t.Fatal("a hook file was written despite the blocked directory")
	}

	// Write failure: the hooks path itself occupied by a directory, so the
	// mkdir succeeds but the file write cannot.
	home := filepath.Join(shared, "agents", "scout2", ".copilot")
	if err := os.MkdirAll(filepath.Join(home, "hooks", copilotAdvisorHooksFileName), 0o755); err != nil {
		t.Fatal(err)
	}
	agent2 := &AgentProcess{Name: "scout2", UID: 2001}
	m.provisionAdvisorHooks(agent2, config.AdvisorCopilotBackend)

	for _, want := range []string{
		"failed to create advisor hook directory",
		"failed to write advisor hook file",
	} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("missing %q warning; logs:\n%s", want, logs.String())
		}
	}
}

// --- task_mcp_scope.go ---------------------------------------------------------

// TestLaunchRepoForAgentLockedLayers pins the precedence the launch repo
// chooser implements: the per-agent primary repo, then the per-agent repo
// list's first entry, then the project primary, and "" when nothing is
// configured. A nil manager is the empty answer, not a panic.
func TestLaunchRepoForAgentLockedLayers(t *testing.T) {
	var nilManager *Manager
	if got := nilManager.launchRepoForAgentLocked("scanner"); got != "" {
		t.Errorf("nil manager = %q, want empty", got)
	}

	mk := func(pc ProjectContext) *Manager {
		return &Manager{
			agents:   make(map[string]*AgentProcess),
			idToName: make(map[string]string),
			logger:   slog.Default(),
			project:  pc,
		}
	}

	m := mk(ProjectContext{Org: "acme", AgentPrimaryRepo: func(string) string { return "scanner-repo" }})
	if got, want := m.launchRepoForAgentLocked("scanner"), "acme/scanner-repo"; got != want {
		t.Errorf("agent primary repo: got %q, want %q", got, want)
	}

	m = mk(ProjectContext{Org: "acme", AgentRepos: func(string) []string { return []string{"one", "two"} }})
	if got, want := m.launchRepoForAgentLocked("scanner"), "acme/one"; got != want {
		t.Errorf("agent repo list: got %q, want %q", got, want)
	}

	// An empty per-agent list falls through to the project primary repo.
	m = mk(ProjectContext{Org: "acme", AgentRepos: func(string) []string { return nil }, PrimaryRepoName: "primary"})
	if got, want := m.launchRepoForAgentLocked("scanner"), "acme/primary"; got != want {
		t.Errorf("project primary fallback: got %q, want %q", got, want)
	}

	m = mk(ProjectContext{Org: "acme"})
	if got := m.launchRepoForAgentLocked("scanner"); got != "" {
		t.Errorf("nothing configured: got %q, want empty", got)
	}
}

// --- claude_first_run.go -------------------------------------------------------

// TestSeedClaudeOnboardingForAgentRefusalArms pins every refusal the merge-only
// seeder makes: a non-claude backend, an absent session file, an unstatable
// path, a non-regular file, an unreadable file, an unparseable file, a file
// that needs nothing, and a file the process cannot rewrite. None of them may
// change the file or fail the launch.
func TestSeedClaudeOnboardingForAgentRefusalArms(t *testing.T) {
	t.Setenv("HIVE_WORK_DIR", t.TempDir())
	m := NewManager(map[string]config.AgentConfig{"seed": {Backend: "claude"}}, discardLogger(), ProjectContext{})
	m.mu.RLock()
	agent := m.agents["seed"]
	m.mu.RUnlock()

	// A non-claude backend never seeds, even with a seedable file present.
	home := t.TempDir()
	file := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(file, []byte(`{"userID":"u"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	m.seedClaudeOnboardingForAgent(agent, "codex", home)
	if data, _ := os.ReadFile(file); string(data) != `{"userID":"u"}` {
		t.Fatalf("non-claude backend changed the session file: %s", data)
	}

	// An absent file stays absent (the login menu is the honest state).
	absentHome := filepath.Join(t.TempDir(), "absent")
	m.seedClaudeOnboardingForAgent(agent, "claude", absentHome)
	if _, err := os.Stat(filepath.Join(absentHome, ".claude.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("seeding created a session file: %v", err)
	}

	// An unstatable path (over PATH_MAX, so the stat itself fails with
	// ENAMETOOLONG rather than a plain missing file) warns and returns.
	longHome := filepath.Join(t.TempDir(), strings.Repeat("a/", 3000))
	m.seedClaudeOnboardingForAgent(agent, "claude", longHome)

	// A symlink at .claude.json is not a regular file: refuse, leave the link.
	home = t.TempDir()
	victim := filepath.Join(home, "victim.json")
	if err := os.WriteFile(victim, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, ".claude.json")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}
	m.seedClaudeOnboardingForAgent(agent, "claude", home)
	if data, err := os.ReadFile(victim); err != nil || string(data) != "private" {
		t.Fatalf("symlink target changed: %q, %v", data, err)
	}

	// An unreadable file cannot be adopted: warn and leave it alone.
	home = t.TempDir()
	file = filepath.Join(home, ".claude.json")
	if err := os.WriteFile(file, []byte(`{"userID":"u"}`), 0o000); err != nil {
		t.Fatal(err)
	}
	m.seedClaudeOnboardingForAgent(agent, "claude", home)

	// An unparseable file is left for the CLI, not rewritten.
	home = t.TempDir()
	file = filepath.Join(home, ".claude.json")
	if err := os.WriteFile(file, []byte("definitely not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.seedClaudeOnboardingForAgent(agent, "claude", home)
	if data, _ := os.ReadFile(file); string(data) != "definitely not json" {
		t.Fatalf("unparseable session was rewritten: %s", data)
	}

	// A file that already carries the flag and the trust entry needs nothing.
	home = t.TempDir()
	file = filepath.Join(home, ".claude.json")
	projDir := filepath.Join(m.workDir, "seed")
	onboarded := fmt.Sprintf(`{"hasCompletedOnboarding":true,"projects":{%q:{"hasTrustDialogAccepted":true}}}`, projDir)
	if err := os.WriteFile(file, []byte(onboarded), 0o644); err != nil {
		t.Fatal(err)
	}
	m.seedClaudeOnboardingForAgent(agent, "claude", home)
	if data, _ := os.ReadFile(file); string(data) != onboarded {
		t.Fatalf("an already-onboarded session was rewritten: %s", data)
	}

	// A file this process cannot rewrite (mode 0444, owned by the test user)
	// fails the write and is left byte-identical.
	home = t.TempDir()
	file = filepath.Join(home, ".claude.json")
	if err := os.WriteFile(file, []byte(`{"userID":"u"}`), 0o444); err != nil {
		t.Fatal(err)
	}
	m.seedClaudeOnboardingForAgent(agent, "claude", home)
	if data, _ := os.ReadFile(file); string(data) != `{"userID":"u"}` {
		t.Fatalf("an unwritable session was rewritten: %s", data)
	}
}

// --- manager_tokens.go ---------------------------------------------------------

// TestPropagateCopilotTokenRelaunchesRejectedPane pins the relaunch half of
// the propagation loop: a running pane carrying a rejected-token verdict is
// relaunched onto the fresh token, and the relaunch failure (here: a
// sandboxed agent refuses a restart) is logged, not propagated. A healthy
// pane only gets the environment push.
func TestPropagateCopilotTokenRelaunchesRejectedPane(t *testing.T) {
	t.Setenv("HIVE_WORK_DIR", t.TempDir())
	logs := &lockedBuffer{}
	yes := true
	m := NewManager(map[string]config.AgentConfig{
		"stuck":   {Backend: "copilot", Sandbox: &config.AgentSandboxOverride{Enabled: &yes}},
		"healthy": {Backend: "copilot"},
	}, slog.New(slog.NewTextHandler(logs, nil)), ProjectContext{})
	m.mu.Lock()
	m.sandboxConfig = config.AgentSandboxConfig{Enabled: true}
	m.copilotAuthToken = "gho_fresh"
	stuck := m.agents["stuck"]
	stuck.State = StateRunning
	stuck.tmuxSession = "hive-covprop-stuck"
	stuck.BackendAuth = BackendAuthState{Status: BackendAuthUnlicensed}
	healthy := m.agents["healthy"]
	healthy.State = StateRunning
	healthy.tmuxSession = "hive-covprop-healthy"
	healthy.BackendAuth = BackendAuthState{Status: BackendAuthOK}
	m.mu.Unlock()

	m.propagateCopilotToken()

	deadline := time.Now().Add(10 * time.Second)
	var out string
	for {
		out = logs.String()
		if strings.Contains(out, "relaunching copilot agent onto the refreshed token") &&
			strings.Contains(out, "copilot token relaunch failed") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("relaunch never logged its start and failure; logs:\n%s", out)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if strings.Contains(out, "agent=healthy") && strings.Contains(out, "relaunching copilot agent") {
		t.Errorf("a healthy pane must not be relaunched; logs:\n%s", out)
	}
	// The relaunch was refused because the agent is sandboxed.
	if !strings.Contains(out, "runs in sandbox") {
		t.Errorf("the relaunch refusal must name the sandbox; logs:\n%s", out)
	}
}

// --- repeat_failure_bash_env.go ------------------------------------------------

// TestWriteFileNoFollowWriteError pins the write-failure arm of the
// no-follow create: a write that cannot complete (here: past a tiny
// RLIMIT_FSIZE, the hermetic stand-in for a full volume) surfaces as an
// error and closes the descriptor, never as a half-written file. The rlimit
// is process-wide, so the test restores it before returning; Go's runtime
// ignores the unwatched SIGXFSZ the kernel raises alongside EFBIG, and the
// agent package's tests run sequentially. Linux only: the enforcement is
// verified here, not on every platform (darwin skip baseline).
func TestWriteFileNoFollowWriteError(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs RLIMIT_FSIZE write enforcement; verified on Linux CI only")
	}
	var lim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &lim); err != nil {
		t.Skipf("cannot read RLIMIT_FSIZE: %v", err)
	}
	saved := lim.Cur
	t.Cleanup(func() {
		_ = syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: saved, Max: lim.Max})
	})
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 1, Max: lim.Max}); err != nil {
		t.Skipf("cannot shrink RLIMIT_FSIZE: %v", err)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "route.sh.new")
	err := writeFileNoFollow(path, []byte("longer than one byte"), 0o600)
	if err == nil {
		t.Fatal("writeFileNoFollow succeeded past a 1-byte file size limit")
	}
	if data, rerr := os.ReadFile(path); rerr == nil && len(data) > 1 {
		t.Fatalf("file grew to %d bytes past the limit", len(data))
	}
}

// --- manager_tmux.go -----------------------------------------------------------

// fakeSuExecFailing installs a fake su-exec that passes every command through
// (dropping the user spec, like withFakeSuExec) but fails the given tmux
// subcommands, so the non-fatal warning arms of a session creation can be
// driven against a real tmux server.
func fakeSuExecFailing(t *testing.T, failMatches ...string) {
	t.Helper()
	dir := t.TempDir()
	var cases bytes.Buffer
	for _, m := range failMatches {
		fmt.Fprintf(&cases, "case \"$*\" in *%s*) exit 1 ;; esac\n", m)
	}
	script := "#!/bin/sh\nshift\n" + cases.String() + "exec \"$@\"\n"
	path := filepath.Join(dir, "su-exec")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	waitExecutable(t, path)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// fakePlukOnPath installs a fake pluk binary that reads stdin to EOF, so the
// launch path's LookPath("pluk") succeeds and pipe-pane can attach.
func fakePlukOnPath(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\nexec cat\n"
	path := filepath.Join(dir, "pluk")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	waitExecutable(t, path)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// ensureTmuxSessionAgent builds a manager and agent pinned for a full
// session creation: per-agent UID (so the su-exec and codex arms run), a
// unique session name on the package test tmux server, and the agent limits
// gate off (the cgroup half has its own tests).
func ensureTmuxSessionAgent(t *testing.T, name, backend string) (*Manager, *AgentProcess) {
	t.Helper()
	if !tmuxAvailable() {
		t.Skip("tmux not available")
	}
	t.Setenv("HIVE_WORK_DIR", t.TempDir())
	t.Setenv(agentlimits.EnvEnabled, "off")
	withSharedAgentHome(t)
	m := NewManager(map[string]config.AgentConfig{name: {Backend: backend}}, discardLogger(), ProjectContext{})
	m.mu.Lock()
	agent := m.agents[name]
	agent.UID = 2001
	agent.tmuxSocket = "hive-" + name
	agent.tmuxSession = "hive-" + name
	m.mu.Unlock()
	t.Cleanup(func() { cleanupAgent(t, m, name) })
	return m, agent
}

// TestEnsureTmuxSessionFullCreateWithPlukAttach drives the whole creation
// path a per-UID codex agent takes: the exists-check falls through, the
// session is created through su-exec, the codex home is provisioned, the
// session environment is applied, the pane is respawned, and — with pluk on
// PATH — the run directories and session log are created and the publisher
// is attached with pipe-pane.
func TestEnsureTmuxSessionFullCreateWithPlukAttach(t *testing.T) {
	withFakeSuExec(t)
	fakePlukOnPath(t)
	runDir := t.TempDir()
	origRunDir := plukRunDir
	plukRunDir = runDir
	t.Cleanup(func() { plukRunDir = origRunDir })
	// Point the codex home prefix at this test's tree: the production
	// default lives under /data, which a CI runner does not have.
	codexRoot := t.TempDir()
	origPrefix := codexHomePrefix
	codexHomePrefix = filepath.Join(codexRoot, ".codex-")
	t.Cleanup(func() { codexHomePrefix = origPrefix })

	m, agent := ensureTmuxSessionAgent(t, "covpluk9a", "codex")
	if err := m.ensureTmuxSession(agent); err != nil {
		t.Fatalf("ensureTmuxSession: %v", err)
	}
	if exists, err := m.tmuxSessionExistsForAgent(agent); err != nil || !exists {
		t.Fatalf("session exists = (%v, %v), want (true, nil)", exists, err)
	}
	// The pluk log for the session was pre-created peer-readable.
	logFile := plukSessionLogPath(runDir, agent.tmuxSession)
	info, err := os.Stat(logFile)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("pluk session log = (%v, %v), want a regular file", info, err)
	}
	// The codex home was provisioned.
	if _, err := os.Stat(codexHomePath("covpluk9a")); err != nil {
		t.Fatalf("codex home not provisioned: %v", err)
	}
}

// TestEnsureTmuxSessionRespawnAndPipePaneFailuresAreNonFatal drives the two
// non-fatal warning arms against a real tmux server: a pane respawn that
// fails (the pane keeps its pre-env shell) and a pluk pipe-pane attach that
// fails (no pluk log for the session). Neither may fail the creation.
func TestEnsureTmuxSessionRespawnAndPipePaneFailuresAreNonFatal(t *testing.T) {
	fakeSuExecFailing(t, "respawn-pane", "pipe-pane")
	fakePlukOnPath(t)
	runDir := t.TempDir()
	origRunDir := plukRunDir
	plukRunDir = runDir
	t.Cleanup(func() { plukRunDir = origRunDir })

	m, agent := ensureTmuxSessionAgent(t, "covpluk9b", "claude")
	if err := m.ensureTmuxSession(agent); err != nil {
		t.Fatalf("ensureTmuxSession must survive a failed respawn and pipe-pane: %v", err)
	}
	if exists, err := m.tmuxSessionExistsForAgent(agent); err != nil || !exists {
		t.Fatalf("session exists = (%v, %v), want (true, nil)", exists, err)
	}
}

// TestEnsureTmuxSessionPlukRunDirFailureIsNonFatal drives the run-directory
// failure arm: when pluk is on PATH but the shared run directories cannot be
// created (a regular file where the logs dir must be), the launch logs the
// degraded state and still attaches the publisher against the fallback log
// path.
func TestEnsureTmuxSessionPlukRunDirFailureIsNonFatal(t *testing.T) {
	withFakeSuExec(t)
	fakePlukOnPath(t)
	runDir := t.TempDir()
	origRunDir := plukRunDir
	plukRunDir = runDir
	t.Cleanup(func() { plukRunDir = origRunDir })
	if err := os.WriteFile(filepath.Join(runDir, "logs"), []byte("blocked"), 0o644); err != nil {
		t.Fatal(err)
	}

	m, agent := ensureTmuxSessionAgent(t, "covpluk9c", "claude")
	if err := m.ensureTmuxSession(agent); err != nil {
		t.Fatalf("ensureTmuxSession must survive a failed pluk run dir setup: %v", err)
	}
	if exists, err := m.tmuxSessionExistsForAgent(agent); err != nil || !exists {
		t.Fatalf("session exists = (%v, %v), want (true, nil)", exists, err)
	}
}
