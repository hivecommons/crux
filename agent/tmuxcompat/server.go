package tmuxcompat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hivecommons/crux/agent/sessionbackend"
)

// Server is one tmux-compatible server.
type Server struct {
	backend sessionbackend.Backend
	path    string
	now     func() time.Time
	ctx     context.Context
	cancel  context.CancelFunc
	clients sync.WaitGroup

	// mu guards everything below. It is released while a pane is written
	// to or captured, which can take long (see call.unlocked).
	mu       sync.Mutex
	ln       net.Listener
	closing  bool
	sessions map[string]*session
	nextID   int
	options  map[string]string
	env      map[string]string // the global environment
	buffers  map[string]string
	bufOrder []string // oldest first
	bufSeq   int
	bindings map[string]string // bind-key, by table and key
}

// session is one session with its single pane.
type session struct {
	name     string
	id       int
	created  time.Time
	activity time.Time
	dir      string
	command  []string // nil for the default shell
	options  map[string]string
	env      map[string]*string // nil values are removed variables
	pane     sessionbackend.Pane
	control  *sessionbackend.Control
	dead     bool // exited and kept by remain-on-exit
	cols     int  // the pane's size at spawn, for a respawn after the pane is gone
	rows     int
	view     view // for clients that attach later
	clients  []*client
	latest   *client // the client that decides the size
}

// Serve runs a server on ln until its last session ends. path is ln's
// socket path, for messages.
func Serve(ctx context.Context, ln net.Listener, path string, backend sessionbackend.Backend) error {
	s := &Server{
		backend: backend, path: path, ln: ln, now: time.Now,
		sessions: map[string]*session{}, options: map[string]string{},
		env: map[string]string{}, buffers: map[string]string{},
		bindings: map[string]string{},
	}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			s.env[k] = v
		}
	}
	s.ctx, s.cancel = context.WithCancel(ctx)
	defer s.cancel()
	stop := context.AfterFunc(ctx, s.shutdown)
	defer stop()
	for {
		conn, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			break
		}
		if err != nil {
			time.Sleep(50 * time.Millisecond) // e.g. out of descriptors
			continue
		}
		s.clients.Add(1)
		go func() {
			defer s.clients.Done()
			defer conn.Close()
			s.serve(conn)
		}()
	}
	s.clients.Wait()
	return nil
}

// shutdown ends every session and stops accepting clients.
func (s *Server) shutdown() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.sessions {
		s.destroy(sess, "[server exited]")
	}
	s.closeIfEmpty()
}

// closeIfEmpty stops a server without sessions. mu is held.
func (s *Server) closeIfEmpty() {
	if len(s.sessions) == 0 && !s.closing {
		s.closing = true
		s.ln.Close() // also unlinks the socket
	}
}

func (s *Server) serve(conn net.Conn) {
	in := bufio.NewReaderSize(conn, 64<<10)
	_ = conn.SetReadDeadline(time.Now().Add(ioTimeout))
	// Turn away a real tmux client at once instead of waiting for a line.
	if b, err := in.Peek(1); err != nil || b[0] != '{' {
		return
	}
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 0, 64<<10), maxMessage)
	if !lines.Scan() {
		return
	}
	var req request
	if json.Unmarshal(lines.Bytes(), &req) != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return // no reply: the client may start another server
	}
	c := &call{srv: s, req: req}
	err := c.run(splitArgv(req.Argv))
	r := reply{Stdout: c.out.String()}
	if err != nil {
		r.Stderr, r.Code = err.Error()+"\n", 1
	}
	var cl *client
	if err == nil && c.attach != nil {
		cl = s.attachClient(c.attach, req.TTY, c.readOnly)
		r.Attach = true
	}
	// A client starts the server just to have its command refused.
	s.closeIfEmpty()
	s.mu.Unlock()

	if writeJSON(conn, r) != nil {
		if cl != nil {
			s.detach(cl, "")
		}
		return
	}
	if cl != nil {
		s.runClient(cl, conn, lines)
	}
}

// call is the execution of one client's commands.
type call struct {
	srv      *Server
	req      request
	name     string // the running command
	out      strings.Builder
	attach   *session // attach the client to this session at the end
	readOnly bool
	target   *session // used by commands without -t, inside if-shell -t
	depth    int
}

func (c *call) printf(format string, args ...any) { fmt.Fprintf(&c.out, format, args...) }

// unlocked runs f without the server lock.
func (c *call) unlocked(f func()) {
	c.srv.mu.Unlock()
	defer c.srv.mu.Lock()
	f()
}

