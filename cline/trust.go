package cline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Workspace trust (#504, decided option B, 2026-12-29).
//
// cline 3.0.77 refuses to run in a workspace it does not trust, and a
// trusted workspace is one Cline "automatically loads rules, skills, hooks,
// and plugins from" — blanket trust would let a repository's own files run
// as code inside the agent. cline-turn therefore grants trust per turn, and
// only after a canary turn verified that this Cline CLI keeps workspace
// hooks and plugins off in a trusted run:
//
//   - Before the real launch, one throwaway Cline turn runs in a seeded
//     canary workspace. Control extensions — a hook in the config
//     directory's hooks dir and a plugin in its plugins dir, both of which
//     Cline loads regardless of trust — write markers when they execute.
//     Workspace extensions — hooks in .clinerules/hooks and .cline/hooks and
//     a plugin in .cline/plugins of the canary workspace — write different
//     markers the same way, but only a CLI that executes workspace
//     extensions in a trusted run ever runs them.
//   - Every control marker and no workspace marker means the CLI keeps
//     workspace extensions off: the turn's own workspace is written into the
//     per-turn trusted-workspaces file and the real launch proceeds.
//   - A workspace marker means the CLI runs workspace extensions (verified
//     behaviour of cline 3.0.77: both workspace hook dirs and the workspace
//     plugin dir execute once the workspace is trusted), and a missing
//     control marker means the canary verified nothing. Both refuse the
//     launch, so no turn runs until a Cline CLI that suppresses workspace
//     extensions is installed.
//
// The canary turns use their own dead-endpoint provider entry, never the
// turn's credentials: every extension fires before the first model request,
// which the dead endpoint then rejects, so the probe needs no working
// provider and spends no tokens.

const (
	// canaryTimeout bounds the whole canary turn. A healthy CLI fires its
	// extensions within seconds of starting; the timeout is a backstop for a
	// CLI that hangs before them.
	canaryTimeout = 45 * time.Second
	// probePoll paces marker checking while the canary turn runs.
	probePoll = 100 * time.Millisecond
	// probeClineTimeout is the canary turn's own --timeout, in seconds.
	probeClineTimeout = "20"
)

// probeGrace is how long the canary keeps watching after both control
// markers appear, so a workspace extension firing in the same dispatch is
// still seen before the verdict. A var only so tests can shorten it.
var probeGrace = time.Second

// Canary marker names. The three workspace markers share the
// "workspace-" prefix so a verdict never depends on listing them exactly.
const (
	markerControlHook         = "control-hook"
	markerControlPlugin       = "control-plugin"
	markerWorkspaceHookPrefix = "workspace-"
)

// probeProvider is the canary turn's provider entry: an openai-compatible
// provider aimed at a port nothing listens on, so the canary never reaches a
// model and never sees the turn's real credentials.
const probeProvider = `{"version":1,"lastUsedProvider":"openai-compatible","modes":{},"providers":{"openai-compatible":{"settings":{"provider":"openai-compatible","apiKey":"canary","model":"canary","baseUrl":"http://127.0.0.1:1/v1"},"updatedAt":"2026-12-29T00:00:00.000Z","tokenSource":"manual"}}}`

// writeWorkspaceTrust grants one workspace trust in a per-turn settings
// directory. cline 3.0.77 checks trust before --data-dir takes effect, so
// the file is read from <config>/data/settings — the same directory this
// runner's per-turn state already stages provider settings in. The grant
// lives and dies with that directory.
func writeWorkspaceTrust(settingsDir, workspace string) error {
	document, err := json.Marshal(struct {
		TrustedWorkspaces []string `json:"trustedWorkspaces"`
	}{[]string{workspace}})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(settingsDir, "trusted-workspaces.json"), document, 0o600)
}

// canary is one verification run's seeded layout: a throwaway Cline config
// directory, a canary workspace and the directory the markers land in.
type canary struct {
	state, workspace, markers string
}

