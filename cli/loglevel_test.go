package cli

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestParseLogLevel(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want slog.Level
	}{
		{"", slog.LevelWarn},
		{"warn", slog.LevelWarn},
		{"WARN", slog.LevelWarn},
		{" info ", slog.LevelInfo},
		{"Info", slog.LevelInfo},
		{"debug", slog.LevelDebug},
		{"error", slog.LevelError},
	} {
		got, err := parseLogLevel(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("parseLogLevel(%q) = %v, %v; want %v", tc.in, got, err, tc.want)
		}
	}
	if _, err := parseLogLevel("verbose"); err == nil || !strings.Contains(err.Error(), "unknown log level") {
		t.Fatalf("verbose: err = %v", err)
	}
}

// TestStderrLoggerHonoursLevel pins the handler construction the knob turns:
// at info an Info record reaches stderr and a Debug record does not, where
// the hardcoded LevelWarn handler dropped both.
func TestStderrLoggerHonoursLevel(t *testing.T) {
	env := &Env{Stderr: &bytes.Buffer{}, logLevel: slog.LevelInfo}
	logger := env.stderrLogger()
	logger.Info("credential watchdog: durable credential restored", "agent", "scout")
	logger.Debug("hidden")
	out := env.Stderr.(*bytes.Buffer).String()
	if !strings.Contains(out, "credential watchdog: durable credential restored") {
		t.Fatalf("info record dropped at info level: %q", out)
	}
	if strings.Contains(out, "hidden") {
		t.Fatalf("debug record passed at info level: %q", out)
	}
}

func TestRunResolvesLogLevel(t *testing.T) {
	// Default: warn, the level both handlers hardcoded before the knob.
	h := newHarness(t)
	if code := h.run("--local", "ps"); code != ExitOK {
		t.Fatalf("ps: code %d stderr %q", code, h.stderr)
	}
	if h.env.logLevel != slog.LevelWarn {
		t.Fatalf("default level = %v", h.env.logLevel)
	}
	// The flag raises it.
	h2 := newHarness(t)
	if code := h2.run("--local", "--log-level", "info", "ps"); code != ExitOK {
		t.Fatalf("ps: code %d stderr %q", code, h2.stderr)
	}
	if h2.env.logLevel != slog.LevelInfo {
		t.Fatalf("flag level = %v", h2.env.logLevel)
	}
	// The env var stands in for the flag, and the flag wins over it.
	t.Setenv(logLevelEnvVar, "debug")
	h3 := newHarness(t)
	if code := h3.run("--local", "ps"); code != ExitOK {
		t.Fatalf("ps: code %d stderr %q", code, h3.stderr)
	}
	if h3.env.logLevel != slog.LevelDebug {
		t.Fatalf("env level = %v", h3.env.logLevel)
	}
	h4 := newHarness(t)
	if code := h4.run("--local", "--log-level", "error", "ps"); code != ExitOK {
		t.Fatalf("ps: code %d stderr %q", code, h4.stderr)
	}
	if h4.env.logLevel != slog.LevelError {
		t.Fatalf("flag-over-env level = %v", h4.env.logLevel)
	}
	// An unknown level is a usage error naming the accepted values, whether
	// it came from the flag or the env var.
	h5 := newHarness(t)
	if code := h5.run("--local", "--log-level", "verbose", "ps"); code != ExitUsage || !strings.Contains(h5.stderr.String(), "unknown log level") {
		t.Fatalf("verbose flag: code %d stderr %q", code, h5.stderr)
	}
	t.Setenv(logLevelEnvVar, "loud")
	h6 := newHarness(t)
	if code := h6.run("--local", "ps"); code != ExitUsage || !strings.Contains(h6.stderr.String(), "unknown log level") {
		t.Fatalf("verbose env: code %d stderr %q", code, h6.stderr)
	}
}
