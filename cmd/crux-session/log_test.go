package main

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// TestParseLogLevel mirrors the crux binary's knob (cli/loglevel_test.go):
// one environment variable, read the same way by both binaries.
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

// TestStderrLoggerHonoursLevel pins the host's logger construction: at info
// an Info record reaches stderr and a Debug record does not; at the default
// warn the Info-level lifecycle records stay off, exactly as the crux
// binary's do.
func TestStderrLoggerHonoursLevel(t *testing.T) {
	t.Run("info", func(t *testing.T) {
		t.Setenv(logLevelEnvVar, "info")
		var buf bytes.Buffer
		logger := stderrLogger(&buf)
		logger.Info("session started")
		logger.Debug("hidden")
		out := buf.String()
		if !strings.Contains(out, "session started") {
			t.Fatalf("info record dropped at info level: %q", out)
		}
		if strings.Contains(out, "hidden") {
			t.Fatalf("debug record passed at info level: %q", out)
		}
	})
	t.Run("default warn", func(t *testing.T) {
		t.Setenv(logLevelEnvVar, "")
		var buf bytes.Buffer
		logger := stderrLogger(&buf)
		logger.Info("session started")
		logger.Warn("kept")
		out := buf.String()
		if strings.Contains(out, "session started") {
			t.Fatalf("info record passed at warn level: %q", out)
		}
		if !strings.Contains(out, "kept") {
			t.Fatalf("warn record dropped at warn level: %q", out)
		}
	})
}

// TestStderrLoggerReportsUnusableLevel: a level that does not parse is
// reported on stderr and keeps the default, instead of taking the host down.
func TestStderrLoggerReportsUnusableLevel(t *testing.T) {
	t.Setenv(logLevelEnvVar, "verbose")
	var buf bytes.Buffer
	logger := stderrLogger(&buf)
	logger.Info("dropped")
	if !strings.Contains(buf.String(), "unknown log level") {
		t.Fatalf("the unusable level went unreported: %q", buf.String())
	}
	if strings.Contains(buf.String(), "dropped") {
		t.Fatalf("an unusable level must not raise the filter: %q", buf.String())
	}
}

// TestHostLogsSessionExit: with the level raised, the host records the
// session's start and its exit — the lifecycle records crux#441 adds.
func TestHostLogsSessionExit(t *testing.T) {
	t.Setenv(logLevelEnvVar, "info")
	dir := shortDir(t)
	var buf bytes.Buffer
	code := make(chan int, 1)
	go func() {
		code <- run(context.Background(),
			[]string{"--name=done", "--run-dir=" + dir, "--backend=" + backend(), "--", "true"}, &buf)
	}()
	select {
	case got := <-code:
		if got != 0 {
			t.Fatalf("exit code %d, stderr %q", got, buf.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the host did not return with its session")
	}
	out := buf.String()
	for _, want := range []string{"session started", "name=done", "session exited"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in the host's records: %q", want, out)
		}
	}
}
