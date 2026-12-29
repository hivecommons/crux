package cline

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWriteWorkspaceTrust(t *testing.T) {
	dir := t.TempDir()
	if err := writeWorkspaceTrust(dir, "/work space"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "trusted-workspaces.json"))
	if err != nil {
		t.Fatal(err)
	}
	// The shape cline 3.0.77 reads: trustedWorkspaces as a list of absolute
	// paths, resolved verbatim.
	want := `{"trustedWorkspaces":["/work space"]}`
	if string(raw) != want {
		t.Fatalf("trust document = %q, want %q", raw, want)
	}
}

func TestSeedCanary(t *testing.T) {
	dir := t.TempDir()
	probe, err := seedCanary(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Control and workspace extensions exist where Cline's search paths
	// look, and the canary workspace is trusted like the real turn's.
	for _, path := range []string{
		filepath.Join(probe.state, "hooks", "TaskStart"),
		filepath.Join(probe.state, "plugins", "canary-control", "index.js"),
		filepath.Join(probe.workspace, ".clinerules", "hooks", "TaskStart"),
		filepath.Join(probe.workspace, ".cline", "hooks", "TaskStart"),
		filepath.Join(probe.workspace, ".cline", "plugins", "canary-workspace", "index.js"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("missing canary file %s: %v", path, err)
		}
	}
	info, err := os.Stat(filepath.Join(probe.state, "hooks", "TaskStart"))
	if err != nil || info.Mode()&0o111 == 0 {
		t.Errorf("control hook must be executable: %v %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(probe.state, "plugins", "canary-control", "plugin.json")); err == nil {
		t.Error("a plugin.json would mark an Agent Plugins v1 package, which the module loader skips")
	}
	// The canary's provider entry is the dead-endpoint one, never the turn's
	// credentials.
	provider, err := os.ReadFile(filepath.Join(probe.state, "data", "settings", "providers.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(provider), "127.0.0.1:1") || strings.Contains(string(provider), "apiKey\":\"test-key") {
		t.Fatalf("canary provider entry is not the dead-endpoint probe: %s", provider)
	}
	trust, err := os.ReadFile(filepath.Join(probe.state, "data", "settings", "trusted-workspaces.json"))
	if err != nil || !strings.Contains(string(trust), probe.workspace) {
		t.Fatalf("canary workspace not trusted: %s %v", trust, err)
	}
}

func TestSeedCanaryFailures(t *testing.T) {
	dir := t.TempDir()
	// A file where a canary directory belongs fails the layout.
	if err := os.WriteFile(filepath.Join(dir, "state"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := seedCanary(dir); err == nil {
		t.Fatal("unreadable canary layout accepted")
	}
	// A directory where a canary file belongs fails the write.
	dir = t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "state", "hooks", "TaskStart"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := seedCanary(dir); err == nil {
		t.Fatal("unwritable canary layout accepted")
	}
}

func TestWorkspaceTrustGrantedAfterCanaryVerifies(t *testing.T) {
	shortCanaryGrace(t)
	root := t.TempDir()
	credentials(t, root, providerConfig)
	// The default fake loads only the config directory's extensions, so the
	// canary's controls fire and its workspace extensions stay off; the real
	// turn then runs, and the fake's trust check (exit 21) proves the turn's
	// own workspace was written into the per-turn trust file.
	binary := fakeCLI(t, `cat >/dev/null; printf '%s\n' '{"type":"run_result","finishReason":"completed","text":"done"}'`)
	opts := options{binary: binary, configDir: root, stateDir: filepath.Join(root, "state"), cwd: root, model: "openrouter/test", timeout: time.Minute}
	var out, stderr bytes.Buffer
	if err := run(opts, strings.NewReader("task"), &out, &stderr); err != nil {
		t.Fatal(err, stderr.String())
	}
	if !strings.Contains(out.String(), "done") {
		t.Fatalf("turn output %s", &out)
	}
}

func TestWorkspaceTrustSuppressedWhileCanaryStillRuns(t *testing.T) {
	shortCanaryGrace(t)
	root := t.TempDir()
	credentials(t, root, providerConfig)
	// FAKE_LINGER keeps the canary invocation alive after its controls fire,
	// so the verdict comes from the grace-period path — the controls ran, the
	// workspace extensions stayed off, the canary is stopped — and the real
	// turn still launches.
	binary := fakeCLI(t, `cat >/dev/null; printf '%s\n' '{"type":"run_result","finishReason":"completed","text":"done"}'`)
	t.Setenv("FAKE_LINGER", "1")
	opts := options{binary: binary, configDir: root, stateDir: filepath.Join(root, "state"), cwd: root, model: "openrouter/test", timeout: time.Minute}
	var out, stderr bytes.Buffer
	start := time.Now()
	if err := run(opts, strings.NewReader("task"), &out, &stderr); err != nil {
		t.Fatal(err, stderr.String())
	}
	if !strings.Contains(out.String(), "done") {
		t.Fatalf("turn output %s", &out)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("lingering canary was not stopped promptly: %v", elapsed)
	}
}

func TestWorkspaceTrustRefusedWhenExtensionsActive(t *testing.T) {
	shortCanaryGrace(t)
	root := t.TempDir()
	credentials(t, root, providerConfig)
	runs := filepath.Join(root, "runs")
	// FAKE_EXTENSIONS=all emulates cline 3.0.77: a trusted workspace's own
	// hooks and plugins execute, so the canary must refuse the launch.
	binary := fakeCLIExtensions(t, `exit 0`, "all")
	t.Setenv("FAKE_RUNS", runs)
	opts := options{binary: binary, configDir: root, stateDir: filepath.Join(root, "state"), cwd: root, model: "openrouter/test", timeout: time.Minute}
	var out, stderr bytes.Buffer
	err := run(opts, strings.NewReader("task"), &out, &stderr)
	if err == nil || !strings.Contains(err.Error(), "refuses to trust") || !strings.Contains(err.Error(), "#504") {
		t.Fatalf("active extensions accepted: %v", err)
	}
	invocations, readErr := os.ReadFile(runs)
	if readErr != nil {
		t.Fatal(readErr)
	}
	// Only the canary ran; the real turn never launched.
	if lines := strings.Split(strings.TrimSpace(string(invocations)), "\n"); len(lines) != 1 || !strings.Contains(lines[0], "workspace") {
		t.Fatalf("expected exactly the canary invocation, got %q", invocations)
	}
}

func TestWorkspaceTrustRefusedWhenCanaryInconclusive(t *testing.T) {
	shortCanaryGrace(t)
	root := t.TempDir()
	credentials(t, root, providerConfig)
	// FAKE_EXTENSIONS=none loads nothing, so the canary's control extensions
	// never execute and nothing is verified: the launch must be refused
	// rather than trusted unverified.
	binary := fakeCLIExtensions(t, `exit 0`, "none")
	opts := options{binary: binary, configDir: root, stateDir: filepath.Join(root, "state"), cwd: root, model: "openrouter/test", timeout: time.Minute}
	var out, stderr bytes.Buffer
	err := run(opts, strings.NewReader("task"), &out, &stderr)
	if err == nil || !strings.Contains(err.Error(), "could not verify") {
		t.Fatalf("inconclusive canary accepted: %v", err)
	}
}

func TestTail(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"", ""},
		{"one line", "one line"},
		{"short\n", "short"},
		{strings.Repeat("a", 3000), strings.Repeat("a", 1024)},
		{"line1\n" + strings.Repeat("b", 2000), strings.Repeat("b", 1024)},
		{strings.Repeat("a", 1500) + "\nline2\n", "line2"},
		{"line1\nline2\n" + strings.Repeat("c", 1000), "line2\n" + strings.Repeat("c", 1000)},
	} {
		if got := tail(tc.input, 1024); got != tc.want {
			t.Errorf("tail(%q) = %q, want %q", tc.input[:min(len(tc.input), 20)], got, tc.want)
		}
	}
}
