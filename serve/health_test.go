package serve

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/agent/tmux"
	"github.com/hivecommons/crux/api"
	"github.com/hivecommons/crux/cruxtest"
)

// fakeTmuxDir returns a directory holding an executable named tmux, for a
// PATH that resolves it without needing a real install.
func fakeTmuxDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestHealthTmuxMissingIs503(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var h api.Health
	newFamServer(t).expect(http.MethodGet, api.PathHealth, nil, http.StatusServiceUnavailable, &h)
	if h.Tmux != "" || h.Version != api.Version {
		t.Fatalf("health: %+v", h)
	}
	// The body is also an api.Error, so api.Client callers see the cause.
	// The exact text pins the single wrap — tmux.LookPath's "<program> not
	// found on PATH: <cause>" quoted verbatim — so a health check that
	// re-wraps it (the doubled prefix) or a funnel that drops its wrap
	// both fail here.
	if h.Code != api.CodeUnavailable || h.Error != `tmux not found on PATH: exec: "tmux": executable file not found in $PATH` {
		t.Fatalf("health error: %+v", h)
	}
}

// The server states its build on /v1/health (#279): the wire API is
// same-version only, and Health.Build is what clients compare against.
func TestHealthReportsServerBuild(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // tmux missing; the 503 body still carries the build
	f := newFamServer(t)
	f.srv.Version = "v1.2.3"
	var h api.Health
	f.expect(http.MethodGet, api.PathHealth, nil, http.StatusServiceUnavailable, &h)
	if h.Build != "v1.2.3" {
		t.Fatalf("health build: %+v", h)
	}
	// A server that was told no version reports none. Decode into a fresh
	// value: build is omitempty, so an absent field leaves a reused struct's
	// stale value in place.
	f.srv.Version = ""
	var reset api.Health
	f.expect(http.MethodGet, api.PathHealth, nil, http.StatusServiceUnavailable, &reset)
	if reset.Build != "" {
		t.Fatalf("health build after reset: %+v", reset)
	}
}

// An unknown CRUX_SESSION_BACKEND is its own cause: the error names the
// variable, not a program missing from PATH.
func TestHealthUnknownBackendIs503(t *testing.T) {
	t.Setenv("PATH", fakeTmuxDir(t))
	t.Setenv(tmux.BackendEnv, "screen")
	var h api.Health
	newFamServer(t).expect(http.MethodGet, api.PathHealth, nil, http.StatusServiceUnavailable, &h)
	if h.Tmux != "" || h.Code != api.CodeUnavailable || !strings.Contains(h.Error, "unknown "+tmux.BackendEnv) {
		t.Fatalf("health: %+v", h)
	}
	if strings.Contains(h.Error, "not found on PATH") {
		t.Fatalf("a backend-value error misread as a missing binary: %s", h.Error)
	}
}

func TestHealthTmuxPresentIs200(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	var h api.Health
	newFamServer(t).expect(http.MethodGet, api.PathHealth, nil, http.StatusOK, &h)
	if h.Tmux == "" {
		t.Fatalf("health: %+v", h)
	}
}

// beatingRuntime is a Recorder wrapped with a fixed loop-liveness report, so
// health tests can drive handleHealth's staleness math directly.
type beatingRuntime struct {
	*cruxtest.Recorder
	statuses []crux.BackgroundLoopStatus
}

func (b *beatingRuntime) BackgroundLoopStatuses() []crux.BackgroundLoopStatus {
	return append([]crux.BackgroundLoopStatus(nil), b.statuses...)
}