// run executes commands in order and stops at the first error, as tmux does.
func (c *call) run(cmds [][]string) error {
	if c.depth++; c.depth > maxDepth {
		return errors.New("too many nested commands")
	}
	defer func() { c.depth-- }()
	if len(cmds) == 0 {
		cmds = [][]string{{"new-session"}}
	}
	for _, args := range cmds {
		cmd, err := findCommand(args[0])
		if err != nil {
			return err
		}
		c.name = cmd.name
		f, err := parseFlags(cmd.name, cmd.flags, args[1:])
		if err != nil {
			return err
		}
		if err := cmd.run(c, f); err != nil {
			return err
		}
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// find resolves a target. Names match exactly: tmux would also accept a
// prefix and could reach another agent's session. mu is held.
func (s *Server) find(c *call, target string) (*session, error) {
	name := strings.TrimPrefix(target, "=")
	if id, ok := strings.CutPrefix(name, "%"); ok {
		name = "$" + id // a pane has its session's number
	}
	if !strings.HasPrefix(name, "$") {
		name, _, _ = strings.Cut(name, ":")
		if sess, ok := s.sessions[name]; ok && name != "" {
			return sess, nil
		}
		// session.pane and window.pane forms.
		name, _, _ = strings.Cut(name, ".")
	}
	if name == "" {
		if c.target != nil {
			return c.target, nil
		}
		return s.current()
	}
	if sess, ok := s.sessions[name]; ok {
		return sess, nil
	}
	for _, sess := range s.sessions {
		if name == "$"+strconv.Itoa(sess.id) {
			return sess, nil
		}
	}
	return nil, errors.New("not found")
}

// current is the session used last, for commands without a target.
func (s *Server) current() (*session, error) {
	var best *session
	for _, sess := range s.sessions {
		if best == nil || sess.activity.After(best.activity) || sess.activity.Equal(best.activity) && sess.id > best.id {
			best = sess
		}
	}
	if best == nil {
		return nil, errors.New("no current target")
	}
	return best, nil
}

func (s *Server) list() []*session {
	var all []*session
	for _, name := range sortedKeys(s.sessions) {
		all = append(all, s.sessions[name])
	}
	return all
}

// environ is the environment a new process in sess gets.
func (s *Server) environ(sess *session, dir string) []string {
	merged := map[string]string{}
	for k, v := range s.env {
		merged[k] = v
	}
	// These describe the terminal the server was started from.
	for _, k := range []string{"TMUX", "TMUX_PANE", "COLUMNS", "LINES", "TERM_PROGRAM", "TERM_PROGRAM_VERSION"} {
		delete(merged, k)
	}
	merged["TERM"], _ = s.option(sess, "default-terminal")
	merged["SHELL"] = s.shell(sess)
	merged["PWD"] = dir
	for k, v := range sess.env {
		if v == nil {
			delete(merged, k)
		} else {
			merged[k] = *v
		}
	}
	env := make([]string, 0, len(merged))
	for _, k := range sortedKeys(merged) {
		env = append(env, k+"="+merged[k])
	}
	return env
}

// spawn starts sess's command and makes it the session's pane. mu is held.
func (s *Server) spawn(sess *session, cols, rows int) error {
	dir := sess.dir
	for _, d := range []string{dir, s.env["HOME"], "/"} {
		if info, err := os.Stat(d); err == nil && info.IsDir() {
			dir = d
			break
		}
	}
	shell := s.shell(sess)
	argv := sess.command
	if len(argv) == 0 {
		if cmd, _ := s.option(sess, "default-command"); cmd != "" {
			argv = []string{cmd}
		}
	}
	switch len(argv) {
	case 0:
		argv = []string{shell, "-l"} // tmux starts login shells
	case 1:
		argv = []string{shell, "-c", argv[0]}
	}
	limit, _ := s.option(sess, "history-limit")
	lines, err := strconv.Atoi(limit)
	if err != nil || lines < 1 {
		lines = 2000
	}
	started, err := s.backend.Spawn(sessionbackend.SpawnOptions{
		ID: sess.name, Argv: argv, Dir: dir, Env: s.environ(sess, dir), ExactEnv: true,
		Cols: cols, Rows: rows, ScrollbackLines: lines,
		NoAlternateScreen: !s.enabled(sess, "alternate-screen"),
		OnClipboard:       func(text string) { go s.copied(sess, text) },
	})
	if err != nil {
		return err
	}
	pane, ok := started.(sessionbackend.Pane)
	if !ok {
		_ = started.Kill()
		return fmt.Errorf("the %s backend cannot host panes", s.backend.Kind())
	}
	sess.pane, sess.dead = pane, false
	sess.cols, sess.rows = cols, rows
	// Best effort: this is how pluk's own commands find the session. The
	// run directory may belong to another uid, or the name may be taken.
	if control, err := sessionbackend.ServeControl(pane, s.backend.Kind(), sessionbackend.PlukRunDir()); err == nil {
		sess.control = control
	}
	go s.waitExit(sess, pane)
	sess.wakeClients()
	return nil
}

func (s *Server) waitExit(sess *session, pane sessionbackend.Pane) {
	<-pane.Done()
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess.pane != pane || s.sessions[sess.name] != sess {
		return // respawned or killed
	}
	if s.enabled(sess, "remain-on-exit") {
		sess.dead = true
		sess.wakeClients()
		return
	}
	s.destroy(sess, "[exited]")
	s.closeIfEmpty()
}

// drop ends the session's pane. mu is held.
func (sess *session) drop() {
	if sess.control != nil {
		_ = sess.control.Stop()
		sess.control = nil
	}
	_ = sess.pane.Hangup()
}

// destroy removes sess and ends its clients. mu is held.
func (s *Server) destroy(sess *session, message string) {
	delete(s.sessions, sess.name)
	for _, cl := range slices.Clone(sess.clients) {
		s.remove(cl, message)
	}
	sess.drop()
}

// vars resolves format variables for a session, seen by a client. Either
// may be nil. mu is held.
func (s *Server) vars(sess *session, cl *client) lookup {
	var state *sessionbackend.PaneState
	pane := func() sessionbackend.PaneState {
		if state == nil {
			st, _ := sess.pane.State()
			state = &st
		}
		return *state
	}
	unix := func(t time.Time) (string, bool) { return strconv.FormatInt(t.Unix(), 10), true }
	num := func(n int) (string, bool) { return strconv.Itoa(n), true }
	return func(name string) (string, bool) {
		if cl != nil {
			switch name {
			case "client_name", "client_tty":
				return cl.name, true
			case "client_pid":
				return num(cl.pid)
			case "client_readonly":
				return boolean(cl.readOnly), true
			case "client_created":
				return unix(cl.created)
			case "client_activity":
				return unix(cl.activity)
			case "client_width":
				return num(cl.cols)
			case "client_height":
				return num(cl.rows)
			case "client_termname":
				return cl.term, true
			case "client_session":
				return sess.name, true
			}
		}
		switch name {
		case "pid":
			return num(os.Getpid())
		case "socket_path":
			return s.path, true
		case "version":
			return version, true
		case "host", "host_short":
			host, _ := os.Hostname()
			if name == "host_short" {
				host, _, _ = strings.Cut(host, ".")
			}
			return host, true
		}
		if sess != nil {
			switch name {
			case "session_name":
				return sess.name, true
			case "session_id":
				return "$" + strconv.Itoa(sess.id), true
			case "session_created":
				return unix(sess.created)
			case "session_activity":
				return unix(sess.activity)
			case "session_attached":
				return num(len(sess.clients))
			case "session_windows", "window_panes", "window_active", "pane_active":
				return "1", true
			case "window_index", "pane_index":
				return "0", true
			case "window_id":
				return "@" + strconv.Itoa(sess.id), true
			case "pane_id":
				return "%" + strconv.Itoa(sess.id), true
			case "window_flags":
				return "*", true
			case "window_name", "pane_title", "pane_current_command":
				return sess.title(), true
			case "pane_pid":
				return num(sess.pane.PID())
			case "pane_dead":
				return boolean(sess.dead), true
			case "pane_dead_status":
				if !sess.dead {
					return "", true
				}
				return num(sess.pane.ExitStatus())
			case "pane_pipe":
				return boolean(sess.pane.Piped()), true
			case "pane_start_path", "session_path":
				return sess.dir, true
			case "pane_current_path":
				if dir, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(sess.pane.PID()), "cwd")); err == nil {
					return dir, true
				}
				return sess.dir, true
			case "window_activity":
				return unix(pane().Changed)
			case "pane_width", "window_width":
				return num(pane().Cols)
			case "pane_height", "window_height":
				return num(pane().Rows)
			case "history_size":
				return num(pane().History)
			case "cursor_x":
				return num(pane().CursorX)
			case "cursor_y":
				return num(pane().CursorY)
			case "alternate_on":
				return boolean(pane().AltScreen), true
			case "mouse_any_flag":
				return boolean(pane().Mouse), true
			case "pane_in_mode":
				return boolean(sess.viewOf(cl).active), true
			case "scroll_position":
				if v := sess.viewOf(cl); v.active {
					return num(v.back)
				}
				return "", true
			case "pane_mode":
				if sess.viewOf(cl).active {
					return "copy-mode", true
				}
				return "", true
			case "history_limit":
				return s.option(sess, "history-limit")
			}
		}
		v, ok := s.option(sess, name)
		if ok && isFlag(name) {
			return boolean(v == "on"), true
		}
		return v, ok
	}
}

// title names the session's program.
func (sess *session) title() string {
	if name := processName(sess.pane.PID()); name != "" {
		return name
	}
	if len(sess.command) > 0 {
		word, _, _ := strings.Cut(sess.command[0], " ")
		return filepath.Base(word)
	}
	return "shell"
}

func (sess *session) viewOf(cl *client) *view {
	if cl != nil {
		return &cl.view
	}
	return &sess.view
}
