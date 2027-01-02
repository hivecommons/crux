package proxy

// The residue tests close the below-floor entries the per-function coverage
// gate baselined for this package (crux#595): the helpers and error paths
// whose own suite never called them. Each test names the entry it closes.

import (
	"bufio"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hivecommons/crux/upstreamproxy"
)

// ---- github_proxy_setters.go: the boot-time seams the hive wires ----

// SetToolResultWorkspaceRoot, SetAgentTokenSource and the three GitHub
// budget setters are wired once at boot by the host, so the proxy's own
// suite never called them; each is asserted through the read path it feeds.
func TestProxySettersInstallTheirSeams(t *testing.T) {
	p := newTestProxy()

	// SetToolResultWorkspaceRoot: the compactor resolves the agent's
	// workspace under it, and refuses one that is not there.
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "scanner"), 0o700); err != nil {
		t.Fatal(err)
	}
	p.SetToolResultWorkspaceRoot(root)
	if got := p.newToolResultCompactor(nil, "scanner").workspace; got != filepath.Join(root, "scanner") {
		t.Fatalf("workspace = %q, want %s/scanner under the installed root", got, root)
	}
	p.SetToolResultWorkspaceRoot("")
	if got := p.newToolResultCompactor(nil, "scanner").workspace; got != "" {
		t.Fatalf("workspace without a root = %q, want empty", got)
	}

	// SetAgentTokenSource: review_thread.go resolves an identified agent's
	// scoped token through it.
	p.SetAgentTokenSource(func(agentName string) (string, bool) {
		if agentName == "scanner" {
			return "scoped-token", true
		}
		return "", false
	})
	if tok, ok := p.agentTokenSource("scanner"); !ok || tok != "scoped-token" {
		t.Fatalf("agentTokenSource(scanner) = %q, %v", tok, ok)
	}

	// SetAgentGitHubBudgetConfig: nil preserves either function, a pair
	// installs both.
	p.SetAgentGitHubBudgetConfig(nil, nil)
	if p.agentGitHubCap("scanner") != defaultAgentGitHubCapForTest() || p.agentGitHubReserveFloor() != defaultAgentGitHubReserveFloorForTest() {
		t.Fatal("nil budget config changed the defaults")
	}
	p.SetAgentGitHubBudgetConfig(func(agentName string) int { return 42 }, func() int { return 7 })
	if p.agentGitHubCap("scanner") != 42 || p.agentGitHubReserveFloor() != 7 {
		t.Fatalf("budget config: cap = %d, floor = %d, want 42, 7", p.agentGitHubCap("scanner"), p.agentGitHubReserveFloor())
	}

	// SetAgentGitHubBudgetIdentity: replicas fold onto their base lane's
	// bucket; an empty answer keeps the caller's own name.
	p.SetAgentGitHubBudgetIdentity(func(agentName string) string {
		if base, _, found := strings.Cut(agentName, "-"); found {
			return base
		}
		return ""
	})
	if got := p.agentGitHubBudgetKey("scanner-2"); got != "scanner" {
		t.Fatalf("budget key for scanner-2 = %q, want scanner", got)
	}
	if got := p.agentGitHubBudgetKey("scanner"); got != "scanner" {
		t.Fatalf("budget key with an empty identity answer = %q, want the caller's own name", got)
	}

	// SetAgentGitHubBudgetNudgeFunc: the refusal path hands the agent its
	// budget message through it.
	var nudged atomic.Value
	p.SetAgentGitHubBudgetNudgeFunc(func(agentName, message string) {
		nudged.Store(agentName + ": " + message)
	})
	p.githubBudgetNudge("scanner", "slow down")
	if got, _ := nudged.Load().(string); got != "scanner: slow down" {
		t.Fatalf("nudge = %q", got)
	}
}

// defaultAgentGitHubCapForTest is the cap the unset budget config answers,
// read through config so the test does not duplicate the constant.
func defaultAgentGitHubCapForTest() int {
	p := &GitHubProxy{}
	return p.agentGitHubCap("any")
}

