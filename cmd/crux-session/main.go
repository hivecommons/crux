// Command crux-session hosts one terminal session in its own process, so the
// session outlives whatever started it, like a session on a tmux server.
//
//	crux-session --name NAME [--detach] [--dir DIR] [--run-dir DIR] [--backend libghostty] [-- command args...]
//
// It serves the session's control socket (docs/session-control.md) and exits
// when the command does; the default command is $SHELL. With --detach it
// returns once the session is up and leaves the host in the background, which
// is how pluk attach --backend=libghostty starts it. The libghostty backend
// needs a build with -tags libghostty.
//
// The host's records and the control-socket counters reach an OTLP endpoint
// when OTEL_EXPORTER_OTLP_* names one — the same env-driven export the crux
// binary has; without an endpoint they stay on stderr and are no-ops.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/hivecommons/crux/agent/sessionbackend"
	"github.com/hivecommons/crux/api"
	"github.com/hivecommons/crux/telemetry"
)

// version is what the telemetry resource reports as service.version — the
// same string `crux --version` prints. Release builds set it with
// -ldflags "-X main.version=<tag>"; a plain `go build` names no version
// (api.UnknownBuild).
var version = api.UnknownBuild

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	// The session must survive the terminal it was started from.
	signal.Ignore(syscall.SIGHUP)
	os.Exit(run(ctx, os.Args[1:], os.Stderr))
}

func run(ctx context.Context, args []string, stderr io.Writer) int {
	// OTLP export when OTEL_EXPORTER_OTLP_* names an endpoint, the same
	// env-driven decision the crux binary makes (cmd/crux/main.go): without
	// an endpoint the global providers stay no-ops and the host records
	// only on stderr, exactly as before. This must precede stderrLogger —
	// the slog bridge attaches to the logs pipeline only if one is already
	// registered — and it is what makes the control-socket counters
	// (agent/sessionbackend/metrics.go) exportable, the runbook's signal
	// for a refusing control socket. A bad configuration costs telemetry,
	// never the session.
	flush, err := telemetry.Init(ctx, version)
	if err != nil {
		fmt.Fprintln(stderr, "crux-session: telemetry disabled:", err)
	}
	defer flush()
	logger := stderrLogger(stderr)
	fs := flag.NewFlagSet("crux-session", flag.ContinueOnError)
	fs.SetOutput(stderr)
	name := fs.String("name", "", "session name (letters, digits, _ and -)")
	dir := fs.String("dir", "", "working directory")
	runDir := fs.String("run-dir", "", "pluk run directory (default: as pluk resolves it)")
	backend := fs.String("backend", string(sessionbackend.KindLibghostty), "libghostty or tmux")
	cols := fs.Int("cols", 0, "terminal width (default 120)")
	rows := fs.Int("rows", 0, "terminal height (default 40)")
	detach := fs.Bool("detach", false, "run the host in the background; return once the session is up")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *detach {
		if err := startDetached(args); err != nil {
			logger.Error("crux-session: starting the detached host failed", "err", err)
			return 1
		}
		return 0
	}
	ready := func(err error) {}
	if os.Getenv(readyEnv) != "" {
		os.Unsetenv(readyEnv)
		// The session must not inherit it: the starter reads until EOF.
		syscall.CloseOnExec(readyFD)
		ready = reportReady
	}
	if err := host(ctx, logger, ready, *name, *runDir, *backend, sessionbackend.SpawnOptions{
		ID: *name, Dir: *dir, Cols: *cols, Rows: *rows, Argv: fs.Args(), Env: userEnv(os.Environ()),
	}); err != nil {
		logger.Error("crux-session: hosting the session failed", "err", err)
		return 1
	}
	return 0
}

// readyEnv tells a detached host to report on descriptor 3 whether the
// session came up.
const (
	readyEnv = "CRUX_SESSION_READY_FD"
	readyFD  = 3
	readyOK  = "ok"
)

func startDetached(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	cmd := exec.Command(exe, withoutDetach(args)...) // #nosec G204 -- self re-exec: exe is os.Executable() and args are this process's own os.Args with --detach dropped by withoutDetach
	cmd.Env = append(os.Environ(), readyEnv+"=1")
	cmd.ExtraFiles = []*os.File{w}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	w.Close()
	if err != nil {
		return err
	}
	status, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if string(status) != readyOK {
		_ = cmd.Wait()
		if len(status) == 0 {
			return errors.New("the session host died while starting")
		}
		return errors.New(string(status))
	}
	return cmd.Process.Release()
}

