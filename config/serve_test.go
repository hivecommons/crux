package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestServeConfigValidateDefaultsAndFailsClosed(t *testing.T) {
	t.Setenv(ServeSocketEnvVar, "")
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())

	var c ServeConfig
	if err := c.Validate(); err != nil {
		t.Fatalf("empty config: %v", err)
	}
	if c.Socket != DefaultServeSocket() {
		t.Fatalf("Socket = %q, want default %q", c.Socket, DefaultServeSocket())
	}

	c = ServeConfig{Listen: "127.0.0.1:9000"}
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), ServeTokenEnvVar) {
		t.Fatalf("TCP without token must be refused, got %v", err)
	}

	c = ServeConfig{Socket: "/x/y.sock", Listen: "127.0.0.1:9000", Token: "s3cret"}
	if err := c.Validate(); err != nil || c.Socket != "/x/y.sock" {
		t.Fatalf("explicit socket + token: err %v socket %q", err, c.Socket)
	}

	// The listener is plain http; a token alone does not make a non-loopback
	// bind safe, so it is refused even with one.
	for _, listen := range []string{"0.0.0.0:9000", ":9000", "[::]:9000", "10.0.0.5:9000", "crux.example:9000"} {
		c = ServeConfig{Listen: listen, Token: "s3cret"}
		err := c.Validate()
		if err == nil || !strings.Contains(err.Error(), "loopback") || !strings.Contains(err.Error(), "listen "+listen) {
			t.Fatalf("Listen %q with token must be refused as non-loopback, got %v", listen, err)
		}
	}
	for _, listen := range []string{"[::1]:9000", "localhost:9000", "127.0.0.2:9000"} {
		c = ServeConfig{Listen: listen, Token: "s3cret"}
		if err := c.Validate(); err != nil {
			t.Fatalf("Listen %q with token: %v", listen, err)
		}
	}
}

// TestLoopbackHost carries the same table as api.TestLoopbackHost, so the
// stdlib-only copy config validates a listen address with (crux#550) cannot
// drift from the wire-side authority. A case added there belongs here too,
// and vice versa.
func TestLoopbackHost(t *testing.T) {
	yes := []string{"127.0.0.1:1", "127.255.0.9:80", "[::1]:1", "::1", "localhost", "LOCALHOST:7777", "[::ffff:127.0.0.1]:1", "[::1%lo]:1", "127.0.0.1"}
	for _, h := range yes {
		if !loopbackHost(h) {
			t.Errorf("loopbackHost(%q) = false, want true", h)
		}
	}
	no := []string{"", ":7777", "0.0.0.0:7777", "[::]:7777", "10.0.0.5:7777", "192.168.1.1", "crux.example:7777", "localhost.example:1", "[::ffff:10.0.0.5]:1", "127.0.0.1.nip.io:1"}
	for _, h := range no {
		if loopbackHost(h) {
			t.Errorf("loopbackHost(%q) = true, want false", h)
		}
	}
}

func TestDefaultServeSocketPrecedence(t *testing.T) {
	t.Setenv(ServeSocketEnvVar, "/override/crux.sock")
	if got := DefaultServeSocket(); got != "/override/crux.sock" {
		t.Fatalf("%s should win, got %q", ServeSocketEnvVar, got)
	}

	t.Setenv(ServeSocketEnvVar, "")
	runtimeDir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	if got, want := DefaultServeSocket(), filepath.Join(runtimeDir, ServeSocketDirName, ServeSocketName); got != want {
		t.Fatalf("XDG default = %q, want %q", got, want)
	}

	t.Setenv("XDG_RUNTIME_DIR", "")
	got := DefaultServeSocket()
	if !strings.HasPrefix(filepath.Base(filepath.Dir(got)), ServeSocketDirName+"-") || filepath.Base(got) != ServeSocketName {
		t.Fatalf("temp-dir default = %q, want <tmp>/%s-<uid>/%s", got, ServeSocketDirName, ServeSocketName)
	}
}
