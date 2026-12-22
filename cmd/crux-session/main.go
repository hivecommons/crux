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
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/hivecommons/crux/agent/sessionbackend"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	// The session must survive the terminal it was started from.
	signal.Ignore(syscall.SIGHUP)
	os.Exit(run(ctx, os.Args[1:], os.Stderr))
}

func run(ctx context.Context, args []string, stderr io.Writer) int {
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
			fmt.Fprintln(stderr, "crux-session:", err)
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
	if err := host(ctx, ready, *name, *runDir, *backend, sessionbackend.SpawnOptions{
		ID: *name, Dir: *dir, Cols: *cols, Rows: *rows, Argv: fs.Args(), Env: userEnv(os.Environ()),
	}); err != nil {
		fmt.Fprintln(stderr, "crux-session:", err)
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
	cmd := exec.Command(exe, withoutDetach(args)...)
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

func host(ctx context.Context, ready func(error), name, runDir, backend string, opts sessionbackend.SpawnOptions) error {
	s, err := start(name, runDir, backend, opts)
	ready(err)
	if err != nil {
		return err
	}
	for !s.Exited() && ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-time.After(100 * time.Millisecond):
		}
	}
	return s.Kill()
}

func start(name, runDir, backend string, opts sessionbackend.SpawnOptions) (sessionbackend.Session, error) {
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
	return sessionbackend.SpawnControlled(b, opts, runDir)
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
