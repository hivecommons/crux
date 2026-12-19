package sessionbackend

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hivecommons/crux/agent/tmux"
)

// TmuxBackend drives sessions through a private tmux server (own socket,
// so it never collides with the Manager's or a human's tmux).
type TmuxBackend struct {
	socket string
	seq    atomic.Int64
}

// NewTmux returns a tmux backend on a process-private socket.
func NewTmux() *TmuxBackend {
	return &TmuxBackend{socket: fmt.Sprintf("crux-sb-%d", os.Getpid())}
}

func (b *TmuxBackend) Kind() Kind { return KindTmux }

func (b *TmuxBackend) cmd(args ...string) *exec.Cmd {
	return tmux.Command(append([]string{"-L", b.socket}, args...)...)
}

type tmuxSession struct {
	backend *TmuxBackend
	id      string
	mu      sync.Mutex
	last    string
	lastAt  time.Time
}

func (b *TmuxBackend) Spawn(opts SpawnOptions) (Session, error) {
	if err := opts.defaults(); err != nil {
		return nil, err
	}
	if _, err := tmux.LookPath(); err != nil {
		return nil, fmt.Errorf("tmux backend: %w", err)
	}
	id := opts.ID
	if id == "" {
		id = fmt.Sprintf("s%d", b.seq.Add(1))
	}
	args := []string{"new-session", "-d", "-s", id,
		"-x", fmt.Sprint(opts.Cols), "-y", fmt.Sprint(opts.Rows)}
	if opts.Dir != "" {
		args = append(args, "-c", opts.Dir)
	}
	for _, kv := range scrubbedEnv(opts.Env) {
		args = append(args, "-e", kv)
	}
	// Run argv directly (no shell) so Kill/exit semantics match the PTY
	// backend; remain-on-exit keeps the pane capturable after exit.
	args = append(args, "--")
	args = append(args, opts.Argv...)
	if out, err := b.cmd(args...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("tmux new-session: %w: %s", err, strings.TrimSpace(string(out)))
	}
	_ = b.cmd("set-option", "-t", id, "remain-on-exit", "on").Run()
	_ = b.cmd("set-option", "-t", id, "history-limit", "50000").Run()
	return &tmuxSession{backend: b, id: id, lastAt: time.Now()}, nil
}

func (s *tmuxSession) ID() string { return s.id }

func (s *tmuxSession) Capture() (string, error) {
	out, err := s.backend.cmd("capture-pane", "-t", s.id, "-p", "-J", "-S", "-5000").Output()
	if err != nil {
		return "", fmt.Errorf("tmux capture-pane: %w", err)
	}
	s.mu.Lock()
	if string(out) != s.last {
		s.last, s.lastAt = string(out), time.Now()
	}
	s.mu.Unlock()
	return string(out), nil
}

func (s *tmuxSession) bracketedPaste() bool {
	out, err := s.backend.cmd("display-message", "-t", s.id, "-p", "#{alternate_on}").Output()
	_ = out
	// tmux itself tracks DECSET 2004 and paste-buffer -p honours it;
	// Send uses paste-buffer, so no manual gating is needed here.
	return err == nil
}

func (s *tmuxSession) Send(text string) error {
	// load-buffer + paste-buffer -p: tmux wraps in bracketed-paste
	// markers only when the pane application enabled DECSET 2004.
	f, err := os.CreateTemp("", "crux-sb-paste-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		return err
	}
	f.Close()
	buf := "sb-" + s.id
	if out, err := s.backend.cmd("load-buffer", "-b", buf, filepath.Clean(f.Name())).CombinedOutput(); err != nil {
		return fmt.Errorf("tmux load-buffer: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if out, err := s.backend.cmd("paste-buffer", "-b", buf, "-t", s.id, "-p", "-d").CombinedOutput(); err != nil {
		return fmt.Errorf("tmux paste-buffer: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *tmuxSession) SendKeys(keys ...string) error {
	args := append([]string{"send-keys", "-t", s.id}, keys...)
	return s.backend.cmd(args...).Run()
}

func (s *tmuxSession) Exited() bool {
	out, err := s.backend.cmd("list-panes", "-t", s.id, "-F", "#{pane_dead}").Output()
	return err != nil || strings.TrimSpace(string(out)) == "1"
}

func (s *tmuxSession) WaitIdle(ctx context.Context, idleFor time.Duration) error {
	for {
		if s.Exited() {
			return nil
		}
		if _, err := s.Capture(); err != nil {
			return err
		}
		s.mu.Lock()
		idle := time.Since(s.lastAt)
		s.mu.Unlock()
		if idle >= idleFor {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func (s *tmuxSession) Kill() error {
	_ = s.backend.cmd("kill-session", "-t", s.id).Run()
	return nil
}
