package proxy

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// The relay holds a listed lane to read_surface.block_pr_listing the way the
// agent proxy does (crux#407), with the same exemptions, and leaves the
// lane's other reads and other lanes alone.
func TestSandboxReadRelayPRListing(t *testing.T) {
	const scoped, unscoped = true, false
	for _, c := range []struct {
		name, lane string
		scoped     bool
		path       string // a REST GET, or
		query      string // a GraphQL document
		want       int
	}{
		{"open pulls", "deps", scoped, "/repos/priv/a/pulls?state=open&per_page=50", "", 403},
		{"default pulls", "deps", scoped, "/repos/priv/a/pulls", "", 403},
		{"escaped path", "deps", scoped, "/repos/priv/a/pu%6Cls", "", 403},
		{"unscoped", "deps", unscoped, "/repos/priv/a/pulls", "", 403},
		{"open issues mix pull requests", "deps", scoped, "/repos/priv/a/issues", "", 403},
		{"qualifier-only search", "deps", unscoped, "/search/issues?q=repo:o/r+is:open", "", 403},
		{"baseline check lookup", "deps", scoped, "/repos/priv/a/pulls?state=open&per_page=100", "", 200},
		{"head ref lookup", "deps", scoped, "/repos/priv/a/pulls?head=priv:topic", "", 200},
		{"one pull request", "deps", scoped, "/repos/priv/a/pulls/7", "", 200},
		{"closed pulls", "deps", scoped, "/repos/priv/a/pulls?state=closed", "", 200},
		{"closed issues", "deps", scoped, "/repos/priv/a/issues?state=closed", "", 200},
		{"unlisted lane", "scanner", scoped, "/repos/priv/a/pulls", "", 200},
		{"graphql pull requests", "deps", unscoped, "", `{ repository(owner:"o",name:"r") { pullRequests(first:9) { nodes { number } } } }`, 403},
		{"graphql issues", "deps", unscoped, "", `{ repository(owner:"o",name:"r") { issues(first:9) { nodes { number } } } }`, 200},
		{"graphql unlisted lane", "scanner", unscoped, "", `{ repository(owner:"o",name:"r") { pullRequests(first:9) { nodes { number } } } }`, 200},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newRelayHarness(t, func() (string, error) { return testReadToken, nil })
			scopeUpstream(h)
			h.relay.p.SetPRListingBlockedFunc(enforceOnly("deps"))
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
			if !strings.Contains(body, "read_surface.block_pr_listing") || strings.Contains(body, "gh pr view") {
				t.Fatalf("refusal must name the setting and only reads the relay serves, got %q", body)
			}
			if h.dials.Load() != 0 {
				t.Fatal("a refused listing opened an upstream connection")
			}
		})
	}
}

// A lane listed under both settings gets the issue refusal for a request
// both classifiers match, and the PR refusal for a pulls collection.
func TestSandboxReadRelayBothListingGates(t *testing.T) {
	h := newRelayHarness(t, func() (string, error) { return testReadToken, nil })
	scopeUpstream(h)
	h.relay.p.SetIssueListingBlockedFunc(enforceOnly("deps"))
	h.relay.p.SetPRListingBlockedFunc(enforceOnly("deps"))
	for path, setting := range map[string]string{
		"/repos/priv/a/issues": "read_surface.block_issue_listing",
		"/repos/priv/a/pulls":  "read_surface.block_pr_listing",
	} {
		user, release := enrollLane(t, h.relay, "deps", true)
		resp, body := issueListingRequest(t, h, user, path, "")
		release()
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, setting) {
			t.Fatalf("%s: status = %d %q, want 403 naming %s", path, resp.StatusCode, body, setting)
		}
	}
}

// A case variant of GET is held to read_surface.block_pr_listing too.
func TestSandboxReadRelayPRListingCaseVariantMethod(t *testing.T) {
	h := newRelayHarness(t, func() (string, error) { return testReadToken, nil })
	scopeUpstream(h)
	h.relay.p.SetPRListingBlockedFunc(enforceOnly("deps"))
	user, release := enrollLane(t, h.relay, "deps", true)
	defer release()
	for _, method := range []string{"get", "GeT"} {
		tc, status := h.connect(t, user, "api.github.com:443")
		if status != http.StatusOK {
			t.Fatalf("CONNECT status = %d", status)
		}
		resp := roundTrip(t, tc, method, "api.github.com", "/repos/priv/a/pulls", nil)
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "read_surface.block_pr_listing") {
			t.Fatalf("%s: status = %d %q, want 403 naming the setting", method, resp.StatusCode, body)
		}
	}
	if h.dials.Load() != 0 {
		t.Fatal("a refused listing opened an upstream connection")
	}
}

// A listing another lane fetched is not served to a listed lane from the cache.
func TestSandboxReadRelayPRListingNotServedFromCache(t *testing.T) {
	h := newRelayHarness(t, func() (string, error) { return testReadToken, nil })
	h.relay.p.SetPRListingBlockedFunc(enforceOnly("deps"))
	for _, c := range []struct {
		lane string
		want int
	}{{"scanner", 200}, {"deps", 403}} {
		user, release := enrollLane(t, h.relay, c.lane, false)
		defer release()
		if resp, body := issueListingRequest(t, h, user, "/repos/o/r/pulls?state=open&per_page=50", ""); resp.StatusCode != c.want {
			t.Fatalf("%s: status = %d %q, want %d", c.lane, resp.StatusCode, body, c.want)
		}
	}
}
