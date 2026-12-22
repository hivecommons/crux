package serve

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hivecommons/crux/agent/tmux"
	"github.com/hivecommons/crux/api"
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
	if h.Code != api.CodeUnavailable || !strings.Contains(h.Error, "tmux not found on PATH") {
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
	// A server that was told no version reports none.
	f.srv.Version = ""
	f.expect(http.MethodGet, api.PathHealth, nil, http.StatusServiceUnavailable, &h)
	if h.Build != "" {
		t.Fatalf("health build after reset: %+v", h)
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
