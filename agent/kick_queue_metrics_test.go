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

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/hivecommons/crux"
)

func newKickQueueMetricsMeter(t *testing.T) (*sdkmetric.MeterProvider, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	return mp, reader
}

func collectMetrics(t *testing.T, reader *sdkmetric.ManualReader) metricdata.ResourceMetrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	return rm
}

// The counter and histogram export one point per kick, labelled by exactly
// agent.role plus the fixed reason enum (counter) or agent.role alone
// (histogram) — no other attribute may leak in. With nothing waiting, the
// gauges stay empty.
func TestKickQueueMetricsRecordBoundedAttributes(t *testing.T) {
	mp, reader := newKickQueueMetricsMeter(t)
	k := newKickQueueMetrics(mp.Meter(spanInstrumentationName), func() []kickQueueSnapshot { return nil })

	k.recordOutcome("scanner", kickQueueReasonDelivered)
	k.recordOutcome(kickRoleUnknown, kickQueueReasonQueueFull)
	k.recordWait("scanner", 3*time.Second)

	rm := collectMetrics(t, reader)
	okSet := attribute.NewSet(attrKickRole.String("scanner"), attrKickOutcome.String(kickQueueReasonDelivered))
	fullSet := attribute.NewSet(attrKickRole.String(kickRoleUnknown), attrKickOutcome.String(kickQueueReasonQueueFull))
	waitSet := attribute.NewSet(attrKickRole.String("scanner"))
	want := map[attribute.Distinct]bool{
		okSet.Equivalent():   true,
		fullSet.Equivalent(): true,
	}
	seen := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			seen[m.Name] = true
			switch data := m.Data.(type) {
			case metricdata.Histogram[float64]:
				if m.Name != kickQueueWaitMetric {
					continue
				}
				if m.Unit != "s" {
					t.Errorf("%s unit = %q, want s", m.Name, m.Unit)
				}
				for _, dp := range data.DataPoints {
					if dp.Attributes.Equivalent() != waitSet.Equivalent() || dp.Count != 1 {
						t.Errorf("%s point %v count=%d unexpected", m.Name, dp.Attributes.ToSlice(), dp.Count)
					}
				}
			case metricdata.Sum[int64]:
				if m.Name != kickQueueOutcomeMetric {
					continue
				}
				for _, dp := range data.DataPoints {
					if !want[dp.Attributes.Equivalent()] || dp.Value != 1 {
						t.Errorf("%s point %v value=%d unexpected", m.Name, dp.Attributes.ToSlice(), dp.Value)
					}
				}
			case metricdata.Gauge[float64]:
				if len(data.DataPoints) != 0 {
					t.Errorf("%s reported %d points with nothing waiting", m.Name, len(data.DataPoints))
				}
			default:
				t.Errorf("%s: unexpected data type %T", m.Name, m.Data)
			}
		}
	}
	for _, name := range []string{kickQueueWaitMetric, kickQueueOutcomeMetric} {
		if !seen[name] {
			t.Errorf("metric %s not exported", name)
		}
	}
}

