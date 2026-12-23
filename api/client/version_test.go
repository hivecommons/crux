package client

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux/api"
	"github.com/hivecommons/crux/cruxtest"
	"github.com/hivecommons/crux/serve"
)

// versionHarness serves a Server with a fixed build over httptest and
// returns a Runtime over it with its own version set and its Logger
// captured, so the same-version policy (#279) is tested against the real
// wire contract.
func versionHarness(t *testing.T, serverBuild, clientVersion string) (*Runtime, *bytes.Buffer) {
	t.Helper()
	fakeTmuxOnPath(t)
	rec := cruxtest.NewRecorder()
	srv := serve.New(rec)
	srv.Token = testToken
	srv.Version = serverBuild
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	rt, err := New(ts.URL, testToken)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	rt.Logger = slog.New(slog.NewTextHandler(&buf, nil))
	rt.Version = clientVersion
	return rt, &buf
}

// fakeTmuxOnPath puts a stub tmux on PATH so /v1/health answers 200: the
// handler reports a missing tmux as 503 and Ready would surface that
// instead of the version verdict.
func fakeTmuxOnPath(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func TestCheckVersionSameAndSkewedBuilds(t *testing.T) {
	rt, _ := versionHarness(t, "v1.2.3", "v1.2.3")
	if err := rt.CheckVersion(context.Background()); err != nil {
		t.Fatalf("same release: %v", err)
	}
	rt.Version = "v1.2.2"
	err := rt.CheckVersion(context.Background())
	if !errors.Is(err, api.ErrVersionMismatch) {
		t.Fatalf("skewed build: %v", err)
	}
	if !strings.Contains(err.Error(), "v1.2.2") || !strings.Contains(err.Error(), "v1.2.3") {
		t.Fatalf("mismatch names no build: %v", err)
	}
}

func TestCheckVersionUnknownBuildsPass(t *testing.T) {
	for _, tc := range []struct {
		server string
		client string
	}{
		{"", "v1.2.3"},
		{api.UnknownBuild, "v1.2.3"},
		{"v1.2.3", ""},
		{"v1.2.3", api.UnknownBuild},
	} {
		rt, _ := versionHarness(t, tc.server, tc.client)
		if err := rt.CheckVersion(context.Background()); err != nil {
			t.Fatalf("client %q against server %q: %v", tc.client, tc.server, err)
		}
	}
}

func TestCheckVersionSameCommitPasses(t *testing.T) {
	rt, _ := versionHarness(t, "ci-1a2b3c4d5e6f", "v0.0.0-20261222000000-1a2b3c4d5e6f")
	if err := rt.CheckVersion(context.Background()); err != nil {
		t.Fatalf("ci build against a pseudo-version of the same commit: %v", err)
	}
}

func TestReadyWarnsOnVersionSkew(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	rt, buf := versionHarness(t, "v1.2.3", "v1.2.2")
	if err := rt.Ready(ctx, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if s := buf.String(); !strings.Contains(s, "v1.2.2") || !strings.Contains(s, "v1.2.3") {
		t.Fatalf("Ready logged no version warning: %q", s)
	}

	rt, buf = versionHarness(t, "v1.2.3", "v1.2.3")
	if err := rt.Ready(ctx, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if s := buf.String(); s != "" {
		t.Fatalf("Ready logged on a matching build: %q", s)
	}

	// A runtime whose Version was cleared opts out of the check.
	rt, buf = versionHarness(t, "v1.2.3", "")
	if err := rt.Ready(ctx, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if s := buf.String(); s != "" {
		t.Fatalf("Ready logged with no client version: %q", s)
	}
}

func TestModuleVersion(t *testing.T) {
	// A test binary builds this module as the main module with no version,
	// so the answer is "" here; in a host it is the linked version, which
	// is always a tag or pseudo-version and starts with "v".
	if v := ModuleVersion(); v != "" && !strings.HasPrefix(v, "v") {
		t.Fatalf("ModuleVersion: %q", v)
	}
}
