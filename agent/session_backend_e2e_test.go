package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux/agent/tmux"
	"github.com/hivecommons/crux/config"
	"github.com/hivecommons/crux/internal/testutil"
)

// TestManagerOnLibghostty launches an agent, kicks it, loses its session
// server and stops it, all on libghostty. It needs a crux-tmux built with
// -tags libghostty on PATH; CI's libghostty job provides one.
func TestManagerOnLibghostty(t *testing.T) {
	if _, err := exec.LookPath(tmux.LibghosttyBinary); err != nil {
		t.Skip("crux-tmux is not on PATH")
	}
	t.Setenv(tmux.BackendEnv, "libghostty")
	// Enough of Claude's screen for the Manager to take it for ready.
	bin := t.TempDir()
	stub := "#!/bin/sh\ntrap '' INT # the Manager clears the prompt with C-c\nwhile :; do printf 'Claude Code\\n❯ '; IFS= read -r line || exit; echo \"got $line\"; done\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Cleanup(func() { _ = tmux.Command("-L", "crux-e2e", "kill-server").Run() })
	m := NewManager(map[string]config.AgentConfig{"e2e": {Backend: "claude", Enabled: true}}, discardLogger(), ProjectContext{})
	m.mu.Lock()
	agent := m.agents["e2e"]
	agent.tmuxSocket = "crux-e2e" // apart from the servers other tests share
	m.mu.Unlock()
	version := func() string {
		out, _ := m.tmuxCmd(agent, "display-message", "-p", "-t", agent.tmuxSession, "#{pid} #{version}").Output()
		return strings.TrimSpace(string(out))
	}
	pid := ""
	launch := func(start func(context.Context, string) error) {
		t.Helper()
		if err := start(context.Background(), "e2e"); err != nil {
			t.Fatalf("launching: %v", err)
		}
		v := version()
		p, name, _ := strings.Cut(v, " ")
		if !strings.HasPrefix(name, "crux") || p == pid {
			t.Fatalf("session runs on %q (server before: %s)", v, pid)
		}
		pid = p
	}
	kick := func(text string) {
		t.Helper()
		if err := m.SendKick("e2e", text); err != nil {
			t.Fatalf("SendKick: %v", err)
		}
		var log string
		testutil.EventuallyEveryFunc(t, 10*time.Second, 50*time.Millisecond, func() bool {
			log, _ = m.CaptureFullLog("e2e")
			return strings.Contains(log, "got "+text)
		}, func() string { return "the kick " + text + " never reached the CLI; pane:\n" + log })
	}
	launch(m.Start)
	kick("first kick")

	// The kill must lose the server the session is on NOW. A server that
	// dies on its own inside the launch–kick window (crux#296) is already
	// tolerated below, but the kick hides the death: SendKick's crash
	// recovery reads the pane through the dead server, finds it bare, and
	// restarts the agent on a NEW server, so the kick lands there while pid
	// still names the corpse — run 52538852018. The kill would then "lose"
	// a server the session had already left, and the assert below would
	// fail a session for outliving a server it was never on. Re-reading
	// the pid after the kick keeps the kill on the session's current
	// server; an empty answer (the session is gone and nothing recreated
	// it) keeps the launch-time pid and the tolerated-loss path below.
	if v := version(); v != "" {
		if p, _, _ := strings.Cut(v, " "); p != "" && p != pid {
			t.Logf("session moved to server %s (launch server %s exited on its own); killing the current one", p, pid)
			pid = p
		}
	}

	// The kill is setup, not the assertion: it only means to LOSE the
	// server, and the line below is what the Manager must survive. A server
	// that exited on its own a moment earlier — one CI run has seen it,
	// hivecommons/crux#296 — already is that loss, so an already-gone pid
	// (signal 0 fails) is tolerated. A kill that fails while the server
	// still stands stays fatal, and a wrongly tolerated one cannot pass
	// either: a live session trips the assert below by definition.
	if err := exec.Command("kill", "-9", pid).Run(); err != nil {
		if exec.Command("kill", "-0", pid).Run() == nil {
			t.Fatalf("killing server %q: %v", pid, err)
		}
		t.Logf("server %q had already exited on its own; treating it as lost", pid)
	}
	testutil.Eventually(t, 10*time.Second, func() bool {
		exists, err := m.tmuxSessionExistsForAgent(agent)
		return err == nil && !exists
	}, "the session outlived its server")
	launch(m.Restart)
	kick("second kick")

	if err := m.Stop("e2e"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}
