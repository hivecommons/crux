package agent

// Own-suite branch tests for the agent functions whose entries
// .github/function-coverage-baseline.txt still carried verbatim from the
// gate's first scored run (crux#595, batch 11): the bob v2 settings
// writer's mkdir/read/unchanged/write arms, the shared .gitconfig bridge
// retirement's foreign-target and remove-refused arms, the agy record-dir
// provisioner's off/non-agy/failure arms, the aider rc writer's
// remove-refused, inspect-failure and write-failure arms, the sign-in
// relink's move-aside failure, and the credential-refreshable probe's
// nil/unknown/non-claude/override/file arms.

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hivecommons/crux/config"
)

func batch11Logger() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, nil)), &buf
}

// --- bob_settings.go ------------------------------------------------------------

// TestEnsureBobV2AuthSettingsMkdirFailure: a home that is a regular file
// cannot hold the settings dir; the failure is logged and nothing is written.
func TestEnsureBobV2AuthSettingsMkdirFailure(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	if err := os.WriteFile(home, []byte("not a dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	logger, logs := batch11Logger()
	m := &Manager{logger: logger}
	m.ensureBobV2AuthSettings("tester", home)
	if !strings.Contains(logs.String(), "bob v2 settings: mkdir failed") {
		t.Fatalf("mkdir failure not logged: %s", logs.String())
	}
}

// TestEnsureBobV2AuthSettingsReadFailure: a settings path that cannot be
// read (a directory) is left alone, not rewritten from empty.
func TestEnsureBobV2AuthSettingsReadFailure(t *testing.T) {
	home := t.TempDir()
	path := bobV2SettingsPath(home)
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	logger, logs := batch11Logger()
	m := &Manager{logger: logger}
	m.ensureBobV2AuthSettings("tester", home)
	if !strings.Contains(logs.String(), "bob v2 settings: read failed") {
		t.Fatalf("read failure not logged: %s", logs.String())
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		t.Fatalf("unreadable settings path was replaced: %v %v", info, err)
	}
}

// TestEnsureBobV2AuthSettingsUnchangedIsNotRewritten: a file that already
// carries the harness provider and the disabled auto-update is not rewritten.
func TestEnsureBobV2AuthSettingsUnchangedIsNotRewritten(t *testing.T) {
	home := t.TempDir()
	m := &Manager{logger: discardLogger()}
	m.ensureBobV2AuthSettings("tester", home)
	path := bobV2SettingsPath(home)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	logger, logs := batch11Logger()
	m.logger = logger
	m.ensureBobV2AuthSettings("tester", home)
	if strings.Contains(logs.String(), "asserted harness provider") {
		t.Fatalf("an already-correct file was rewritten: %s", logs.String())
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("settings changed on a no-op pass:\nbefore %s\nafter  %s", before, after)
	}
}

// TestEnsureBobV2AuthSettingsWriteFailure: a settings dir that refuses the
// write logs the failure and leaves no file behind.
func TestEnsureBobV2AuthSettingsWriteFailure(t *testing.T) {
	requireUnprivileged(t)
	home := t.TempDir()
	path := bobV2SettingsPath(home)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	restoreMode(t, dir)
	logger, logs := batch11Logger()
	m := &Manager{logger: logger}
	m.ensureBobV2AuthSettings("tester", home)
	if !strings.Contains(logs.String(), "bob v2 settings: write failed") {
		t.Fatalf("write failure not logged: %s", logs.String())
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("settings file appeared despite the refused write: %v", err)
	}
}

// --- interactive_home_gitconfig.go ------------------------------------------------

// TestRetireSharedGitConfigBridgeForeignTarget: a .gitconfig symlink that
// points anywhere but the shared file is the agent's own and stays; a home
// with no .gitconfig at all is a no-op.
func TestRetireSharedGitConfigBridgeForeignTarget(t *testing.T) {
	withSharedAgentHome(t)
	logger, logs := batch11Logger()
	m := &Manager{logger: logger}
	home := t.TempDir()

	m.retireSharedGitConfigBridge("scanner", home) // nothing there

	elsewhere := filepath.Join(t.TempDir(), "my.gitconfig")
	if err := os.WriteFile(elsewhere, []byte("[alias]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, gitConfigFileName)
	if err := os.Symlink(elsewhere, link); err != nil {
		t.Fatal(err)
	}
	m.retireSharedGitConfigBridge("scanner", home)
	if target, err := os.Readlink(link); err != nil || target != elsewhere {
		t.Fatalf("foreign .gitconfig link was touched: %q %v", target, err)
	}
	if logs.Len() != 0 {
		t.Fatalf("no-op passes logged: %s", logs.String())
	}
}

// TestRetireSharedGitConfigBridgeRemoveRefused: a home that refuses the
// unlink keeps the bridge and logs why global config stays shared.
func TestRetireSharedGitConfigBridgeRemoveRefused(t *testing.T) {
	requireUnprivileged(t)
	shared := withSharedAgentHome(t)
	logger, logs := batch11Logger()
	m := &Manager{logger: logger}
	home := t.TempDir()
	link := filepath.Join(home, gitConfigFileName)
	if err := os.Symlink(filepath.Join(shared, gitConfigFileName), link); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home, 0o555); err != nil {
		t.Fatal(err)
	}
	restoreMode(t, home)
	m.retireSharedGitConfigBridge("scanner", home)
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("bridge vanished despite the refused remove: %v", err)
	}
	if !strings.Contains(logs.String(), "failed to retire shared .gitconfig bridge") {
		t.Fatalf("remove failure not logged: %s", logs.String())
	}
}

// --- repeat_failure_agy.go ------------------------------------------------------

// TestProvisionRepeatFailureAgyRecordDirArms: another backend, an
// interactive agy launch and a check that is off create nothing; a record
// dir that cannot be created is logged and the launch goes on.
func TestProvisionRepeatFailureAgyRecordDirArms(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(agyLaunchModeEnv, agyLaunchModeHeadless)
	logger, logs := batch11Logger()
	m := NewManager(map[string]config.AgentConfig{"scanner": {Backend: "agy", Model: "m"}}, logger, ProjectContext{})
	ap := &AgentProcess{Name: "scanner", Config: config.AgentConfig{Backend: "agy", Model: "m"}}
	on := false
	m.SetRepeatFailureEnabledResolver(func() bool { return on })
	recordDir := filepath.Dir(RepeatFailureRecordPath(home))

	m.provisionRepeatFailureAgyRecordDir(ap, "agy") // check off
	on = true
	m.provisionRepeatFailureAgyRecordDir(ap, "claude") // not agy
	if _, err := os.Lstat(recordDir); !os.IsNotExist(err) {
		t.Fatalf("record dir created while the route does not apply: %v", err)
	}

	// ~/.hive is a regular file, so the record dir cannot be made under it.
	if err := os.WriteFile(filepath.Join(home, ".hive"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.provisionRepeatFailureAgyRecordDir(ap, "agy")
	if !strings.Contains(logs.String(), "creating the agy record dir failed") {
		t.Fatalf("record dir failure not logged: %s", logs.String())
	}
}

// --- repeat_failure_aider.go ----------------------------------------------------

// TestProvisionRepeatFailureAiderBashrcFailureArms pins the three
// best-effort failure arms: Hive's own rc file that cannot be removed once
// the route is off, an rc path that cannot be inspected, and a staging file
// that cannot be created. Each is logged and leaves the home as it was.
func TestProvisionRepeatFailureAiderBashrcFailureArms(t *testing.T) {
	withSharedAgentHome(t)
	on := true
	m := aiderRFManager(t, &on)
	logger, logs := batch11Logger()
	m.logger = logger
	ap := &AgentProcess{Name: "scanner", UID: 4242, Config: config.AgentConfig{Backend: "aider", Model: "m"}}

	t.Run("remove refused", func(t *testing.T) {
		requireUnprivileged(t)
		logs.Reset()
		home := t.TempDir()
		on = true
		m.provisionRepeatFailureAiderBashrc(ap, home, "aider")
		rc := filepath.Join(home, ".bashrc")
		if ours, _ := isRepeatFailureAiderBashrc(rc); !ours {
			t.Fatal("setup: route rc file not written")
		}
		if err := os.Chmod(home, 0o555); err != nil {
			t.Fatal(err)
		}
		restoreMode(t, home)
		on = false
		m.provisionRepeatFailureAiderBashrc(ap, home, "aider")
		if ours, _ := isRepeatFailureAiderBashrc(rc); !ours {
			t.Fatal("rc file vanished despite the refused remove")
		}
		if !strings.Contains(logs.String(), "removing the aider ~/.bashrc failed") {
			t.Fatalf("remove failure not logged: %s", logs.String())
		}
	})

	t.Run("inspect failed", func(t *testing.T) {
		logs.Reset()
		on = true
		home := filepath.Join(t.TempDir(), "home")
		if err := os.WriteFile(home, []byte("not a dir"), 0o600); err != nil {
			t.Fatal(err)
		}
		m.provisionRepeatFailureAiderBashrc(ap, home, "aider")
		if !strings.Contains(logs.String(), "inspecting ~/.bashrc failed") {
			t.Fatalf("inspect failure not logged: %s", logs.String())
		}
	})

	t.Run("write failed", func(t *testing.T) {
		logs.Reset()
		on = true
		home := t.TempDir()
		rc := filepath.Join(home, ".bashrc")
		// A non-empty directory at the staging name survives the pre-clean
		// remove, so the O_EXCL create fails.
		tmp := rc + ".hive-new"
		if err := os.MkdirAll(filepath.Join(tmp, "keep"), 0o755); err != nil {
			t.Fatal(err)
		}
		m.provisionRepeatFailureAiderBashrc(ap, home, "aider")
		if !strings.Contains(logs.String(), "writing the aider ~/.bashrc failed") {
			t.Fatalf("write failure not logged: %s", logs.String())
		}
		if _, err := os.Lstat(rc); !os.IsNotExist(err) {
			t.Fatalf("rc file installed despite the failed write: %v", err)
		}
	})
}

// --- claude_credential_bridge.go ------------------------------------------------

// TestRelinkUnreadableAfterSignInMoveAsideFails: a private credential that
// cannot be moved aside is reported, no repair is recorded and no symlink is
// planted.
func TestRelinkUnreadableAfterSignInMoveAsideFails(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, ".credentials.json")
	target := filepath.Join(t.TempDir(), "shared.json")
	m := &Manager{logger: discardLogger()}
	rep, err := m.relinkUnreadableAfterSignIn("scanner", link, target)
	if err == nil || !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "move private credential aside") {
		t.Fatalf("err = %v, want a wrapped not-exist move-aside failure", err)
	}
	if rep != nil {
		t.Fatalf("repair recorded for a failed move-aside: %+v", rep)
	}
	if _, lerr := os.Lstat(link); !os.IsNotExist(lerr) {
		t.Fatalf("symlink planted despite the failure: %v", lerr)
	}
}

// --- authprobe.go -------------------------------------------------------------------

// TestAgentCredentialRefreshableArms: a nil manager, an unknown agent and a
// non-claude backend claim nothing; a claude override on another backend is
// probed; and the file probe decides for a claude agent whose grant is not
// revoked.
func TestAgentCredentialRefreshableArms(t *testing.T) {
	emptySharedPaths(t)
	t.Setenv("HOME", t.TempDir())

	var nilM *Manager
	if r, k := nilM.AgentCredentialRefreshable("scanner"); r || k {
		t.Fatalf("nil manager = %v,%v", r, k)
	}

	m := NewManager(map[string]config.AgentConfig{}, discardLogger(), ProjectContext{})
	if r, k := m.AgentCredentialRefreshable("ghost"); r || k {
		t.Fatalf("unknown agent = %v,%v", r, k)
	}

	m.mu.Lock()
	m.agents["copilot"] = &AgentProcess{Name: "copilot", Config: config.AgentConfig{Backend: "copilot"}}
	m.agents["override"] = &AgentProcess{Name: "override", Config: config.AgentConfig{Backend: "claude"}, BackendOverride: "copilot"}
	m.agents["claude"] = &AgentProcess{Name: "claude", Config: config.AgentConfig{Backend: "copilot"}, BackendOverride: "claude"}
	m.mu.Unlock()

	if r, k := m.AgentCredentialRefreshable("copilot"); r || k {
		t.Fatalf("copilot backend = %v,%v; ADR-0024 records no idle-refresh path", r, k)
	}
	if r, k := m.AgentCredentialRefreshable("override"); r || k {
		t.Fatalf("claude overridden to copilot = %v,%v", r, k)
	}
	if r, k := m.AgentCredentialRefreshable("claude"); r || !k {
		t.Fatalf("claude with no credential file = %v,%v, want false,true", r, k)
	}
	writeClaudeCreds(t, filepath.Join(os.Getenv("HOME"), ".claude", ".credentials.json"))
	if r, k := m.AgentCredentialRefreshable("claude"); !r || !k {
		t.Fatalf("claude with a live credential file = %v,%v, want true,true", r, k)
	}
}