// The depth and oldest-wait gauges observe one point per waiting agent,
// labelled by exactly agent.role; an agent whose oldest age is unknown
// reports depth but not age.
func TestKickQueueMetricsGaugesObserveSnapshots(t *testing.T) {
	mp, reader := newKickQueueMetricsMeter(t)
	snaps := []kickQueueSnapshot{
		{role: "scanner", depth: 2, oldestWait: 90 * time.Second},
		{role: "guide", depth: 1},
	}
	_ = newKickQueueMetrics(mp.Meter(spanInstrumentationName), func() []kickQueueSnapshot { return snaps })

	rm := collectMetrics(t, reader)
	depth, oldest := map[string]float64{}, map[string]float64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			data, ok := m.Data.(metricdata.Gauge[float64])
			if !ok {
				continue
			}
			for _, dp := range data.DataPoints {
				role, ok := dp.Attributes.Value(attrKickRole)
				if !ok || len(dp.Attributes.ToSlice()) != 1 {
					t.Errorf("%s point %v: want exactly one agent.role attribute", m.Name, dp.Attributes.ToSlice())
					continue
				}
				switch m.Name {
				case kickQueueDepthMetric:
					depth[role.AsString()] = dp.Value
				case kickQueueOldestMetric:
					oldest[role.AsString()] = dp.Value
				default:
					t.Errorf("unexpected gauge %s", m.Name)
				}
			}
		}
	}
	if depth["scanner"] != 2 || depth["guide"] != 1 {
		t.Errorf("depth points = %v, want scanner=2 guide=1", depth)
	}
	if oldest["scanner"] != 90 {
		t.Errorf("oldest-wait point for scanner = %v, want 90", oldest["scanner"])
	}
	if _, ok := oldest["guide"]; ok {
		t.Errorf("oldest-wait reported for guide with no known age: %v", oldest)
	}
}

// appendSnapshots reports one snapshot per agent with kicks waiting, with the
// depth and the age of the oldest waiting kick.
func TestKickQueueAppendSnapshots(t *testing.T) {
	var q kickQueue
	q.initLocked()
	now := time.Now()
	q.mu.Lock()
	q.pending["scanner"] = []*queuedKick{{id: "k1"}, {id: "k2"}}
	q.pending["drained"] = nil
	q.statuses["k1"] = &crux.KickStatus{ID: "k1", Phase: crux.KickPhaseQueued, QueuedAt: now.Add(-90 * time.Second)}
	q.mu.Unlock()

	got := q.appendSnapshots(nil, now)
	if len(got) != 1 {
		t.Fatalf("snapshots = %+v, want one for scanner only", got)
	}
	s := got[0]
	if s.role != "scanner" || s.depth != 2 {
		t.Fatalf("snapshot = %+v, want scanner with depth 2", s)
	}
	if s.oldestWait < 89*time.Second || s.oldestWait > 91*time.Second {
		t.Fatalf("oldest wait = %s, want ~90s", s.oldestWait)
	}
}

// A queue that ran initLocked joins the registry the global gauges read, so
// its waiting kicks show up in the registry-wide snapshot walk.
func TestKickQueueRegistrySnapshots(t *testing.T) {
	var q kickQueue
	q.initLocked()
	now := time.Now()
	q.mu.Lock()
	q.pending["registry-probe"] = []*queuedKick{{id: "k1"}}
	q.statuses["k1"] = &crux.KickStatus{ID: "k1", Phase: crux.KickPhaseQueued, QueuedAt: now.Add(-30 * time.Second)}
	q.mu.Unlock()

	found := false
	for _, s := range kickQueueRegistrySnapshots() {
		if s.role != "registry-probe" {
			continue
		}
		found = s.depth == 1 && s.oldestWait >= 29*time.Second && s.oldestWait <= 31*time.Second
	}
	if !found {
		t.Fatal("registered queue's snapshot not observed by the gauge walk")
	}
}

// capturingLogger returns a logger whose output the test can read back.
func capturingLogger() (*slog.Logger, func() string) {
	l := &lockedWriter{mu: &sync.Mutex{}, w: &bytes.Buffer{}}
	return slog.New(slog.NewTextHandler(l, nil)), func() string {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.w.String()
	}
}

// waitForLog polls until logged() contains every want, since the pump
// goroutine writes its warn line just after the status turns terminal.
func waitForLog(t *testing.T, logged func() string, want ...string) {
	t.Helper()
	deadline := time.Now().Add(kqTestWait)
	for time.Now().Before(deadline) {
		msg := logged()
		all := true
		for _, w := range want {
			all = all && strings.Contains(msg, w)
		}
		if all {
			return
		}
		<-time.After(kqTestPoll)
	}
	t.Fatalf("log = %q, want all of %v", logged(), want)
}

