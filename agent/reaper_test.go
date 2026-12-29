package agent

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/hivecommons/crux/config"
)

func TestContainsCLIMarker(t *testing.T) {
	cases := []struct {
		cmdline string
		want    bool
	}{
		{"claude --model claude-opus-4.7 --dangerously-skip-permissions", true},
		{"node /usr/lib/node_modules/@anthropic-ai/claude-code/cli.js", true},
		{"copilot --model gpt-5 --allow-all", true},
		{"gemini --model gemini-2.5-pro", true},
		{"goose run -s", true},
		{"bob", true},
		{"/bin/bash -l", false},
		{"tmux new-session -d -s hive-scanner", false},
		{"", false},
	}
	for _, c := range cases {
		if got := containsCLIMarker(c.cmdline); got != c.want {
			t.Errorf("containsCLIMarker(%q) = %v, want %v", c.cmdline, got, c.want)
		}
	}
}

func TestEnvironHasMarker(t *testing.T) {
	// /proc environ is NUL-separated KEY=VALUE pairs.
	environ := "PATH=/usr/bin\x00HIVE_AGENT=scanner\x00HOME=/data/home\x00"
	if !environHasMarker(environ, "HIVE_AGENT=scanner") {
		t.Errorf("expected match for exact agent")
	}
	// Prefix collision guard: scanner must not match scanner-2 and vice versa.
	if environHasMarker(environ, "HIVE_AGENT=scanner-2") {
		t.Errorf("scanner-2 must not match scanner's environ")
	}
	environ2 := "HIVE_AGENT=scanner-2\x00"
	if environHasMarker(environ2, "HIVE_AGENT=scanner") {
		t.Errorf("scanner must not match scanner-2's environ (prefix collision)")
	}
	if !environHasMarker(environ2, "HIVE_AGENT=scanner-2") {
		t.Errorf("expected match for scanner-2")
	}
	if environHasMarker("", "HIVE_AGENT=scanner") {
		t.Errorf("empty environ must not match")
	}
}

const reapTargetEnv = "CRUX_TEST_REAP_TARGET"

// A re-executed test binary parks here as a process for the reaper to find.
// Package variables initialize before any init, so the child never reaches the
// agent-pane guard or TestMain. /bin/sleep would not do: darwin can withhold a
// system binary's environment.
var _ = parkAsReapTarget()

func parkAsReapTarget() bool {
	if os.Getenv(reapTargetEnv) == "" {
		return false
	}
	fmt.Println("ready")
	time.Sleep(time.Minute)
	os.Exit(0)
	return true
}

// startReapTarget runs a child whose argv names a CLI ("goose", so no real CLI
// is needed) and whose environment names agentName.
func startReapTarget(t *testing.T, agentName string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Args = []string{"goose"}
	cmd.Env = []string{"HIVE_AGENT=" + agentName, reapTargetEnv + "=1"}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("could not start target process: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
	if _, err := bufio.NewReader(stdout).ReadString('\n'); err != nil {
		t.Fatalf("target process never came up: %v", err)
	}
	return cmd
}

// TestReapAgentCLI_KillsMarkedProcess verifies, against the host's real process
// table, that reapAgentCLI kills a CLI carrying the agent's HIVE_AGENT marker
// and leaves another agent's alone.
func TestReapAgentCLI_KillsMarkedProcess(t *testing.T) {
	m := NewManager(map[string]config.AgentConfig{
		"scanner":   {Backend: "claude"},
		"scanner-2": {Backend: "claude"},
	}, discardLogger(), ProjectContext{})

	target := startReapTarget(t, "scanner")
	decoy := startReapTarget(t, "scanner-2")

	agent := m.agents["scanner"]
	reaped := m.reapAgentCLI(agent)
	if reaped < 1 {
		t.Fatalf("reapAgentCLI reaped %d, want >= 1", reaped)
	}

	// Wait reaps the SIGKILL'd child (otherwise it lingers as a zombie that
	// kill(pid,0) still reports as alive). Wait returning is itself proof the
	// process was terminated by the reaper.
	waitErr := target.Wait()
	if waitErr == nil {
		t.Errorf("target exited cleanly; expected it to be killed by the reaper")
	}
	if ws, ok := exitSignal(waitErr); ok && ws != syscall.SIGKILL {
		t.Errorf("target killed by %v, want SIGKILL", ws)
	}

	// The decoy (different agent) must still be alive — the reaper must match
	// the exact agent, never another agent sharing the dev UID.
	if !processAlive(decoy.Process.Pid) {
		t.Errorf("decoy pid %d (scanner-2) was killed; reaper matched wrong agent", decoy.Process.Pid)
	}
}

func TestParseProcArgs2(t *testing.T) {
	buf := func(argc uint32, rest string) []byte {
		return append(binary.NativeEndian.AppendUint32(nil, argc), rest...)
	}
	cases := []struct {
		name             string
		in               []byte
		cmdline, environ string
		ok               bool
	}{
		{
			name:    "padded path, argv, environment, trailing kernel strings",
			in:      buf(2, "/usr/bin/node\x00\x00\x00node\x00claude\x00A=1\x00HIVE_AGENT=scanner\x00\x00ptr_munge=\x00"),
			cmdline: "node claude", environ: "A=1\x00HIVE_AGENT=scanner", ok: true,
		},
		{
			name:    "empty argument does not end argv",
			in:      buf(3, "/x\x00claude\x00-p\x00\x00HIVE_AGENT=scanner\x00\x00"),
			cmdline: "claude -p ", environ: "HIVE_AGENT=scanner", ok: true,
		},
		{
			name:    "argument is never read as environment",
			in:      buf(2, "/x\x00claude\x00HIVE_AGENT=scanner\x00"),
			cmdline: "claude HIVE_AGENT=scanner", ok: true,
		},
		{name: "argc past the buffer", in: buf(9, "/x\x00claude\x00")},
		{name: "unterminated path", in: buf(1, "/x")},
		{name: "short", in: []byte{1, 0}},
	}
	for _, c := range cases {
		cmdline, environ, ok := parseProcArgs2(c.in)
		if cmdline != c.cmdline || environ != c.environ || ok != c.ok {
			t.Errorf("%s: parseProcArgs2 = %q, %q, %v; want %q, %q, %v",
				c.name, cmdline, environ, ok, c.cmdline, c.environ, c.ok)
		}
	}
}

// processAlive reports whether a PID exists (signal 0 probes without delivering).
func processAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

// exitSignal extracts the terminating signal from an *exec.Cmd Wait error.
func exitSignal(err error) (syscall.Signal, bool) {
	ee, ok := err.(*exec.ExitError)
	if !ok {
		return 0, false
	}
	ws, ok := ee.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() {
		return 0, false
	}
	return ws.Signal(), true
}
