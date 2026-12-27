package proxy

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux/agent"
)

// gatePathTestHost is a registered GitHub Enterprise host these tests relay
// for. It exists only for the life of each test that registers it.
const gatePathTestHost = "ghe.gate-path-test.example"

func TestGatePathForHost(t *testing.T) {
	RegisterGitHubHost(gatePathTestHost)
	t.Cleanup(func() { unregisterGitHubHost(gatePathTestHost) })

	cases := []struct{ name, host, path, want string }{
		{"GHE REST prefix stripped", gatePathTestHost, "/api/v3/repos/o/r/issues", "/repos/o/r/issues"},
		{"GHE GraphQL mapped", gatePathTestHost, "/api/graphql", "/graphql"},
		{"GHE API root", gatePathTestHost, "/api/v3", "/"},
		{"GHE git smart-HTTP path untouched", gatePathTestHost, "/o/r.git/git-receive-pack", "/o/r.git/git-receive-pack"},
		{"GHE github.com spelling untouched", gatePathTestHost, "/repos/o/r", "/repos/o/r"},
		{"GHE host is case-insensitive", "GHE.Gate-Path-Test.Example", "/api/v3/repos/o/r", "/repos/o/r"},
		{"public API host untouched", "api.github.com", "/api/v3/repos/o/r", "/api/v3/repos/o/r"},
		{"public web host untouched", "github.com", "/api/graphql", "/api/graphql"},
		{"unregistered host untouched", "ghe.not-registered.example", "/api/v3/repos/o/r", "/api/v3/repos/o/r"},
		{"Linear host untouched", "api.linear.app", "/api/v3/x", "/api/v3/x"},
		{"empty host (GitHub-implied relay) untouched", "", "/api/v3/repos/o/r", "/api/v3/repos/o/r"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := gatePathForHost(tc.host, tc.path); got != tc.want {
				t.Errorf("gatePathForHost(%q, %q) = %q, want %q", tc.host, tc.path, got, tc.want)
			}
		})
	}
}

// TestGatePathVerdictParity is the issue's done-when: each gated route gets
// the same verdict in its github.com spelling (relayed for api.github.com)
// and its GitHub Enterprise spelling (relayed for a registered GHE host), and
// a forwarded GHE request keeps the spelling the client sent.
func TestGatePathVerdictParity(t *testing.T) {
	RegisterGitHubHost(gatePathTestHost)
	t.Cleanup(func() { unregisterGitHubHost(gatePathTestHost) })

	cases := []struct {
		name       string
		method     string
		path       string // the github.com spelling
		body       string
		mode       agent.AgentMode
		wantBlock  bool
		wantReason string // X-Hive-Proxy-Reason when blocked
	}{
		{name: "REST read below no tier", method: "GET", path: "/repos/org/repo", mode: agent.ModeAdvisory},
		{name: "REST write below tier", method: "POST", path: "/repos/org/repo/issues/42/labels", body: `["bug"]`, mode: agent.ModeAdvisory, wantBlock: true, wantReason: DenyReasonMode},
		{name: "REST write at tier", method: "POST", path: "/repos/org/repo/issues/42/labels", body: `["bug"]`, mode: agent.ModeIssuesOnly},
		{name: "PR create hard-denied", method: "POST", path: "/repos/org/repo/pulls", body: `{"title":"t"}`, mode: agent.ModeIssuesAndPRs, wantBlock: true, wantReason: DenyReasonHardDeny},
		{name: "merge hard-denied", method: "PUT", path: "/repos/org/repo/pulls/7/merge", mode: agent.ModeIssuesPRsMerge, wantBlock: true, wantReason: DenyReasonHardDeny},
		{name: "update-branch at merge tier", method: "PUT", path: "/repos/org/repo/pulls/7/update-branch", mode: agent.ModeIssuesPRsMerge},
		{name: "GraphQL query", method: "POST", path: "/graphql", body: `{"query":"{ viewer { login } }"}`, mode: agent.ModeAdvisory},
		{name: "GraphQL mutation below tier", method: "POST", path: "/graphql", body: `{"query":"mutation { addComment(input:{subjectId:\"x\"}){ clientMutationId } }"}`, mode: agent.ModeAdvisory, wantBlock: true, wantReason: DenyReasonGraphQLMutation},
		{name: "GraphQL mutation at tier", method: "POST", path: "/graphql", body: `{"query":"mutation { addComment(input:{subjectId:\"x\"}){ clientMutationId } }"}`, mode: agent.ModeIssuesOnly},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ghePath := "/api/v3" + tc.path
			if tc.path == "/graphql" {
				ghePath = gheGraphQLAPIPath
			}

			dotcomBlocked, dotcomReason, _ := runGatePathExchange(t, newGatePathTestProxy(), "api.github.com", tc.mode,
				gatePathRawRequest("api.github.com", tc.method, tc.path, tc.body))
			gheBlocked, gheReason, gheForwarded := runGatePathExchange(t, newGatePathTestProxy(), gatePathTestHost, tc.mode,
				gatePathRawRequest(gatePathTestHost, tc.method, ghePath, tc.body))

			if dotcomBlocked != tc.wantBlock {
				t.Errorf("github.com spelling: blocked = %v, want %v (reason %q)", dotcomBlocked, tc.wantBlock, dotcomReason)
			}
			if gheBlocked != tc.wantBlock {
				t.Errorf("GHE spelling: blocked = %v, want %v (reason %q)", gheBlocked, tc.wantBlock, gheReason)
			}
			if tc.wantBlock {
				if gheReason != tc.wantReason || dotcomReason != tc.wantReason {
					t.Errorf("verdicts differ or wrong reason: github.com %q, GHE %q, want %q", dotcomReason, gheReason, tc.wantReason)
				}
				return
			}
			// Forwarded: both spellings reach upstream, the GHE one verbatim.
			if want := tc.method + " " + ghePath; gheForwarded != want {
				t.Errorf("upstream request line = %q, want the client's original %q", gheForwarded, want)
			}
		})
	}
}

