package agent

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/config"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// The instruments export one depth and oldest-wait point per agent (from the
// snapshot function), one wait-time point per delivered kick and one outcome
// count per settled kick, labelled by exactly agent.role (plus outcome on the
// counter) — no other attribute may leak in.
func TestQueuedKickMetricsRecordBoundedAttributes(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	snapshots := func() []queuedKickSnapshot {
		return []queuedKickSnapshot{
			{role: "scanner", depth: 2, oldestWait: 90 * time.Second},
			{role: "guide", depth: 1, oldestWait: 5 * time.Second},
		}
	}
	k := newQueuedKickMetrics(mp.Meter(spanInstrumentationName), snapshots)

	k.recordOutcome("scanner", queuedKickDelivered)
	k.recordOutcome("scanner", queuedKickWaitTimeout)
	k.recordWait("scanner", 4*time.Second)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	scanner := attribute.NewSet(attrKickRole.String("scanner"))
	guide := attribute.NewSet(attrKickRole.String("guide"))
	delivered := attribute.NewSet(attrKickRole.String("scanner"), attrKickOutcome.String(queuedKickDelivered))
	waitTimeout := attribute.NewSet(attrKickRole.String("scanner"), attrKickOutcome.String(queuedKickWaitTimeout))
	seen := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			seen[m.Name] = true
			switch data := m.Data.(type) {
			case metricdata.Gauge[int64]:
				if m.Name != queuedKickDepthMetric {
					t.Errorf("%s: unexpected gauge", m.Name)
					continue
				}
				want := map[attribute.Distinct]int64{scanner.Equivalent(): 2, guide.Equivalent(): 1}
				for _, dp := range data.DataPoints {
					if got, ok := want[dp.Attributes.Equivalent()]; !ok || dp.Value != got {
						t.Errorf("%s point %v = %d, want %d", m.Name, dp.Attributes.ToSlice(), dp.Value, got)
					}
				}
			case metricdata.Gauge[float64]:
				if m.Name != queuedKickOldestWaitMetric {
					t.Errorf("%s: unexpected gauge", m.Name)
					continue
				}
				if m.Unit != "s" {
					t.Errorf("%s unit = %q, want s", m.Name, m.Unit)
				}
				want := map[attribute.Distinct]float64{scanner.Equivalent(): 90, guide.Equivalent(): 5}
				for _, dp := range data.DataPoints {
					if got, ok := want[dp.Attributes.Equivalent()]; !ok || dp.Value != got {
						t.Errorf("%s point %v = %v, want %v", m.Name, dp.Attributes.ToSlice(), dp.Value, got)
					}
				}
			case metricdata.Histogram[float64]:
				if m.Unit != "s" {
					t.Errorf("%s unit = %q, want s", m.Name, m.Unit)
				}
				for _, dp := range data.DataPoints {
					if dp.Attributes.Equivalent() != scanner.Equivalent() || dp.Count != 1 {
						t.Errorf("%s point %v count=%d unexpected", m.Name, dp.Attributes.ToSlice(), dp.Count)
					}
				}
			case metricdata.Sum[int64]:
				want := map[attribute.Distinct]int64{delivered.Equivalent(): 1, waitTimeout.Equivalent(): 1}
				for _, dp := range data.DataPoints {
					if got, ok := want[dp.Attributes.Equivalent()]; !ok || dp.Value != got {
						t.Errorf("%s point %v = %d, want %d", m.Name, dp.Attributes.ToSlice(), dp.Value, got)
					}
				}
			default:
				t.Errorf("%s: unexpected data type %T", m.Name, m.Data)
			}
		}
	}
	for _, name := range []string{queuedKickDepthMetric, queuedKickOldestWaitMetric, queuedKickWaitMetric, queuedKickOutcomeMetric} {
		if !seen[name] {
			t.Errorf("metric %s not exported", name)
		}
	}
}

// A zero-depth snapshot observes the depth gauge but not the oldest-wait
// gauge: with nothing waiting there is no oldest kick to age.
func TestQueuedKickMetricsSkipOldestWaitWhenEmpty(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	snapshots := func() []queuedKickSnapshot {
		return []queuedKickSnapshot{{role: "scanner", depth: 0}}
	}
	_ = newQueuedKickMetrics(mp.Meter(spanInstrumentationName), snapshots)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Gauge[int64]:
				for _, dp := range data.DataPoints {
					if dp.Value != 0 {
						t.Errorf("%s point %v = %d, want 0", m.Name, dp.Attributes.ToSlice(), dp.Value)
					}
				}
			case metricdata.Gauge[float64]:
				t.Errorf("%s exported for an empty queue", m.Name)
			}
		}
	}
}

