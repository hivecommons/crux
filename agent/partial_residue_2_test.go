package agent

// Tests for the second batch of partially covered functions recorded in
// .github/function-coverage-baseline.txt (crux#595): the arms the existing
// suite leaves unreached, exercised through direct calls and the package's
// existing seams without changing production behaviour.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/claude"
	"github.com/hivecommons/crux/config"
	"github.com/hivecommons/crux/sharedfile"
)

// --- model_rejection.go --------------------------------------------------------

func TestParkForModelRejection_PauseFailure(t *testing.T) {
	m := interactiveHomeTestManager(t)
	if m.parkForModelRejection("missing", "model-x", 3) {
		t.Fatal("pausing an unknown agent must report failure, not success")
	}
}

func TestRestartAfterModelChange_UnknownAgent(t *testing.T) {
	m := interactiveHomeTestManager(t)
	if err := m.RestartAfterModelChange(context.Background(), "missing", "op"); err == nil {
		t.Fatal("restarting an unknown agent must fail before the relaunch")
	}
}

// --- usersession_remove.go -----------------------------------------------------

func TestKeepSessionForLogin(t *testing.T) {
	if err := keepSessionForLogin(nil); err != nil {
		t.Fatalf("a passing login check must allow removal: %v", err)
	}
	if err := keepSessionForLogin(sharedfile.ErrTooLarge); err != nil {
		t.Fatalf("an oversized file is not a login: %v", err)
	}
	if err := keepSessionForLogin(crux.ErrUserSessionHoldsLogin); !errors.Is(err, crux.ErrUserSessionHoldsLogin) {
		t.Fatalf("a held login must stop the removal: %v", err)
	}
	err := keepSessionForLogin(errors.New("check failed"))
	if err == nil || !strings.Contains(err.Error(), "could not be checked") {
		t.Fatalf("an uncheckable sign-in must keep the session: %v", err)
	}
}

// --- usersession_login.go ------------------------------------------------------

func TestSessionClaudeLoginIsHiveCopy(t *testing.T) {
	if sessionClaudeLoginIsHiveCopy(nil, &claude.OAuthTokens{}) {
		t.Fatal("a nil session holds no credential")
	}
	if !sessionClaudeLoginIsHiveCopy(&claude.OAuthTokens{}, nil) {
		t.Fatal("a refresh-less copy is hive's")
	}
	shared := &claude.OAuthTokens{RefreshToken: "r1"}
	if !sessionClaudeLoginIsHiveCopy(&claude.OAuthTokens{RefreshToken: "r1"}, shared) {
		t.Fatal("the shared refresh token marks hive's copy")
	}
	if sessionClaudeLoginIsHiveCopy(&claude.OAuthTokens{RefreshToken: "r2"}, shared) {
		t.Fatal("a different refresh token is the session's own credential")
	}
	if sessionClaudeLoginIsHiveCopy(&claude.OAuthTokens{RefreshToken: "r2"}, nil) {
		t.Fatal("a refresh token with no shared file is the session's own credential")
	}
}

func TestSessionLoginOpsSessionUID(t *testing.T) {
	ops := sessionLoginOps{statUID: func(string) (int, error) { return 0, errors.New("gone") }}
	if _, err := ops.sessionUID("home"); err == nil || !strings.Contains(err.Error(), "session sandbox unavailable") {
		t.Fatalf("a failing stat must refuse the session: %v", err)
	}
	ops.statUID = func(string) (int, error) {
		return userSessionUIDBase() + userSessionUIDSlots(), nil
	}
	if _, err := ops.sessionUID("home"); err == nil || !strings.Contains(err.Error(), "outside the reserved session range") {
		t.Fatalf("a uid past the reserved range must refuse: %v", err)
	}
	base := userSessionUIDBase()
	ops.statUID = func(string) (int, error) { return base, nil }
	uid, err := ops.sessionUID("home")
	if err != nil || uid != base {
		t.Fatalf("an in-range uid must pass: %d, %v", uid, err)
	}
}