// TestHealthReportsBackgroundLoopLiveness covers the health route's loop
// freshness report: a loop whose last tick is recent reads fresh, one whose
// last tick is several intervals old reads stale, and a runtime that does
// not implement crux.BackgroundLoopReporter gets no report at all (#260).
// Since #440 the stale loop also turns the route's answer non-2xx.
func TestHealthReportsBackgroundLoopLiveness(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	rt := &beatingRuntime{Recorder: cruxtest.NewRecorder(), statuses: []crux.BackgroundLoopStatus{
		{Name: "StartTranscriptActivityRefresh", LastTick: now.Add(-2 * time.Second), Interval: 10 * time.Second},
		{Name: "StartCredentialWatchdog", LastTick: now.Add(-10 * time.Minute), Interval: 10 * time.Second},
		{Name: "StartAgentTokenRefresh", LastTick: now.Add(-time.Hour), Interval: 0},
	}}
	srv := New(rt)
	srv.now = func() time.Time { return now }
	t.Setenv("PATH", fakeTmuxDir(t))
	var h api.Health
	newFamServerFor(t, srv).expect(http.MethodGet, api.PathHealth, nil, http.StatusServiceUnavailable, &h)

	if len(h.BackgroundLoops) != 3 {
		t.Fatalf("background loops: %+v", h.BackgroundLoops)
	}
	// Sorted by name: AgentTokenRefresh, CredentialWatchdog, TranscriptActivityRefresh.
	fresh := h.BackgroundLoops[2]
	if fresh.Name != "StartTranscriptActivityRefresh" || fresh.Stale {
		t.Fatalf("fresh loop: %+v", fresh)
	}
	if fresh.AgeSeconds != 2 || fresh.IntervalSeconds != 10 || !fresh.LastTick.Equal(now.Add(-2*time.Second)) {
		t.Fatalf("fresh loop fields: %+v", fresh)
	}
	wedged := h.BackgroundLoops[1]
	if wedged.Name != "StartCredentialWatchdog" || !wedged.Stale || wedged.AgeSeconds != 600 {
		t.Fatalf("wedged loop: %+v", wedged)
	}
	// Unknown interval: timestamps reported, staleness not judged.
	unknown := h.BackgroundLoops[0]
	if unknown.Name != "StartAgentTokenRefresh" || unknown.Stale || unknown.IntervalSeconds != 0 {
		t.Fatalf("unknown-interval loop: %+v", unknown)
	}
	// A wedged loop is a 503 an HTTP prober can see, and the body names the
	// loop (#440) the same way it names a missing tmux or a dead broker.
	if h.Code != api.CodeUnavailable || !strings.Contains(h.Error, "StartCredentialWatchdog") {
		t.Fatalf("stale-loop error: %+v", h)
	}
}

// TestHealthFreshBackgroundLoopsStay200 pins the other side of #440: loops
// ticking within their interval — and loops whose interval the runtime does
// not know, which are never judged stale — leave the route 200 with no
// error, so the liveness report itself cannot flap a healthy instance.
func TestHealthFreshBackgroundLoopsStay200(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	rt := &beatingRuntime{Recorder: cruxtest.NewRecorder(), statuses: []crux.BackgroundLoopStatus{
		{Name: "StartTranscriptActivityRefresh", LastTick: now.Add(-2 * time.Second), Interval: 10 * time.Second},
		{Name: "StartAgentTokenRefresh", LastTick: now.Add(-time.Hour), Interval: 0},
	}}
	srv := New(rt)
	srv.now = func() time.Time { return now }
	t.Setenv("PATH", fakeTmuxDir(t))
	var h api.Health
	newFamServerFor(t, srv).expect(http.MethodGet, api.PathHealth, nil, http.StatusOK, &h)
	if h.Error != "" || h.Code != "" {
		t.Fatalf("fresh loops must not fail health: %+v", h)
	}
}

// TestHealthOmitsBackgroundLoopsWithoutReporter pins the absent case: a
// runtime that reports no heartbeats keeps the boot-time Background list as
// the only loop information on health.
func TestHealthOmitsBackgroundLoopsWithoutReporter(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var h api.Health
	newFamServer(t).expect(http.MethodGet, api.PathHealth, nil, http.StatusServiceUnavailable, &h)
	if h.BackgroundLoops != nil {
		t.Fatalf("background loops reported without a reporter: %+v", h.BackgroundLoops)
	}
}
