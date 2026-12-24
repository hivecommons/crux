package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hivecommons/crux/agent/tmux"
	"github.com/hivecommons/crux/config"
	"github.com/hivecommons/crux/internal/testutil"
)

// TestManagerCrashOnLibghostty files the Manager-level crash row of the
// restart-survival gate in docs/tmux-vs-libghostty-ab.md (#209, #216):
// with the libghostty backend and sessions under load, kill -9 the
// Manager, restart it, and check that the sessions survived, the
// restarted Manager reached them (each session was found again, nothing
// was spawned twice) and no process was orphaned.
//
// The Manager cannot kill -9 itself, so each Manager generation runs in a
// child process — the pattern TestABDriver in agent/sessionbackend uses
// at the seam level — and the generations hand over through JSON files in
// a directory the parent passes down. Like TestManagerOnLibghostty it
// needs a crux-tmux built with -tags libghostty on PATH; CI's libghostty
// job provides one and runs it.
//
// Both generations and the parent must address the same crux-tmux server,
// whose socket lives under TMUX_TMPDIR. The agent-pane guard gives every
// process its own private TMUX_TMPDIR, so the parent hands its own down
// (crashRowTmuxEnv) and each driver points itself at it for the duration
// of the test; t.Setenv restores the child's private directory before the
// guard's exit probe runs, and the shared directory is itself private to
// this test run, so no run ever reaches a caller's or a live server.
func TestManagerCrashOnLibghostty(t *testing.T) {
	if _, err := exec.LookPath(tmux.LibghosttyBinary); err != nil {
		t.Skip("crux-tmux is not on PATH")
	}
	t.Setenv(tmux.BackendEnv, "libghostty")
	dir := t.TempDir()
	socket := fmt.Sprintf("crux-crash-%d", os.Getpid())
	// The stub CLI stamps every reply with a random id minted at startup, so
	// the replies prove process identity across the crash: generation 2's
	// kick answered by the same id means the very process generation 1 kicked
	// is still the one running. (A kick counter would be brittle — the kick
	// machinery sends C-c and fresh-prompt Enters the stub reads as lines.)
	// The stub lives under dir so both generations find it through
	// crashRowBinEnv.
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	stub := "#!/bin/sh\ntrap '' INT # the Manager clears the prompt with C-c\nid=\"p$$-$(date +%s)\"\nwhile :; do printf 'Claude Code\\n❯ '; IFS= read -r line || exit; echo \"got id=$id $line\"; done\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tmux.Command("-L", socket, "kill-server").Run() })

	sessions := func() []string {
		t.Helper()
		out, err := tmux.Command("-L", socket, "list-sessions").Output()
		if err != nil {
			t.Fatalf("list-sessions: %v", err)
		}
		var names []string
		for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if name, _, ok := strings.Cut(l, ":"); ok {
				names = append(names, name)
			}
		}
		return names
	}
	wantSessions := func(stage string) {
		t.Helper()
		want := make([]string, len(crashRowAgents))
		for i, name := range crashRowAgents {
			want[i] = "hive-" + name
		}
		if got := sessions(); !slices.Equal(got, want) {
			t.Fatalf("%s: sessions = %v, want exactly %v", stage, got, want)
		}
	}

	// Generation 1: the Manager that dies.
	child1, out1 := crashRowChild(t, dir, socket, "1")
	before := crashRowWaitState(t, filepath.Join(dir, "state-1.json"), out1)
	wantSessions("after generation 1 reported ready")
	if err := child1.Process.Kill(); err != nil {
		t.Fatalf("kill -9 the Manager: %v", err)
	}
	_ = child1.Wait()

	// The sessions survived the Manager's death and none was orphaned:
	// every pane pid is still alive and the server still lists exactly the
	// sessions it had.
	wantSessions("after kill -9 the Manager")
	for name, pid := range before.Sessions {
		if !crashRowAlive(pid) {
			t.Fatalf("session %s (pane pid %d) died with the Manager", name, pid)
		}
	}

	// Generation 2: the restarted Manager.
	child2, out2 := crashRowChild(t, dir, socket, "2")
	after := crashRowWaitState(t, filepath.Join(dir, "state-2.json"), out2)
	if err := child2.Wait(); err != nil {
		t.Fatalf("generation 2 failed: %v\n%s", err, out2.String())
	}
	wantSessions("after the restarted Manager")

	// The restarted Manager reached each session: same pane pids (nothing
	// was spawned twice), the server pid survived both generations, the
	// skip-launch path adopted every pane, and no restart was recorded.
	if after.ServerPid != before.ServerPid {
		t.Fatalf("server pid changed across the Manager restart: %d then %d", before.ServerPid, after.ServerPid)
	}
	for name, pid := range before.Sessions {
		if after.Sessions[name] != pid {
			t.Fatalf("agent %s respawned: pane pid %d in generation 1, %d in generation 2", name, pid, after.Sessions[name])
		}
		if after.Ids[name] != before.Ids[name] {
			t.Fatalf("agent %s's kick was answered by a different CLI process: id %q in generation 1, %q in generation 2", name, before.Ids[name], after.Ids[name])
		}
		if after.Restarts[name] != 0 {
			t.Fatalf("agent %s recorded restart_count %d; the surviving session must be adopted, not restarted", name, after.Restarts[name])
		}
		if !after.Reused[name] {
			t.Fatalf("agent %s was relaunched into its surviving pane instead of adopted", name)
		}
	}

	// No process was orphaned: with every session killed, the server — the
	// process the dead Manager left holding them — exits on its own, and
	// the panes it held follow it down. A pane's death is asynchronous:
	// kill-session's SIGHUP (sessionbackend's Hangup) and the pty the dying
	// server closes both reach the pane through signal delivery, nothing
	// the parent observes, so the last-killed session's pane can still be
	// mid-exit when the server's death is already visible — on a loaded
	// runner that window is the whole race. Poll for the panes like for the
	// server instead of checking once: orphaned means it never died, not
	// that it had not died yet.
	for _, name := range crashRowAgents {
		if err := tmux.Command("-L", socket, "kill-session", "-t", "hive-"+name).Run(); err != nil {
			t.Fatalf("kill-session %s: %v", name, err)
		}
	}
	testutil.Eventually(t, 15*time.Second, func() bool { return !crashRowAlive(after.ServerPid) },
		"the crux-tmux server outlived its last session")
	testutil.EventuallyEveryFunc(t, 15*time.Second, 50*time.Millisecond, func() bool {
		for _, pid := range before.Sessions {
			if crashRowAlive(pid) {
				return false
			}
		}
		return true
	}, func() string {
		for name, pid := range before.Sessions {
			if crashRowAlive(pid) {
				return fmt.Sprintf("pane pid %d of agent %s outlived its session", pid, name)
			}
		}
		return "every pane died with its session"
	})
	t.Logf("Manager crash row: %d sessions survived kill -9 of the Manager (server pid %d), were adopted by the restarted Manager without a respawn, and left nothing behind",
		len(before.Sessions), before.ServerPid)
}