func defaultAgentGitHubReserveFloorForTest() int {
	p := &GitHubProxy{}
	return p.agentGitHubReserveFloor()
}

// ---- inference_resilience.go: the idle-timeout error's net.Error answers ----

// inferenceIdleTimeoutError implements net.Error; Temporary and Timeout were
// never called by the suite that constructs it.
func TestInferenceIdleTimeoutErrorIsANetError(t *testing.T) {
	var err net.Error = inferenceIdleTimeoutError{}
	if !err.Timeout() {
		t.Error("an idle cut must report Timeout so the client retries rather than treats it as a body error")
	}
	if err.Temporary() {
		t.Error("an idle cut must not report Temporary: the stream is gone, retrying the same response cannot work")
	}
	if err.Error() == "" {
		t.Error("Error() is empty")
	}
}

// ---- lane_github_sni.go: clientHelloRecorder's passthrough arms ----

// The ClientHello recorder's Write and Close keep the throwaway tls.Server's
// contract: writes are swallowed, Close is a no-op on the client's conn.
func TestClientHelloRecorderWriteAndClose(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = client.Close() }()
	defer func() { _ = server.Close() }()
	rec := &clientHelloRecorder{Conn: server}
	if n, err := rec.Write([]byte("server hello")); n != len("server hello") || err != nil {
		t.Fatalf("Write = %d, %v, want every byte swallowed", n, err)
	}
	if err := rec.Close(); err != nil {
		t.Fatalf("Close = %v, want nil (the client's conn is not ours to close)", err)
	}
}

// ---- metrics.go: translatorStatusRecorder.Unwrap ----

// Unwrap lets http.ResponseController reach the underlying writer's Flush;
// the recorder's own suite never type-asserted the interface.
func TestTranslatorStatusRecorderUnwrap(t *testing.T) {
	inner := httptest.NewRecorder()
	rec := &translatorStatusRecorder{ResponseWriter: inner}
	if rec.Unwrap() != http.ResponseWriter(inner) {
		t.Fatal("Unwrap did not return the wrapped writer")
	}
	// The response controller reaches the recorder's inner Flush through it.
	rec.WriteHeader(http.StatusTeapot)
	if rec.status != http.StatusTeapot || inner.Code != http.StatusTeapot {
		t.Fatalf("status = %d, inner = %d, want %d on both", rec.status, inner.Code, http.StatusTeapot)
	}
}

// ---- plain_forward_guard.go: the dial refusal's message ----

func TestPlainForwardDeniedErrorNamesTargetAndReason(t *testing.T) {
	err := &plainForwardDenied{target: "127.0.0.1:8080", reason: "loopback"}
	got := err.Error()
	if !strings.Contains(got, "127.0.0.1:8080") || !strings.Contains(got, "loopback") {
		t.Fatalf("Error() = %q, want the target and the reason class", got)
	}
}

// ---- lane_write_guard_nodes.go: defaultGraphQLLookup ----