// --- usersession_priv.go -------------------------------------------------------

func TestUserSessionReaderGID(t *testing.T) {
	t.Setenv("HIVE_SESSIONS_READER_GID", "not-a-number")
	if _, err := userSessionReaderGID(); err == nil || !strings.Contains(err.Error(), "positive integer") {
		t.Fatalf("a non-numeric override must fail closed: %v", err)
	}
	t.Setenv("HIVE_SESSIONS_READER_GID", "0")
	if _, err := userSessionReaderGID(); err == nil {
		t.Fatal("a zero override must fail closed")
	}
	t.Setenv("HIVE_SESSIONS_READER_GID", "4242")
	if gid, err := userSessionReaderGID(); err != nil || gid != 4242 {
		t.Fatalf("a numeric override must win: %d, %v", gid, err)
	}
	t.Setenv("HIVE_SESSIONS_READER_GID", "")
	if _, err := userSessionReaderGID(); err == nil || !strings.Contains(err.Error(), userSessionReaderGroup) {
		t.Fatalf("without the group or override the check must fail closed: %v", err)
	}
}

// --- usersession_publish.go ----------------------------------------------------

func TestExecUserSessionPrivStream(t *testing.T) {
	if _, err := execUserSessionPrivStream(context.Background(), userSessionRootSpec, io.Discard, "true"); err == nil ||
		!strings.Contains(err.Error(), "as root") {
		t.Fatalf("streaming a root child must be refused: %v", err)
	}
	if _, err := execUserSessionPrivStream(context.Background(), "", io.Discard, "true"); err == nil {
		t.Fatal("an empty identity must be refused")
	}
	// A non-root identity reaches the child command: on a test host without
	// su-exec the run fails after the command is built, which still exercises
	// the stream path end to end.
	_, _ = execUserSessionPrivStream(context.Background(), "1000:1000", io.Discard, "false")
}

// --- usersession_workspace.go --------------------------------------------------

func TestRemoveWorkspaceStaging(t *testing.T) {
	r := &UserSessionRuntime{priv: func(context.Context, string, io.Reader, ...string) ([]byte, error) {
		return nil, errors.New("handover failed")
	}}
	if err := r.removeWorkspaceStaging("/tmp/staging"); err == nil {
		t.Fatal("a failed privileged removal must surface its error")
	}
	r.priv = func(context.Context, string, io.Reader, ...string) ([]byte, error) { return nil, nil }
	if err := r.removeWorkspaceStaging("/tmp/staging"); err != nil {
		t.Fatalf("a successful privileged removal must pass: %v", err)
	}
}

// --- manager_restart.go --------------------------------------------------------

func TestIsTmuxDuplicateSessionError(t *testing.T) {
	if isTmuxDuplicateSessionError(nil) {
		t.Fatal("nil is not a duplicate-session error")
	}
	if !isTmuxDuplicateSessionError(errors.New("duplicate session: scanner")) {
		t.Fatal("the exact phrase must match")
	}
	if !isTmuxDuplicateSessionError(errors.New("Duplicate Session: scanner")) {
		t.Fatal("the match is case-insensitive")
	}
	if isTmuxDuplicateSessionError(errors.New("no server running")) {
		t.Fatal("an unrelated error must not match")
	}
}

// --- pane_classify.go ----------------------------------------------------------

func TestInferenceBackendMessage(t *testing.T) {
	if got := inferenceBackendMessage("error: inference backend returned 401: rate limited"); got != "rate limited" {
		t.Fatalf("401 fallback = %q, want %q", got, "rate limited")
	}
	if got := inferenceBackendMessage(`{"message":"inference backend returned 401: quota"}`); got != `quota"}` {
		t.Fatalf("401 json fallback = %q", got)
	}
	if got := inferenceBackendMessage("plain pane line"); got != "" {
		t.Fatalf("a line without a message = %q, want empty", got)
	}
	if got := inferenceBackendMessage(`{"message":"model overloaded"}`); got != "model overloaded" {
		t.Fatalf("json message = %q", got)
	}
}

