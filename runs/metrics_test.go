package runs

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/hivecommons/crux/api"
	"github.com/hivecommons/crux/runstate"
	"github.com/hivecommons/crux/sandbox"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// useTestRunMetrics points the service's global instruments at an
// in-memory reader for the test's lifetime (serve does the same for its
// request metrics).
func useTestRunMetrics(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	m := newRunMetrics(mp.Meter(instrumentationName))
	prev := globalRunMetrics
	globalRunMetrics = func() runMetrics { return m }
	t.Cleanup(func() {
		globalRunMetrics = prev
		_ = mp.Shutdown(context.Background())
	})
	return reader
}

// collected is what one Collect saw: the outcome counter's points by
// outcome value, and the duration histogram's point count.
type collected struct {
	outcomes  map[string]int64
	durations int64
}

func collectRunMetrics(t *testing.T, reader *sdkmetric.ManualReader) collected {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	c := collected{outcomes: map[string]int64{}}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				if m.Name != runsOutcomeMetric {
					t.Errorf("unexpected counter %q", m.Name)
					continue
				}
				for _, dp := range data.DataPoints {
					outcome, ok := soleOutcome(t, m.Name, dp.Attributes)
					if ok {
						c.outcomes[outcome] += dp.Value
					}
				}
			case metricdata.Histogram[float64]:
				if m.Name != runsDurationMetric {
					t.Errorf("unexpected histogram %q", m.Name)
					continue
				}
				if m.Unit != "s" {
					t.Errorf("%s unit = %q, want s", m.Name, m.Unit)
				}
				for _, dp := range data.DataPoints {
					if _, ok := soleOutcome(t, m.Name, dp.Attributes); ok {
						c.durations += int64(dp.Count)
					}
				}
			default:
				t.Errorf("%s: unexpected data type %T", m.Name, m.Data)
			}
		}
	}
	return c
}

// soleOutcome asserts the point carries exactly the one bounded outcome
// attribute — no run id, repo or reason may leak into a label.
func soleOutcome(t *testing.T, metric string, set attribute.Set) (string, bool) {
	t.Helper()
	attrs := set.ToSlice()
	if len(attrs) != 1 || attrs[0].Key != attrRunOutcome {
		t.Errorf("%s attributes = %v, want exactly %s", metric, attrs, attrRunOutcome)
		return "", false
	}
	return attrs[0].Value.Emit(), true
}

// stateWriteFailures reads the dropped-state-write counter by the status
// the write meant to record, failing if a point carries any label other
// than status and error_class.
func stateWriteFailures(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	out := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != runsStateWriteMetric {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				var status string
				hasClass := false
				attrs := dp.Attributes.ToSlice()
				for _, a := range attrs {
					switch a.Key {
					case attrStateWrite:
						status = a.Value.Emit()
					case attrErrorClass:
						hasClass = true
					}
				}
				if len(attrs) != 2 || status == "" || !hasClass {
					t.Fatalf("%s attributes = %v, want exactly %s and %s", m.Name, attrs, attrStateWrite, attrErrorClass)
				}
				out[status] += dp.Value
			}
		}
	}
	return out
}

// testLogger returns the service's logger over a buffer an assertion can
// read.
func testLogger() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, nil)), &buf
}

// A run that fails is counted by its runstate status, its create-to-finish
// duration observed once, and logged at Warn naming the run and the reason
// — the line an operator watching `crux serve` needs (hivecommons/crux#280).
func TestFailedRunCountedAndLogged(t *testing.T) {
	reader := useTestRunMetrics(t)
	f := newFixture(t, newFakeLauncher(func(_ context.Context, _ sandbox.LaunchSpec) (sandbox.Result, error) {
		return sandbox.Result{}, errors.New("image pull failed")
	}))
	logger, logbuf := testLogger()
	f.svc.Logger = logger
	run := f.wait(f.start(api.ContainedRunRequest{WorkspacePath: f.workspace(), Command: []string{"x"}}).ID)
	if run.Status != api.RunFailed {
		t.Fatalf("status = %s", run.Status)
	}
	c := collectRunMetrics(t, reader)
	if c.outcomes[runstate.StatusFailed] != 1 || c.durations != 1 {
		t.Fatalf("outcomes = %v, duration points = %d", c.outcomes, c.durations)
	}
	if out := logbuf.String(); !strings.Contains(out, "level=WARN") || !strings.Contains(out, "run failed") ||
		!strings.Contains(out, run.ID) || !strings.Contains(out, "image pull failed") {
		t.Fatalf("failure not logged: %s", out)
	}
}

