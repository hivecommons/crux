package sessionbackend

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// scriptedSession is a Session with an attach of its own, so the socket's
// side of attach is tested in builds without libghostty too.
type scriptedSession struct {
	mu     sync.Mutex
	calls  []string
	exited bool
}

func (s *scriptedSession) note(format string, args ...any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, fmt.Sprintf(format, args...))
	return nil
}

func (s *scriptedSession) seen() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.calls, " ")
}

func (s *scriptedSession) ID() string                                    { return "scripted" }
func (s *scriptedSession) Capture() (string, error)                      { return "history", nil }
func (s *scriptedSession) Screen() (string, error)                       { return "screen", nil }
func (s *scriptedSession) Send(text string) error                        { return s.note("send:%s", text) }
func (s *scriptedSession) Type(text string) error                        { return s.note("type:%s", text) }
func (s *scriptedSession) SendKeys(keys ...string) error                 { return s.note("keys:%v", keys) }
func (s *scriptedSession) Pipe(command string) error                     { return s.note("pipe:%s", command) }
func (s *scriptedSession) Piped() bool                                   { return false }
func (s *scriptedSession) WaitIdle(context.Context, time.Duration) error { return nil }
func (s *scriptedSession) Exited() bool                                  { return s.exited }
func (s *scriptedSession) Kill() error                                   { return nil }
func (s *scriptedSession) Resize(cols, rows int) error {
	if err := checkSize(cols, rows); err != nil {
		return err
	}
	return s.note("resize:%dx%d", cols, rows)
}

func (s *scriptedSession) Attach(ctx context.Context, w io.Writer) error {
	if _, err := io.WriteString(w, "PAINT"); err != nil {
		return err
	}
	<-ctx.Done()
	return s.note("detached")
}

func serve(t *testing.T, s Session) string {
	t.Helper()
	dir := shortDir(t)
	c, err := ServeControl(s, KindLibghostty, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return dir
}

func dialAttach(t *testing.T, dir, id string) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.Dial("unix", ControlSocketPath(dir, id))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	fmt.Fprintln(conn, `{"op":"attach","cols":90,"rows":30}`)
	r := bufio.NewReader(conn)
	line, err := r.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var reply controlReply
	if err := json.Unmarshal(line, &reply); err != nil || !reply.OK {
		t.Fatalf("attach reply %s: %v", line, err)
	}
	return conn, r
}

func TestControlAttachProtocol(t *testing.T) {
	s := &scriptedSession{}
	dir := serve(t, s)
	conn, r := dialAttach(t, dir, s.ID())
	paint := make([]byte, 5)
	if _, err := io.ReadFull(r, paint); err != nil || string(paint) != "PAINT" {
		t.Fatalf("after the reply: %q, %v; want the screen", paint, err)
	}
	fmt.Fprintln(conn, `{"op":"type","text":"a"}`)
	fmt.Fprintln(conn, `{"op":"resize","cols":100,"rows":40}`)
	eventually(t, "requests in order", func() bool { return s.seen() == "resize:90x30 type:a resize:100x40" })
	conn.Close()
	eventually(t, "a closed client to detach", func() bool { return strings.HasSuffix(s.seen(), "detached") })

	bad, badReader := dialAttach(t, dir, s.ID())
	fmt.Fprintln(bad, "not json")
	if _, err := io.ReadAll(badReader); err != nil {
		t.Fatalf("a client that breaks the protocol should be hung up on: %v", err)
	}
}

