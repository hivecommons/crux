package proxy

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestIsUntrustedBodyRESTRead(t *testing.T) {
	yes := []string{
		"/repos/o/r/issues/7",
		"/repos/o/r/issues/7/comments",
		"/repos/o/r/issues/comments/123",
		"/repos/o/r/pulls/7",
		"/repos/o/r/pulls/7/comments",
		"/repos/o/r/pulls/7/reviews",
		"/repos/o/r/pulls/7/reviews/9/comments",
		"/repos/o/r/issues/7?state=all",
	}
	for _, p := range yes {
		if !isUntrustedBodyRESTRead("GET", p) {
			t.Errorf("GET %s = false, want true", p)
		}
	}
	no := []struct{ method, path string }{
		{"POST", "/repos/o/r/issues/7"},
		{"PATCH", "/repos/o/r/issues/7"},
		{"GET", "/repos/o/r/issues/7/labels"},
		{"GET", "/repos/o/r/pulls/7/files"},
		{"GET", "/repos/o/r/repos/other"},
		{"GET", "/user"},
	}
	for _, c := range no {
		if isUntrustedBodyRESTRead(c.method, c.path) {
			t.Errorf("%s %s = true, want false", c.method, c.path)
		}
	}
}

// An unflagged response must be byte-identical to an unwrapped one: the
// wrapper must not buffer-then-replace or reorder anything, and the observer
// must see the relayed bytes.
func TestResponseBodyTaintReadIsByteIdentical(t *testing.T) {
	original := bytes.Repeat([]byte("issue body with code\n"), 1000)
	var got []byte
	var gotAgent, gotPath, gotEnc string
	rc := responseBodyTaintRead(io.NopCloser(bytes.NewReader(original)), "agent-a", "/repos/o/r/issues/7", "", func(agent, path, enc string, body []byte) {
		gotAgent, gotPath, gotEnc, got = agent, path, enc, body
	}, nil)
	out, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(out, original) {
		t.Fatalf("relayed body differs: got %d bytes, want %d", len(out), len(original))
	}
	if !bytes.Equal(got, original) {
		t.Errorf("observed %d bytes, want %d identical", len(got), len(original))
	}
	if gotAgent != "agent-a" || gotPath != "/repos/o/r/issues/7" || gotEnc != "" {
		t.Errorf("observed metadata = %q %q %q", gotAgent, gotPath, gotEnc)
	}
	if err := rc.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
}

func TestResponseBodyTaintReadObservesOnceAtClose(t *testing.T) {
	calls := 0
	rc := responseBodyTaintRead(io.NopCloser(strings.NewReader("abc")), "agent-a", "/repos/o/r/pulls/1", "gzip", func(string, string, string, []byte) { calls++ }, nil)
	if _, err := io.ReadAll(rc); err != nil {
		t.Fatal(err)
	}
	_ = rc.Close()
	_ = rc.Close()
	if calls != 1 {
		t.Fatalf("observe calls = %d, want 1", calls)
	}
}

func TestResponseBodyTaintReadBoundsPrefix(t *testing.T) {
	var n int
	body := bytes.Repeat([]byte("x"), responseBodyTaintLimit+4096)
	rc := responseBodyTaintRead(io.NopCloser(bytes.NewReader(body)), "agent-a", "/repos/o/r/issues/1", "", func(_, _, _ string, b []byte) { n = len(b) }, nil)
	out, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(body) {
		t.Errorf("relayed %d bytes, want %d", len(out), len(body))
	}
	if n != responseBodyTaintLimit {
		t.Errorf("observed %d bytes, want the %d-byte prefix", n, responseBodyTaintLimit)
	}
}

// The observer runs off the relay: a panic inside it must not change the
// response the agent receives.
func TestResponseBodyTaintReadAbsorbsObserverPanic(t *testing.T) {
	rc := responseBodyTaintRead(io.NopCloser(strings.NewReader("abc")), "agent-a", "/repos/o/r/issues/1", "", func(string, string, string, []byte) {
		panic("observer bug")
	}, nil)
	out, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(out) != "abc" {
		t.Errorf("body = %q, want abc", out)
	}
}

