package watchdog

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// useWatchdogTestMetrics swaps the package's metric global for a
// ManualReader-backed provider, the way the sandbox run metrics are tested.
func useWatchdogTestMetrics(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	m := newWatchdogMetrics(mp.Meter(instrumentationName))
	prev := globalWatchdogMetrics
	globalWatchdogMetrics = func() watchdogMetrics { return m }
	t.Cleanup(func() {
		globalWatchdogMetrics = prev
		_ = mp.Shutdown(context.Background())
	})
	return reader
}

// collectWatchdogCounts returns the exported sum points of one instrument,
// keyed by attribute set. An instrument that never recorded exports nothing,
// so an empty map means "no events", not "missing instrument" — the tests
// below fatal on that separately when they expect a point.
func collectWatchdogCounts(t *testing.T, reader *sdkmetric.ManualReader, name string) map[attribute.Distinct]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	got := map[attribute.Distinct]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s: unexpected data type %T", m.Name, m.Data)
			}
			for _, dp := range sum.DataPoints {
				got[dp.Attributes.Equivalent()] += dp.Value
			}
		}
	}
	return got
}

// restartCountFor returns the recorded count for one restart outcome.
func restartCountFor(t *testing.T, reader *sdkmetric.ManualReader, outcome string) int64 {
	t.Helper()
	want := attribute.NewSet(attrRestartOutcome.String(outcome))
	return collectWatchdogCounts(t, reader, watchdogRestartsMetric)[want.Equivalent()]
}

// The instruments export one count per event, labelled by exactly the bounded
// enums — outcome on restarts, from/to on transitions, nothing on
// escalations. No other attribute may leak in, and no other metric may exist.
func TestWatchdogMetricsRecordBoundedAttributes(t *testing.T) {
	reader := useWatchdogTestMetrics(t)

	recordRestartOutcome(restartOutcomeCompleted)
	recordRestartOutcome(restartOutcomeFailed)
	recordRestartOutcome(restartOutcomeWedgedTimeout)
	recordCrashLoopEscalation()
	recordLivenessTransition(ClassReady, ClassNoSession)

	completed := attribute.NewSet(attrRestartOutcome.String(restartOutcomeCompleted))
	failed := attribute.NewSet(attrRestartOutcome.String(restartOutcomeFailed))
	wedged := attribute.NewSet(attrRestartOutcome.String(restartOutcomeWedgedTimeout))
	wantRestarts := map[attribute.Distinct]int64{
		completed.Equivalent(): 1,
		failed.Equivalent():    1,
		wedged.Equivalent():    1,
	}
	gotRestarts := collectWatchdogCounts(t, reader, watchdogRestartsMetric)
	if len(gotRestarts) != len(wantRestarts) {
		t.Fatalf("restart points = %v, want %v", gotRestarts, wantRestarts)
	}
	for set, value := range wantRestarts {
		if gotRestarts[set] != value {
			t.Errorf("restart point %v value = %d, want %d", set, gotRestarts[set], value)
		}
	}

	// Escalations carry no attributes: one count is one crash-loop pause.
	noAttrs := attribute.NewSet()
	gotEscalations := collectWatchdogCounts(t, reader, watchdogEscalationsMetric)
	if len(gotEscalations) != 1 || gotEscalations[noAttrs.Equivalent()] != 1 {
		t.Errorf("escalation points = %v, want one unlabelled count of 1", gotEscalations)
	}

	wantTransition := attribute.NewSet(
		attrTransitionFrom.String(string(ClassReady)),
		attrTransitionTo.String(string(ClassNoSession)),
	)
	gotTransitions := collectWatchdogCounts(t, reader, watchdogLivenessTransitionsMetric)
	if len(gotTransitions) != 1 || gotTransitions[wantTransition.Equivalent()] != 1 {
		t.Errorf("transition points = %v, want one ready→no-session count of 1", gotTransitions)
	}
}

// A restart the reconciler completes records outcome=completed
// (hivecommons/crux#265: the action existed only as a log line before).
func TestRestartMetricRecordedOnCompletion(t *testing.T) {
	reader := useWatchdogTestMetrics(t)
	fleet := newFakeFleet("a1")
	fleet.setObs("a1", deadObs())
	r := newTestReconciler(t, fastSettings(), fleet, newFakeAlerter(), newFakeClock())

	r.Tick(context.Background())
	fleet.waitRestart(t, r)

	if got := restartCountFor(t, reader, restartOutcomeCompleted); got != 1 {
		t.Errorf("completed restart count = %d, want 1", got)
	}
	if got := restartCountFor(t, reader, restartOutcomeFailed); got != 0 {
		t.Errorf("failed restart count = %d, want 0", got)
	}
}

// A restart the fleet refuses records outcome=failed, not silence.
func TestRestartMetricRecordedOnFailure(t *testing.T) {
	reader := useWatchdogTestMetrics(t)
	fleet := newFakeFleet("a1")
	fleet.setObs("a1", deadObs())
	fleet.restartErr = errors.New("tmux kill-session failed")
	r := newTestReconciler(t, fastSettings(), fleet, newFakeAlerter(), newFakeClock())

	r.Tick(context.Background())
	fleet.waitRestart(t, r)

	if got := restartCountFor(t, reader, restartOutcomeFailed); got != 1 {
		t.Errorf("failed restart count = %d, want 1", got)
	}
	if got := restartCountFor(t, reader, restartOutcomeCompleted); got != 0 {
		t.Errorf("completed restart count = %d, want 0", got)
	}
}