// crashRowAgents are the agents both Manager generations run. Three is
// enough to prove per-session recovery without slowing the lane.
var crashRowAgents = []string{"crash-row-a", "crash-row-b", "crash-row-c"}

const (
	crashRowDirEnv    = "CRUX_CRASH_ROW_DIR"
	crashRowGenEnv    = "CRUX_CRASH_ROW_GEN"
	crashRowSocketEnv = "CRUX_CRASH_ROW_SOCKET"
	crashRowBinEnv    = "CRUX_CRASH_ROW_BIN"  // the id-stamping stub claude's directory
	crashRowTmuxEnv   = "CRUX_CRASH_ROW_TMUX" // the TMUX_TMPDIR both generations share

	crashRowStateFile = "state-%s.json"
)

// crashRowState is what one Manager generation reports to the parent test.
type crashRowState struct {
	Gen       string            `json:"gen"`
	Sessions  map[string]int    `json:"sessions"`   // agent -> pane pid
	ServerPid int               `json:"server_pid"` // the crux-tmux server
	Ids       map[string]string `json:"ids"`        // agent -> the id the stub's kick reply carried
	Restarts  map[string]int    `json:"restarts"`   // agent -> RestartCount
	Reused    map[string]bool   `json:"reused"`     // agent -> adopted via the skip-launch path
}

// crashRowChild starts one Manager generation (a driver child process) and
// returns its captured output for failure reporting.
func crashRowChild(t *testing.T, dir, socket, gen string) (*exec.Cmd, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	cmd := exec.Command(os.Args[0], "-test.run=^TestManagerCrashRowDriver$", "-test.timeout=10m", "-test.v=true")
	cmd.Env = append(os.Environ(),
		crashRowDirEnv+"="+dir,
		crashRowGenEnv+"="+gen,
		crashRowSocketEnv+"="+socket,
		crashRowBinEnv+"="+filepath.Join(dir, "bin"),
		crashRowTmuxEnv+"="+os.Getenv("TMUX_TMPDIR"))
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return cmd, &out
}