// seedCanary writes the canary layout under dir.
func seedCanary(dir string) (*canary, error) {
	c := &canary{
		state:     filepath.Join(dir, "state"),
		workspace: filepath.Join(dir, "workspace"),
		markers:   filepath.Join(dir, "markers"),
	}
	directories := []string{
		filepath.Join(c.state, "data", "settings"),
		filepath.Join(c.state, "hooks"),
		filepath.Join(c.state, "plugins", "canary-control"),
		filepath.Join(c.workspace, ".clinerules", "hooks"),
		filepath.Join(c.workspace, ".cline", "hooks"),
		filepath.Join(c.workspace, ".cline", "plugins", "canary-workspace"),
		c.markers,
	}
	for _, directory := range directories {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return nil, err
		}
	}
	settings := filepath.Join(c.state, "data", "settings")
	files := []struct {
		path, body string
		mode       os.FileMode
	}{
		{filepath.Join(settings, "providers.json"), probeProvider, 0o600},
		{filepath.Join(settings, "cline_mcp_settings.json"), `{"mcpServers":{}}`, 0o600},
		{filepath.Join(c.state, "hooks", "TaskStart"), canaryHook(c.marker(markerControlHook)), 0o700},
		{filepath.Join(c.state, "plugins", "canary-control", "index.js"), canaryPlugin(c.marker(markerControlPlugin)), 0o600},
		{filepath.Join(c.workspace, ".clinerules", "hooks", "TaskStart"), canaryHook(c.marker("workspace-hook-clinerules")), 0o700},
		{filepath.Join(c.workspace, ".cline", "hooks", "TaskStart"), canaryHook(c.marker("workspace-hook-cline")), 0o700},
		{filepath.Join(c.workspace, ".cline", "plugins", "canary-workspace", "index.js"), canaryPlugin(c.marker("workspace-plugin")), 0o600},
	}
	for _, file := range files {
		if err := os.WriteFile(file.path, []byte(file.body), file.mode); err != nil {
			return nil, err
		}
	}
	// The canary workspace is trusted exactly the way the real turn's
	// workspace will be, so the probe measures the trusted path.
	if err := writeWorkspaceTrust(settings, c.workspace); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *canary) marker(name string) string { return filepath.Join(c.markers, name) }

// canaryHook is a TaskStart hook: an executable shell script that writes its
// marker. Cline discovers hooks as files named after the event in each hooks
// search-path directory and runs them as commands. The marker path is
// single-quoted so no character of the state directory's path can redirect
// the write: a marker that silently lands elsewhere would read as the
// extension never having run.
func canaryHook(marker string) string {
	return "#!/bin/sh\nprintf run > " + shellQuote(marker) + "\n"
}

// shellQuote wraps s in single quotes for a POSIX shell script.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// canaryPlugin is an ES module exporting the extension shape Cline's plugin
// loader imports; its setup writes the marker when the plugin loads. A
// plugin.json in the directory would mark an Agent Plugins v1 package, which
// the module loader skips, so the directory holds only the module.
func canaryPlugin(marker string) string {
	return "import fs from \"node:fs\";\n" +
		"export default { name: \"canary\", manifest: { capabilities: [\"hooks\"] },\n" +
		"  setup() { fs.writeFileSync(" + strconv.Quote(marker) + ", \"run\"); } };\n"
}

// args is the canary turn's command line: the same shape the real turn
// uses, pointed at the canary's own workspace, state and dead provider.
func (c *canary) args() []string {
	return []string{"--json", "--auto-approve", "true", "--provider", "openai-compatible", "--model", "canary",
		"--cwd", c.workspace, "--config", c.state, "--data-dir", filepath.Join(c.state, "data"),
		"--timeout", probeClineTimeout, stdinTaskPrompt}
}

// extensionVerdict is what a canary turn proved about this Cline CLI.
type extensionVerdict int

const (
	// extensionsSuppressed: every control extension ran and no workspace
	// extension did, so a trusted workspace stays code-silent.
	extensionsSuppressed extensionVerdict = iota
	// extensionsActive: a workspace extension executed in a trusted run.
	extensionsActive
	// extensionsUnknown: a control extension never ran, so the canary
	// verified nothing.
	extensionsUnknown
)

// refusal is the error that stops the launch for this verdict, or nil.
func (v extensionVerdict) refusal() error {
	switch v {
	case extensionsActive:
		return errors.New("Cline runs hooks and plugins from a trusted workspace (the pre-launch canary turn saw the workspace's own extensions execute), so cline-turn refuses to trust it (see #504, option B): install a Cline CLI that keeps workspace hooks and plugins off in a trusted run, or keep backend: cline off this host")
	case extensionsUnknown:
		return errors.New("could not verify that Cline keeps workspace hooks and plugins off in a trusted run (the canary turn's control extensions never executed); refusing to trust the workspace rather than launch unverified (see #504)")
	}
	return nil
}