// TestGatePathWriteSurfaceGraphQLQueryNotREST: an enforced lane's GHE GraphQL
// QUERY must be judged by the GraphQL body gate (a read, allowed), not refused
// as a REST write by the /api/graphql spelling the REST classifier does not
// recognise.
func TestGatePathWriteSurfaceGraphQLQueryNotREST(t *testing.T) {
	RegisterGitHubHost(gatePathTestHost)
	t.Cleanup(func() { unregisterGitHubHost(gatePathTestHost) })

	p := newTestProxy()
	p.SetWriteSurfaceEnforceFunc(enforceOnly("scanner"))
	blocked, reason, forwarded := runGatePathExchange(t, p, gatePathTestHost, agent.ModeAdvisory,
		gatePathRawRequest(gatePathTestHost, "POST", gheGraphQLAPIPath, `{"query":"{ viewer { login } }"}`))
	if blocked {
		t.Fatalf("an enforced lane's GraphQL query was refused (reason %q); only its mutations may be", reason)
	}
	if want := "POST " + gheGraphQLAPIPath; forwarded != want {
		t.Errorf("upstream request line = %q, want %q", forwarded, want)
	}
}

// TestGatePathUntrustedReadTaintParity: the response-side taint observer
// (#24004) must judge the same route the request-side gates judged. Its
// patterns anchor on the github.com spelling and it runs AFTER the restore
// that hands the forward the client's spelling, so a GHE issue read relayed
// as /api/v3/repos/... is classified, and the observer told, the gate
// spelling — otherwise the session-taint labels are silently never recorded
// for GHE reads.
func TestGatePathUntrustedReadTaintParity(t *testing.T) {
	RegisterGitHubHost(gatePathTestHost)
	t.Cleanup(func() { unregisterGitHubHost(gatePathTestHost) })

	observed := make(chan string, 2)
	newObservedProxy := func() *GitHubProxy {
		p := newGatePathTestProxy()
		p.SetResponseBodyTaint(func(agent, path, contentEncoding string, body []byte) {
			observed <- path
		})
		return p
	}

	// Both spellings of the same issue read; each exchange returns only
	// after the relayed body reached the client, so the observation (which
	// fires when the body is drained or closed) has happened by then.
	runGatePathTaintExchange(t, newObservedProxy(), "api.github.com", "/repos/org/repo/issues/123")
	runGatePathTaintExchange(t, newObservedProxy(), gatePathTestHost, "/api/v3/repos/org/repo/issues/123")

	var paths []string
	for {
		select {
		case p := <-observed:
			paths = append(paths, p)
			continue
		default:
		}
		break
	}
	want := "/repos/org/repo/issues/123"
	if len(paths) != 2 || paths[0] != want || paths[1] != want {
		t.Errorf("taint observer saw paths %q, want the gate spelling %q for both spellings", paths, want)
	}
}

