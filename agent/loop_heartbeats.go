package agent

import (
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hivecommons/crux"
)

// Background loop names for heartbeat tracking. They are the crux.Background
// method names, so the liveness report joins Health's Background list by name.
const (
	loopAgentTokenRefresh         = "StartAgentTokenRefresh"
	loopCredentialWatchdog        = "StartCredentialWatchdog" // #nosec G101 -- background loop name, not a credential
	loopCopilotSessionRefresh     = "StartCopilotSessionRefresh"
	loopTranscriptActivityRefresh = "StartTranscriptActivityRefresh"
	loopRepeatFailureMonitor      = "StartRepeatFailureMonitor"
)

// loopHeartbeats records each Background loop's liveness: one timestamp per
// loop, seeded when the loop starts and advanced each time a tick completes
// (#260). Before this, Health listed the loops from a static boot-time list,
// so a loop wedged mid-tick kept reading as a running background service
// while agent liveness reads went stale and credentials quietly expired.
//
// Own mutex, never m.mu: the loops tick on their own goroutines and must not
// contend with agent state. The zero value is ready.
type loopHeartbeats struct {
	mu    sync.Mutex
	now   func() time.Time
	loops map[string]*loopHeartbeat
}

// loopHeartbeat is one loop's tracked state. last is atomic so a reader never
// needs the map lock per loop, but all map access goes through loopHeartbeats.
type loopHeartbeat struct {
	last     atomic.Int64 // unix nanoseconds of the last recorded progress; 0 = never
	interval time.Duration
}

// track records that loop name started, expected to tick every interval. It
// seeds the progress timestamp, so a loop that wedges in boot-time work or
// before its first tick goes stale measured from its start.
func (l *loopHeartbeats) track(name string, interval time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.loops[name]
	if h == nil {
		h = &loopHeartbeat{}
		if l.loops == nil {
			l.loops = map[string]*loopHeartbeat{}
		}
		l.loops[name] = h
	}
	h.interval = interval
	h.last.Store(l.clock().UnixNano())
}

// note records that loop name completed a tick. A loop noted without a prior
// track is tracked with a zero (unknown) interval rather than dropped, so a
// driver that forgot to track still surfaces its liveness timestamps.
func (l *loopHeartbeats) note(name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.loops[name]
	if h == nil {
		h = &loopHeartbeat{}
		if l.loops == nil {
			l.loops = map[string]*loopHeartbeat{}
		}
		l.loops[name] = h
	}
	h.last.Store(l.clock().UnixNano())
}

// statuses snapshots the tracked loops, sorted by name.
func (l *loopHeartbeats) statuses() []crux.BackgroundLoopStatus {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]crux.BackgroundLoopStatus, 0, len(l.loops))
	for name, h := range l.loops {
		st := crux.BackgroundLoopStatus{Name: name, Interval: h.interval}
		if n := h.last.Load(); n != 0 {
			st.LastTick = time.Unix(0, n)
		}
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// clock resolves the heartbeat clock; tests replace it for determinism.
func (l *loopHeartbeats) clock() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

// BackgroundLoopStatuses implements crux.BackgroundLoopReporter: each
// Background loop this manager has started, with when it last recorded
// progress and the interval it ticks at.
func (m *Manager) BackgroundLoopStatuses() []crux.BackgroundLoopStatus {
	return m.loopBeats.statuses()
}