// A completed run is counted with its duration but stays off the log: the
// caller asked for it and already holds the result.
func TestCompletedRunCountedWithoutAWarnLine(t *testing.T) {
	reader := useTestRunMetrics(t)
	f := newFixture(t, newFakeLauncher(func(_ context.Context, _ sandbox.LaunchSpec) (sandbox.Result, error) {
		return sandbox.Result{Stdout: "hello"}, nil
	}))
	logger, logbuf := testLogger()
	f.svc.Logger = logger
	run := f.wait(f.start(api.ContainedRunRequest{WorkspacePath: f.workspace(), Command: []string{"x"}}).ID)
	if run.Status != api.RunCompleted {
		t.Fatalf("status = %s", run.Status)
	}
	c := collectRunMetrics(t, reader)
	if c.outcomes[runstate.StatusCompleted] != 1 || c.durations != 1 {
		t.Fatalf("outcomes = %v, duration points = %d", c.outcomes, c.durations)
	}
	if logbuf.Len() != 0 {
		t.Fatalf("completed run logged: %s", logbuf.String())
	}
}

// The boot reconcile counts and logs every run it marks unfinished. No
// duration is observed: the run's true duration ended with the previous
// process and is not knowable.
func TestReconcileCountedAndLogged(t *testing.T) {
	reader := useTestRunMetrics(t)
	f := newFixture(t, blocking())
	stale, _, err := f.svc.Store.Create(runstate.Record{})
	if err != nil {
		t.Fatal(err)
	}
	logger, logbuf := testLogger()
	f.svc.Logger = logger
	recs, err := f.svc.Reconcile()
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].Status != runstate.StatusUnfinished {
		t.Fatalf("reconciled = %+v", recs)
	}
	c := collectRunMetrics(t, reader)
	if c.outcomes[runstate.StatusUnfinished] != 1 || c.durations != 0 {
		t.Fatalf("outcomes = %v, duration points = %d", c.outcomes, c.durations)
	}
	if out := logbuf.String(); !strings.Contains(out, "run was in flight at the last shutdown") ||
		!strings.Contains(out, "run="+stale.ID) || !strings.Contains(out, ReconcileReason) {
		t.Fatalf("reconcile not logged: %s", out)
	}
}

// A step session that loses its worktree provisioning is counted and
// logged like any other failed run.
func TestFailedSessionProvisioningCountedAndLogged(t *testing.T) {
	reader := useTestRunMetrics(t)
	f := newFixture(t, blocking())
	f.svc.Provisioner = provisionFunc(func(context.Context, string, api.ContainedRunWorktree) (string, error) {
		return "", errors.New("clone refused")
	})
	logger, logbuf := testLogger()
	f.svc.Logger = logger
	wt := &api.ContainedRunWorktree{Repo: "https://github.com/hivecommons/hive", Commit: testSHA}
	run := f.wait(f.start(api.ContainedRunRequest{Profile: api.RunProfileAgent, Network: api.RunNetworkNone, Worktree: wt}).ID)
	if run.Status != api.RunFailed {
		t.Fatalf("status = %s", run.Status)
	}
	c := collectRunMetrics(t, reader)
	if c.outcomes[runstate.StatusFailed] != 1 || c.durations != 1 {
		t.Fatalf("outcomes = %v, duration points = %d", c.outcomes, c.durations)
	}
	if out := logbuf.String(); !strings.Contains(out, "run failed") || !strings.Contains(out, "clone refused") {
		t.Fatalf("failure not logged: %s", out)
	}
}
