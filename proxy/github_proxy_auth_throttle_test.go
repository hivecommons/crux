package proxy

import (
	"bytes"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"
)

// rewriteGitHubAuth's no-credential WARNs (#553): the no-token-source and
// no-hub-token conditions hold on every MITM'd request while they last (the
// registry-empty window after a hive restart, an agent whose mint lane is
// broken), and the rewrite runs per request on the hottest path in the
// system — so each condition must log one WARN per agent and cause per
// authWarnWindow, not one per request, and a successful injection must
// re-arm the agent so a relapse warns at once.

// authThrottleProxy returns an injection-on proxy whose requests identify as
// agentName and whose agentTokenSource reports the ok flag, logging to buf at
// Debug level so dropped repeats stay visible to the assertions.
func authThrottleProxy(buf *bytes.Buffer, ok bool) *GitHubProxy {
	return &GitHubProxy{
		logger:       slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})),
		injectGHAuth: true,
		agentTokenSource: func(string) (string, bool) {
			return "", ok
		},
	}
}

func authThrottleReq(t *testing.T) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "https://api.github.com/repos/o/r/pulls", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	return req
}

// warnCount counts buf's lines at the given level carrying msg.
func warnCount(buf *bytes.Buffer, level, msg string) int {
	n := 0
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.Contains(line, "level="+level) && strings.Contains(line, msg) {
			n++
		}
	}
	return n
}

const (
	noSourceMsg = "proxy auth injection enabled but no token source wired"
	noTokenMsg  = "proxy auth injection: no hub-held token for identified agent"
)

func TestRewriteGitHubAuthNoTokenSourceWarnsOncePerAgent(t *testing.T) {
	var buf bytes.Buffer
	p := authThrottleProxy(&buf, false)
	p.agentTokenSource = nil // the misconfiguration branch, not the mint-lane one

	for i := 0; i < 25; i++ {
		p.rewriteGitHubAuth(authThrottleReq(t), "scanner")
	}

	if got := warnCount(&buf, "WARN", noSourceMsg); got != 1 {
		t.Errorf("WARN lines = %d, want 1 for a burst of 25 requests", got)
	}
	if got := warnCount(&buf, "DEBUG", noSourceMsg); got != 24 {
		t.Errorf("DEBUG lines = %d, want 24 (every repeat still logged)", got)
	}
	if got := warnCount(&buf, "WARN", noTokenMsg); got != 0 {
		t.Errorf("no-token WARN lines = %d, want 0", got)
	}
}

func TestRewriteGitHubAuthNoHubTokenWarnsOncePerAgent(t *testing.T) {
	var buf bytes.Buffer
	p := authThrottleProxy(&buf, false)

	for i := 0; i < 25; i++ {
		p.rewriteGitHubAuth(authThrottleReq(t), "scanner")
	}

	if got := warnCount(&buf, "WARN", noTokenMsg); got != 1 {
		t.Errorf("WARN lines = %d, want 1 for a burst of 25 requests", got)
	}
	if got := warnCount(&buf, "DEBUG", noTokenMsg); got != 24 {
		t.Errorf("DEBUG lines = %d, want 24 (every repeat still logged)", got)
	}
	if got := warnCount(&buf, "WARN", noSourceMsg); got != 0 {
		t.Errorf("no-source WARN lines = %d, want 0", got)
	}
}

func TestRewriteGitHubAuthThrottleIsPerAgent(t *testing.T) {
	var buf bytes.Buffer
	p := authThrottleProxy(&buf, false)

	for i := 0; i < 5; i++ {
		p.rewriteGitHubAuth(authThrottleReq(t), "scanner")
		p.rewriteGitHubAuth(authThrottleReq(t), "builder")
	}

	if got := warnCount(&buf, "WARN", noTokenMsg); got != 2 {
		t.Errorf("WARN lines = %d, want 2 (one per agent, not one per burst)", got)
	}
}

func TestRewriteGitHubAuthThrottleRearmsAfterInjection(t *testing.T) {
	var buf bytes.Buffer
	p := authThrottleProxy(&buf, false)

	p.rewriteGitHubAuth(authThrottleReq(t), "scanner")
	p.rewriteGitHubAuth(authThrottleReq(t), "scanner")
	if got := warnCount(&buf, "WARN", noTokenMsg); got != 1 {
		t.Fatalf("WARN lines before recovery = %d, want 1", got)
	}

	// The mint lane delivers: the next request carries a token.
	p.agentTokenSource = func(string) (string, bool) { return "tok", true }
	p.rewriteGitHubAuth(authThrottleReq(t), "scanner")

	// Relapse: the WARN must fire at once, not wait out the window.
	p.agentTokenSource = func(string) (string, bool) { return "", false }
	p.rewriteGitHubAuth(authThrottleReq(t), "scanner")

	if got := warnCount(&buf, "WARN", noTokenMsg); got != 2 {
		t.Errorf("WARN lines = %d, want 2 (recovery re-armed the agent)", got)
	}
}

func TestRewriteGitHubAuthThrottleReLogsAfterWindow(t *testing.T) {
	var buf bytes.Buffer
	p := authThrottleProxy(&buf, false)

	p.rewriteGitHubAuth(authThrottleReq(t), "scanner")
	if got := warnCount(&buf, "WARN", noTokenMsg); got != 1 {
		t.Fatalf("WARN lines = %d, want 1", got)
	}

	// A sustained condition (a mint lane broken for hours) still re-logs at
	// a bounded cadence: age the entry past the window and warn again.
	p.authInjectWarnAt.Store(authWarnCauseNoToken+"\x00"+"scanner",
		time.Now().Add(-authWarnWindow-time.Second))
	p.rewriteGitHubAuth(authThrottleReq(t), "scanner")

	if got := warnCount(&buf, "WARN", noTokenMsg); got != 2 {
		t.Errorf("WARN lines = %d, want 2 (one per elapsed window)", got)
	}
}