// defaultGraphQLLookup is the live lookup the write guard falls back to; the
// suite always injected one. Every arm is driven against a local origin.
func TestDefaultGraphQLLookupPaths(t *testing.T) {
	var gotAuth, gotType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotType = r.Header.Get("Content-Type")
		_, _ = io.WriteString(w, `{"data":{"node":{}}}`)
	}))
	defer srv.Close()

	// The happy path posts the payload with the bearer token.
	body, err := defaultGraphQLLookup(srv.URL+"/graphql", "ghp-secret", []byte(`{"query":"{node}"}`))
	if err != nil || string(body) != `{"data":{"node":{}}}` {
		t.Fatalf("lookup = %q, %v", body, err)
	}
	if gotAuth != "bearer ghp-secret" || gotType != "application/json" {
		t.Fatalf("headers: Authorization = %q, Content-Type = %q", gotAuth, gotType)
	}

	// An empty token sends no Authorization header at all.
	if _, err := defaultGraphQLLookup(srv.URL+"/graphql", "", []byte(`{}`)); err != nil {
		t.Fatalf("no-token lookup: %v", err)
	}
	if gotAuth != "" {
		t.Fatalf("empty token still sent Authorization = %q", gotAuth)
	}

	// A non-2xx answer is an error naming the status.
	teapot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	defer teapot.Close()
	if _, err := defaultGraphQLLookup(teapot.URL, "t", []byte(`{}`)); err == nil || !strings.Contains(err.Error(), "418") {
		t.Fatalf("non-2xx error = %v, want the status", err)
	}

	// A unreachable origin is the client's error.
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	if _, err := defaultGraphQLLookup(deadURL, "t", []byte(`{}`)); err == nil {
		t.Fatal("closed origin: no error")
	}

	// An unparseable URL fails before any request is sent.
	if _, err := defaultGraphQLLookup("http://example.com/\x00", "t", []byte(`{}`)); err == nil {
		t.Fatal("control character in URL: no error")
	}

	// A body cut short mid-read is an error, not a partial answer.
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "32")
		_, _ = io.WriteString(w, "short")
		panic(http.ErrAbortHandler)
	}))
	defer cut.Close()
	if _, err := defaultGraphQLLookup(cut.URL, "t", []byte(`{}`)); err == nil {
		t.Fatal("truncated body: no error")
	}
}

// ---- push_person_pr.go: BranchHeadPRs ----

// BranchHeadPRs is the exported shape over branchHeadPRs; the suite tested
// the inner function. The mapping — canonical repo, number, author, label
// names — and the error pass-through are pinned here.
func TestBranchHeadPRsMapsRepositoryAuthorAndLabels(t *testing.T) {
	const prJSON = `[{"number":7,"user":{"login":"alice","type":"User"},"labels":[{"name":"bug"}]}]`
	lookup := func(url string) ([]byte, error) {
		if strings.Contains(url, "/pulls?") {
			return []byte(prJSON), nil
		}
		return []byte(`{"full_name":"o/r","fork":false}`), nil
	}
	prs, err := BranchHeadPRs(lookup, "https://api.github.com", "o/r", "main")
	if err != nil {
		t.Fatal(err)
	}
	want := []BranchHeadPR{{Repo: "o/r", Number: 7, Login: "alice", Labels: []string{"bug"}}}
	if len(prs) != len(want) {
		t.Fatalf("BranchHeadPRs = %+v, want %+v", prs, want)
	}
	for i := range want {
		if prs[i].Repo != want[i].Repo || prs[i].Number != want[i].Number || prs[i].Login != want[i].Login || !slices.Equal(prs[i].Labels, want[i].Labels) {
			t.Fatalf("BranchHeadPRs = %+v, want %+v", prs, want)
		}
	}

	failing := func(string) ([]byte, error) { return nil, errors.New("lookup refused") }
	if _, err := BranchHeadPRs(failing, "https://api.github.com", "o/r", "main"); err == nil {
		t.Fatal("lookup error was swallowed")
	}
}

// ---- reference_repos.go: defaultReferenceLookup ----

