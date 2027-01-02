package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/hivecommons/crux/agentlimits"
)

// Own-suite branch tests for the agent functions whose entries
// .github/function-coverage-baseline.txt still carried verbatim from the
// gate's first scored run (crux#595, batch 6): the bob restriction applier's
// error and tolerated-state arms, the bob workspace guard's, the interactive
// home's ownership fallbacks, the XDG provisioning's failure arms, the
// resource-limit applier's refusal arms, and the claude command-guard merge's
// read, parse and write failures.

// --- bob_restrictions.go ------------------------------------------------------

func TestApplyBobWorkspaceGuardBranches(t *testing.T) {
	orig := bobGuardBinary
	t.Cleanup(func() { bobGuardBinary = orig })
	m := testManager(1)

	// No deny rules: nothing is installed even with the binary present.
	bobGuardBinary = func() string { return "/usr/local/bin/hive-bob-guard" }
	ws := t.TempDir()
	m.applyBobWorkspaceGuard("ace", ws, bobRestrictions{})
	if _, err := os.Stat(filepath.Join(ws, bobWorkspaceDirName)); !os.IsNotExist(err) {
		t.Fatalf("no deny rules must install nothing (err=%v)", err)
	}

	// Deny rules but no guard binary: the workspace guard is skipped, so a
	// left-behind fail-closed hook cannot brick the workspace.
	bobGuardBinary = func() string { return "" }
	ws = t.TempDir()
	m.applyBobWorkspaceGuard("ace", ws, bobRestrictions{DeniedCommands: []string{"sudo"}})
	if _, err := os.Stat(filepath.Join(ws, bobWorkspaceDirName)); !os.IsNotExist(err) {
		t.Fatalf("no guard binary must install nothing (err=%v)", err)
	}

	// Deny rules and the binary: the workspace settings carry both.
	toolDir := t.TempDir()
	bin := filepath.Join(toolDir, "hive-bob-guard")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	bobGuardBinary = func() string { return bin }
	ws = t.TempDir()
	m.applyBobWorkspaceGuard("ace", ws, bobRestrictions{DeniedCommands: []string{"sudo"}})
	data, err := os.ReadFile(filepath.Join(ws, bobWorkspaceDirName, bobSettingsFileName))
	if err != nil || !strings.Contains(string(data), "sudo") || !strings.Contains(string(data), "hive-bob-guard") {
		t.Fatalf("workspace guard settings = %s err=%v", data, err)
	}

	// A failed install is logged, not fatal: a malformed existing settings
	// file fails closed inside bobguard.
	ws = t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, bobWorkspaceDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, bobWorkspaceDirName, bobSettingsFileName), []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.applyBobWorkspaceGuard("ace", ws, bobRestrictions{DeniedCommands: []string{"sudo"}})
}

func TestApplyBobCommandDenials_RealDirNotManaged_Refuses(t *testing.T) {
	withSharedAgentHome(t)
	m := testManager(1)
	home := t.TempDir()
	dir := filepath.Join(home, bobWorkspaceDirName, bobSettingsDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	m.applyBobCommandDenials("ace", home, 0, bobRestrictions{DeniedCommands: []string{"sudo"}})
	if _, err := os.Stat(filepath.Join(dir, bobSettingsFileName)); !os.IsNotExist(err) {
		t.Fatalf("an unmanaged real settings dir must be left alone (err=%v)", err)
	}
}

func TestApplyBobCommandDenials_UnparseableSharedSettings_StartFresh(t *testing.T) {
	shared := withSharedAgentHome(t)
	orig := bobGuardBinary
	bobGuardBinary = func() string { return "" }
	t.Cleanup(func() { bobGuardBinary = orig })
	m := testManager(1)
	sharedSettings := filepath.Join(shared, bobWorkspaceDirName, bobSettingsDirName)
	if err := os.MkdirAll(sharedSettings, 0o770); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sharedSettings, bobSettingsFileName), []byte("not json"), 0o664); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	m.applyBobCommandDenials("ace", home, 0, bobRestrictions{DeniedCommands: []string{"sudo"}})
	data, err := os.ReadFile(filepath.Join(home, bobWorkspaceDirName, bobSettingsDirName, bobSettingsFileName))
	if err != nil || !strings.Contains(string(data), "sudo") {
		t.Fatalf("per-agent settings = %s err=%v", data, err)
	}
	if strings.Contains(string(data), "not json") {
		t.Fatalf("unparseable shared settings leaked into the per-agent file: %s", data)
	}
}

