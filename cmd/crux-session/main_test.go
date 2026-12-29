package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hivecommons/crux/agent/sessionbackend"
)

// TestMain lets the test binary stand in for crux-session, so --detach
// re-executes something real.
func TestMain(m *testing.M) {
	if os.Getenv("CRUX_SESSION_TEST_MAIN") != "" {
		main()
	}
	os.Exit(m.Run())
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "crux-host-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func hostCmd(args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "CRUX_SESSION_TEST_MAIN=1", "HOST_TEST_VAR=from-the-user", "TMUX=stale")
	return cmd
}

func ask(dir, name, request string) (reply map[string]any, err error) {
	conn, err := net.Dial("unix", sessionbackend.ControlSocketPath(dir, name))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	fmt.Fprintln(conn, request)
	return reply, json.NewDecoder(conn).Decode(&reply)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// backend is libghostty when this binary has it, else tmux: the host's own
// behaviour is the same.
func backend() string {
	if _, err := sessionbackend.NewLibghostty(); err != nil {
		return "tmux"
	}
	return "libghostty"
}

func TestDetachedHostOutlivesItsStarter(t *testing.T) {
	dir, work := shortDir(t), t.TempDir()
	args := []string{"--name", "bg", "--detach", "--dir", work, "--run-dir", dir, "--backend", backend(), "--",
		"sh", "-c", `echo "pwd:$PWD var:$HOST_TEST_VAR tmux:[$TMUX_STALE]"; read -r x; echo bye`, "--detach"}
	cmd := hostCmd(args...)
	// In a process group of its own that is killed once the starter returns,
	// like a closing terminal would.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("detach: %v: %s", err, out)
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	// Up already when --detach returns.
	if r, err := ask(dir, "bg", `{"op":"info"}`); err != nil || r["ok"] != true {
		t.Fatalf("info = %v, %v", r, err)
	}
	waitFor(t, "the session's output", func() bool {
		r, _ := ask(dir, "bg", `{"op":"capture","scrollback":true}`)
		text, _ := r["text"].(string)
		return strings.Contains(text, filepath.Base(work)) && strings.Contains(text, "var:from-the-user")
	})
	if out, err := hostCmd(args...).CombinedOutput(); err == nil || !strings.Contains(string(out), "already exists") {
		t.Fatalf("a duplicate name = %v: %s", err, out)
	}
	if _, err := ask(dir, "bg", `{"op":"keys","keys":["Enter"]}`); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the host to leave with its session", func() bool {
		_, err := os.Lstat(sessionbackend.ControlSocketPath(dir, "bg"))
		return os.IsNotExist(err)
	})
}

func TestHostStopsOnSignal(t *testing.T) {
	// The level raised so the host's lifecycle records reach stderr (crux#441).
	t.Setenv("CRUX_LOG_LEVEL", "info")
	dir := shortDir(t)
	var buf bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	code := make(chan int, 1)
	go func() {
		code <- run(ctx, []string{"--name=fg", "--run-dir=" + dir, "--backend=" + backend(), "--", "sleep", "60"}, &buf)
	}()
	waitFor(t, "the session", func() bool { _, err := ask(dir, "fg", `{"op":"info"}`); return err == nil })
	cancel()
	if got := <-code; got != 0 {
		t.Fatalf("exit code %d, stderr %q", got, buf.String())
	}
	if !strings.Contains(buf.String(), "session host stopping") {
		t.Errorf("no record of the host stopping on signal: %q", buf.String())
	}
}

func TestHostErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{nil, 1, "--name is required"},
		{[]string{"--nope"}, 2, "not defined"},
		{[]string{"--name=x", "--backend=screen"}, 1, "screen"},
		{[]string{"--name=a/b", "--backend=" + backend(), "--", "sleep", "9"}, 1, "unsafe session name"},
	} {
		var stderr bytes.Buffer
		if got := run(context.Background(), append(tc.args, "--run-dir="+shortDir(t))[:len(tc.args)], &stderr); got != tc.code || !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("run(%v) = %d, %q; want %d, %q", tc.args, got, stderr.String(), tc.code, tc.want)
		}
	}
	// A detached start reports the host's failure instead of losing it.
	out, err := hostCmd("--name=x", "--detach", "--run-dir="+shortDir(t), "--backend=screen").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "screen") {
		t.Errorf("failed detach = %v: %s", err, out)
	}
}

// TestRunReportsUnusableTelemetry: a telemetry configuration Init refuses
// (crux exports OTLP over http/protobuf only) is reported on stderr and
// costs the telemetry alone — the session still runs and exits 0, the same
// contract the crux binary's run() keeps (cmd/crux/main.go).
func TestRunReportsUnusableTelemetry(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://collector.local:4318")
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "grpc")
	dir := shortDir(t)
	var buf bytes.Buffer
	code := make(chan int, 1)
	go func() {
		code <- run(context.Background(),
			[]string{"--name=tel", "--run-dir=" + dir, "--backend=" + backend(), "--", "true"}, &buf)
	}()
	select {
	case got := <-code:
		if got != 0 {
			t.Fatalf("exit code %d, stderr %q", got, buf.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the host did not return with its session")
	}
	if !strings.Contains(buf.String(), "crux-session: telemetry disabled:") {
		t.Errorf("the unusable telemetry went unreported: %q", buf.String())
	}
}

func TestUserEnv(t *testing.T) {
	got := userEnv([]string{"A=1", "TERM=dumb", "TMUX=x", "TMUX_PANE=%1", "COLUMNS=9", "API_KEY=k"})
	if !slices.Equal(got, []string{"A=1", "API_KEY=k"}) {
		t.Fatalf("userEnv = %v", got)
	}
}
