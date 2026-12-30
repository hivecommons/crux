package sessionbackend

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// PlukOptions connects a session to pluk (github.com/hivecommons/pluk).
type PlukOptions struct {
	// RunDir is pluk's run directory; "" resolves it the way pluk does.
	RunDir string
	// CLI names the pattern set: claude, copilot, codex, ... ("" = claude).
	CLI string
	// Bin is the pluk executable; "" finds it on PATH.
	Bin string
	// PatternsDir is passed as --patterns-dir when set.
	PatternsDir string
	// NoRaw leaves raw_output events out of the log.
	NoRaw bool
}

// PlukRunDir is pluk's default run directory: $PLUK_RUN_DIR, else
// $XDG_RUNTIME_DIR/pluk, else <tmpdir>/pluk-<uid>.
func PlukRunDir() string {
	if dir := strings.TrimSpace(os.Getenv("PLUK_RUN_DIR")); dir != "" {
		return dir
	}
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "pluk")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("pluk-%d", os.Getuid()))
}

// PlukLogPath is the event log pluk subscribe reads for session id.
func PlukLogPath(runDir, id string) string {
	return filepath.Join(runDir, "logs", id+".jsonl")
}

// SpawnPluk spawns a session pluk monitors and can drive: its output goes
// through "pluk watch" into the session's event log from the first byte,
// and its control socket lets pluk send, sessions, attach and watch
// --capture find it by name. opts.ID is required.
func SpawnPluk(b Backend, opts SpawnOptions, p PlukOptions) (Session, error) {
	if !safeName.MatchString(opts.ID) {
		return nil, fmt.Errorf("unsafe session name %q (want letters, digits, _ and -)", opts.ID)
	}
	if opts.PipeCommand != "" {
		return nil, errors.New("SpawnPluk sets PipeCommand itself")
	}
	if p.RunDir == "" {
		p.RunDir = PlukRunDir()
	}
	runDir, err := filepath.Abs(p.RunDir)
	if err != nil {
		return nil, err
	}
	p.RunDir = runDir
	if p.Bin == "" {
		if p.Bin, err = exec.LookPath("pluk"); err != nil {
			return nil, fmt.Errorf("pluk is not installed: %w", err)
		}
	}
	logFile := PlukLogPath(runDir, opts.ID)
	// Not privateDir: hive shares an existing logs dir between agent uids.
	if err := os.MkdirAll(filepath.Dir(logFile), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, fmt.Errorf("pluk log: %w", err)
	}
	info, err := f.Stat()
	f.Close()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("pluk log %s is not a regular file", logFile)
	}
	opts.PipeCommand = plukWatchCommand(p, opts.ID, logFile)
	return SpawnControlled(b, opts, runDir)
}

// plukWatchEnv names the pluk knobs the watcher spawned by plukWatchCommand
// inherits from this process: its shell runs scrubbed, so a knob the watcher
// reads must be prefixed onto the command to reach it at all. This is the
// crux-side pin of pluk's FORWARDED_WATCH_ENV (src/attach.ts in
// hivecommons/pluk); nothing derives either list from the knobs pluk's watch
// path actually reads, and the two already differ — pluk additionally
// forwards PLUK_CONTROL_CALL_TIMEOUT_MS and PLUK_TMUX_QUERY_TIMEOUT_MS for
// its pipe-pane watcher's capture polls, while this spawn passes the logging
// knobs only. Extending it is a deliberate decision: change this slice and
// TestPlukWatchCommandEnv together, reconciling with pluk's list (#570).
var plukWatchEnv = []string{
	"PLUK_LOG_MAX_BYTES",
	"PLUK_LOG_KEEP_LINES",
	"PLUK_LOG_FORMAT",
}

func plukWatchCommand(p PlukOptions, id, logFile string) string {
	if p.CLI == "" {
		p.CLI = "claude"
	}
	words := []string{"umask 077; PLUK_RUN_DIR=" + quote(p.RunDir)}
	// The watcher's environment is scrubbed; pass its own settings along.
	for _, name := range plukWatchEnv {
		if v := os.Getenv(name); v != "" {
			words = append(words, name+"="+quote(v))
		}
	}
	words = append(words, quote(p.Bin), "watch", id, "--cli="+quote(p.CLI))
	if !p.NoRaw {
		words = append(words, "--include-raw")
	}
	if p.PatternsDir != "" {
		words = append(words, "--patterns-dir="+quote(p.PatternsDir))
	}
	return strings.Join(append(words, ">>", quote(logFile)), " ")
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// SpawnControlled spawns a session with its control socket under runDir.
// Kill removes the socket. controlOpts are the socket's serving options, so
// WithControlLogger applies here too (crux#441).
func SpawnControlled(b Backend, opts SpawnOptions, runDir string, controlOpts ...ControlOption) (Session, error) {
	s, err := b.Spawn(opts)
	if err != nil {
		return nil, err
	}
	c, err := ServeControl(s, b.Kind(), runDir, controlOpts...)
	if err != nil {
		_ = s.Kill()
		return nil, err
	}
	return &controlledSession{Session: s, control: c}, nil
}

type controlledSession struct {
	Session
	control *Control
}

func (s *controlledSession) Kill() error {
	return errors.Join(s.Session.Kill(), s.control.Close())
}
