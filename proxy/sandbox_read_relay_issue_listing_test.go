package proxy

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// The relay holds a listed lane to read_surface.block_issue_listing the way
// the agent proxy does, and leaves its other reads and other lanes alone.
func TestSandboxReadRelayIssueListing(t *testing.T) {
	const scoped, unscoped = true, false
	for _, c := range []struct {
		name, lane string
		scoped     bool
		path       string // a REST GET, or
		query      string // a GraphQL document
		want       int
	}{
		{"open issues", "deps", scoped, "/repos/priv/a/issues", "", 403},
		{"open issues, public repo", "deps", scoped, "/repos/pub/r/issues?state=all", "", 403},
		{"escaped path", "deps", scoped, "/repos/priv/a/iss%75es", "", 403},
		{"unscoped", "deps", unscoped, "/repos/priv/a/issues", "", 403},
		{"one issue", "deps", scoped, "/repos/priv/a/issues/7", "", 200},
		{"closed issues", "deps", scoped, "/repos/priv/a/issues?state=closed", "", 200},
		{"pull requests", "deps", scoped, "/repos/priv/a/pulls?state=open", "", 200},
		{"unlisted lane", "scanner", scoped, "/repos/priv/a/issues", "", 200},
		{"graphql issues", "deps", unscoped, "", `{ repository(owner:"o",name:"r") { issues(first:9) { nodes { number } } } }`, 403},
		{"graphql other read", "deps", unscoped, "", `{ viewer { login } }`, 200},
		{"graphql unlisted lane", "scanner", unscoped, "", `{ repository(owner:"o",name:"r") { issues(first:9) { nodes { number } } } }`, 200},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newRelayHarness(t, func() (string, error) { return testReadToken, nil })
			scopeUpstream(h)
			h.relay.p.SetIssueListingBlockedFunc(enforceOnly("deps"))
			user, release := enrollLane(t, h.relay, c.lane, c.scoped)
			defer release()
			resp, body := issueListingRequest(t, h, user, c.path, c.query)
			if resp.StatusCode != c.want {
				t.Fatalf("status = %d %q, want %d", resp.StatusCode, body, c.want)
			}
			if c.want == http.StatusOK {
				if c.query != "" {
					seen := h.seen()
					if got := seen[len(seen)-1].ContentLength; got <= 0 {
						t.Fatalf("forwarded GraphQL body length = %d, want the body restored", got)
					}
				}
				return
			}
			if !strings.Contains(body, "read_surface.block_issue_listing") || strings.Contains(body, "gh issue view") {
				t.Fatalf("refusal must name the setting and only reads the relay serves, got %q", body)
			}
			if h.dials.Load() != 0 {
				t.Fatal("a refused listing opened an upstream connection")
			}
		})
	}
}

// The relay allows a method in any case (SandboxReadPolicy upper-cases it) and
// forwards it unchanged, so a case variant of GET — `curl -X get` — must be
// held to read_surface.block_issue_listing too, not forwarded with the read
// token attached.
func TestSandboxReadRelayIssueListingCaseVariantMethod(t *testing.T) {
	h := newRelayHarness(t, func() (string, error) { return testReadToken, nil })
	scopeUpstream(h)
	h.relay.p.SetIssueListingBlockedFunc(enforceOnly("deps"))
	user, release := enrollLane(t, h.relay, "deps", true)
	defer release()
	for _, method := range []string{"get", "GeT"} {
		tc, status := h.connect(t, user, "api.github.com:443")
		if status != http.StatusOK {
			t.Fatalf("CONNECT status = %d", status)
		}
		resp := roundTrip(t, tc, method, "api.github.com", "/repos/priv/a/issues", nil)
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s: status = %d %q, want 403", method, resp.StatusCode, body)
		}
		if !strings.Contains(string(body), "read_surface.block_issue_listing") {
			t.Fatalf("%s: refusal must name the setting, got %q", method, body)
		}
	}
	if h.dials.Load() != 0 {
		t.Fatal("a refused listing opened an upstream connection")
	}
}

// A listing another lane fetched is not served to a listed lane from the cache.
func TestSandboxReadRelayIssueListingNotServedFromCache(t *testing.T) {
	h := newRelayHarness(t, func() (string, error) { return testReadToken, nil })
	h.relay.p.SetIssueListingBlockedFunc(enforceOnly("deps"))
	for _, c := range []struct {
		lane string
		want int
	}{{"scanner", 200}, {"deps", 403}} {
		user, release := enrollLane(t, h.relay, c.lane, false)
		defer release()
		if resp, body := issueListingRequest(t, h, user, "/repos/o/r/issues", ""); resp.StatusCode != c.want {
			t.Fatalf("%s: status = %d %q, want %d", c.lane, resp.StatusCode, body, c.want)
		}
	}
}

func enrollLane(t *testing.T, r *SandboxReadRelay, lane string, scoped bool) (string, func()) {
	t.Helper()
	if !scoped {
		return enrollKey(t, r, lane)
	}
	proxyURL, _, release, err := r.EnrollScoped(lane, []string{"priv/a"})
	if err != nil {
		t.Fatal(err)
	}
	user, _, _ := strings.Cut(strings.TrimPrefix(proxyURL, "https://"), "@")
	return user, release
}

func issueListingRequest(t *testing.T, h *relayHarness, user, path, query string) (*http.Response, string) {
	t.Helper()
	tc, status := h.connect(t, user, "api.github.com:443")
	if status != http.StatusOK {
		t.Fatalf("CONNECT status = %d", status)
	}
	method, payload := http.MethodGet, ""
	if query != "" {
		b, err := json.Marshal(map[string]string{"query": query})
		if err != nil {
			t.Fatal(err)
		}
		method, path, payload = http.MethodPost, "/graphql", string(b)
	}
	req, err := http.NewRequest(method, "https://api.github.com"+path, strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	if err := req.Write(tc); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(tc), req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(body)
}