// A restart detected wedged past the hard timeout records
// outcome=wedged_timeout once (not per sweep), and the attempt settling later
// records its own outcome on top — the outcomes are signals, not a partition.
func TestWedgedRestartMetricRecorded(t *testing.T) {
	reader := useWatchdogTestMetrics(t)
	fleet := newFakeFleet("a1")
	fleet.setObs("a1", deadObs())
	fleet.restartBlock = make(chan struct{}) // Restart wedges until closed
	clock := newFakeClock()
	s := fastSettings()
	r := newTestReconciler(t, s, fleet, newFakeAlerter(), clock)

	r.Tick(context.Background())
	waitFor(t, func() bool { return fleet.restartCount() == 1 },
		"wedged restart goroutine must enter Fleet.Restart")

	// Past the hard timeout the wedge is detected and counted.
	clock.Advance(s.RestartTimeout + time.Second)
	clock.Advance(20 * time.Minute) // well past any backoff window too
	r.Tick(context.Background())
	if got := restartCountFor(t, reader, restartOutcomeWedgedTimeout); got != 1 {
		t.Fatalf("wedged restart count = %d, want 1", got)
	}

	// Un-wedge: the attempt settles and records its own outcome; the wedge
	// detection is not re-counted.
	close(fleet.restartBlock)
	fleet.waitRestart(t, r)
	if got := restartCountFor(t, reader, restartOutcomeWedgedTimeout); got != 1 {
		t.Errorf("wedged restart count after settle = %d, want 1 (counted once)", got)
	}
	if got := restartCountFor(t, reader, restartOutcomeCompleted); got != 1 {
		t.Errorf("completed restart count = %d, want 1", got)
	}
}

// The crash-loop escalation to pause records one count per episode.
func TestCrashLoopEscalationMetricRecorded(t *testing.T) {
	reader := useWatchdogTestMetrics(t)
	fleet := newFakeFleet("a1")
	fleet.setObs("a1", deadObs())
	clock := newFakeClock()
	s := fastSettings()
	s.CrashLoopAfter = 2
	s.Backoff = []time.Duration{time.Millisecond}
	r := newTestReconciler(t, s, fleet, newFakeAlerter(), clock)

	for i := 0; i < 2; i++ {
		r.Tick(context.Background())
		fleet.waitRestart(t, r)
		clock.Advance(time.Second)
	}
	r.Tick(context.Background()) // crosses the cap: escalation, no restart
	if fleet.pauseCount() != 1 {
		t.Fatal("precondition: crash loop must escalate to pause")
	}

	// Latched: later sweeps must not re-count the escalation.
	clock.Advance(time.Hour)
	r.Tick(context.Background())
	noAttrs := attribute.NewSet()
	got := collectWatchdogCounts(t, reader, watchdogEscalationsMetric)
	if len(got) != 1 || got[noAttrs.Equivalent()] != 1 {
		t.Errorf("escalation points = %v, want one unlabelled count of 1", got)
	}
}

// Observe mode reports a would-be pause but does not take it, so it must not
// count an escalation.
func TestObserveModeDoesNotCountEscalation(t *testing.T) {
	reader := useWatchdogTestMetrics(t)
	fleet := newFakeFleet("a1")
	fleet.setObs("a1", deadObs())
	s := fastSettings()
	s.Mode = ModeObserve
	s.CrashLoopAfter = 2
	r := newTestReconciler(t, s, fleet, newFakeAlerter(), newFakeClock())

	// Seed a record already at the cap, as a heal-mode run would have left it.
	r.mu.Lock()
	r.recordLocked("a1").Failures = 2
	r.mu.Unlock()

	r.Tick(context.Background())

	if got := collectWatchdogCounts(t, reader, watchdogEscalationsMetric); len(got) != 0 {
		t.Errorf("observe mode must not count an escalation it did not take: %v", got)
	}
}

// A liveness transition between two classified states records one count with
// from/to attributes; an agent's first classification is a baseline, not a
// transition, and records nothing.
func TestLivenessTransitionMetricRecorded(t *testing.T) {
	reader := useWatchdogTestMetrics(t)
	fleet := newFakeFleet("a1")
	fleet.setObs("a1", readyObs())
	clock := newFakeClock()
	r := newTestReconciler(t, fastSettings(), fleet, newFakeAlerter(), clock)

	r.Tick(context.Background())
	if got := collectWatchdogCounts(t, reader, watchdogLivenessTransitionsMetric); len(got) != 0 {
		t.Fatalf("first classification must not count as a transition: %v", got)
	}

	fleet.setObs("a1", deadObs())
	clock.Advance(time.Minute)
	r.Tick(context.Background())
	// The dead pane also triggers a detached restart; let it settle so it
	// cannot record into the global after this test restores it.
	fleet.waitRestart(t, r)

	want := attribute.NewSet(
		attrTransitionFrom.String(string(ClassReady)),
		attrTransitionTo.String(string(ClassShellPrompt)),
	)
	got := collectWatchdogCounts(t, reader, watchdogLivenessTransitionsMetric)
	if len(got) != 1 || got[want.Equivalent()] != 1 {
		t.Fatalf("transition points = %v, want one ready→shell-prompt count of 1", got)
	}
}