// runGatePathTaintExchange relays one advisory GET through the MITM relay
// like runGatePathExchange, but the fake upstream answers with a JSON body
// and the client drains it, so a response-body wrapper's observation fires
// before the exchange returns.
func runGatePathTaintExchange(t *testing.T, p *GitHubProxy, host, path string) {
	t.Helper()
	clientConn, proxyClient := net.Pipe()
	upstreamConn, proxyUpstream := net.Pipe()

	proxyDone := make(chan struct{})
	go func() {
		defer close(proxyDone)
		p.proxyHTTPHost(proxyClient, proxyUpstream, host, "scanner", agent.ModeAdvisory, agent.AgentCapabilities{})
		_ = proxyClient.Close()
		_ = proxyUpstream.Close()
	}()

	const body = `{"body":"outside text"}`
	go func() {
		req, err := http.ReadRequest(bufio.NewReader(upstreamConn))
		if err != nil {
			return
		}
		if req.Body != nil {
			_, _ = io.Copy(io.Discard, req.Body)
			_ = req.Body.Close()
		}
		_, _ = io.WriteString(upstreamConn, fmt.Sprintf(
			"HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", len(body), body))
	}()

	go func() { _, _ = io.WriteString(clientConn, gatePathRawRequest(host, "GET", path, "")) }()

	_ = clientConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var sb strings.Builder
	buf := make([]byte, 4096)
	for !strings.Contains(sb.String(), body) {
		n, err := clientConn.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	_ = clientConn.Close()
	select {
	case <-proxyDone:
	case <-time.After(2 * time.Second):
		t.Fatal("proxyHTTPHost did not return after the client hung up")
	}
	_ = upstreamConn.Close()

	if head := sb.String(); !strings.Contains(head, " 200 ") {
		t.Fatalf("unexpected response from the relay:\n%s", head)
	}
}

// gatePathRawRequest renders a request line + headers for the MITM relay. The
// Host header must name the same host the relay was entered for, or the
// request-target guard refuses it before any gate runs.
func gatePathRawRequest(host, method, path, body string) string {
	return fmt.Sprintf("%s %s HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n%s", method, path, host, len(body), body)
}

// newGatePathTestProxy answers the lane write guard's PR lookup offline with a
// hive-authored PR, so update-branch is judged by the path gates alone. The
// App bot identity is the login the person's-PR rule matches that PR's author
// against: without it the rule finds no hive login and refuses the write as a
// person's, fail-closed.
func newGatePathTestProxy() *GitHubProxy {
	p := newTestProxy()
	p.referenceLookup = func(string, string) ([]byte, error) { return []byte(pullHiveJSON), nil }
	p.SetAppBotIdentityFunc(func() (int64, string) { return 1, hiveAppLogin })
	return p
}

// runGatePathExchange drives one raw request through the MITM relay for host
// and reports the verdict: blocked (with the X-Hive-Proxy-Reason code), or
// forwarded (with the request line the upstream received).
func runGatePathExchange(t *testing.T, p *GitHubProxy, host string, mode agent.AgentMode, raw string) (blocked bool, reason, forwarded string) {
	t.Helper()
	clientConn, proxyClient := net.Pipe()
	upstreamConn, proxyUpstream := net.Pipe()

	proxyDone := make(chan struct{})
	go func() {
		defer close(proxyDone)
		p.proxyHTTPHost(proxyClient, proxyUpstream, host, "scanner", mode, agent.AgentCapabilities{})
		_ = proxyClient.Close()
		_ = proxyUpstream.Close()
	}()

	forwardedCh := make(chan string, 1)
	go func() {
		req, err := http.ReadRequest(bufio.NewReader(upstreamConn))
		if err != nil {
			return
		}
		line := req.Method + " " + req.URL.RequestURI()
		if req.Body != nil {
			_, _ = io.Copy(io.Discard, req.Body)
			_ = req.Body.Close()
		}
		forwardedCh <- line
		_, _ = io.WriteString(upstreamConn, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
	}()

	go func() { _, _ = io.WriteString(clientConn, raw) }()

	head := readGateResponseHead(t, clientConn)
	_ = clientConn.Close()
	select {
	case <-proxyDone:
	case <-time.After(2 * time.Second):
		t.Fatal("proxyHTTPHost did not return after the client hung up")
	}
	_ = upstreamConn.Close()

	switch {
	case strings.Contains(head, " 403 "):
		return true, gatePathReasonCode(head), ""
	case strings.Contains(head, " 200 "):
		select {
		case line := <-forwardedCh:
			return false, "", line
		case <-time.After(2 * time.Second):
			t.Fatal("client was answered but upstream saw no request")
		}
	default:
		t.Fatalf("unexpected response from the relay:\n%s", head)
	}
	return false, "", ""
}

// readGateResponseHead reads until the response headers are complete, so it
// works for both the Content-Length'd 200 the fake upstream sends and the
// close-delimited 403 a blocked request gets.
func readGateResponseHead(t *testing.T, c net.Conn) string {
	t.Helper()
	var sb strings.Builder
	buf := make([]byte, 4096)
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	for !strings.Contains(sb.String(), "\r\n\r\n") {
		n, err := c.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return sb.String()
}

// gatePathReasonCode pulls the machine-readable deny code out of the header
// block of a blocked response.
func gatePathReasonCode(head string) string {
	for _, line := range strings.Split(head, "\r\n") {
		if v, ok := strings.CutPrefix(line, ProxyDenialHeader+": "); ok {
			return v
		}
	}
	return ""
}