// --- bob_restrictions.go -------------------------------------------------------

func TestSplitMCPPattern(t *testing.T) {
	for _, tc := range []struct {
		pattern string
		server  string
		tool    string
		ok      bool
	}{
		{pattern: "denied-cmd"},
		{pattern: "mcp__"},
		{pattern: "mcp__docs", server: "docs", ok: true},
		{pattern: "mcp__docs__search", server: "docs", tool: "search", ok: true},
	} {
		server, tool, ok := splitMCPPattern(tc.pattern)
		if server != tc.server || tool != tc.tool || ok != tc.ok {
			t.Errorf("splitMCPPattern(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.pattern, server, tool, ok, tc.server, tc.tool, tc.ok)
		}
	}
}

// --- kick_observer_source.go ---------------------------------------------------

func TestKickObserverDetailSource(t *testing.T) {
	detail := "kick refused" + kickObserverSourcePrefix + " dashboard "
	if got := KickObserverDetailSource(detail); got != "dashboard" {
		t.Fatalf("source = %q, want %q", got, "dashboard")
	}
	if got := KickObserverDetailSource("no source here"); got != "" {
		t.Fatalf("a detail without a source = %q, want empty", got)
	}
}

// --- manager_options.go --------------------------------------------------------

func TestSaveUIDMap(t *testing.T) {
	m := interactiveHomeTestManager(t)
	m.uidMap = nil
	m.saveUIDMap() // a nil map has nothing to save; must not panic

	run := filepath.Join(t.TempDir(), "run-uid-map.json")
	persisted := filepath.Join(t.TempDir(), "persisted-uid-map.json")
	oldRun, oldPersisted := UIDMapPath, PersistedUIDMapPath
	UIDMapPath, PersistedUIDMapPath = run, persisted
	t.Cleanup(func() { UIDMapPath, PersistedUIDMapPath = oldRun, oldPersisted })

	m.uidMap = NewUIDMap()
	m.uidMapPath = persisted
	m.saveUIDMap()
	for _, path := range []string{run, persisted} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("uid map not written to %s: %v", path, err)
		}
	}
}

// --- manager_modes.go ----------------------------------------------------------

func TestWriteAgentCapsFile_WriteFailure(t *testing.T) {
	m := interactiveHomeTestManager(t)
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := agentStateDir
	agentStateDir = blocker
	t.Cleanup(func() { agentStateDir = old })
	m.writeAgentCapsFile("scanner", AgentCapabilities{}) // the failure is logged, not returned
	if _, err := os.Stat(CapsFilePath("scanner")); err == nil {
		t.Fatal("no caps file can exist under a file path")
	}
}

// --- claude_turn.go ------------------------------------------------------------

func TestRunClaudeTurn_ArgumentErrors(t *testing.T) {
	var out bytes.Buffer
	if code := RunClaudeTurn([]string{"-h"}, &out, &out); code != 0 {
		t.Fatalf("help exit code = %d, want 0", code)
	}
	if code := RunClaudeTurn([]string{"--prompt-file", ""}, &out, &out); code != 2 {
		t.Fatalf("missing prompt file exit code = %d, want 2", code)
	}
	if code := RunClaudeTurn([]string{"--prompt-file", "f", "--", "claude", "-p"}, &out, &out); code != 2 {
		t.Fatalf("reserved flag exit code = %d, want 2", code)
	}
}

// --- claude_remote_control.go --------------------------------------------------