// defaultReferenceLookup is the live REST lookup; the suite injected
// p.referenceLookup instead. Every arm is driven against a local origin.
func TestDefaultReferenceLookupPaths(t *testing.T) {
	var gotAuth, gotAccept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAccept = r.Header.Get("Accept")
		_, _ = io.WriteString(w, `{"full_name":"o/r"}`)
	}))
	defer srv.Close()

	body, err := defaultReferenceLookup(srv.URL+"/repos/o/r", "ghp-secret")
	if err != nil || string(body) != `{"full_name":"o/r"}` {
		t.Fatalf("lookup = %q, %v", body, err)
	}
	if gotAuth != "token ghp-secret" || gotAccept != "application/vnd.github+json" {
		t.Fatalf("headers: Authorization = %q, Accept = %q", gotAuth, gotAccept)
	}

	if _, err := defaultReferenceLookup(srv.URL+"/repos/o/r", ""); err != nil {
		t.Fatalf("no-token lookup: %v", err)
	}
	if gotAuth != "" {
		t.Fatalf("empty token still sent Authorization = %q", gotAuth)
	}

	refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer refused.Close()
	if _, err := defaultReferenceLookup(refused.URL, "t"); err == nil {
		t.Fatal("non-2xx answer: no error")
	}

	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	if _, err := defaultReferenceLookup(deadURL, "t"); err == nil {
		t.Fatal("closed origin: no error")
	}

	if _, err := defaultReferenceLookup("http://example.com/\x00", "t"); err == nil {
		t.Fatal("control character in URL: no error")
	}

	// The method on GitHubProxy falls back to the plain lookup for a host
	// with no installed GHE root...
	p := newTestProxy()
	if got, err := p.defaultReferenceLookup(srv.URL+"/repos/o/r", "t"); err != nil || string(got) != `{"full_name":"o/r"}` {
		t.Fatalf("method without a GHE root = %q, %v", got, err)
	}

	// ...and dials a GHE host through its own trust root, following a
	// redirect that stays on the original HTTPS host.
	ghe := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/repos/o/r", http.StatusFound)
			return
		}
		if r.Header.Get("Authorization") != "token ghp-ghe" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"full_name":"ghe/o/r"}`)
	}))
	defer ghe.Close()
	gheHostPort := strings.TrimPrefix(ghe.URL, "https://")
	gheHost, _, _ := net.SplitHostPort(gheHostPort)
	pool := x509.NewCertPool()
	pool.AddCert(ghe.Certificate())
	p.gheMu.Lock()
	if p.gheRoots == nil {
		p.gheRoots = map[string]*x509.CertPool{}
	}
	p.gheRoots[canonicalHost(gheHost)] = pool
	p.gheMu.Unlock()
	for _, path := range []string{"/repos/o/r", "/redirect"} {
		if got, err := p.defaultReferenceLookup(ghe.URL+path, "ghp-ghe"); err != nil || string(got) != `{"full_name":"ghe/o/r"}` {
			t.Fatalf("method with a GHE root (%s) = %q, %v", path, got, err)
		}
	}
}

// ---- sandbox_read_relay_cache.go: removeLocked ----

// Replacing a cached entry removes the old one first, so the byte budget
// cannot double-count a key.
func TestSandboxReadCacheReplaceRemovesTheOldEntry(t *testing.T) {
	c := newSandboxReadCache()
	hdr := http.Header{}
	hdr.Set("ETag", `"v1"`)
	now := time.Now()
	c.put("k", hdr, []byte("one"), now)
	c.put("k", hdr, []byte("two-more-bytes"), now)
	e, ok := c.get("k")
	if !ok || string(e.body) != "two-more-bytes" {
		t.Fatalf("get after replace = %q, %v", e.body, ok)
	}
	if c.bytes != len("two-more-bytes") {
		t.Fatalf("cache bytes = %d, want %d: the replaced body must not still be counted", c.bytes, len("two-more-bytes"))
	}
	if len(c.items) != 1 || c.lru.Len() != 1 {
		t.Fatalf("items = %d, lru = %d, want 1, 1", len(c.items), c.lru.Len())
	}
}

// ---- tool_result_compact.go: fitToolResultPrefix ----

// fitToolResultPrefix is the last-resort truncation; the compact tests
// reached it only through fitToolResult's larger paths.
func TestFitToolResultPrefix(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		suffix   string
		maxBytes int
		want     string
	}{
		{name: "body fits whole", body: "abcdef", suffix: "!", maxBytes: 100, want: "abcdef!"},
		{name: "overshoot shrinks by the measured step", body: "abc", suffix: "!", maxBytes: 5, want: "ab!"},
		{name: "nothing fits but the suffix", body: "abc", suffix: "!", maxBytes: 3, want: "!"},
		{name: "cut backs up to a rune start", body: "aéé", suffix: "x", maxBytes: 7, want: "aéx"},
		{name: "multibyte budget met exactly", body: "aéé", suffix: "x", maxBytes: 6, want: "aéx"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := fitToolResultPrefix(tc.body, tc.suffix, tc.maxBytes)
			if !ok {
				t.Fatalf("fitToolResultPrefix = %q, false, want true", got)
			}
			if got != tc.want {
				t.Fatalf("fitToolResultPrefix = %q, want %q", got, tc.want)
			}
		})
	}
}

// ---- write_counters_store.go: FlushWriteCounters and StartWriteCounterPersistence ----

func TestFlushWriteCountersMergesPendingCounts(t *testing.T) {
	p := newTestProxy()
	p.writes.record("scanner", "")
	p.writes.record("scanner", "DenyReasonMode")

	path := filepath.Join(t.TempDir(), "write-counters.json")
	if err := p.FlushWriteCounters(path); err != nil {
		t.Fatal(err)
	}
	d, err := LoadDurableWriteCounts(path)
	if err != nil {
		t.Fatal(err)
	}
	if d.Totals["scanner"].Attempted != 2 || d.Totals["scanner"].Blocked != 1 || d.Totals["scanner"].BlockedByReason["DenyReasonMode"] != 1 {
		t.Fatalf("flushed totals = %+v", d.Totals["scanner"])
	}

	// A second flush with nothing pending is a no-op, not an error.
	if err := p.FlushWriteCounters(path); err != nil {
		t.Fatalf("empty flush: %v", err)
	}
	d, _ = LoadDurableWriteCounts(path)
	if d.Totals["scanner"].Attempted != 2 {
		t.Fatalf("empty flush changed the totals: %+v", d.Totals["scanner"])
	}
}

// StartWriteCounterPersistence's stop func halts the loop and does a final
// flush; a failing flush is logged (never returned) and keeps its counts
// pending for the next try.
func TestStartWriteCounterPersistenceStopsAndFlushes(t *testing.T) {
	p := newTestProxy()
	p.writes.record("scanner", "")

	path := filepath.Join(t.TempDir(), "write-counters.json")
	stop := p.StartWriteCounterPersistence(path)
	stop()
	d, err := LoadDurableWriteCounts(path)
	if err != nil {
		t.Fatal(err)
	}
	if d.Totals["scanner"].Attempted != 1 {
		t.Fatalf("stop's final flush = %+v, want the pending count", d.Totals["scanner"])
	}

	// A path under a file makes both flushes fail: the counts stay pending
	// and the failure is only logged.
	blocked := filepath.Join(t.TempDir(), "occupied")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	q := newTestProxy()
	q.writes.record("reviewer", "")
	stop = q.StartWriteCounterPersistence(filepath.Join(blocked, "wc.json"))
	stop()
	if q.writes.pending.Totals["reviewer"].Attempted != 1 {
		t.Fatalf("failed flush dropped the pending counts: %+v", q.writes.pending.Totals)
	}
}

// ---- anthropic_stream.go: relayMessage and relayOpenAIResponse ----

// relayMessage writes a complete Anthropic message as the rest of the
// stream: text and tool_use blocks, then message_delta and message_stop.
func TestRelayMessageWritesBlocksDeltaAndStop(t *testing.T) {
	var buf strings.Builder
	s := newAnthropicStream(&buf, "m")
	s.relayMessage(anthropicResponse{
		Content: []anthropicContentBlock{
			{Type: "text", Text: "hello"},
			{Type: "text"}, // an empty text block starts and stops without a delta
			{Type: "tool_use", ID: "tu_1", Name: "grep", Input: json.RawMessage(`{"q":"x"}`)},
		},
		StopReason: "end_turn",
		Usage:      &anthropicUsage{OutputTokens: 5},
	})

	var blockTypes []string
	var stopReason string
	var outputTokens int
	sawStop := false
	for _, ev := range parseGatewayCanarySSE(t, buf.String()) {
		switch ev.Event {
		case "content_block_start":
			var payload struct {
				ContentBlock struct {
					Type string `json:"type"`
				} `json:"content_block"`
			}
			if err := json.Unmarshal([]byte(ev.Data), &payload); err != nil {
				t.Fatal(err)
			}
			blockTypes = append(blockTypes, payload.ContentBlock.Type)
		case "content_block_delta":
			var payload struct {
				Delta struct {
					Type        string `json:"type"`
					Text        string `json:"text"`
					PartialJSON string `json:"partial_json"`
				} `json:"delta"`
			}
			if err := json.Unmarshal([]byte(ev.Data), &payload); err != nil {
				t.Fatal(err)
			}
			switch payload.Delta.Type {
			case "text_delta":
				if payload.Delta.Text != "hello" {
					t.Fatalf("text delta = %q", payload.Delta.Text)
				}
			case "input_json_delta":
				if payload.Delta.PartialJSON != `{"q":"x"}` {
					t.Fatalf("tool input delta = %q", payload.Delta.PartialJSON)
				}
			}
		case "message_delta":
			var payload struct {
				Delta struct {
					StopReason string `json:"stop_reason"`
				} `json:"delta"`
				Usage struct {
					OutputTokens int `json:"output_tokens"`
				} `json:"usage"`
			}
			if err := json.Unmarshal([]byte(ev.Data), &payload); err != nil {
				t.Fatal(err)
			}
			stopReason, outputTokens = payload.Delta.StopReason, payload.Usage.OutputTokens
		case "message_stop":
			sawStop = true
		}
	}
	if strings.Join(blockTypes, ",") != "text,text,tool_use" {
		t.Fatalf("content blocks = %v", blockTypes)
	}
	if stopReason != "end_turn" || outputTokens != 5 {
		t.Fatalf("message_delta = %q, %d tokens", stopReason, outputTokens)
	}
	if !sawStop {
		t.Fatal("no message_stop event")
	}
}

// relayOpenAIResponse translates a complete OpenAI body through
// openAIResponseToAnthropic and relays it; a body that does not translate
// fails the stream with an error event.
func TestRelayOpenAIResponseTranslatesOrFails(t *testing.T) {
	body := []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"answer","tool_calls":[` +
		`{"id":"call_1","type":"function","function":{"name":"grep","arguments":"{\"q\":1}"}}]},` +
		`"finish_reason":"stop"}]}`)

	var buf strings.Builder
	s := newAnthropicStream(&buf, "m")
	if err := s.relayOpenAIResponse(body, "m"); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{`"text":"answer"`, `"name":"grep"`, `"partial_json":"{\"q\":1}"`, "message_stop"} {
		if !strings.Contains(out, want) {
			t.Errorf("relayed stream missing %s in: %s", want, out)
		}
	}

	var errBuf strings.Builder
	f := newAnthropicStream(&errBuf, "m")
	if err := f.relayOpenAIResponse([]byte("not json"), "m"); err == nil {
		t.Fatal("untranslatable body: no error")
	}
	if !strings.Contains(errBuf.String(), `"event": "error"`) && !strings.Contains(errBuf.String(), `"type":"error"`) {
		t.Fatalf("failed relay wrote no error event: %s", errBuf.String())
	}
}

