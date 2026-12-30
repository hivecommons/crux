package proxy

// Tests for the auth-injection WARN throttle (#553). rewriteGitHubAuth runs
// once per MITM'd request, and its two forwarding-without-credentials
// conditions hold for every request an agent makes until the wiring or the
// mint lane is fixed — after a hive restart the registry is empty until the
// next mint, and a broken mint lane never delivers — so each WARN must log
// once per agent and cause per window, not once per request, and re-arm after
// a successful injection so a failure following recovery is visible at once.

import (
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"
)

// newAuthThrottleTestProxy returns an injection-on proxy whose logger records
// everything at Debug and above, plus the buffer it writes to. token is the
// agentTokenSource to install (nil for the no-source condition).
func newAuthThrottleTestProxy(token func(string) (string, bool)) (*GitHubProxy, *strings.Builder) {
	var buf strings.Builder
	p := &GitHubProxy{
		logger:       slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})),
		injectGHAuth: true,
	}
	p.agentTokenSource = token
	return p, &buf
}

// authThrottleReq builds one plain GitHub REST request; a fresh one per call,
// because rewriteGitHubAuth strips the Authorization header as a side effect.
func authThrottleReq() *http.Request {
	req, _ := http.NewRequest(http.MethodGet, "https://api.github.com/repos/org/repo", nil)
	return req
}

// countAuthLogLevels counts the records carrying msg, split by level.
func countAuthLogLevels(buf *strings.Builder, msg string) (warns, debugs int) {
	for _, line := range strings.Split(buf.String(), "\n") {
		if !strings.Contains(line, msg) {
			continue
		}
		if strings.Contains(line, "level=WARN") {
			warns++
		} else if strings.Contains(line, "level=DEBUG") {
			debugs++
		}
	}
	return warns, debugs
}

// TestInjectAuth_NoTokenSourceWarnOncePerAgent: the misconfiguration WARN
// (agentTokenSource nil) must log one WARN per agent on the burst, with the
// repeats visible at Debug only — a per-request WARN here floods the
// WARN-and-above feeds for as long as the misconfiguration stands (#553).
func TestInjectAuth_NoTokenSourceWarnOncePerAgent(t *testing.T) {
	p, buf := newAuthThrottleTestProxy(nil)

	for i := 0; i < 3; i++ {
		p.rewriteGitHubAuth(authThrottleReq(), testAgentName)
	}
	warns, debugs := countAuthLogLevels(buf, "no token source wired")
	if warns != 1 {
		t.Errorf("no-token-source WARN logged %d times for one agent's burst, want 1", warns)
	}
	if debugs != 2 {
		t.Errorf("no-token-source repeats logged %d DEBUG lines for 3 requests, want 2", debugs)
	}

	// A second agent gets its own line: the flood bound is per agent, not
	// global, so an operator still sees which agents were affected.
	p.rewriteGitHubAuth(authThrottleReq(), "other-agent")
	warns, _ = countAuthLogLevels(buf, "no token source wired")
	if warns != 2 {
		t.Errorf("no-token-source WARN logged %d times across two agents, want 2 (one each)", warns)
	}
}

// TestInjectAuth_NoHubTokenWarnOncePerAgent: the mint-lane WARN (identified
// agent, no hub-held token) must log one WARN per agent on the burst, repeats
// at Debug — the exact window the issue describes, every agent request after
// a restart until the next mint (#553).
func TestInjectAuth_NoHubTokenWarnOncePerAgent(t *testing.T) {
	p, buf := newAuthThrottleTestProxy(func(string) (string, bool) { return "", false })

	for i := 0; i < 3; i++ {
		p.rewriteGitHubAuth(authThrottleReq(), testAgentName)
	}
	warns, debugs := countAuthLogLevels(buf, "no hub-held token for identified agent")
	if warns != 1 {
		t.Errorf("no-hub-token WARN logged %d times for one agent's burst, want 1", warns)
	}
	if debugs != 2 {
		t.Errorf("no-hub-token repeats logged %d DEBUG lines for 3 requests, want 2", debugs)
	}

	p.rewriteGitHubAuth(authThrottleReq(), "other-agent")
	warns, _ = countAuthLogLevels(buf, "no hub-held token for identified agent")
	if warns != 2 {
		t.Errorf("no-hub-token WARN logged %d times across two agents, want 2 (one each)", warns)
	}
}

// TestInjectAuth_WarnRearmsAfterSuccessfulInjection: a successful injection
// re-arms the agent's throttle entries, so a failure following recovery (a
// fresh mint-lane outage) logs at WARN immediately rather than silently for
// the rest of the window (#553).
func TestInjectAuth_WarnRearmsAfterSuccessfulInjection(t *testing.T) {
	missing := func(string) (string, bool) { return "", false }
	delivered := func(string) (string, bool) { return testScopedToken, true }
	p, buf := newAuthThrottleTestProxy(missing)

	p.rewriteGitHubAuth(authThrottleReq(), testAgentName) // outage: WARN

	// Recovery: the mint lane delivers, the request carries the scoped token.
	p.agentTokenSource = delivered
	ok := authThrottleReq()
	p.rewriteGitHubAuth(ok, testAgentName)
	if got, want := ok.Header.Get("Authorization"), "token "+testScopedToken; got != want {
		t.Fatalf("recovered injection Authorization = %q, want %q", got, want)
	}

	// Fresh outage inside the same window: must WARN again, not drop to Debug.
	p.agentTokenSource = missing
	p.rewriteGitHubAuth(authThrottleReq(), testAgentName)

	warns, _ := countAuthLogLevels(buf, "no hub-held token for identified agent")
	if warns != 2 {
		t.Errorf("no-hub-token WARN logged %d times across outage-recovery-outage, want 2 (re-arm made the second outage visible)", warns)
	}
}

// TestInjectAuth_SustainedOutageRewarnsPerWindow: the window is the floor for
// a sustained condition — a mint lane broken for hours still re-logs at a
// bounded cadence instead of going quiet after the first line (#553).
func TestInjectAuth_SustainedOutageRewarnsPerWindow(t *testing.T) {
	p, buf := newAuthThrottleTestProxy(func(string) (string, bool) { return "", false })

	p.rewriteGitHubAuth(authThrottleReq(), testAgentName)
	warns, _ := countAuthLogLevels(buf, "no hub-held token for identified agent")
	if warns != 1 {
		t.Fatalf("sustained-outage WARN logged %d times on entry, want 1", warns)
	}

	// Age the agent's entry past the window, as hours of a broken mint lane
	// would, and confirm the next request re-logs at WARN.
	p.timeoutWarnMu.Lock()
	p.timeoutWarnAt[authNoTokenWarnKey+testAgentName] = time.Now().Add(-timeoutWarnWindow - time.Second)
	p.timeoutWarnMu.Unlock()

	p.rewriteGitHubAuth(authThrottleReq(), testAgentName)
	warns, _ = countAuthLogLevels(buf, "no hub-held token for identified agent")
	if warns != 2 {
		t.Errorf("sustained outage re-logged %d WARNs after the window elapsed, want 2", warns)
	}
}
