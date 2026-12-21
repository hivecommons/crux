//go:build libghostty

package sessionbackend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/creack/pty"
	"go.mitchellh.com/libghostty"
)

// LibghosttyBackend is the opt-in backend from docs/libghostty-pilot.md:
// creack/pty spawns the agent, PTY bytes feed a libghostty-vt shadow
// terminal, capture/send/wait are library calls (~0.16 MB/session
// marginal, 65 µs capture vs ~5 ms tmux CLI, measured 2026-12-18).
//
// Restart survival: unlike tmux, the PTY master dies with this process.
// The mitigation is shared-supervisor + task retry (the host re-queues
// the agent's task); a dtach-style shim is the fallback if retry is not
// enough. tmux stays the default until A/B proves the switch.
type LibghosttyBackend struct{ seq atomic.Int64 }

func NewLibghostty() (Backend, error) { return &LibghosttyBackend{}, nil }

func (b *LibghosttyBackend) Kind() Kind { return KindLibghostty }

type ghosttySession struct {
	id     string
	cmd    *exec.Cmd
	ptmx   *os.File
	term   *libghostty.Terminal
	mu     sync.Mutex
	lastAt time.Time
	exited bool
	closed bool
}

func (b *LibghosttyBackend) Spawn(opts SpawnOptions) (Session, error) {
	if err := opts.defaults(); err != nil {
		return nil, err
	}
	term, err := libghostty.NewTerminal(libghostty.WithSize(uint16(opts.Cols), uint16(opts.Rows)))
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(opts.Argv[0], opts.Argv[1:]...)
	cmd.Dir = opts.Dir
	cmd.Env = scrubbedEnv(opts.Env)
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: uint16(opts.Rows), Cols: uint16(opts.Cols)})
	if err != nil {
		term.Close()
		return nil, err
	}
	id := opts.ID
	if id == "" {
		id = fmt.Sprintf("s%d", b.seq.Add(1))
	}
	s := &ghosttySession{id: id, cmd: cmd, ptmx: ptmx, term: term, lastAt: time.Now()}
	go func() {
		buf := make([]byte, 32768)
		for {
			n, err := ptmx.Read(buf)
			if n > 0 {
				s.mu.Lock()
				if !s.closed {
					term.Write(buf[:n])
					s.lastAt = time.Now()
				}
				s.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		_ = cmd.Wait()
		s.mu.Lock()
		s.exited = true
		s.mu.Unlock()
	}()
	return s, nil
}

func (s *ghosttySession) ID() string { return s.id }

func (s *ghosttySession) Capture() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", errors.New("session closed")
	}
	f, err := libghostty.NewFormatter(s.term,
		libghostty.WithFormatterFormat(libghostty.FormatterFormatPlain),
		libghostty.WithFormatterTrim(true))
	if err != nil {
		return "", err
	}
	defer f.Close()
	return f.FormatString()
}

func (s *ghosttySession) writeInput(text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.exited {
		return errors.New("session exited or closed")
	}
	_ = s.ptmx.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := io.WriteString(s.ptmx, text)
	_ = s.ptmx.SetWriteDeadline(time.Time{})
	if err == nil {
		// Input is activity: WaitIdle must measure quiet from the write,
		// not from the last output, or it returns before the reply (echo,
		// the agent's answer) has been read back from the PTY.
		s.lastAt = time.Now()
	}
	return err
}

func (s *ghosttySession) Send(text string) error {
	s.mu.Lock()
	bracketed := false
	if !s.closed {
		on, err := s.term.Mode(libghostty.ModeBracketedPaste)
		bracketed = err == nil && on
	}
	s.mu.Unlock()
	return s.writeInput(encodePaste(text, bracketed))
}

var keyBytes = map[string]string{
	"Enter": "\r", "C-c": "\x03", "C-d": "\x04", "Escape": "\x1b",
	"Tab": "\t", "BSpace": "\x7f", "Space": " ",
	"Up": "\x1b[A", "Down": "\x1b[B", "Right": "\x1b[C", "Left": "\x1b[D",
}

func (s *ghosttySession) SendKeys(keys ...string) error {
	for _, k := range keys {
		b, ok := keyBytes[k]
		if !ok {
			return fmt.Errorf("unsupported key %q", k)
		}
		if err := s.writeInput(b); err != nil {
			return err
		}
	}
	return nil
}

func (s *ghosttySession) Exited() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exited
}

func (s *ghosttySession) WaitIdle(ctx context.Context, idleFor time.Duration) error {
	for {
		if s.Exited() {
			return nil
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
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (s *ghosttySession) Kill() error {
	if pid := s.cmd.Process.Pid; pid > 1 {
		// pty.Start makes the child a session leader: kill the group so
		// grandchildren do not orphan holding the PTY.
		if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil {
			_ = s.cmd.Process.Kill()
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for !s.Exited() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.ptmx.Close()
		s.term.Close()
	}
	s.mu.Unlock()
	return nil
}