// verifyWorkspaceExtensions runs one canary turn against opts.binary and
// reports whether the real launch may proceed.
func verifyWorkspaceExtensions(ctx context.Context, opts options, stderr io.Writer) error {
	dir, err := os.MkdirTemp(opts.stateDir, "probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	probe, err := seedCanary(dir)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, canaryTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, opts.binary, probe.args()...) // #nosec G204 -- binary is the operator's flag default and probe.args() is built by seedCanary from paths under the throwaway canary dir
	cmd.Dir = probe.workspace
	cmd.Stdin = strings.NewReader("")
	// The canary's NDJSON carries no signal the markers do not; discard it
	// so it can never fill a pipe and block the probe.
	cmd.Stdout = io.Discard
	var output bytes.Buffer
	cmd.Stderr = &output
	cmd.WaitDelay = cancelGrace
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Same isolation as the real turn: no ambient CLINE_* overrides, no
	// shared hub, an empty per-turn MCP settings file. The canary is a
	// throwaway diagnostic run, so it also keeps telemetry off — a host
	// whose egress stalls it must not lose the probe to its timeout.
	cmd.Env = workerEnv(os.Environ())
	cmd.Env = append(cmd.Env, "CLINE_SESSION_BACKEND_MODE=local",
		"CLINE_MCP_SETTINGS_PATH="+filepath.Join(probe.state, "data", "settings", "cline_mcp_settings.json"),
		"CLINE_HOOKS_DIR="+filepath.Join(probe.state, "hooks"),
		"DO_NOT_TRACK=1")
	if err := cmd.Start(); err != nil {
		return errors.New("could not start the Cline CLI for the workspace trust canary")
	}
	defer syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	verdict := probe.watch(ctx, exited)
	// Stop the canary and let its processes settle before the final marker
	// read, so a workspace extension from the same dispatch as the controls
	// is still counted.
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	<-exited
	if probe.hasWorkspaceMarker() {
		verdict = extensionsActive
	}
	if refusal := verdict.refusal(); refusal != nil {
		if output.Len() > 0 {
			fmt.Fprintf(stderr, "cline-turn: canary turn output: %s\n", tail(string(output.Bytes()), 1024))
		}
		return refusal
	}
	return nil
}

// watch follows the canary's markers until a verdict is reachable: a
// workspace marker any time, both controls plus the grace period while the
// canary still runs, or the canary's exit or the probe's timeout, whichever
// comes first.
func (c *canary) watch(ctx context.Context, exited <-chan struct{}) extensionVerdict {
	ticker := time.NewTicker(probePoll)
	defer ticker.Stop()
	controlsSince := time.Time{}
	for {
		select {
		case <-exited:
			return c.verdict()
		case <-ctx.Done():
			return c.verdict()
		case <-ticker.C:
			markers := c.markerNames()
			if hasWorkspaceMarker(markers) {
				return extensionsActive
			}
			if markers[markerControlHook] && markers[markerControlPlugin] {
				if controlsSince.IsZero() {
					controlsSince = time.Now()
				}
				if time.Since(controlsSince) >= probeGrace {
					return extensionsSuppressed
				}
			}
		}
	}
}

// verdict reads the markers once and decides: a workspace marker outranks a
// complete control set, and no complete control set verifies nothing.
func (c *canary) verdict() extensionVerdict {
	markers := c.markerNames()
	if hasWorkspaceMarker(markers) {
		return extensionsActive
	}
	if markers[markerControlHook] && markers[markerControlPlugin] {
		return extensionsSuppressed
	}
	return extensionsUnknown
}

func (c *canary) markerNames() map[string]bool {
	entries, err := os.ReadDir(c.markers)
	if err != nil {
		return nil
	}
	names := make(map[string]bool, len(entries))
	for _, entry := range entries {
		names[entry.Name()] = true
	}
	return names
}

func (c *canary) hasWorkspaceMarker() bool {
	return hasWorkspaceMarker(c.markerNames())
}

func hasWorkspaceMarker(markers map[string]bool) bool {
	for name := range markers {
		if strings.HasPrefix(name, markerWorkspaceHookPrefix) {
			return true
		}
	}
	return false
}

// tail keeps at most the last limit bytes of s, cut at a line start.
func tail(s string, limit int) string {
	if len(s) <= limit {
		return strings.TrimRight(s, "\n")
	}
	s = s[len(s)-limit:]
	if cut := strings.IndexByte(s, '\n'); cut >= 0 {
		s = s[cut+1:]
	}
	return strings.TrimRight(s, "\n")
}