func TestControlCloseDropsAttachedClients(t *testing.T) {
	s := &scriptedSession{}
	dir := shortDir(t)
	c, err := ServeControl(s, KindLibghostty, dir)
	if err != nil {
		t.Fatal(err)
	}
	_, r := dialAttach(t, dir, s.ID())
	// The screen follows the reply, so a Close before it arrives may drop it.
	paint := make([]byte, 5)
	if _, err := io.ReadFull(r, paint); err != nil || string(paint) != "PAINT" {
		t.Fatalf("after the reply: %q, %v; want the screen", paint, err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if rest, err := io.ReadAll(r); err != nil || len(rest) != 0 {
		t.Fatalf("client got %q, %v; want EOF", rest, err)
	}
	if _, err := os.Lstat(ControlSocketPath(dir, s.ID())); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket left behind: %v", err)
	}
}

func TestControlAttachRefusals(t *testing.T) {
	dir := serve(t, &scriptedSession{})
	if r := call(t, dir, "scripted", `{"op":"attach","cols":1000000,"rows":2}`); r.OK {
		t.Fatalf("absurd size accepted: %+v", r)
	}
	if r := call(t, serve(t, &scriptedSession{exited: true}), "scripted", `{"op":"attach"}`); r.Error != "session exited" {
		t.Fatalf("attach to an ended session = %+v", r)
	}
	if r := call(t, dir, "scripted", "{"); !strings.HasPrefix(r.Error, "bad request") {
		t.Fatalf("broken JSON = %+v", r)
	}
	if r := call(t, dir, "scripted", `{"op":"capture","scrollback":true}`); r.Text != "history" {
		t.Fatalf("scrollback capture = %+v", r)
	}
}

func TestControlSocketDirMustBePrivate(t *testing.T) {
	dir := shortDir(t)
	if err := os.WriteFile(filepath.Join(dir, "sessions"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ServeControl(&scriptedSession{}, KindLibghostty, dir); err == nil {
		t.Fatal("served under a path that is not a directory")
	}
	linked := shortDir(t)
	if err := os.Symlink(t.TempDir(), filepath.Join(linked, "sessions")); err != nil {
		t.Fatal(err)
	}
	if _, err := ServeControl(&scriptedSession{}, KindLibghostty, linked); err == nil {
		t.Fatal("served through a symlinked sessions directory")
	}
	if _, err := ServeControl(&scriptedSession{}, KindLibghostty, filepath.Join(shortDir(t), strings.Repeat("x", 120))); err == nil {
		t.Fatal("a path too long for a socket should fail")
	}
}

// The ancestor half of the sessions dir's privacy (crux#724): a run dir this
// user owns but others can rearrange — writable without the sticky bit — can
// have its sessions dir renamed away and a fake socket planted, so serving
// under it fails. The sticky bit that pins entries to their owners is what
// the tmpdir run-dir fallback sits under, so it must keep working.
func TestControlSocketRunDirMustNotBeWritableByOthers(t *testing.T) {
	s := &scriptedSession{}
	dir := shortDir(t)
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := ServeControl(s, KindLibghostty, dir); err == nil {
		t.Fatal("served under a run dir writable by others")
	}
	if err := os.Chmod(dir, os.ModeSticky|0o777); err != nil {
		t.Fatal(err)
	}
	c, err := ServeControl(s, KindLibghostty, dir)
	if err != nil {
		t.Fatalf("serving under a sticky run dir: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}

// trustedAncestors walks the whole path above a dir (crux#724): a missing
// directory or a regular file on the walk is not trusted, and the system
// temp dir's own layout — a private dir under a root-owned sticky / — is.
func TestTrustedAncestors(t *testing.T) {
	base := shortDir(t)
	if err := trustedAncestors(filepath.Join(base, "missing")); err == nil {
		t.Error("a missing directory was trusted")
	}
	file := filepath.Join(base, "not-a-dir")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := trustedAncestors(file); err == nil {
		t.Error("a regular file was trusted as a directory")
	}
	if err := trustedAncestors(base); err != nil {
		t.Errorf("a private dir under the system temp dir was not trusted: %v", err)
	}
}

// The resolved-target half of the ancestor walk (crux#725): statting each
// lexical level follows exactly one symlink hop, so a run dir symlinked out
// of a sticky temp dir into territory someone else rearranges — the attack
// of the review, with an other-writable directory standing in for the
// attacker's — passed while the hop landed on a leaf this user owns. The
// walk now follows the link: the chain it resolves to is held to the same
// rule, and the link's own owner is who can retarget it.
func TestControlSocketRunDirSymlinkedIntoUntrustedTerritory(t *testing.T) {
	s := &scriptedSession{}
	att := shortDir(t)
	if err := os.Chmod(att, 0o777); err != nil { // no sticky bit: anyone can rearrange it
		t.Fatal(err)
	}
	nest := filepath.Join(att, "nest")
	if err := os.Mkdir(nest, 0o700); err != nil {
		t.Fatal(err)
	}
	run := filepath.Join(shortDir(t), "run")
	if err := os.Symlink(nest, run); err != nil {
		t.Fatal(err)
	}
	if _, err := ServeControl(s, KindLibghostty, run); err == nil {
		t.Fatal("served under a run dir symlinked into a directory others can rearrange")
	}
}

// A symlink on the run dir's path is not refused outright — systems
// legitimately symlink the temp dir (macOS /tmp) — when the link belongs to
// this user and the chain it resolves to passes the same walk (crux#725).
func TestControlSocketSymlinkedRunDirServes(t *testing.T) {
	s := &scriptedSession{}
	run := filepath.Join(shortDir(t), "run")
	if err := os.Symlink(shortDir(t), run); err != nil {
		t.Fatal(err)
	}
	c, err := ServeControl(s, KindLibghostty, run)
	if err != nil {
		t.Fatalf("serving under a run dir symlinked into this user's own territory: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}

// trustedAncestors follows a symlink level to what it resolves to
// (crux#725): a dangling link and a link to a directory sitting in
// untrusted territory are refused, a link to a private dir of this user's
// is not.
func TestTrustedAncestorsFollowsSymlinkLevels(t *testing.T) {
	base := shortDir(t)
	dangling := filepath.Join(base, "dangling")
	if err := os.Symlink(filepath.Join(base, "gone"), dangling); err != nil {
		t.Fatal(err)
	}
	if err := trustedAncestors(dangling); err == nil {
		t.Error("a dangling symlink was trusted")
	}
	att := shortDir(t)
	if err := os.Chmod(att, 0o777); err != nil {
		t.Fatal(err)
	}
	intoAtt := filepath.Join(att, "nest")
	if err := os.Mkdir(intoAtt, 0o700); err != nil {
		t.Fatal(err)
	}
	badLink := filepath.Join(base, "bad")
	if err := os.Symlink(intoAtt, badLink); err != nil {
		t.Fatal(err)
	}
	if err := trustedAncestors(badLink); err == nil {
		t.Error("a symlink into a directory others can rearrange was trusted")
	}
	goodLink := filepath.Join(base, "good")
	if err := os.Symlink(shortDir(t), goodLink); err != nil {
		t.Fatal(err)
	}
	if err := trustedAncestors(goodLink); err != nil {
		t.Errorf("a symlink into this user's own territory was not trusted: %v", err)
	}
}

// The intermediate-hop half of the symlink walk (crux#725 review): resolving
// a link with EvalSymlinks collapsed nested links and walked only the final
// target's own ancestors, so a chain routed through a hop that sits in a
// world-writable directory without the sticky bit — where anyone can
// rearrange entries and so retarget where the run dir resolves — passed
// while both the first link and the final target were this user's. The walk
// now resolves one hop at a time, so the directory holding the hop is
// checked like any other level. A hop under the sticky bit — the tmpdir
// fallback's own layout — keeps passing, as do a relative link target and a
// loop of links, which fails rather than recursing forever.
func TestTrustedAncestorsFollowsIntermediateHops(t *testing.T) {
	base := shortDir(t)
	att := shortDir(t)
	if err := os.Chmod(att, 0o777); err != nil { // no sticky bit: anyone can rearrange it
		t.Fatal(err)
	}
	home := shortDir(t) // this user's own territory, trusted on its own
	via := filepath.Join(att, "hop")
	if err := os.Symlink(home, via); err != nil {
		t.Fatal(err)
	}
	through := filepath.Join(base, "through")
	if err := os.Symlink(via, through); err != nil {
		t.Fatal(err)
	}
	if err := trustedAncestors(through); err == nil {
		t.Error("a symlink chain through a directory others can rearrange was trusted")
	}
	sticky := shortDir(t)
	if err := os.Chmod(sticky, os.ModeSticky|0o777); err != nil {
		t.Fatal(err)
	}
	pinned := filepath.Join(sticky, "hop")
	if err := os.Symlink(home, pinned); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(pinned, filepath.Join(base, "pinned")); err != nil {
		t.Fatal(err)
	}
	if err := trustedAncestors(filepath.Join(base, "pinned")); err != nil {
		t.Errorf("a symlink chain through a sticky directory was not trusted: %v", err)
	}
	if err := os.Mkdir(filepath.Join(base, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	rel := filepath.Join(base, "rel")
	if err := os.Symlink("sub", rel); err != nil {
		t.Fatal(err)
	}
	if err := trustedAncestors(rel); err != nil {
		t.Errorf("a relative link target was not trusted: %v", err)
	}
	loop := filepath.Join(base, "loop")
	if err := os.Symlink("loop2", loop); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("loop", filepath.Join(base, "loop2")); err != nil {
		t.Fatal(err)
	}
	if err := trustedAncestors(loop); err == nil {
		t.Error("a symlink loop was trusted")
	}
}

// The serving side of the intermediate-hop rule (crux#725 review): the run
// dir is a link this user owns, but it resolves through a second link that
// sits in a world-writable directory without the sticky bit, landing on a
// directory this user owns — the attack the EvalSymlinks walk could not
// see, since only the final target's ancestors were examined.
func TestControlSocketRunDirSymlinkedThroughUntrustedHop(t *testing.T) {
	s := &scriptedSession{}
	att := shortDir(t)
	if err := os.Chmod(att, 0o777); err != nil { // no sticky bit: anyone can rearrange it
		t.Fatal(err)
	}
	home := shortDir(t) // passes the walk on its own
	via := filepath.Join(att, "hop")
	if err := os.Symlink(home, via); err != nil {
		t.Fatal(err)
	}
	run := filepath.Join(shortDir(t), "run")
	if err := os.Symlink(via, run); err != nil {
		t.Fatal(err)
	}
	if _, err := ServeControl(s, KindLibghostty, run); err == nil {
		t.Fatal("served under a run dir symlinked through a directory others can rearrange")
	}
}

func TestSpawnControlledKillsTheSessionItCannotServe(t *testing.T) {
	b := NewTmux()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	dir := shortDir(t)
	opts := SpawnOptions{ID: "taken", Argv: []string{"cat"}}
	first, err := SpawnControlled(NewTmux(), opts, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Kill()
	if _, err := SpawnControlled(b, opts, dir); err == nil {
		t.Fatal("two live sessions share a control socket")
	}
}

func TestOutputPipe(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	p, err := startPipe("cat > "+quote(out), scrubbedEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !p.open() {
		t.Fatal("a running pipe reads as closed")
	}
	p.write([]byte("one "))
	p.write([]byte("two"))
	p.close()
	p.waitFlushed(5 * time.Second)
	p.write([]byte("late"))
	eventually(t, "queued output to arrive", func() bool { return readFile(out) == "one two" })
	if p.open() {
		t.Fatal("a closed pipe reads as open")
	}

	quits, err := startPipe("exec true", scrubbedEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "a command that quit to be noticed", func() bool { return !quits.open() })
	quits.waitFlushed(5 * time.Second)

	stuck, err := startPipe("exec sleep 1", scrubbedEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	stuck.write(make([]byte, 1<<20))
	start := time.Now()
	stuck.waitFlushed(50 * time.Millisecond)
	if time.Since(start) > 900*time.Millisecond {
		t.Fatal("waitFlushed ignored its timeout")
	}
	eventually(t, "a write to a command that never read to end", func() bool { return !stuck.open() })
}
