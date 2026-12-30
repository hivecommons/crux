package agent

import (
	"bytes"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux/config"
	"github.com/hivecommons/crux/internal/testutil"
)

// A tmux server inherits the environment of the process that starts it, and
// copies that GLOBAL environment into every pane it forks. The hive process
// legitimately holds credentials in its environment (the Linear work-source
// key, the Linear OAuth app secrets, the full App installation token), so an
// agent's tmux server carries them globally — and `set-environment -u`, which
// the creation-time strip used, only deletes the SESSION entry: the global
// value shows straight through. Observed live: an agent with the sanctioned
// OAuth LINEAR_ACCESS_TOKEN in its session env used the operator's personal
// LINEAR_API_KEY from the global env instead, and every issue it filed was
// created by the operator.
//
// This drives the REAL applySessionEnv against a REAL tmux server started
// with leaked credentials in its environment, then forks a pane and reads
// what that pane actually sees. It first proves the leak is real on this
// tmux (the control), then that the strip closes it and the sanctioned pair
// survives.
func TestApplySessionEnv_RemovesInheritedCredentialsFromPanes(t *testing.T) {
	if !tmuxAvailable() {
		t.Skip("tmux not available")
	}
	socket := fmt.Sprintf("hleak%d", os.Getpid())
	const session = "hive-leak"
	dir := t.TempDir()
	const customForgeTokenEnv = "CUSTOM_FORGE_PAT"
	config.AddExtraCredentialEnvVars(customForgeTokenEnv)

	// A dedicated server, so ITS global environment is exactly this process
	// env plus the planted credentials — the package-wide test server was
	// started elsewhere with whatever env that had.
	start := exec.Command("tmux", "-L", socket, "new-session", "-d", "-s", session, "-c", dir, "sleep 60")
	start.Env = append(os.Environ(),
		"LINEAR_API_KEY=lin_api_leaked",
		"LINEAR_CLIENT_SECRET=client_secret_leaked",
		"LINEAR_WEBHOOK_SECRET=webhook_secret_leaked",
		"HIVE_GITHUB_TOKEN=ghs_full_token_leaked",
		"GITHUB_TOKEN=ghs_inherited_leaked",
		// Hub-provisioned and Compose/Podman per-hive secrets: the dashboard
		// shared token (owner-equivalent on the Go API), the terminal, invite
		// and heartbeat signing keys, the legacy master, the ttyd credential
		// and the corporate proxy URL whose userinfo is a Basic credential.
		"DASHBOARD_AUTH_TOKEN=dash_auth_leaked",
		"HIVE_DASHBOARD_TOKEN=hive_dash_leaked",
		"HIVE_TERMINAL_KEY=terminal_key_leaked",
		"HIVE_INVITE_KEY=invite_key_leaked",
		"HIVE_HEARTBEAT_KEY=heartbeat_key_leaked",
		"HIVE_HUB_SECRET=hub_secret_leaked",
		"HIVE_TTYD_CREDENTIAL=hive:ttyd_leaked",
		"HIVE_UPSTREAM_PROXY_URL=http://proxyuser:proxypass@proxy.corp.example:3128",
		"HIVE_UPSTREAM_PROXY_HOSTS=ghe.corp.example",
		"HIVE_UPSTREAM_PROXY_NO_PROXY=10.0.0.0/8",
		"HIVE_NO_PROXY=10.0.0.0/8",
		"HIVE_CLAUDE_OAUTH_TOKEN=sk-ant-oat01-operator_leaked",
		"GITLAB_TOKEN=gitlab_default_leaked",
		"GITEA_TOKEN=gitea_default_leaked",
		"FORGEJO_TOKEN=forgejo_default_leaked",
		customForgeTokenEnv+"=custom_forge_leaked",
	)
	if out, err := start.CombinedOutput(); err != nil {
		t.Fatalf("starting tmux server: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })

	// paneEnvTimeout bounds how long a fresh pane gets to write its environment.
	const paneEnvTimeout = 5 * time.Second

	// paneEnv forks a fresh pane in the session and returns the environment
	// that pane's shell was given — the only thing that matters to a CLI.
	paneEnv := func(tag string) map[string]string {
		t.Helper()
		out := filepath.Join(dir, tag+".env")
		if err := exec.Command("tmux", "-L", socket, "new-window", "-t", session, "sh -c 'env > "+out+".tmp && mv "+out+".tmp "+out+"'").Run(); err != nil {
			t.Fatalf("new-window: %v", err)
		}
		return testutil.EventuallyValue(t, paneEnvTimeout, func() (map[string]string, bool) {
			data, err := os.ReadFile(out)
			if err != nil || len(data) == 0 {
				return nil, false
			}
			env := map[string]string{}
			for _, line := range strings.Split(string(data), "\n") {
				if k, v, ok := strings.Cut(line, "="); ok {
					env[k] = v
				}
			}
			return env, true
		}, "pane never wrote its environment to %s", out)
	}

	// CONTROL: before the strip, the planted credentials reach a pane. If this
	// ever fails, the leak this test guards against no longer exists on this
	// tmux and the assertions below prove nothing.
	before := paneEnv("before")
	if before["LINEAR_API_KEY"] != "lin_api_leaked" || before["LINEAR_CLIENT_SECRET"] != "client_secret_leaked" {
		t.Fatalf("control: expected the planted credentials in a fresh pane, got LINEAR_API_KEY=%q LINEAR_CLIENT_SECRET=%q", before["LINEAR_API_KEY"], before["LINEAR_CLIENT_SECRET"])
	}
	if before["GITLAB_TOKEN"] != "gitlab_default_leaked" || before["GITEA_TOKEN"] != "gitea_default_leaked" || before["FORGEJO_TOKEN"] != "forgejo_default_leaked" || before[customForgeTokenEnv] != "custom_forge_leaked" {
		t.Fatalf("control: expected the planted forge tokens in a fresh pane, got GITLAB_TOKEN=%q GITEA_TOKEN=%q FORGEJO_TOKEN=%q %s=%q", before["GITLAB_TOKEN"], before["GITEA_TOKEN"], before["FORGEJO_TOKEN"], customForgeTokenEnv, before[customForgeTokenEnv])
	}
	if before["DASHBOARD_AUTH_TOKEN"] != "dash_auth_leaked" || before["HIVE_TERMINAL_KEY"] != "terminal_key_leaked" {
		t.Fatalf("control: expected the planted hub secrets in a fresh pane, got DASHBOARD_AUTH_TOKEN=%q HIVE_TERMINAL_KEY=%q", before["DASHBOARD_AUTH_TOKEN"], before["HIVE_TERMINAL_KEY"])
	}

	// An ISSUES_ONLY agent on this socket whose sanctioned Linear credential
	// is the OAuth token. It may hold LINEAR_ACCESS_TOKEN and nothing else
	// Linear-related; it cannot push, so no GitHub token either.
	m := NewManager(map[string]config.AgentConfig{
		"leak": {Backend: "claude", Mode: "ISSUES_ONLY"},
	}, discardLogger(), ProjectContext{ACMMLevel: 3})
	m.SetLinearCredentialResolver(func() LinearCredential { return LinearCredential{AccessToken: "lin_oauth_sanctioned"} })
	m.mu.Lock()
	agent := m.agents["leak"]
	agent.UID = 0
	agent.tmuxSocket = socket
	agent.tmuxSession = session
	m.mu.Unlock()

	m.applySessionEnv(agent)

	after := paneEnv("after")
	for _, k := range []string{
		"LINEAR_API_KEY", "LINEAR_CLIENT_SECRET", "LINEAR_WEBHOOK_SECRET", "HIVE_GITHUB_TOKEN", "GITHUB_TOKEN",
		"DASHBOARD_AUTH_TOKEN", "HIVE_DASHBOARD_TOKEN", "HIVE_TERMINAL_KEY", "HIVE_INVITE_KEY", "HIVE_HEARTBEAT_KEY",
		"HIVE_HUB_SECRET", "HIVE_TTYD_CREDENTIAL", "HIVE_UPSTREAM_PROXY_URL", "HIVE_UPSTREAM_PROXY_HOSTS",
		"HIVE_UPSTREAM_PROXY_NO_PROXY", "HIVE_NO_PROXY", "HIVE_CLAUDE_OAUTH_TOKEN",
		"GITLAB_TOKEN", "GITEA_TOKEN", "FORGEJO_TOKEN", customForgeTokenEnv,
	} {
		if v, ok := after[k]; ok {
			t.Errorf("%s=%q still reaches a pane after applySessionEnv — the inherited credential was not removed", k, v)
		}
	}
	if after["LINEAR_ACCESS_TOKEN"] != "lin_oauth_sanctioned" {
		t.Errorf("the sanctioned LINEAR_ACCESS_TOKEN must survive the strip, got %q", after["LINEAR_ACCESS_TOKEN"])
	}

	// A downgrade below the ISSUES_ONLY floor must take the sanctioned token
	// away again on the next refresh tick — with a removal that also hides
	// any globally inherited value, not just the session entry.
	m.mu.Lock()
	agent.Config.Mode = "ADVISORY"
	m.mu.Unlock()
	for _, args := range m.linearRefreshTmuxArgs(agent) {
		if err := m.tmuxCmd(agent, args...).Run(); err != nil {
			t.Fatalf("refresh-tick %v: %v", args, err)
		}
	}
	downgraded := paneEnv("downgraded")
	for _, k := range []string{"LINEAR_ACCESS_TOKEN", "LINEAR_API_KEY"} {
		if v, ok := downgraded[k]; ok {
			t.Errorf("%s=%q reaches a pane after the downgrade tick", k, v)
		}
	}
}

// With proxy-side GitHub auth injection on (#9586), no agent may hold a
// usable GitHub credential in any env var — push-capable agents included. A
// GH_TOKEN inherited from the hive process would outrank the placeholder
// GITHUB_TOKEN in gh, so it must be removed for every agent. With injection
// off, push-capable agents keep today's behavior.
func TestStripsInheritedGitHubTokens(t *testing.T) {
	m := NewManager(map[string]config.AgentConfig{
		"pusher":  {Backend: "claude", Mode: "ISSUES_AND_PRS"},
		"filer":   {Backend: "claude", Mode: "ISSUES_ONLY"},
		"watcher": {Backend: "claude", Mode: "ADVISORY"},
	}, discardLogger(), ProjectContext{ACMMLevel: 3})

	cases := []struct {
		inject string
		agent  string
		want   bool
	}{
		{"", "pusher", false},
		{"false", "pusher", false},
		{"TRUE", "pusher", false},
		{"true", "pusher", true},
		{"", "filer", true},
		{"", "watcher", true},
		{"true", "filer", true},
		{"true", "watcher", true},
	}
	for _, tc := range cases {
		t.Run(tc.agent+"/"+tc.inject, func(t *testing.T) {
			t.Setenv(config.ProxyInjectGHAuthEnv, tc.inject)
			if got := m.stripsInheritedGitHubTokens(m.agents[tc.agent]); got != tc.want {
				t.Errorf("stripsInheritedGitHubTokens(%s) with %s=%q = %v, want %v", tc.agent, config.ProxyInjectGHAuthEnv, tc.inject, got, tc.want)
			}
		})
	}
}

// Drives the real applySessionEnv against a real tmux server started with
// real-looking GitHub tokens in its environment, for a push-capable agent under
// injection: no inherited GitHub token may reach a pane (#9586).
func TestApplySessionEnv_InjectionRemovesInheritedGitHubTokensForPushAgents(t *testing.T) {
	if !tmuxAvailable() {
		t.Skip("tmux not available")
	}
	t.Setenv(config.ProxyInjectGHAuthEnv, config.ProxyInjectGHAuthOnValue)
	socket := fmt.Sprintf("hinject%d", os.Getpid())
	const session = "hive-inject"
	dir := t.TempDir()

	start := exec.Command("tmux", "-L", socket, "new-session", "-d", "-s", session, "-c", dir, "sleep 60")
	start.Env = append(os.Environ(),
		"GH_TOKEN=ghp_inherited_leaked",
		"GITHUB_TOKEN=ghs_inherited_leaked",
		"GH_ENTERPRISE_TOKEN=ghp_enterprise_leaked",
		"GITHUB_ENTERPRISE_TOKEN=ghp_enterprise_leaked",
	)
	if out, err := start.CombinedOutput(); err != nil {
		t.Fatalf("starting tmux server: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "-L", socket, "kill-server").Run() })

	out := filepath.Join(dir, "after.env")
	m := NewManager(map[string]config.AgentConfig{
		"pusher": {Backend: "claude", Mode: "ISSUES_AND_PRS"},
	}, discardLogger(), ProjectContext{ACMMLevel: 3})
	m.mu.Lock()
	agent := m.agents["pusher"]
	agent.UID = 0
	agent.tmuxSocket = socket
	agent.tmuxSession = session
	m.mu.Unlock()

	m.applySessionEnv(agent)

	if err := exec.Command("tmux", "-L", socket, "new-window", "-t", session, "sh -c 'env > "+out+".tmp && mv "+out+".tmp "+out+"'").Run(); err != nil {
		t.Fatalf("new-window: %v", err)
	}
	env := testutil.EventuallyValue(t, 5*time.Second, func() (map[string]string, bool) {
		data, err := os.ReadFile(out)
		if err != nil || len(data) == 0 {
			return nil, false
		}
		env := map[string]string{}
		for _, line := range strings.Split(string(data), "\n") {
			if k, v, ok := strings.Cut(line, "="); ok {
				env[k] = v
			}
		}
		return env, true
	}, "pane never wrote its environment to %s", out)
	for _, k := range githubTokenEnvVars {
		if v, ok := env[k]; ok {
			t.Errorf("%s=%q reaches a push-capable agent's pane under proxy injection", k, v)
		}
	}
}

// applySessionEnv must not discard a failed tmux set-environment (#579). A
// failed removal leaves a credential in a session the design says must not
// hold one; a failed set launches the pane's CLI without a credential it was
// supposed to hold. Both were previously invisible — nothing in the launch
// path verifies the session environment — so the resulting authentication
// breakage was misdiagnosed as a backend or credential-minting problem.
//
// This drives the real applySessionEnv against a socket no server listens
// on: every set-environment call errors (the cheapest deterministic failure;
// only new-session cold-starts a server, so a client command on a dead socket
// fails fast), and each failure must reach the log naming the agent, session
// and variable. The GitHub-token removals are the security property behind
// stripsInheritedGitHubTokens, so they must surface at Error; the inherited
// credential removals and the sanctioned pair sets at Warn. No VALUE may ever
// appear — pairs carry credentials.
func TestApplySessionEnv_LogsSetEnvironmentFailures(t *testing.T) {
	if !tmuxAvailable() {
		t.Skip("tmux not available")
	}
	// A pair agentEnvPairs passes through verbatim, so the test can prove the
	// logging never carries a value. The sentinel is not a secret.
	const sentinel = "sentinel-never-a-secret-value"
	t.Setenv("HIVE_ID", sentinel)

	var logs bytes.Buffer
	// ADVISORY cannot push, so stripsInheritedGitHubTokens holds: the GitHub
	// token strip runs and its failures must be Errors.
	m := NewManager(map[string]config.AgentConfig{
		"leaker": {Backend: "claude", Mode: "ADVISORY"},
	}, slog.New(slog.NewTextHandler(&logs, nil)), ProjectContext{ACMMLevel: 3})
	m.mu.Lock()
	agent := m.agents["leaker"]
	agent.UID = 0
	agent.tmuxSocket = fmt.Sprintf("hdead%d", os.Getpid())
	agent.tmuxSession = "hive-dead"
	m.mu.Unlock()

	m.applySessionEnv(agent)

	var errorLines, warnLines []string
	for _, line := range strings.Split(logs.String(), "\n") {
		switch {
		case strings.Contains(line, "level=ERROR"):
			errorLines = append(errorLines, line)
		case strings.Contains(line, "level=WARN"):
			warnLines = append(warnLines, line)
		}
	}

	// Every GitHub token whose removal failed must be named by an Error line
	// that also names the agent and session, so an operator reading the hive
	// log can see which session may still hold a credential.
	for _, k := range githubTokenEnvVars {
		found := false
		for _, line := range errorLines {
			if strings.Contains(line, "variable="+k) &&
				strings.Contains(line, "agent=leaker") &&
				strings.Contains(line, "session=hive-dead") &&
				strings.Contains(line, "GitHub token") &&
				strings.Contains(line, "error=") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("failed removal of %s must log at Error naming agent, session, variable and error, got %d error lines:\n%s", k, len(errorLines), logs.String())
		}
	}

	// The inherited-credential removals and the sanctioned pair sets surface
	// at Warn, each naming its variable. (Other Warn lines — the agentEnvPairs
	// mode-file write, for instance — have no variable and are ignored.)
	warnNames := func(action string) []string {
		var names []string
		for _, line := range warnLines {
			if !strings.Contains(line, action) {
				continue
			}
			for _, field := range strings.Fields(line) {
				if v, ok := strings.CutPrefix(field, "variable="); ok {
					names = append(names, v)
				}
			}
		}
		return names
	}
	if got := warnNames("removing inherited credential"); !slices.Contains(got, linearAPIKeyEnvVar) {
		t.Errorf("a failed inherited-credential removal (at least %s) must log at Warn, warn variables: %v", linearAPIKeyEnvVar, got)
	}
	if got := warnNames("setting sanctioned pair"); !slices.Contains(got, "HIVE_AGENT") {
		t.Errorf("a failed sanctioned-pair set (at least HIVE_AGENT) must log at Warn, warn variables: %v", got)
	}

	// Never a value: the sentinel pair value must not appear anywhere in the
	// log, and no log record may carry a value= attribute.
	if strings.Contains(logs.String(), sentinel) {
		t.Errorf("the value of a sanctioned pair reached the log; set-environment failures must name variables only:\n%s", logs.String())
	}
	if strings.Contains(logs.String(), "value=") {
		t.Errorf("a log record carries a value attribute; set-environment failures must name variables only:\n%s", logs.String())
	}
}
