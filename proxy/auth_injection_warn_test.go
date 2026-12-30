package proxy

import (
	"bytes"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

// TestRewriteGitHubAuth_MissingTokenWarnsOncePerAgent pins #553: a missing
// hub-held token logs one WARN per agent per window, not one per request.
func TestRewriteGitHubAuth_MissingTokenWarnsOncePerAgent(t *testing.T) {
	var buf bytes.Buffer
	p := &GitHubProxy{
		logger:           slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})),
		injectGHAuth:     true,
		agentTokenSource: func(string) (string, bool) { return "", false },
	}
	for i := 0; i < 20; i++ {
		req, _ := http.NewRequest("GET", "https://api.github.com/user", nil)
		p.rewriteGitHubAuth(req, "agent-a")
	}
	req, _ := http.NewRequest("GET", "https://api.github.com/user", nil)
	p.rewriteGitHubAuth(req, "agent-b")
	if got := strings.Count(buf.String(), "no hub-held token"); got != 2 {
		t.Fatalf("WARN lines = %d, want 2 (one per agent):\n%s", got, buf.String())
	}
}

func TestRewriteGitHubAuth_NoTokenSourceWarnsOncePerAgent(t *testing.T) {
	var buf bytes.Buffer
	p := &GitHubProxy{
		logger:       slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})),
		injectGHAuth: true,
	}
	for i := 0; i < 20; i++ {
		req, _ := http.NewRequest("GET", "https://api.github.com/user", nil)
		p.rewriteGitHubAuth(req, "agent-a")
	}
	if got := strings.Count(buf.String(), "no token source wired"); got != 1 {
		t.Fatalf("WARN lines = %d, want 1:\n%s", got, buf.String())
	}
}