// withoutDetach drops --detach from the host's own flags, not from the
// session command after them.
func withoutDetach(args []string) []string {
	var out []string
	for i, a := range args {
		if a == "--" {
			return append(out, args[i:]...)
		}
		if a != "--detach" && a != "-detach" && a != "--detach=true" && a != "-detach=true" {
			out = append(out, a)
		}
	}
	return out
}

func reportReady(err error) {
	f := os.NewFile(readyFD, "ready")
	defer f.Close()
	if err != nil {
		fmt.Fprint(f, err)
		return
	}
	fmt.Fprint(f, readyOK)
}

func host(ctx context.Context, logger *slog.Logger, ready func(error), name, runDir, backend string, opts sessionbackend.SpawnOptions) error {
	s, err := start(name, runDir, backend, opts, sessionbackend.WithControlLogger(logger))
	ready(err)
	if err != nil {
		return err
	}
	logger.Info("session started", "name", name, "backend", backend)
	for !s.Exited() && ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-time.After(100 * time.Millisecond):
		}
	}
	if ctx.Err() != nil {
		logger.Info("session host stopping", "reason", ctx.Err())
	} else {
		logger.Info("session exited", "name", name)
	}
	return s.Kill()
}

func start(name, runDir, backend string, opts sessionbackend.SpawnOptions, controlOpts ...sessionbackend.ControlOption) (sessionbackend.Session, error) {
	if name == "" {
		return nil, errors.New("--name is required")
	}
	b, err := sessionbackend.New(backend)
	if err != nil {
		return nil, err
	}
	if runDir == "" {
		runDir = sessionbackend.PlukRunDir()
	}
	if len(opts.Argv) == 0 {
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/sh"
		}
		opts.Argv = []string{shell}
	}
	return sessionbackend.SpawnControlled(b, opts, runDir, controlOpts...)
}

// logLevelEnvVar is the level the host's stderr logger filters at — the same
// knob, and the same warn default, the crux binary reads (cli/loglevel.go):
// without it the host records only warnings and errors, so its Info-level
// lifecycle records stay off until an operator raises the level.
const logLevelEnvVar = "CRUX_LOG_LEVEL"

// parseLogLevel mirrors the crux binary's cli.parseLogLevel
// (cli/loglevel.go): case-insensitive, surrounding space ignored, empty is
// warn, so the two binaries read one knob the same way.
func parseLogLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "warn":
		return slog.LevelWarn, nil
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("unknown log level %q (want debug, info, warn or error)", s)
	}
}

// stderrLogger builds the host's operational logger the way the main binary
// builds its own (cli/loglevel.go): a leveled slog text handler on stderr,
// filtered by CRUX_LOG_LEVEL, bridged onto the OTel logs pipeline by
// telemetry.SlogHandler when one is registered. Without a pipeline the
// bridge returns the text handler unchanged, so stderr is what it was. An
// unusable level must not take the host down: it is reported and the default
// kept.
func stderrLogger(w io.Writer) *slog.Logger {
	level := slog.LevelWarn
	if s := os.Getenv(logLevelEnvVar); s != "" {
		if l, err := parseLogLevel(s); err != nil {
			fmt.Fprintln(w, "crux-session:", err)
		} else {
			level = l
		}
	}
	return slog.New(telemetry.SlogHandler("crux-session",
		slog.NewTextHandler(w, &slog.HandlerOptions{Level: level})))
}

// userEnv is the environment the session starts with. Unlike a supervisor's
// agents, this session belongs to the user who ran the command, so it gets
// their environment, as a new tmux server would give it, minus what
// describes the terminal it was started from.
func userEnv(environ []string) []string {
	var env []string
	for _, kv := range environ {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "TERM", "TMUX", "TMUX_PANE", "COLUMNS", "LINES", "TERM_PROGRAM", "TERM_PROGRAM_VERSION":
		default:
			env = append(env, kv)
		}
	}
	return env
}