// The queue's own snapshot reports the FIFO depth and the head's wait, and a
// queue that has taken a kick is visible to the global gauges' registry.
func TestKickQueueSnapshotFeedsGaugeRegistry(t *testing.T) {
	m := newKickQueueManager(t, func(string) bool { return false }, nil)
	if _, err := m.EnqueueKick(kqTestAgent, "snap-1", "one"); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if _, err := m.EnqueueKick(kqTestAgent, "snap-2", "two"); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	var snap queuedKickSnapshot
	for _, s := range m.kickQueue.snapshot() {
		if s.role == kqTestAgent {
			snap = s
		}
	}
	if snap.depth != 2 {
		t.Fatalf("snapshot depth = %d, want 2", snap.depth)
	}
	if snap.oldestWait <= 0 {
		t.Fatalf("snapshot oldest wait = %v, want > 0", snap.oldestWait)
	}
	found := false
	for _, s := range registeredKickQueueSnapshots() {
		if s.role == kqTestAgent && s.depth == 2 && s.oldestWait > 0 {
			found = true
		}
	}
	if !found {
		t.Fatal("registered snapshots did not include the enqueued queue")
	}
}

// A kick that terminally fails on the queue writes a WARN-level line naming
// the agent and the kick, so the loss is visible without an OTLP endpoint.
func TestKickQueueLogsTerminalFailures(t *testing.T) {
	newLoggedManager := func(t *testing.T) (*Manager, *syncLogBuffer) {
		t.Helper()
		buf := &syncLogBuffer{}
		m := NewManager(map[string]config.AgentConfig{kqTestAgent: {Backend: "claude"}},
			slog.New(slog.NewTextHandler(buf, nil)), ProjectContext{})
		m.kickQueuePollInterval = kqTestPoll
		t.Cleanup(func() {
			m.kickQueue.mu.Lock()
			for name := range m.kickQueue.pending {
				m.kickQueue.pending[name] = nil
			}
			m.kickQueue.mu.Unlock()
		})
		return m, buf
	}

	t.Run("wait timeout", func(t *testing.T) {
		t.Setenv(kickQueueWaitTimeoutEnv, "1ms")
		m, buf := newLoggedManager(t)
		m.kickQueueIdleFn = func(string) bool { return false }
		id, err := m.EnqueueKick(kqTestAgent, "", "never")
		if err != nil {
			t.Fatalf("enqueue: %v", err)
		}
		waitKickPhase(t, m, id, crux.KickPhaseFailed)
		buf.waitFor(t, "level=WARN", "queued kick failed", kqTestAgent, id)
	})

	t.Run("deliver error", func(t *testing.T) {
		m, buf := newLoggedManager(t)
		m.kickQueueIdleFn = func(string) bool { return true }
		m.kickQueueDeliverFn = func(string, string) error { return errors.New("tmux exploded") }
		id, err := m.EnqueueKick(kqTestAgent, "", "broken")
		if err != nil {
			t.Fatalf("enqueue: %v", err)
		}
		st := waitKickPhase(t, m, id, crux.KickPhaseFailed)
		buf.waitFor(t, "level=WARN", "queued kick delivery failed", kqTestAgent, id, st.Error)
	})

	t.Run("turn timeout", func(t *testing.T) {
		t.Setenv(kickQueueTurnTimeoutEnv, "1m")
		m, buf := newLoggedManager(t)
		now := time.Now()
		m.kickQueue.mu.Lock()
		m.kickQueue.initLocked()
		m.kickQueue.inflight[kqTestAgent] = &queuedKick{id: "slow", agent: kqTestAgent}
		m.kickQueue.recordLocked(&crux.KickStatus{ID: "slow", Agent: kqTestAgent, Phase: crux.KickPhaseDelivered, DeliveredAt: now})
		m.kickQueue.mu.Unlock()
		if m.kickQueueAgentIdle(kqTestAgent, now.Add(2*time.Minute)) {
			t.Fatal("agent past the turn timeout reported idle")
		}
		buf.waitFor(t, "level=WARN", "turn did not end", kqTestAgent, "slow")
	})
}

// syncLogBuffer is a slog sink safe to read while the queue pump goroutine
// writes it. The pump logs after it settles a kick's status, so a test that
// saw the terminal phase must still wait for the line to land.
type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// waitFor polls until every want substring is in the log, or fails the test.
func (b *syncLogBuffer) waitFor(t *testing.T, wants ...string) {
	t.Helper()
	deadline := time.Now().Add(kqTestWait)
	for {
		log, missing := b.String(), ""
		for _, w := range wants {
			if !strings.Contains(log, w) {
				missing = w
				break
			}
		}
		if missing == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("log = %q, want it to contain %q", log, missing)
		}
		<-time.After(kqTestPoll)
	}
}