func TestMoveSharedClaudeSettingsAside(t *testing.T) {
	m := interactiveHomeTestManager(t)
	// A missing file is the steady state; nothing to move.
	m.moveSharedClaudeSettingsAside("scanner", filepath.Join(t.TempDir(), "absent"), "test")

	// Rename failure: the source is a directory and the rejected target
	// exists as a file, so the move fails and is only logged.
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+sharedClaudeSettingsRejectedSuffix, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.moveSharedClaudeSettingsAside("scanner", path, "test")
	rejected, err := os.ReadFile(path + sharedClaudeSettingsRejectedSuffix)
	if err != nil || string(rejected) != "old" {
		t.Fatalf("a failed move must leave the earlier rejected copy: %q, %v", rejected, err)
	}

	// Success: the file is moved onto the rejected path.
	home := t.TempDir()
	live := filepath.Join(home, "settings.json")
	if err := os.WriteFile(live, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.moveSharedClaudeSettingsAside("scanner", live, "test")
	if _, err := os.Stat(live); !os.IsNotExist(err) {
		t.Fatalf("the settings file must be moved aside: %v", err)
	}
	rejected, rerr := os.ReadFile(live + sharedClaudeSettingsRejectedSuffix)
	if rerr != nil || string(rejected) != "{}" {
		t.Fatalf("the rejected copy = %q, %v", rejected, rerr)
	}
}

// --- sandbox_workspace.go ------------------------------------------------------

func TestSandboxExecutorTeardownWorkspace(t *testing.T) {
	e := &SandboxExecutor{Logger: discardLogger()}

	// Retain failure: the transcript path is a directory, so the read fails
	// and the teardown logs it but still removes the workspace.
	root := t.TempDir()
	ws := filepath.Join(root, "ws-retain-fail")
	if err := os.MkdirAll(filepath.Join(ws, ".hive", "sandbox-transcript.log"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.teardownWorkspace(SandboxKickSpec{Agent: "scanner", WorkspaceDir: root}, SandboxKickResult{Workspace: ws})
	if _, err := os.Stat(ws); !os.IsNotExist(err) {
		t.Fatalf("the workspace must still be removed after a retain failure: %v", err)
	}

	// Removal failure: a read-protected subdirectory blocks RemoveAll for an
	// unprivileged runner, leaving the tree to the workspace sweep.
	requireUnprivileged(t)
	root = t.TempDir()
	ws = filepath.Join(root, "ws-locked")
	if err := os.MkdirAll(filepath.Join(ws, "locked"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "locked", "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(ws, "locked"), 0o555); err != nil {
		t.Fatal(err)
	}
	restoreMode(t, filepath.Join(ws, "locked"))
	e.teardownWorkspace(SandboxKickSpec{Agent: "scanner", WorkspaceDir: root}, SandboxKickResult{Workspace: ws})
	if _, err := os.Stat(ws); err != nil {
		t.Fatalf("the workspace must survive a failed removal: %v", err)
	}

	// Success: no transcript, a plain tree, everything removed.
	root = t.TempDir()
	ws = filepath.Join(root, "ws-ok")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	e.teardownWorkspace(SandboxKickSpec{Agent: "scanner", WorkspaceDir: root}, SandboxKickResult{Workspace: ws})
	if _, err := os.Stat(ws); !os.IsNotExist(err) {
		t.Fatalf("the workspace must be removed: %v", err)
	}
}

// --- sandbox_inference_relay.go ------------------------------------------------

func TestSandboxExecutorWarnInferenceRelay(t *testing.T) {
	var logs bytes.Buffer
	e := &SandboxExecutor{Logger: slog.New(slog.NewTextHandler(&logs, nil))}
	e.warnInferenceRelay("scanner", "listen", errors.New("down"))
	if !strings.Contains(logs.String(), "sandbox inference listener unavailable") {
		t.Fatalf("the warning was not logged: %s", logs.String())
	}
}

// --- cline.go ------------------------------------------------------------------

func TestValidateClineLaunch(t *testing.T) {
	ctx := context.Background()
	confined := &AgentProcess{Name: "scanner", UID: 1001, Config: config.AgentConfig{Model: "openrouter/x"}}
	unconfined := &AgentProcess{Name: "scanner", UID: 0, Config: config.AgentConfig{Model: "openrouter/x"}}

	// No OS sandbox: the launch is refused rather than run unconstrained.
	t.Setenv("HIVE_CLINE_DANGEROUSLY_RUN_UNCONFINED", "")
	if err := validateClineLaunch(ctx, "/nonexistent/cline", unconfined, ""); err == nil ||
		!strings.Contains(err.Error(), "HIVE_CLINE_DANGEROUSLY_RUN_UNCONFINED") {
		t.Fatalf("an unconfined launch must be refused: %v", err)
	}

	// A missing CLI binary fails the probe.
	if err := validateClineLaunch(ctx, "/nonexistent/cline", confined, ""); err == nil ||
		!strings.Contains(err.Error(), "Cline CLI unavailable") {
		t.Fatalf("a missing binary must fail the probe: %v", err)
	}

	// A capable CLI reaches the credential check, which fails on an empty
	// config dir (providers.json is missing) — the arm, not a panic.
	fake := filepath.Join(t.TempDir(), "cline")
	script := "#!/bin/sh\necho '--json --provider --model --cwd --config --data-dir --timeout --auto-approve --thinking'\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HIVE_CLINE_CONFIG_DIR", t.TempDir())
	if err := validateClineLaunch(ctx, fake, confined, ""); err == nil ||
		!strings.Contains(err.Error(), "Cline provider config missing") {
		t.Fatalf("an empty credential dir must fail the config check: %v", err)
	}
}

// --- repeat_failure_bash_env.go ------------------------------------------------

func TestEnsureRepeatFailureRecordDirAs(t *testing.T) {
	dir := t.TempDir()
	recordPath := filepath.Join(dir, "records", "raw.jsonl")
	if err := ensureRepeatFailureRecordDirAs("", recordPath); err != nil {
		t.Fatalf("direct creation failed: %v", err)
	}
	// The su-exec arm: on a host without su-exec the provisioning fails and
	// the error is wrapped; with it, the dir is created as the agent user.
	_ = ensureRepeatFailureRecordDirAs("1000:1000", recordPath)
}

func TestWriteRepeatFailureRouteFile(t *testing.T) {
	dir := t.TempDir()
	// A record path under a file ancestor cannot be created.
	blocked := filepath.Join(dir, "file-parent")
	if err := os.WriteFile(blocked, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeRepeatFailureRouteFile("", filepath.Join(blocked, "sub", "raw.jsonl"),
		filepath.Join(dir, "route.sh"), []byte("x")); err == nil {
		t.Fatal("an uncreatable record dir must fail the route write")
	}
	// The agent-user arm delegates to writeFileAsUser; its outcome depends on
	// su-exec, but the arm itself is what the residue holds.
	recordPath := filepath.Join(dir, "records", "raw.jsonl")
	if err := ensureRepeatFailureRecordDirAs("", recordPath); err != nil {
		t.Fatal(err)
	}
	_ = writeRepeatFailureRouteFile("1000:1000", recordPath, filepath.Join(dir, "route.sh"), []byte("x"))
}

func TestWriteRepeatFailureRouteFileNoFollow(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "route.sh")
	if err := writeRepeatFailureRouteFileNoFollow(path, []byte("content")); err != nil {
		t.Fatalf("a plain write failed: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "content" {
		t.Fatalf("route file = %q, %v", data, err)
	}

	// Write failure: a non-empty directory at the temp path survives the
	// remove and blocks the O_EXCL create.
	if err := os.MkdirAll(filepath.Join(path+".new", "child"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeRepeatFailureRouteFileNoFollow(path, []byte("x")); err == nil {
		t.Fatal("a blocked temp path must fail the write")
	}

	// Rename failure: the target is a non-empty directory.
	target := filepath.Join(dir, "route-target")
	if err := os.MkdirAll(filepath.Join(target, "child"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeRepeatFailureRouteFileNoFollow(target, []byte("x")); err == nil {
		t.Fatal("renaming onto a non-empty directory must fail")
	}
}

// --- repeat_failure_record.go --------------------------------------------------

func TestOwnRepeatFailureDir(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "record")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ownRepeatFailureDir(path, 0, 0o700); err != nil {
		t.Fatalf("uid 0 only chmods: %v", err)
	}
	if err := ownRepeatFailureDir(path, os.Getuid(), 0o700); err != nil {
		t.Fatalf("chown to the owning uid must pass: %v", err)
	}
	requireUnprivileged(t)
	if err := ownRepeatFailureDir(path, mismatchUID, 0o700); err == nil {
		t.Fatal("chown to another uid must fail unprivileged")
	}
	if err := ownRepeatFailureDir(filepath.Join(dir, "absent"), 0, 0o700); err == nil {
		t.Fatal("chmod of a missing path must fail")
	}
}

// --- interactive_home_bridge.go ------------------------------------------------

func TestEnsureSharedBridgeTarget(t *testing.T) {
	m := interactiveHomeTestManager(t)
	shared := withSharedAgentHome(t)

	// Success: the target is created inside the shared root.
	inside := filepath.Join(shared, "agents", "scanner", ".local", "share", "opencode")
	m.ensureSharedBridgeTarget("scanner", inside)
	if info, err := os.Stat(inside); err != nil || !info.IsDir() {
		t.Fatalf("shared bridge target not created: %v", err)
	}

	// A target outside the shared root is an escape, reported as a warning.
	m.ensureSharedBridgeTarget("scanner", filepath.Join(t.TempDir(), "outside"))

	// A read-protected parent is the expected not-owner steady state.
	requireUnprivileged(t)
	locked := filepath.Join(shared, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	restoreMode(t, locked)
	m.ensureSharedBridgeTarget("scanner", filepath.Join(locked, "denied"))
}

func TestBridgeXDGDataFile(t *testing.T) {
	shared := withSharedAgentHome(t)
	m := interactiveHomeTestManager(t)
	home := filepath.Join(shared, "agents", "scanner")

	// Plain bridge: the per-agent dir is created and the entry linked.
	m.bridgeXDGDataFile("scanner", home, "opencode/log/id", 0)
	if _, err := os.Lstat(filepath.Join(agentXDGDataHome(home), "opencode", "log", "id")); err != nil {
		t.Fatalf("bridged entry not created: %v", err)
	}

	// Legacy whole-directory bridge: the symlink is retired, not followed.
	legacy := filepath.Join(agentXDGDataHome(home), "legacy")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(shared, "elsewhere"), legacy); err != nil {
		t.Fatal(err)
	}
	m.bridgeXDGDataFile("scanner", home, "legacy/file", 0)
	if info, err := os.Lstat(legacy); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("the legacy link must be retired for a real directory: %v, %v", info, err)
	}

	// A stale link behind a read-only parent cannot be removed.
	stale := filepath.Join(agentXDGDataHome(home), "stale")
	if err := os.Symlink(filepath.Join(shared, "elsewhere"), stale); err != nil {
		t.Fatal(err)
	}
	requireUnprivileged(t)
	if err := os.Chmod(filepath.Dir(stale), 0o555); err != nil {
		t.Fatal(err)
	}
	restoreMode(t, filepath.Dir(stale))
	m.bridgeXDGDataFile("scanner", home, "stale/file", 0)
	if got, err := os.Readlink(stale); err != nil || got != filepath.Join(shared, "elsewhere") {
		t.Fatalf("the stale link must survive a failed remove: %q, %v", got, err)
	}

	// A read-protected parent also blocks the per-agent dir creation.
	m.bridgeXDGDataFile("scanner", home, "blocked/file", 0)
	if _, err := os.Lstat(filepath.Join(filepath.Dir(stale), "blocked")); !os.IsNotExist(err) {
		t.Fatalf("a blocked parent must not create the per-agent dir: %v", err)
	}
}
