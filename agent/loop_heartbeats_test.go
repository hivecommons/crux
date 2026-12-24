package agent

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/config"
)

// loopStatus finds one loop's heartbeat status, failing the test when the
// loop was never tracked.
func loopStatus(t *testing.T, m *Manager, name string) crux.BackgroundLoopStatus {
	t.Helper()
	for _, st := range m.BackgroundLoopStatuses() {
		if st.Name == name {
			return st
		}
	}
	t.Fatalf("loop %s not tracked; statuses: %+v", name, m.BackgroundLoopStatuses())
	return crux.BackgroundLoopStatus{}
}

func TestLoopHeartbeatsTrackNoteStatuses(t *testing.T) {
	var l loopHeartbeats
	base := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return base }

	l.track(loopTranscriptActivityRefresh, 10*time.Second)
	got := l.statuses()
	if len(got) != 1 || got[0].Name != loopTranscriptActivityRefresh {
		t.Fatalf("after track: %+v", got)
	}
	if got[0].Interval != 10*time.Second {
		t.Fatalf("interval = %v, want 10s", got[0].Interval)
	}
	if !got[0].LastTick.Equal(base) {
		t.Fatalf("track seeds LastTick = %v, want %v", got[0].LastTick, base)
	}

	// A completed tick advances the timestamp, not the interval.
	later := base.Add(3 * time.Second)
	l.now = func() time.Time { return later }
	l.note(loopTranscriptActivityRefresh)
	got = l.statuses()
	if !got[0].LastTick.Equal(later) || got[0].Interval != 10*time.Second {
		t.Fatalf("after note: %+v", got[0])
	}

	// Noting an untracked loop tracks it with an unknown (zero) interval
	// rather than dropping its liveness.
	l.note(loopAgentTokenRefresh)
	got = l.statuses()
	if len(got) != 2 {
		t.Fatalf("statuses: %+v", got)
	}
	if got[0].Name != loopAgentTokenRefresh || got[0].Interval != 0 || !got[0].LastTick.Equal(later) {
		t.Fatalf("untracked note: %+v", got[0])
	}
	if got[1].Name != loopTranscriptActivityRefresh {
		t.Fatalf("statuses not sorted by name: %+v", got)
	}
}

// TestRunTranscriptActivityRefreshRecordsHeartbeat covers the transcript
// loop's beat: the heartbeat advances to the clock of the last completed
// pass, so a scan that overruns its interval reads as a stale loop.
func TestRunTranscriptActivityRefreshRecordsHeartbeat(t *testing.T) {
	m, _ := transcriptRefreshTestManager(t)
	first := time.Date(2026, 10, 21, 17, 0, 0, 0, time.UTC)
	var clock atomic.Int64
	clock.Store(first.UnixNano())
	now := func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	m.loopBeats.now = now
	ticks := make(chan time.Time)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.runTranscriptActivityRefresh(ctx, ticks, now)
	}()

	// The tick send is only accepted once the initial pass has finished, so
	// the heartbeat observed below is the tick's, not the initial pass's.
	tick := first.Add(transcriptLivenessScanInterval)
	clock.Store(tick.UnixNano())
	ticks <- tick
	cancel()
	<-done

	st := loopStatus(t, m, loopTranscriptActivityRefresh)
	if st.Interval != transcriptLivenessScanInterval {
		t.Fatalf("interval = %v, want %v", st.Interval, transcriptLivenessScanInterval)
	}
	if !st.LastTick.Equal(tick) {
		t.Fatalf("LastTick = %v, want %v", st.LastTick, tick)
	}
}

// TestRunRepeatFailureMonitorRecordsHeartbeat covers the repeat-failure
// monitor's beat: each completed collection advances the heartbeat to the
// collection clock.
func TestRunRepeatFailureMonitorRecordsHeartbeat(t *testing.T) {
	m := NewManager(map[string]config.AgentConfig{}, slog.New(slog.DiscardHandler), ProjectContext{})
	base := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	var clock atomic.Int64
	clock.Store(base.UnixNano())
	m.loopBeats.now = func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	m.loopBeats.track(loopRepeatFailureMonitor, RepeatFailureCollectInterval)
	ticks := make(chan time.Time)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.RunRepeatFailureMonitor(ctx, ticks)
	}()

	// Each further tick send proves the previous pass completed.
	t1 := base.Add(RepeatFailureCollectInterval)
	clock.Store(t1.UnixNano())
	ticks <- t1
	t2 := base.Add(2 * RepeatFailureCollectInterval)
	clock.Store(t2.UnixNano())
	ticks <- t2
	cancel()
	<-done

	st := loopStatus(t, m, loopRepeatFailureMonitor)
	if st.Interval != RepeatFailureCollectInterval {
		t.Fatalf("interval = %v, want %v", st.Interval, RepeatFailureCollectInterval)
	}
	if !st.LastTick.Equal(t2) {
		t.Fatalf("LastTick = %v, want %v", st.LastTick, t2)
	}
}