// crashRowWaitState waits for a generation's state file and decodes it,
// naming the child's output when it never appears.
func crashRowWaitState(t *testing.T, path string, out *bytes.Buffer) crashRowState {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for {
		if data, err := os.ReadFile(path); err == nil {
			var st crashRowState
			if json.Unmarshal(data, &st) == nil {
				return st
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("generation never wrote %s; child output:\n%s", path, out.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// crashRowAlive is false for a zombie too: a dead pane's pid can linger
// without a reaping init.
func crashRowAlive(pid int) bool {
	if pid <= 0 || syscall.Kill(pid, 0) != nil {
		return false
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	return err != nil || !strings.Contains(string(stat), ") Z ")
}

// TestManagerCrashRowDriver is TestManagerCrashOnLibghostty's child
// process, not a test. One generation of the Manager under test runs here:
// it starts the agents, kicks them (generation 1) or adopts the surviving
// sessions and kicks them again (generation 2), writes its state file, and
// blocks until the parent kills it (generation 1) or exits (generation 2).
func TestManagerCrashRowDriver(t *testing.T) {
	dir := os.Getenv(crashRowDirEnv)
	if dir == "" {
		t.Skip("helper process for the Manager crash row test")
	}
	gen := os.Getenv(crashRowGenEnv)
	socket := os.Getenv(crashRowSocketEnv)

	// Point this generation at the parent's private TMUX_TMPDIR (see the
	// parent's comment) and give the launch a stub PATH and a scratch HOME,
	// so the id-stamping stub wins over TestMain's and no launch path reads
	// or writes the host's real ~/.claude. t.Setenv restores each of them —
	// TMUX_TMPDIR to this child's own private dir — before the guard's exit
	// probe runs.
	t.Setenv("TMUX_TMPDIR", os.Getenv(crashRowTmuxEnv))
	t.Setenv("PATH", os.Getenv(crashRowBinEnv)+":"+os.Getenv("PATH"))
	home := filepath.Join(dir, "home-"+gen)
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)

	agents := make(map[string]config.AgentConfig, len(crashRowAgents))
	for _, name := range crashRowAgents {
		agents[name] = config.AgentConfig{Backend: "claude", Enabled: true}
	}
	logBuf := &crashRowLog{path: filepath.Join(dir, "manager-"+gen+".log")}
	m := NewManager(agents, slog.New(slog.NewTextHandler(logBuf, nil)), ProjectContext{})
	m.mu.Lock()
	for _, name := range crashRowAgents {
		m.agents[name].tmuxSocket = socket // apart from the servers other tests share
	}
	m.mu.Unlock()

	serverPid := func() int {
		t.Helper()
		m.mu.RLock()
		agent := m.agents[crashRowAgents[0]]
		m.mu.RUnlock()
		out, err := m.tmuxCmd(agent, "display-message", "-p", "#{pid}").Output()
		if err != nil {
			t.Fatalf("server pid: %v", err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil {
			t.Fatalf("server pid: %q", string(out))
		}
		return pid
	}
	panePid := func(name string) int {
		t.Helper()
		m.mu.RLock()
		agent := m.agents[name]
		m.mu.RUnlock()
		out, err := m.tmuxCmd(agent, "display-message", "-p", "-t", agent.tmuxSession, "#{pane_pid}").Output()
		if err != nil {
			t.Fatalf("pane pid of %s: %v", name, err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil {
			t.Fatalf("pane pid of %s: %q", name, string(out))
		}
		return pid
	}
	// kick delivers the kick and returns the id the stub's reply carried:
	// the reply line reads "got id=<pid>-<timestamp> <text>", and the id is
	// the process-identity proof the parent compares across generations.
	kick := func(name, text string) string {
		t.Helper()
		if err := m.SendKick(name, text); err != nil {
			t.Fatalf("SendKick %s: %v", name, err)
		}
		re := regexp.MustCompile(`got id=(\S+) ` + regexp.QuoteMeta(text))
		var pane, id string
		testutil.EventuallyEveryFunc(t, 30*time.Second, 50*time.Millisecond, func() bool {
			pane, _ = m.CaptureFullLog(name)
			if match := re.FindStringSubmatch(pane); match != nil {
				id = match[1]
				return true
			}
			return false
		}, func() string { return "the kick " + text + " never reached the CLI; pane:\n" + pane })
		return id
	}

	st := crashRowState{
		Gen:      gen,
		Sessions: map[string]int{},
		Ids:      map[string]string{},
		Restarts: map[string]int{},
		Reused:   map[string]bool{},
	}
	for _, name := range crashRowAgents {
		if err := m.Start(context.Background(), name); err != nil {
			t.Fatalf("starting %s: %v", name, err)
		}
	}
	for _, name := range crashRowAgents {
		st.Ids[name] = kick(name, gen+"-kick")
	}
	for _, name := range crashRowAgents {
		st.Sessions[name] = panePid(name)
	}
	st.ServerPid = serverPid()
	m.mu.RLock()
	for _, name := range crashRowAgents {
		st.Restarts[name] = m.agents[name].RestartCount
	}
	m.mu.RUnlock()
	// "CLI already running in tmux pane, skipping launch" is logged per
	// agent; a per-line match keeps one agent's line from covering another.
	for _, line := range strings.Split(logBuf.String(), "\n") {
		if !strings.Contains(line, "skipping launch") {
			continue
		}
		for _, name := range crashRowAgents {
			if strings.Contains(line, "name="+name) {
				st.Reused[name] = true
			}
		}
	}
	data, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf(crashRowStateFile, gen)), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if gen == "1" {
		for { // the parent kills this process with SIGKILL
			time.Sleep(time.Hour)
		}
	}
}

// crashRowLog is the driver's slog sink: a mutex-guarded buffer (slog
// serializes its own writes, the driver's end-of-run read does not) that
// also tees to a file, so a failed generation leaves its Manager log
// behind for the parent's failure report.
type crashRowLog struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	path string
}

func (l *crashRowLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		_, _ = f.Write(p)
		_ = f.Close()
	}
	return l.buf.Write(p)
}

func (l *crashRowLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}