// Every terminal failure of a queued kick leaves a warn line naming the
// agent and the kick, so loss is visible without an OTLP endpoint
// (hivecommons/crux#241).
func TestKickQueue_FailuresAreLogged(t *testing.T) {
	t.Run("wait timeout", func(t *testing.T) {
		t.Setenv(kickQueueWaitTimeoutEnv, "1ms")
		logger, logged := capturingLogger()
		m := newKickQueueManagerWithLogger(t, logger, func(string) bool { return false }, nil)
		id, err := m.EnqueueKick(kqTestAgent, "waiter", "never")
		if err != nil {
			t.Fatalf("enqueue: %v", err)
		}
		waitKickPhase(t, m, id, crux.KickPhaseFailed)
		waitForLog(t, logged, "did not become idle", "waiter")
	})

	t.Run("delivery error", func(t *testing.T) {
		logger, logged := capturingLogger()
		m := newKickQueueManagerWithLogger(t, logger, func(string) bool { return true },
			func(_, _ string) error { return errors.New("tmux exploded") })
		id, err := m.EnqueueKick(kqTestAgent, "broken", "x")
		if err != nil {
			t.Fatalf("enqueue: %v", err)
		}
		waitKickPhase(t, m, id, crux.KickPhaseFailed)
		waitForLog(t, logged, "delivery error", "tmux exploded", "broken")
	})

	t.Run("turn timeout", func(t *testing.T) {
		t.Setenv(kickQueueTurnTimeoutEnv, "1m")
		// No idle override: the turn-timeout branch runs inside the real
		// idleness check, before the agent state is consulted.
		logger, logged := capturingLogger()
		m := newKickQueueManagerWithLogger(t, logger, nil, nil)
		now := time.Now()
		m.kickQueue.mu.Lock()
		m.kickQueue.initLocked()
		m.kickQueue.inflight[kqTestAgent] = &queuedKick{id: "slow", agent: kqTestAgent}
		m.kickQueue.recordLocked(&crux.KickStatus{ID: "slow", Agent: kqTestAgent, Phase: crux.KickPhaseDelivered, DeliveredAt: now})
		m.kickQueue.mu.Unlock()
		m.kickQueueAgentIdle(kqTestAgent, now.Add(2*time.Minute))
		waitForLog(t, logged, "turn did not end", "slow")
	})

	t.Run("queue full", func(t *testing.T) {
		t.Setenv(kickQueueSizeEnv, "1")
		logger, logged := capturingLogger()
		m := newKickQueueManagerWithLogger(t, logger, func(string) bool { return false }, nil)
		if _, err := m.EnqueueKick(kqTestAgent, "", "one"); err != nil {
			t.Fatalf("first enqueue: %v", err)
		}
		if _, err := m.EnqueueKick(kqTestAgent, "extra", "two"); !errors.Is(err, crux.ErrKickQueueFull) {
			t.Fatalf("second enqueue err = %v, want ErrKickQueueFull", err)
		}
		waitForLog(t, logged, "queue is full", kqTestAgent)
	})
}

// The queued-kick instruments must be created before the queue mutex is
// taken. The OTel SDK runs the gauge callbacks under its pipeline mutex,
// those callbacks take q.mu, and creating an instrument takes the same
// pipeline mutex (hivecommons/crux#241).
func TestKickQueueLockForEnqueueCreatesInstrumentsBeforeLocking(t *testing.T) {
	var q kickQueue
	lockFree := false
	q.lockForEnqueue(func() {
		if q.mu.TryLock() {
			lockFree = true
			q.mu.Unlock()
		}
	})
	initialised := q.pending != nil
	q.mu.Unlock()
	if !lockFree {
		t.Fatal("instruments were created while the kick queue mutex was held")
	}
	if !initialised {
		t.Fatal("lockForEnqueue did not initialise the queue")
	}
}
