package agent

// Own-suite branch tests for the agent functions whose entries
// .github/function-coverage-baseline.txt still carried verbatim from the
// gate's first scored run (crux#595, batch 12): the codex hook trust
// exchange's write, parse and protocol error arms, hiveClientVersion's
// no-build-info arms, the Claude settings bridge's unusable-shared-settings
// arms, the canary retry's default delivery and its failure log, the sandbox
// Job event kinds the watcher reports, and the missing-session restart's
// nil-context, unknown-agent and bad-spec validation arms.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/hivecommons/crux/config"
	"github.com/hivecommons/crux/kubejob"
	"github.com/hivecommons/crux/sandbox"
)

// --- advisor_hook.go --------------------------------------------------------

// codexFailWriter fails every write from the failOn-th call onward, so a
// test can cut the trust RPC sequence at any message; failOn 0 never fails.
type codexFailWriter struct {
	failOn int
	writes int
}

func (w *codexFailWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.failOn > 0 && w.writes >= w.failOn {
		return 0, errors.New("scripted write failure")
	}
	return len(p), nil
}

// codexErrReader fails every read, for the scanner-error arm.
type codexErrReader struct{}

func (codexErrReader) Read([]byte) (int, error) {
	return 0, errors.New("scripted read failure")
}

// codexTrustLine marshals v to the JSON-RPC line the fake app-server sends.
func codexTrustLine(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// codexTrustHooksLine answers hooks/list with one Stop hook from sourcePath
// in the given trust state.
func codexTrustHooksLine(sourcePath, trust, key, hash string) string {
	return codexTrustLine(map[string]any{
		"id": 2,
		"result": map[string]any{
			"data": []any{map[string]any{
				"hooks": []any{map[string]any{
					"key":         key,
					"eventName":   "stop",
					"sourcePath":  sourcePath,
					"trustStatus": trust,
					"currentHash": hash,
				}},
			}},
		},
	})
}

// codexTrustReader serves the given response lines, then EOF.
func codexTrustReader(lines ...string) io.Reader {
	if len(lines) == 0 {
		return strings.NewReader("")
	}
	return strings.NewReader(strings.Join(lines, "\n") + "\n")
}

// TestCodexHookTrustExchangeErrorPaths drives every error return of the
// exchange directly over its io.Writer/io.Reader seams: each RPC send can
// fail, each response can be malformed, rejected or unparseable, the hook
// list can lack the Stop hook or its key and hash, and the batch write can
// report a status other than ok.
func TestCodexHookTrustExchangeErrorPaths(t *testing.T) {
	const hooksPath = "/data/home/scout/.codex/hooks.json"
	initOK := codexTrustLine(map[string]any{"id": 1, "result": map[string]any{"userAgent": "fake"}})
	untrusted := codexTrustHooksLine(hooksPath, "untrusted", hooksPath+":stop:0:0", "sha256:abc123")
	otherHook := codexTrustHooksLine("/elsewhere/hooks.json", "untrusted", "other:stop:0:0", "sha256:other")
	noKey := codexTrustHooksLine(hooksPath, "untrusted", "", "")
	writeOK := codexTrustLine(map[string]any{"id": 3, "result": map[string]any{"status": "ok"}})

	tests := []struct {
		name    string
		writer  *codexFailWriter
		reader  io.Reader
		wantErr string
	}{
		{"initialize send fails", &codexFailWriter{failOn: 1}, codexTrustReader(), "send initialize"},
		{"initialized send fails", &codexFailWriter{failOn: 2}, codexTrustReader(initOK), "send initialized"},
		{"hooks/list send fails", &codexFailWriter{failOn: 3}, codexTrustReader(initOK), "send hooks/list"},
		{"config/batchWrite send fails", &codexFailWriter{failOn: 4}, codexTrustReader(initOK, untrusted), "send config/batchWrite"},
		{"malformed initialize response", &codexFailWriter{}, codexTrustReader("{oops}"), "malformed app-server line"},
		{"initialize rejected", &codexFailWriter{}, codexTrustReader(`{"id":1,"error":"too old"}`), "initialize rejected"},
		{"scanner read error", &codexFailWriter{}, io.MultiReader(strings.NewReader(initOK+"\n"), codexErrReader{}), "scripted read failure"},
		{"unparseable hooks/list result", &codexFailWriter{}, codexTrustReader(initOK, `{"id":2,"result":"nope"}`), "parse hooks/list result"},
		{"no Stop hook from the hooks path", &codexFailWriter{}, codexTrustReader(initOK, otherHook), "reported no Stop hook"},
		{"untrusted hook without key or hash", &codexFailWriter{}, codexTrustReader(initOK, noKey), "has no key or currentHash"},
		{"unparseable config/batchWrite result", &codexFailWriter{}, codexTrustReader(initOK, untrusted, `{"id":3,"result":"nope"}`), "parse config/batchWrite result"},
		{"config/batchWrite status not ok", &codexFailWriter{}, codexTrustReader(initOK, untrusted, `{"id":3,"result":{"status":"error"}}`), `config/batchWrite status "error", want "ok"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := codexHookTrustExchange(tt.writer, tt.reader, hooksPath)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("codexHookTrustExchange err = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}

	// The full happy path over the same seams: an untrusted hook is trusted
	// through config/batchWrite and the exchange reports success.
	w := &codexFailWriter{}
	if err := codexHookTrustExchange(w, codexTrustReader(initOK, untrusted, writeOK), hooksPath); err != nil {
		t.Fatalf("untrusted hook must be trusted end to end, got %v", err)
	}
	if w.writes != 4 {
		t.Fatalf("writes = %d, want the four RPCs initialize, initialized, hooks/list and config/batchWrite", w.writes)
	}
}

// TestHiveClientVersion pins both arms of the version the initialize
// request reports: a build without readable info, or with an empty
// Main.Version, falls back to "dev"; a versioned build reports its version.
func TestHiveClientVersion(t *testing.T) {
	if v := hiveClientVersion(); v == "" {
		t.Fatal("hiveClientVersion returned an empty version for a live build")
	}
	orig := hiveClientBuildInfo
	t.Cleanup(func() { hiveClientBuildInfo = orig })

	hiveClientBuildInfo = func() (*debug.BuildInfo, bool) { return nil, false }
	if got := hiveClientVersion(); got != "dev" {
		t.Fatalf("no build info: hiveClientVersion = %q, want dev", got)
	}
	hiveClientBuildInfo = func() (*debug.BuildInfo, bool) { return &debug.BuildInfo{}, true }
	if got := hiveClientVersion(); got != "dev" {
		t.Fatalf("empty Main.Version: hiveClientVersion = %q, want dev", got)
	}
	hiveClientBuildInfo = func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Version: "v1.9.2"}}, true
	}
	if got := hiveClientVersion(); got != "v1.9.2" {
		t.Fatalf("versioned build: hiveClientVersion = %q, want v1.9.2", got)
	}
}

// --- claude_command_guard.go ------------------------------------------------

// TestClaudeSettingsBridgeRefusesUnusableSharedSettings: the bridge refuses
// to run before it can guarantee the shared settings are hive's — a missing
// shared .claude directory, a missing settings.json, a symlinked replacement
// and a group-writable one each stop the launch-side bridge with the reason
// named, rather than launching without the guard hook.
func TestClaudeSettingsBridgeRefusesUnusableSharedSettings(t *testing.T) {
	t.Setenv("HIVE_SHARED_AGENT_HOME", "")
	shared := withSharedAgentHome(t)
	agent := rcTestAgent()
	m := quietManager()

	if err := m.ensureClaudeSettingsBridge(agent); err == nil || !strings.Contains(err.Error(), "unavailable shared Claude settings directory") {
		t.Fatalf("missing shared dir err = %v", err)
	}

	if err := os.MkdirAll(filepath.Join(shared, claudeHomeDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	target := sharedClaudeSettingsFile()
	if err := m.ensureClaudeSettingsBridge(agent); err == nil || !os.IsNotExist(err) {
		t.Fatalf("missing shared settings err = %v, want the Lstat failure", err)
	}

	if err := os.Symlink(filepath.Join(shared, "elsewhere.json"), target); err != nil {
		t.Fatal(err)
	}
	if err := m.ensureClaudeSettingsBridge(agent); err == nil || !strings.Contains(err.Error(), "invalid shared Claude settings: symlink") {
		t.Fatalf("symlinked shared settings err = %v", err)
	}

	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := m.ensureClaudeSettingsBridge(agent); err == nil || !strings.Contains(err.Error(), "writable by agents") {
		t.Fatalf("group-writable shared settings err = %v", err)
	}
}

// --- kick_canary_retry.go ---------------------------------------------------

// TestRetryRefusedCanaryKickDefaultDeliveryLogsFailure: without the
// canaryRetryDeliver seam the retry goes through the production SendKick
// chain on its own goroutine, and a delivery that cannot be made is logged,
// not dropped.
func TestRetryRefusedCanaryKickDefaultDeliveryLogsFailure(t *testing.T) {
	logs := &syncBuffer{}
	m := NewManager(map[string]config.AgentConfig{}, slog.New(slog.NewTextHandler(logs, nil)), ProjectContext{})
	work := "[agent:scanner]\n\nScan cncf/techdocs for stale pages."
	agent := &AgentProcess{Name: "scanner", lastKickInput: testCanaryPreamble + work}

	m.retryRefusedCanaryKick(agent)

	pollUntil(t, "the default canary re-delivery to fail", func() bool {
		return strings.Contains(logs.String(), "canary-free re-delivery of refused kick failed")
	})
	if got := logs.String(); !strings.Contains(got, "agent scanner not found") {
		t.Fatalf("the re-delivery failure must name the sendKick error, got:\n%s", got)
	}
}

// --- manager_sandbox_job.go -------------------------------------------------

// TestOnJobEventReportsEachKind drives every event kind the Job watcher
// reports: the placement phases surface on the dashboard, the start-grace
// extension, node avoidance and node retry are audited with the node and
// detail, and an event for an unknown agent is dropped without an audit.
func TestOnJobEventReportsEachKind(t *testing.T) {
	m, audits := infraManager(t, infraLauncher{})
	const node = "p1-worker-93"

	m.onJobEvent("ghost", kubejob.Event{Kind: kubejob.EventNodeAvoided, Node: node})
	if got := audits.find(auditSandboxNodeAvoided); got != "" {
		t.Fatalf("an event for an unknown agent must not audit, got %q", got)
	}

	m.onJobEvent("deps", kubejob.Event{Kind: kubejob.EventWaitingForNode, Detail: "no nodes"})
	ph := m.AllStatuses()["deps"].SandboxPhase
	if ph == nil || ph.Phase != sandbox.FailReasonWaitingForNode || ph.Detail != "no nodes" {
		t.Fatalf("phase = %+v, want waiting_for_node with the detail", ph)
	}
	if got := audits.find(auditSandboxWaitingForNode); !strings.Contains(got, "reason=no nodes") {
		t.Errorf("waiting-for-node audit = %q", got)
	}
	if lines := m.AllStatuses()["deps"].OutputBuffer.Last(1); len(lines) != 1 || !strings.Contains(lines[0], "sandbox Job waiting for a node: no nodes") {
		t.Errorf("waiting-for-node buffer = %v", lines)
	}

	// Scheduling clears the placement phase; a later start clears it again.
	m.onJobEvent("deps", kubejob.Event{Kind: kubejob.EventScheduled})
	if ph := m.AllStatuses()["deps"].SandboxPhase; ph != nil {
		t.Fatalf("scheduled must clear the phase, got %+v", ph)
	}
	m.onJobEvent("deps", kubejob.Event{Kind: kubejob.EventWaitingForNode, Detail: "still no nodes"})
	m.onJobEvent("deps", kubejob.Event{Kind: kubejob.EventStarted})
	if ph := m.AllStatuses()["deps"].SandboxPhase; ph != nil {
		t.Fatalf("started must clear the phase, got %+v", ph)
	}

	m.onJobEvent("deps", kubejob.Event{Kind: kubejob.EventStartExtended, Node: node, Detail: "still pulling"})
	if got := audits.find(auditSandboxStartExtended); !strings.Contains(got, "node="+node) || !strings.Contains(got, "still pulling") {
		t.Errorf("start-extended audit = %q", got)
	}

	m.onJobEvent("deps", kubejob.Event{Kind: kubejob.EventNodeAvoided, Node: node})
	if got := audits.find(auditSandboxNodeAvoided); !strings.Contains(got, "node="+node) {
		t.Errorf("node-avoided audit = %q", got)
	}

	m.onJobEvent("deps", kubejob.Event{Kind: kubejob.EventNodeRetry, Node: node, Detail: "ImagePullBackOff"})
	if got := audits.find(auditSandboxNodeRetry); !strings.Contains(got, "node="+node) || !strings.Contains(got, "reason=ImagePullBackOff") {
		t.Errorf("node-retry audit = %q", got)
	}
}

// --- manager_restart.go -----------------------------------------------------

// TestRestartMissingSessionWithReasonValidation: the missing-session recovery
// runs on a nil context (the watchdog's fallback when none is at hand),
// refuses an unknown agent, and stops at a spec that cannot be loaded rather
// than relaunching with a half-applied one.
func TestRestartMissingSessionWithReasonValidation(t *testing.T) {
	m := testManager(5)
	if _, err := m.RestartMissingSessionWithReason(t.Context(), "ghost", "test"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("unknown agent err = %v, want not found", err)
	}

	m.agents["a"] = &AgentProcess{
		Name:       "a",
		State:      StateStopped,
		baseConfig: config.AgentConfig{AgentSpec: filepath.Join(t.TempDir(), "absent-spec.yaml")},
	}
	var nilCtx context.Context
	restarted, err := m.RestartMissingSessionWithReason(nilCtx, "a", "test")
	if restarted || err == nil || !strings.Contains(err.Error(), "agent spec") {
		t.Fatalf("absent spec: restarted = %v, err = %v, want the spec load failure", restarted, err)
	}
}