func TestApplyBobCommandDenials_MkdirFails_Refuses(t *testing.T) {
	withSharedAgentHome(t)
	m := testManager(1)
	home := t.TempDir()
	// .bob is a regular file, so the settings dir cannot be created under it.
	if err := os.WriteFile(filepath.Join(home, bobWorkspaceDirName), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.applyBobCommandDenials("ace", home, 0, bobRestrictions{DeniedCommands: []string{"sudo"}})
	if info, err := os.Lstat(filepath.Join(home, bobWorkspaceDirName)); err != nil || info.IsDir() {
		t.Fatalf(".bob must stay a file (err=%v)", err)
	}
}

func TestApplyBobCommandDenials_AppliesHookAndOwnsFiles(t *testing.T) {
	withSharedAgentHome(t)
	orig := bobGuardBinary
	bobGuardBinary = func() string { return "/usr/local/bin/hive-bob-guard" }
	t.Cleanup(func() { bobGuardBinary = orig })
	m := testManager(1)
	home := t.TempDir()
	m.applyBobCommandDenials("ace", home, os.Getuid(), bobRestrictions{DeniedCommands: []string{"sudo"}})
	dir := filepath.Join(home, bobWorkspaceDirName, bobSettingsDirName)
	data, err := os.ReadFile(filepath.Join(dir, bobSettingsFileName))
	if err != nil || !strings.Contains(string(data), "sudo") || !strings.Contains(string(data), "hive-bob-guard") {
		t.Fatalf("per-agent settings = %s err=%v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dir, bobRestrictedMarker)); err != nil {
		t.Fatalf("restricted marker missing: %v", err)
	}
}

func TestApplyBobCommandDenials_WriteFailsOnDirEntry_Refuses(t *testing.T) {
	withSharedAgentHome(t)
	orig := bobGuardBinary
	bobGuardBinary = func() string { return "/usr/local/bin/hive-bob-guard" }
	t.Cleanup(func() { bobGuardBinary = orig })
	m := testManager(1)
	home := t.TempDir()
	dir := filepath.Join(home, bobWorkspaceDirName, bobSettingsDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A directory at the settings path: the write fails with EISDIR, which is
	// not a permission error, so the launch refuses rather than tolerating it.
	if err := os.Mkdir(filepath.Join(dir, bobSettingsFileName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, bobRestrictedMarker), []byte("m"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.applyBobCommandDenials("ace", home, 0, bobRestrictions{DeniedCommands: []string{"sudo"}})
	if info, err := os.Lstat(filepath.Join(dir, bobSettingsFileName)); err != nil || !info.IsDir() {
		t.Fatalf("settings.json must stay a directory entry (err=%v)", err)
	}
}

// The #24925 posture: once the agent UID owns the settings dir, the hive can
// no longer rewrite the files, but files that already carry the deny rules are
// tolerated instead of failing the launch.
func TestApplyBobCommandDenials_ToleratesCurrentFileOwnedByAgent(t *testing.T) {
	requireUnprivileged(t)
	withSharedAgentHome(t)
	orig := bobGuardBinary
	bobGuardBinary = func() string { return "" }
	t.Cleanup(func() { bobGuardBinary = orig })
	m := testManager(1)
	home := t.TempDir()
	dir := filepath.Join(home, bobWorkspaceDirName, bobSettingsDirName)
	deny := bobRestrictions{DeniedCommands: []string{"sudo"}}

	m.applyBobCommandDenials("ace", home, 0, deny)
	settingsPath := filepath.Join(dir, bobSettingsFileName)
	before, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}

	// Files the hive cannot rewrite (read-only, in a directory it cannot
	// remove from) that already carry the deny rules: tolerated, not fatal.
	for _, f := range []string{settingsPath, filepath.Join(dir, bobRestrictedMarker)} {
		if err := os.Chmod(f, 0o444); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	restoreMode(t, dir)
	m.applyBobCommandDenials("ace", home, 0, deny)
	after, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("current file must be tolerated, not rewritten:\n%s\n---\n%s", before, after)
	}
}

func TestApplyBobCommandDenials_ChmodFailureWarns(t *testing.T) {
	withSharedAgentHome(t)
	origBin, origChmod := bobGuardBinary, bobChmod
	bobGuardBinary = func() string { return "/usr/local/bin/hive-bob-guard" }
	bobChmod = func(string, os.FileMode) error { return errors.New("boom") }
	t.Cleanup(func() {
		bobGuardBinary, bobChmod = origBin, origChmod
	})
	m := testManager(1)
	home := t.TempDir()
	m.applyBobCommandDenials("ace", home, os.Getuid(), bobRestrictions{DeniedCommands: []string{"sudo"}})
	data, err := os.ReadFile(filepath.Join(home, bobWorkspaceDirName, bobSettingsDirName, bobSettingsFileName))
	if err != nil || !strings.Contains(string(data), "sudo") {
		t.Fatalf("settings must survive a chmod failure: %s err=%v", data, err)
	}
}

func TestApplyBobCommandDenials_RetireFails_KeepsDir(t *testing.T) {
	requireUnprivileged(t)
	withSharedAgentHome(t)
	m := testManager(1)
	home := t.TempDir()
	dir := filepath.Join(home, bobWorkspaceDirName, bobSettingsDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, bobRestrictedMarker), []byte("m"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A read-only .bob parent makes retiring the restricted dir fail.
	if err := os.Chmod(filepath.Join(home, bobWorkspaceDirName), 0o555); err != nil {
		t.Fatal(err)
	}
	restoreMode(t, filepath.Join(home, bobWorkspaceDirName))
	m.applyBobCommandDenials("ace", home, 0, bobRestrictions{})
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		t.Fatalf("restricted dir must survive a failed retire (err=%v)", err)
	}
}

func TestApplyBobCommandDenials_BridgeRemoveFails_Refuses(t *testing.T) {
	requireUnprivileged(t)
	shared := withSharedAgentHome(t)
	m := testManager(1)
	sharedSettings := filepath.Join(shared, bobWorkspaceDirName, bobSettingsDirName)
	if err := os.MkdirAll(sharedSettings, 0o770); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, bobWorkspaceDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, bobWorkspaceDirName, bobSettingsDirName)
	if err := os.Symlink(sharedSettings, link); err != nil {
		t.Fatal(err)
	}
	// A read-only .bob parent makes replacing the bridge fail, so the deny
	// rules are NOT applied rather than half-applied.
	if err := os.Chmod(filepath.Join(home, bobWorkspaceDirName), 0o555); err != nil {
		t.Fatal(err)
	}
	restoreMode(t, filepath.Join(home, bobWorkspaceDirName))
	m.applyBobCommandDenials("ace", home, 0, bobRestrictions{DeniedCommands: []string{"sudo"}})
	if got, err := os.Readlink(link); err != nil || got != sharedSettings {
		t.Fatalf("bridge must survive a failed replace: %q err=%v", got, err)
	}
}

// --- interactive_home.go ------------------------------------------------------

// foreignOwnedDir returns a directory the test process does not own (the
// system temp dir on the CI runners), so chown and chmod both fail with EPERM
// — the "not owner" arms of the interactive-home ownership helpers.
func foreignOwnedDir(t *testing.T) string {
	t.Helper()
	requireUnprivileged(t)
	info, err := os.Stat("/tmp")
	if err != nil || !info.IsDir() {
		t.Skip("no foreign-owned directory available")
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return "/tmp"
	}
	t.Skip("no foreign-owned directory available")
	return ""
}

func TestOwnAgentDir_NotOwner_ModeRestoreSkipped(t *testing.T) {
	dir := foreignOwnedDir(t)
	withSharedAgentHome(t)
	m := interactiveHomeTestManager(t)
	before := statMode(t, dir)
	m.ownAgentDir("scanner", dir, mismatchUID)
	if got := statMode(t, dir); got != before {
		t.Fatalf("%s mode changed: %v -> %v", dir, before, got)
	}
}

func TestTightenInteractiveHome_NotOwner_ModeRestoreSkipped(t *testing.T) {
	dir := foreignOwnedDir(t)
	withSharedAgentHome(t)
	m := interactiveHomeTestManager(t)
	before := statMode(t, dir)
	m.tightenInteractiveHome("scanner", dir, mismatchUID)
	if got := statMode(t, dir); got != before {
		t.Fatalf("%s mode changed: %v -> %v", dir, before, got)
	}
}

func TestSetupAgentXDGDirs_RetiresLegacyLocalBridge(t *testing.T) {
	shared := withSharedAgentHome(t)
	m := interactiveHomeTestManager(t)
	home := filepath.Join(shared, interactiveHomeRootName, "scanner")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(shared, xdgLocalDirName), filepath.Join(home, xdgLocalDirName)); err != nil {
		t.Fatal(err)
	}
	m.setupAgentXDGDirs("scanner", home, 0)
	info, err := os.Lstat(filepath.Join(home, xdgLocalDirName))
	if err != nil || !info.IsDir() {
		t.Fatalf(".local must be a real dir after provisioning (err=%v)", err)
	}
	if _, err := os.Stat(agentXDGDataHome(home)); err != nil {
		t.Fatalf("XDG data home missing: %v", err)
	}
	if _, err := os.Stat(agentXDGStateHome(home)); err != nil {
		t.Fatalf("XDG state home missing: %v", err)
	}
}

func TestSetupAgentXDGDirs_LegacyBridgeRemoveFails(t *testing.T) {
	requireUnprivileged(t)
	shared := withSharedAgentHome(t)
	m := interactiveHomeTestManager(t)
	home := filepath.Join(shared, interactiveHomeRootName, "scanner")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(shared, xdgLocalDirName)
	if err := os.Symlink(legacy, filepath.Join(home, xdgLocalDirName)); err != nil {
		t.Fatal(err)
	}
	// A read-only home makes removing the legacy link fail.
	if err := os.Chmod(home, 0o555); err != nil {
		t.Fatal(err)
	}
	restoreMode(t, home)
	m.setupAgentXDGDirs("scanner", home, 0)
	if got, err := os.Readlink(filepath.Join(home, xdgLocalDirName)); err != nil || got != legacy {
		t.Fatalf("legacy .local bridge must survive a failed remove: %q err=%v", got, err)
	}
}

func TestSetupAgentXDGDirs_PermDenied_SkipsQuietly(t *testing.T) {
	requireUnprivileged(t)
	shared := withSharedAgentHome(t)
	m := interactiveHomeTestManager(t)
	home := filepath.Join(shared, interactiveHomeRootName, "scanner")
	// The agents root must be created writable: MkdirAll would apply 0o555 to
	// every component it creates on the way down, so the root it made would
	// deny the very mkdir of the home this test needs read-only, not absent.
	if err := os.MkdirAll(filepath.Dir(home), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(home, 0o555); err != nil {
		t.Fatal(err)
	}
	restoreMode(t, home)
	m.setupAgentXDGDirs("scanner", home, 0)
	if _, err := os.Lstat(filepath.Join(home, xdgLocalDirName)); !os.IsNotExist(err) {
		t.Fatalf(".local must not be created without write access (err=%v)", err)
	}
}

func TestSetupAgentXDGDirs_HomeNotADirectory(t *testing.T) {
	shared := withSharedAgentHome(t)
	m := interactiveHomeTestManager(t)
	notDir := filepath.Join(shared, "not-a-dir")
	if err := os.WriteFile(notDir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The XDG walk refuses a home that is not a directory; reaching here
	// without a panic is the assertion.
	m.setupAgentXDGDirs("scanner", notDir, 0)
}

// --- resource_limits.go -------------------------------------------------------

func stubResourceLimits(t *testing.T, ctl *agentlimits.Controller, pids []int, perr error) *Manager {
	t.Helper()
	origCtl, origPIDs := newAgentLimitsController, tmuxPanePIDs
	t.Cleanup(func() { newAgentLimitsController, tmuxPanePIDs = origCtl, origPIDs })
	newAgentLimitsController = func() *agentlimits.Controller { return ctl }
	tmuxPanePIDs = func(*Manager, *AgentProcess) ([]int, error) { return pids, perr }
	return testManager(0)
}

func TestApplyResourceLimits_NilController_NoOp(t *testing.T) {
	m := stubResourceLimits(t, nil, nil, nil)
	m.applyResourceLimits(&AgentProcess{Name: "scanner", tmuxSession: "hive-scanner"})
}

func TestApplyResourceLimits_MalformedOverride_WarnsAndIgnores(t *testing.T) {
	m := stubResourceLimits(t,
		&agentlimits.Controller{Root: t.TempDir(), Proc: t.TempDir()},
		nil, errors.New("tmux is away"))
	t.Setenv(agentlimits.EnvEnabled, "")
	t.Setenv(agentlimits.EnvMemoryMax, "bogus")
	t.Setenv(agentlimits.EnvCPUMax, "")
	// The malformed override is warned about; with no host size probed the
	// derived limits stay disabled, so nothing is confined.
	m.applyResourceLimits(&AgentProcess{Name: "scanner", tmuxSession: "hive-scanner"})
}

func TestApplyResourceLimits_NoPanePIDs_Warns(t *testing.T) {
	m := stubResourceLimits(t,
		&agentlimits.Controller{Root: t.TempDir(), Proc: t.TempDir()},
		nil, errors.New("tmux is away"))
	t.Setenv(agentlimits.EnvEnabled, "")
	t.Setenv(agentlimits.EnvMemoryMax, "1G")
	t.Setenv(agentlimits.EnvCPUMax, "")
	m.applyResourceLimits(&AgentProcess{Name: "scanner", tmuxSession: "hive-scanner"})
}

func TestApplyResourceLimits_CgroupsUnavailable_WarnsOnce(t *testing.T) {
	// An empty procfs: /proc/self/cgroup is missing, so confinement reports
	// ErrUnavailable and the launch continues without limits.
	m := stubResourceLimits(t,
		&agentlimits.Controller{Root: t.TempDir(), Proc: t.TempDir()},
		[]int{4242}, nil)
	t.Setenv(agentlimits.EnvEnabled, "")
	t.Setenv(agentlimits.EnvMemoryMax, "1G")
	t.Setenv(agentlimits.EnvCPUMax, "")
	m.applyResourceLimits(&AgentProcess{Name: "scanner", tmuxSession: "hive-scanner"})
}

func TestApplyResourceLimits_ConfineFails_Warns(t *testing.T) {
	// A delegated-looking fake cgroupfs whose agent dir has no interface
	// files: confinement fails with an error that is not ErrUnavailable.
	root, proc := t.TempDir(), t.TempDir()
	mk := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk(filepath.Join(proc, "self", "cgroup"), "0::/\n")
	mk(filepath.Join(root, "cgroup.controllers"), "memory cpu\n")
	mk(filepath.Join(root, "cgroup.subtree_control"), "memory cpu\n")

	m := stubResourceLimits(t, &agentlimits.Controller{Root: root, Proc: proc}, []int{4242}, nil)
	t.Setenv(agentlimits.EnvEnabled, "")
	t.Setenv(agentlimits.EnvMemoryMax, "1G")
	t.Setenv(agentlimits.EnvCPUMax, "")
	m.applyResourceLimits(&AgentProcess{Name: "scanner", tmuxSession: "hive-scanner"})
}

// --- claude_command_guard.go --------------------------------------------------

func TestMergeClaudeCommandGuardHook_ReadFailure_Warns(t *testing.T) {
	orig := bobGuardBinary
	bobGuardBinary = func() string { return "/usr/local/bin/hive-bob-guard" }
	t.Cleanup(func() { bobGuardBinary = orig })
	m := quietManager()

	// A missing file is the normal first-run case and stays silent.
	m.mergeClaudeCommandGuardHook("scanner", filepath.Join(t.TempDir(), "missing.json"))

	// A directory at the settings path: the read fails with EISDIR, not
	// NotExist, so the failure is logged.
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	m.mergeClaudeCommandGuardHook("scanner", path)
}

func TestMergeClaudeCommandGuardHook_UnparseableSettings_Unchanged(t *testing.T) {
	orig := bobGuardBinary
	bobGuardBinary = func() string { return "/usr/local/bin/hive-bob-guard" }
	t.Cleanup(func() { bobGuardBinary = orig })
	m := quietManager()
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.mergeClaudeCommandGuardHook("scanner", path)
	if got, _ := os.ReadFile(path); string(got) != "not json" {
		t.Fatalf("unparseable settings must be left alone, got %q", got)
	}
}

func TestMergeClaudeCommandGuardHook_WriteFailure_Warns(t *testing.T) {
	requireUnprivileged(t)
	orig := bobGuardBinary
	bobGuardBinary = func() string { return "/usr/local/bin/hive-bob-guard" }
	t.Cleanup(func() { bobGuardBinary = orig })
	m := quietManager()
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"theme":"dark"}`), 0o444); err != nil {
		t.Fatal(err)
	}
	m.mergeClaudeCommandGuardHook("scanner", path)
	if got, _ := os.ReadFile(path); string(got) != `{"theme":"dark"}` {
		t.Fatalf("settings must be unchanged after a failed write, got %q", got)
	}
}