// TestStartAgentTokenRefreshRecordsHeartbeat runs the real token-refresh loop
// at a test interval against an empty manager (each tick no-ops safely) and
// asserts its heartbeat lands: without the beat, the loop reads as a running
// background service with no progress signal (#260).
func TestStartAgentTokenRefreshRecordsHeartbeat(t *testing.T) {
	t.Setenv(AgentTokenRefreshIntervalEnv, "10ms")
	m := NewManager(map[string]config.AgentConfig{}, slog.New(slog.DiscardHandler), ProjectContext{})
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	m.StartAgentTokenRefresh(ctx)

	st := loopStatus(t, m, loopAgentTokenRefresh)
	if st.Interval != 10*time.Millisecond {
		t.Fatalf("interval = %v, want 10ms", st.Interval)
	}
	if st.LastTick.IsZero() || time.Since(st.LastTick) > 5*time.Second {
		t.Fatalf("LastTick = %v, want a recent completed tick", st.LastTick)
	}
}

// TestStartCopilotSessionRefreshRecordsHeartbeat runs the real Copilot
// session-refresh loop at a test interval and zero start delay against a
// manager with no copilot-backend agent (each refresh is a gated-out no-op),
// and asserts its heartbeat lands.
func TestStartCopilotSessionRefreshRecordsHeartbeat(t *testing.T) {
	t.Setenv(CopilotSessionRefreshIntervalEnv, "10ms")
	t.Setenv(CopilotSessionRefreshStartDelayEnv, "0")
	m := NewManager(map[string]config.AgentConfig{"w": {Backend: "codex"}}, slog.New(slog.DiscardHandler), ProjectContext{})
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	m.StartCopilotSessionRefresh(ctx)

	st := loopStatus(t, m, loopCopilotSessionRefresh)
	if st.Interval != 10*time.Millisecond {
		t.Fatalf("interval = %v, want 10ms", st.Interval)
	}
	if st.LastTick.IsZero() || time.Since(st.LastTick) > 5*time.Second {
		t.Fatalf("LastTick = %v, want a recent completed tick", st.LastTick)
	}
}

// TestStartCredentialWatchdogRecordsHeartbeat runs the real credential
// watchdog at test intervals against a manager whose only agent uses a
// backend with nothing to watch, and asserts its heartbeat lands. The
// session-sandbox root and shared home point at empty temp dirs so the boot
// work and per-tick session sync touch nothing live.
func TestStartCredentialWatchdogRecordsHeartbeat(t *testing.T) {
	t.Setenv(CredentialWatchdogIntervalEnv, "10ms")
	t.Setenv(ClaudeBridgeIntervalEnv, "10ms")
	t.Setenv(ClaudeSharedRefreshIntervalEnv, "10ms")
	t.Setenv(userSessionSandboxDirEnv, t.TempDir())
	oldHome := sharedAgentHome
	sharedAgentHome = t.TempDir()
	t.Cleanup(func() { sharedAgentHome = oldHome })
	m := NewManager(map[string]config.AgentConfig{"w": {Backend: "codex"}}, slog.New(slog.DiscardHandler), ProjectContext{})
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	m.StartCredentialWatchdog(ctx)

	st := loopStatus(t, m, loopCredentialWatchdog)
	if st.Interval != 10*time.Millisecond {
		t.Fatalf("interval = %v, want 10ms (the shortest of the loop's tickers)", st.Interval)
	}
	if st.LastTick.IsZero() || time.Since(st.LastTick) > 5*time.Second {
		t.Fatalf("LastTick = %v, want a recent completed tick", st.LastTick)
	}
}