// ---- sandbox_read_relay.go: tunnel ----

// echoConnectProxy answers every CONNECT with 200 and relays both directions
// to a fixed local echo origin, whatever target was named: the tunnel's
// upstream leg is driven without any network access.
type echoConnectProxy struct {
	ln     net.Listener
	target atomic.Value
}

func startEchoConnectProxy(t *testing.T) *echoConnectProxy {
	t.Helper()
	origin, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = origin.Close() })
	go func() {
		for {
			c, err := origin.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				_, _ = io.Copy(c, c)
			}()
		}
	}()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	cp := &echoConnectProxy{ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go cp.serve(c, origin.Addr().String())
		}
	}()
	return cp
}

func (cp *echoConnectProxy) serve(c net.Conn, originAddr string) {
	defer func() { _ = c.Close() }()
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil || req.Method != http.MethodConnect {
		return
	}
	cp.target.Store(req.Host)
	up, err := net.Dial("tcp", originAddr)
	if err != nil {
		return
	}
	defer func() { _ = up.Close() }()
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(up, br)
		close(done)
	}()
	_, _ = io.Copy(c, up)
	<-done
}

// The sandbox read relay's opaque tunnel: a private-DNS name is refused
// before any dial, a failed upstream dial answers 502, a live one relays
// bytes untouched, and releasing the kick's key tears the tunnel down.
func TestSandboxReadTunnelGuardsDialsRelaysAndTearsDown(t *testing.T) {
	h := newRelayHarness(t, nil)
	p := h.relay.p

	newKick := func() *sandboxReadKick {
		return &sandboxReadKick{agent: "deps", released: make(chan struct{})}
	}

	t.Run("private destination is refused with 403", func(t *testing.T) {
		cp := startTestConnectProxy(t)
		sel, err := upstreamproxy.New("http://"+cp.ln.Addr().String(), nil, nil, "test")
		if err != nil {
			t.Fatal(err)
		}
		p.SetUpstreamProxy(sel)
		p.allowPrivateForward = false
		h.relay.resolve = func(_ context.Context, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("10.1.2.3")}, nil
		}

		conn, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		defer func() { _ = conn.Close() }()
		go h.relay.tunnel(conn, "internal.corp.test", newKick())

		_ = peer.SetDeadline(time.Now().Add(10 * time.Second))
		req, _ := http.NewRequest(http.MethodConnect, "https://internal.corp.test:443", nil)
		resp, err := http.ReadResponse(bufio.NewReader(peer), req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "internal.corp.test") {
			t.Fatalf("refused tunnel = %d %q, want 403 naming the host", resp.StatusCode, body)
		}
	})

	t.Run("failed upstream dial answers 502", func(t *testing.T) {
		cp := startTestConnectProxy(t)
		cp.refuse.Store(true)
		sel, err := upstreamproxy.New("http://"+cp.ln.Addr().String(), nil, nil, "test")
		if err != nil {
			t.Fatal(err)
		}
		p.SetUpstreamProxy(sel)
		// The guard is not under test here: only the upstream dial fails.
		p.allowPrivateForward = true

		conn, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		defer func() { _ = conn.Close() }()
		go h.relay.tunnel(conn, "ok.example.test", newKick())

		_ = peer.SetDeadline(time.Now().Add(10 * time.Second))
		req, _ := http.NewRequest(http.MethodConnect, "https://ok.example.test:443", nil)
		resp, err := http.ReadResponse(bufio.NewReader(peer), req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("dial-refused tunnel = %d, want 502", resp.StatusCode)
		}
	})

	t.Run("live upstream relays and key release tears down", func(t *testing.T) {
		cp := startEchoConnectProxy(t)
		sel, err := upstreamproxy.New("http://"+cp.ln.Addr().String(), nil, nil, "test")
		if err != nil {
			t.Fatal(err)
		}
		p.SetUpstreamProxy(sel)
		// The guard is not under test here either: the dial must reach the
		// local CONNECT proxy.
		p.allowPrivateForward = true

		conn, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		kick := newKick()
		go h.relay.tunnel(conn, "ok.example.test", kick)

		_ = peer.SetDeadline(time.Now().Add(10 * time.Second))
		br := bufio.NewReader(peer)
		req, _ := http.NewRequest(http.MethodConnect, "https://ok.example.test:443", nil)
		resp, err := http.ReadResponse(br, req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("tunnel status = %d, want 200", resp.StatusCode)
		}
		if got, _ := cp.target.Load().(string); got != "ok.example.test:443" {
			t.Fatalf("upstream CONNECT target = %q, want ok.example.test:443", got)
		}

		// Bytes relay untouched in both directions.
		if _, err := io.WriteString(peer, "ping"); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 4)
		if _, err := io.ReadFull(br, buf); err != nil || string(buf) != "ping" {
			t.Fatalf("echo = %q, %v, want ping", buf, err)
		}

		// Releasing the kick's key closes the tunnel's connections.
		kick.release()
		_ = peer.SetReadDeadline(time.Now().Add(10 * time.Second))
		if _, err := br.ReadByte(); err == nil {
			t.Fatal("tunnel still readable after the kick's key was released")
		}
	})
}
