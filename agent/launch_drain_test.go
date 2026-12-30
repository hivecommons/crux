package agent

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux/config"
)

// These tests pin the launch-goroutine drain cleanupAgent relies on (#557):
// every launch goroutine is registered with the agent's launch WaitGroup, and
// deliverStartupKick unwinds its readiness waits when the launch context is
// cancelled — so teardown waits on their ACTUAL return instead of sleeping
// past a poll interval. Without that, cleanupAgent's old unconditional 5s
// sleep cost the agent lane 51 tests × 5s ≈ 255s per OS.

// TestWaitLaunchDrain_WaitsForTrackedGoroutines pins both halves of the
// drain's contract: it must NOT report completion while a tracked goroutine
// is still running (a bare `go` that bypasses trackLaunchGoroutine would make
// this fail by draining instantly), and it must report completion once every
// tracked goroutine has returned.
func TestWaitLaunchDrain_WaitsForTrackedGoroutines(t *testing.T) {
	a := &AgentProcess{Name: "drn-wg"}
	release := make(chan struct{})
	started := make(chan struct{})
	a.trackLaunchGoroutine(func() {
		close(started)
		<-release
	})
	<-started

	if a.waitLaunchDrain(50 * time.Millisecond) {
		t.Fatal("waitLaunchDrain reported a drain while a tracked goroutine was still blocked")
	}

	close(release)
	if !a.waitLaunchDrain(2 * time.Second) {
		t.Fatal("waitLaunchDrain did not report the drain after the tracked goroutine unblocked")
	}
}

// TestWaitLaunchDrain_EmptyAndFinishedAgents covers the two fast paths: an
// agent that never launched (nothing tracked) and one whose tracked
// goroutine already returned both drain at once.
func TestWaitLaunchDrain_EmptyAndFinishedAgents(t *testing.T) {
	a := &AgentProcess{Name: "drn-wg-done"}
	if !a.waitLaunchDrain(2 * time.Second) {
		t.Fatal("waitLaunchDrain timed out with no tracked goroutines")
	}
	a.trackLaunchGoroutine(func() {})
	if !a.waitLaunchDrain(2 * time.Second) {
		t.Fatal("waitLaunchDrain timed out after a tracked goroutine that already returned")
	}
}

// TestDeliverStartupKick_CancelledContextDropsFast pins the cancellation half
// of #557: a startup kick whose launch context is already cancelled must
// unwind at its first readiness gate — not poll a dead session until
// cliReadyTimeout — and drop on the expected-restart path: Info log, in-flight
// flag cleared, no kick failure recorded against the next launch.
func TestDeliverStartupKick_CancelledContextDropsFast(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	m := NewManager(map[string]config.AgentConfig{"drn-cancel": {Backend: "claude"}}, logger, ProjectContext{})
	m.mu.Lock()
	agent := m.agents["drn-cancel"]
	agent.State = StateRunning
	agent.launchGen = 4
	agent.startupKickInFlight = true
	agent.startupKickGen = 4
	m.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	m.deliverStartupKick(ctx, agent, "bootstrap prompt", 4)
	elapsed := time.Since(start)

	// The abort predicate is consulted before the first poll tick, so this
	// returns in microseconds; anything close to the (test-shrunk) 5s
	// cliReadyTimeout means the wait ignored the cancellation.
	if elapsed > time.Second {
		t.Fatalf("deliverStartupKick on a cancelled launch context took %s; the readiness wait did not observe the cancellation", elapsed)
	}
	m.mu.RLock()
	inFlight := agent.startupKickInFlight
	failures := agent.ConsecutiveKickFailures
	lastKick := agent.LastKick
	m.mu.RUnlock()
	if inFlight {
		t.Error("cancelled startup kick left startupKickInFlight set")
	}
	if failures != 0 {
		t.Errorf("cancelled startup kick recorded %d kick failures; a cancelled launch must not charge the next one", failures)
	}
	if lastKick != nil {
		t.Error("cancelled startup kick delivered a kick")
	}
	out := buf.String()
	if !strings.Contains(out, "agent restarted or stopped while waiting") {
		t.Errorf("cancelled drop was not logged: %q", out)
	}
	if strings.Contains(out, "level=WARN") {
		t.Errorf("cancelled drop must not log at WARN (self-reported): %q", out)
	}
}

// TestStart_LaunchGoroutinesDrainAfterCancel drives a REAL launch (tmux +
// stubs) and pins the end-to-end drain cleanupAgent performs: right after
// Start the tracked launch goroutines are alive (the drain must not complete),
// and after the launch context is cancelled and the session killed they all
// return well inside the drain bound — including deliverStartupKick, which
// with a never-ready CLI (plain cat, no pane marker) would otherwise keep
// polling the dead session until cliReadyTimeout.
func TestStart_LaunchGoroutinesDrainAfterCancel(t *testing.T) {
	if !tmuxAvailable() {
		t.Skip("tmux not available")
	}
	t.Setenv("HIVE_WORK_DIR", t.TempDir())
	m := NewManager(map[string]config.AgentConfig{
		"drain1": {Backend: "claude", LaunchCmd: "cat"},
	}, discardLogger(), ProjectContext{})
	t.Cleanup(func() { cleanupAgent(t, m, "drain1") })

	m.MarkStartupLaunchQueued([]string{"drain1"})
	if err := m.Start(context.Background(), "drain1"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	m.mu.RLock()
	agent := m.agents["drain1"]
	session := agent.tmuxSession
	m.mu.RUnlock()

	// Before cancellation the launch goroutines (pane poller, trust watcher,
	// startup-kick delivery against a never-ready pane) are alive and
	// tracked: the drain must not report completion. If a spawn site
	// bypassed trackLaunchGoroutine this flips to true and the drain in
	// cleanupAgent would be lying about teardown.
	if agent.waitLaunchDrain(250 * time.Millisecond) {
		t.Fatal("launch goroutines were not registered with the launch drain")
	}

	// cleanupAgent's teardown sequence: retire the launch generation, then
	// kill the session it was driving.
	m.mu.Lock()
	if agent.cancel != nil {
		agent.cancel()
	}
	m.mu.Unlock()
	_ = m.tmuxCmd(agent, "kill-session", "-t", session).Run()

	if !agent.waitLaunchDrain(cleanupAgentDrainTimeout) {
		t.Fatal("launch goroutines did not drain within the cleanup bound after cancellation")
	}
}
