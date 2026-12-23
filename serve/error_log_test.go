package serve

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hivecommons/crux/api"
)

// errorLogger returns a Server whose Logger writes to buf at the WARN level
// cli/serve.go installs on stderr, so an Error line passes exactly as it
// would in the stock deployment.
func errorLogger() (*Server, *bytes.Buffer) {
	var buf bytes.Buffer
	s := New(newFakeRuntime())
	s.Logger = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	return s, &buf
}

// The full chain a crux serve request goes through must leave a server-side
// record for a 5xx answer: with no OTel collector configured — the stock
// deployment — the span and counters instrument records are no-ops, so the
// log line is the only trace a failed request leaves (hivecommons/crux#238).
func TestHandlerLogsServerErrorWithRouteAndStatus(t *testing.T) {
	s, buf := errorLogger()
	s.Token = "agent-admin"
	h := s.Handler()

	req := httptest.NewRequest(http.MethodPost, api.PathRuns, nil)
	req.Header.Set("Authorization", "Bearer agent-admin")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("POST %s answered %d, want 501 (no contained-run service)", api.PathRuns, rec.Code)
	}
	log := buf.String()
	for _, want := range []string{
		"level=ERROR",
		"POST " + api.PathRuns,
		"status=501",
		"contained runs are not enabled",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("5xx log record missing %q, got:\n%s", want, log)
		}
	}
}

// The record carries the route pattern (never the concrete path, which may
// embed an agent name) and the message the handler already sent the client;
// 4xx and 2xx answers leave nothing, so client errors are not noise. A 5xx
// written without writeError (no recorded cause) still leaves a record, just
// without the err attribute.
func TestInstrumentLogsServerErrorCauseNotPath(t *testing.T) {
	s, buf := errorLogger()
	h := instrument(func() http.Handler {
		mux := http.NewServeMux()
		mux.HandleFunc("POST /v1/agents/{name}/start", func(w http.ResponseWriter, _ *http.Request) {
			s.writeError(w, http.StatusInternalServerError, api.CodeRuntime, "start: no such agent")
		})
		mux.HandleFunc("GET /v1/agents/{name}", func(w http.ResponseWriter, _ *http.Request) {
			s.writeError(w, http.StatusNotFound, api.CodeNotFound, "agent not found")
		})
		mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, _ *http.Request) {
			s.writeJSON(w, http.StatusOK, api.Names{})
		})
		mux.HandleFunc("GET /v1/broken", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		})
		return mux
	}(), s.Logger)

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/agents/secret-agent-xyz/start", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/agents/secret-agent-xyz", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/health", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/v1/broken", nil))

	log := buf.String()
	for _, want := range []string{
		"level=ERROR",
		"POST /v1/agents/{name}/start",
		"status=500",
		"start: no such agent",
		"GET /v1/broken",
		"status=502",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("5xx log record missing %q, got:\n%s", want, log)
		}
	}
	if strings.Contains(log, "secret-agent-xyz") {
		t.Errorf("log record leaks the concrete request path:\n%s", log)
	}
	if n := strings.Count(log, "level=ERROR"); n != 2 {
		t.Errorf("ERROR lines = %d, want exactly two (4xx and 2xx stay out):\n%s", n, log)
	}
	if n := strings.Count(log, "err="); n != 1 {
		t.Errorf("err attributes = %d, want one (only the writeError cause):\n%s", n, log)
	}
}

// A handler panic unwinds through instrument's defer, and net/http recovers
// it further up answering 500 with an empty body, so the record must be
// written while the panic unwinds.
func TestPanickingHandlerLeavesServerErrorRecord(t *testing.T) {
	s, buf := errorLogger()
	h := instrument(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }), s.Logger)

	func() {
		defer func() { _ = recover() }()
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	}()

	log := buf.String()
	for _, want := range []string{"level=ERROR", "status=500", "handler panic"} {
		if !strings.Contains(log, want) {
			t.Errorf("panic log record missing %q, got:\n%s", want, log)
		}
	}
}