// An absorbed panic must not be silent: the tee reports it with the agent and
// path so the failure class stays observable (#580).
func TestResponseBodyTaintReadReportsObserverPanic(t *testing.T) {
	var gotAgent, gotPath string
	calls := 0
	rc := responseBodyTaintRead(io.NopCloser(strings.NewReader("abc")), "agent-a", "/repos/o/r/issues/1", "", func(string, string, string, []byte) {
		panic("observer bug")
	}, func(agent, path string) {
		calls++
		gotAgent, gotPath = agent, path
	})
	if _, err := io.ReadAll(rc); err != nil {
		t.Fatalf("read: %v", err)
	}
	if calls != 1 {
		t.Fatalf("panic notes = %d, want 1", calls)
	}
	if gotAgent != "agent-a" || gotPath != "/repos/o/r/issues/1" {
		t.Errorf("panic note = %q %q, want agent-a /repos/o/r/issues/1", gotAgent, gotPath)
	}
	// An empty body never calls the observer, so it must not report a panic.
	rc = responseBodyTaintRead(io.NopCloser(strings.NewReader("")), "agent-a", "/repos/o/r/issues/1", "", func(string, string, string, []byte) {
		panic("observer bug")
	}, func(agent, path string) { calls++ })
	if _, err := io.ReadAll(rc); err != nil {
		t.Fatalf("read: %v", err)
	}
	if calls != 1 {
		t.Errorf("an empty body must not report a panic; panic notes = %d, want 1", calls)
	}
}

// noteResponseBodyTaintPanic counts every absorbed panic and WARNs at most
// once per window, so an observer that panics on every body is both visible
// and cannot flood the log (#580). The WARN carries the running total as of
// its emission: the leading-edge throttle (allowTimeoutWarn, like every other
// WARN it gates) emits on the burst's first panic, so a 24-panic burst logs
// one line saying total_panics=1 while the counter holds 24 — the exposed
// counter, not the line, is the running total.
func TestNoteResponseBodyTaintPanicCountsAndThrottlesWarn(t *testing.T) {
	var buf bytes.Buffer
	p := &GitHubProxy{logger: slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	for i := 0; i < 24; i++ {
		p.noteResponseBodyTaintPanic("agent-a", "/repos/o/r/issues/1")
	}
	if got := p.ResponseBodyTaintPanics(); got != 24 {
		t.Fatalf("absorbed panics = %d, want 24", got)
	}
	if got := strings.Count(buf.String(), "level=WARN"); got != 1 {
		t.Fatalf("WARN lines = %d, want 1 (throttled to one per window)", got)
	}
	if got := strings.Count(buf.String(), responseBodyTaintPanicMsg); got != 1 {
		t.Fatalf("panic WARN lines = %d, want 1", got)
	}
	// The one WARN carries agent and path, never body content, plus the
	// running total at emission time — the burst's first panic.
	for _, want := range []string{"agent=agent-a", "path=/repos/o/r/issues/1", "total_panics=1"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("WARN is missing %s: %s", want, buf.String())
		}
	}
	// Once the window has elapsed the next panic WARNs again, carrying the
	// accumulated total, so consecutive lines show the count climbing.
	p.timeoutWarnMu.Lock()
	p.timeoutWarnAt[responseBodyTaintPanicMsg] = time.Now().Add(-timeoutWarnWindow - time.Second)
	p.timeoutWarnMu.Unlock()
	p.noteResponseBodyTaintPanic("agent-a", "/repos/o/r/issues/1")
	if got := p.ResponseBodyTaintPanics(); got != 25 {
		t.Fatalf("absorbed panics after the window = %d, want 25", got)
	}
	if got := strings.Count(buf.String(), "level=WARN"); got != 2 {
		t.Fatalf("WARN lines after the window = %d, want 2", got)
	}
	if !strings.Contains(buf.String(), "total_panics=25") {
		t.Errorf("post-window WARN is missing total_panics=25: %s", buf.String())
	}
}

func TestResponseBodyTaintReadPassthrough(t *testing.T) {
	rc := io.NopCloser(strings.NewReader("abc"))
	if got := responseBodyTaintRead(rc, "agent-a", "/repos/o/r/issues/1", "", nil, nil); got != rc {
		t.Error("a nil observer must leave the body unwrapped")
	}
	if got := responseBodyTaintRead(rc, "", "/repos/o/r/issues/1", "", func(string, string, string, []byte) {}, nil); got != rc {
		t.Error("an unattributed caller must leave the body unwrapped")
	}
}

// A read error is passed through unchanged and still flushes what was read.
func TestResponseBodyTaintReadPassesErrorAndFlushes(t *testing.T) {
	boom := errors.New("upstream reset")
	var got string
	rc := responseBodyTaintRead(&taintErrAfterReader{data: "partial", err: boom}, "agent-a", "/repos/o/r/issues/1", "", func(_, _, _ string, b []byte) { got = string(b) }, nil)
	_, err := io.ReadAll(rc)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
	if got != "partial" {
		t.Errorf("observed %q, want partial", got)
	}
}

type taintErrAfterReader struct {
	data string
	err  error
	done bool
}

func (r *taintErrAfterReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, r.err
	}
	r.done = true
	n := copy(p, r.data)
	return n, nil
}

func (r *taintErrAfterReader) Close() error { return nil }
