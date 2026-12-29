package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/config"
	"github.com/hivecommons/crux/internal/testutil"
	"github.com/hivecommons/crux/pushbroker"
	"github.com/hivecommons/crux/sandbox"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestSandboxRunOutcome(t *testing.T) {
	cases := []struct {
		name      string
		res       SandboxKickResult
		err       error
		cancelled bool
		want      string
	}{
		{"success", SandboxKickResult{}, nil, false, sandboxRunSucceeded},
		{"failure", SandboxKickResult{}, errors.New("sandbox exited 1"), false, sandboxRunFailed},
		{"timeout", SandboxKickResult{TimedOut: true}, errors.New("sandbox kick timed out"), false, sandboxRunTimedOut},
		{"operator cancel", SandboxKickResult{}, context.Canceled, true, sandboxRunCancelled},
		{"cancel wins over timeout", SandboxKickResult{TimedOut: true}, context.Canceled, true, sandboxRunCancelled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sandboxRunOutcome(tc.res, tc.err, tc.cancelled); got != tc.want {
				t.Errorf("sandboxRunOutcome(%v, %v, %v) = %q, want %q", tc.res.TimedOut, tc.err, tc.cancelled, got, tc.want)
			}
		})
	}
}

func TestSandboxRunTimeoutPhaseLabel(t *testing.T) {
	cases := []struct {
		phase string
		want  string
	}{
		{"", "running agent"},
		{"running agent", "running agent"},
		{"setting up then running agent", "setting up then running agent"},
		{"preparing workspace", "preparing workspace"},
		{"verifying (publish gate)", "verifying (publish gate)"},
		{"publishing", "publishing"},
		{"scheduling", "scheduling"},
		{"scheduling (waiting for a node: 0/3 nodes are available: port is already allocated)", "scheduling"},
		{"a phase wording this label does not know", sandboxTimeoutPhaseOther},
	}
	for _, tc := range cases {
		if got := sandboxRunTimeoutPhaseLabel(tc.phase); got != tc.want {
			t.Errorf("sandboxRunTimeoutPhaseLabel(%q) = %q, want %q", tc.phase, got, tc.want)
		}
	}
}

func TestSandboxRunPublish(t *testing.T) {
	refused := SandboxKickResult{PRWithheld: "target PR closed"}
	cases := []struct {
		name string
		res  SandboxKickResult
		err  error
		want string
	}{
		{"nothing to publish", SandboxKickResult{}, nil, ""},
		{"pr opened", SandboxKickResult{PR: &crux.PRResult{Number: 42}}, nil, sandboxPublishPushed},
		{"branch pushed without a pr", SandboxKickResult{Broker: &pushbroker.Result{Pushed: true}}, nil, sandboxPublishPushed},
		{"pr withheld", SandboxKickResult{PRWithheld: "agent reported failure"}, errors.New("sandbox run reported failure"), sandboxPublishWithheldLabel},
		{"target pr refused", refused, fmt.Errorf("%w: pr 7 is closed", ErrSandboxTargetPRRefused), sandboxPublishRefused},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sandboxRunPublish(tc.res, tc.err); got != tc.want {
				t.Errorf("sandboxRunPublish = %q, want %q", got, tc.want)
			}
		})
	}
}

// useSandboxRunTestMetrics swaps the package's metric global for a
// ManualReader-backed provider, the way serve's request metrics are tested.
func useSandboxRunTestMetrics(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	m := newSandboxRunMetrics(mp.Meter(spanInstrumentationName))
	prev := globalSandboxRunMetrics
	globalSandboxRunMetrics = func() sandboxRunMetrics { return m }
	t.Cleanup(func() {
		globalSandboxRunMetrics = prev
		_ = mp.Shutdown(context.Background())
	})
	return reader
}

func collectSandboxRunOutcomes(t *testing.T, reader *sdkmetric.ManualReader) map[attribute.Distinct]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	got := map[attribute.Distinct]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != sandboxRunOutcomeMetric {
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
	if len(got) == 0 {
		t.Fatalf("%s not exported", sandboxRunOutcomeMetric)
	}
	return got
}

// The counter exports one count per run, labelled by exactly the bounded
// enums — outcome always, timeout_phase on timeouts, publish when the run
// produced a publish signal. No other attribute may leak in.
func TestSandboxRunMetricsRecordBoundedAttributes(t *testing.T) {
	reader := useSandboxRunTestMetrics(t)
	sm := globalSandboxRunMetrics()

	sm.record(SandboxKickResult{PR: &crux.PRResult{Number: 42}}, nil, false)
	sm.record(SandboxKickResult{TimedOut: true, TimeoutPhase: "scheduling (waiting for a node: port is already allocated)", PRWithheld: "agent reported failure"},
		errors.New("sandbox kick timed out"), false)
	sm.record(SandboxKickResult{}, context.Canceled, true)
	// The launcher's failure reason labels a failed run, collapsed to "other"
	// outside the enum, and never a cancelled one (#488).
	unhealthy := SandboxKickResult{Sandbox: sandbox.Result{Node: "n1", FailReason: sandbox.FailReasonNodeUnhealthy}}
	sm.record(unhealthy, errors.New("sandbox: node_unhealthy"), false)
	sm.record(unhealthy, context.Canceled, true)
	sm.record(SandboxKickResult{Sandbox: sandbox.Result{FailReason: "a reason this label does not know"}}, errors.New("x"), false)

	// Set.Equivalent has a pointer receiver, so the sets need named locals
	// before the map literal can key off their equivalents.
	pushed := attribute.NewSet(
		attrKickOutcome.String(sandboxRunSucceeded),
		attrSandboxPublish.String(sandboxPublishPushed),
	)
	withheld := attribute.NewSet(
		attrKickOutcome.String(sandboxRunTimedOut),
		attrSandboxTimeoutPhase.String("scheduling"),
		attrSandboxPublish.String(sandboxPublishWithheldLabel),
	)
	cancelled := attribute.NewSet(
		attrKickOutcome.String(sandboxRunCancelled),
	)
	nodeUnhealthy := attribute.NewSet(
		attrKickOutcome.String(sandboxRunFailed),
		attrSandboxFailReason.String(sandbox.FailReasonNodeUnhealthy),
	)
	unknownReason := attribute.NewSet(
		attrKickOutcome.String(sandboxRunFailed),
		attrSandboxFailReason.String(sandboxFailReasonOther),
	)
	want := map[attribute.Distinct]int64{
		pushed.Equivalent():        1,
		withheld.Equivalent():      1,
		cancelled.Equivalent():     2,
		nodeUnhealthy.Equivalent(): 1,
		unknownReason.Equivalent(): 1,
	}
	got := collectSandboxRunOutcomes(t, reader)
	if len(got) != len(want) {
		t.Fatalf("data points = %d, want %d", len(got), len(want))
	}
	for set, value := range want {
		if got[set] != value {
			t.Errorf("point %v value = %d, want %d", set, got[set], value)
		}
	}
}

// The manager's run-completion path records one count per completed run: a
// run that fails records outcome=failed, not just the delivery-time kick
// counter (hivecommons/crux#259).
func TestSandboxRunOutcomeMetricRecordedOnFailure(t *testing.T) {
	reader := useSandboxRunTestMetrics(t)
	launcher := &kickHealthLauncher{entered: make(chan struct{}), allow: make(chan struct{}), failBefore: true}
	m := sandboxKickHealthManager(t, launcher)
	if started, err := m.SendKickAsync("scanner", "task"); !started || err != nil {
		t.Fatalf("queue = %v, %v", started, err)
	}
	select {
	case <-launcher.entered:
	case <-time.After(sandboxStateTransitionTimeout):
		t.Fatal("launcher not reached")
	}
	close(launcher.allow)
	testutil.EventuallyValue(t, sandboxStateTransitionTimeout, func() (*crux.Process, bool) {
		status, _ := m.GetStatus("scanner")
		return status, status != nil && status.State == StateFailed
	}, "sandbox run did not fail")

	wantSet := attribute.NewSet(attrKickOutcome.String(sandboxRunFailed))
	want := wantSet.Equivalent()
	got := collectSandboxRunOutcomes(t, reader)
	if got[want] != 1 {
		t.Errorf("failed run count = %d (points %v), want 1 at %v", got[want], got, want)
	}
}

// A run that completes records outcome=succeeded with no publish attribute
// when it had nothing to publish.
func TestSandboxRunOutcomeMetricRecordedOnSuccess(t *testing.T) {
	reader := useSandboxRunTestMetrics(t)
	yes := true
	m, _, _ := jobRuntimeManager(t,
		&config.AgentSandboxOverride{Enabled: &yes},
		config.AgentSandboxConfig{Enabled: true, Image: "agent-image",
			Job: &config.SandboxJobConfig{WorkspaceClaim: "hive-data"}})
	if err := m.SendKick("deps", "fix"); err != nil {
		t.Fatalf("SendKick: %v", err)
	}
	waitIdle(t, m, "deps")

	wantSet := attribute.NewSet(attrKickOutcome.String(sandboxRunSucceeded))
	want := wantSet.Equivalent()
	got := collectSandboxRunOutcomes(t, reader)
	if got[want] != 1 {
		t.Errorf("succeeded run count = %d (points %v), want 1 at %v", got[want], got, want)
	}
}

// errorLogCapture collects every record at Error level or above, so a test
// can assert a failure produced a durable log line.
type errorLogCapture struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *errorLogCapture) Enabled(_ context.Context, l slog.Level) bool {
	return l >= slog.LevelError
}

func (h *errorLogCapture) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r)
	return nil
}

func (h *errorLogCapture) WithAttrs(attrs []slog.Attr) slog.Handler { return h }
func (h *errorLogCapture) WithGroup(name string) slog.Handler       { return h }

func (h *errorLogCapture) find(message string) (slog.Record, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range h.records {
		if r.Message == message {
			return r, true
		}
	}
	return slog.Record{}, false
}

// A failed run leaves one error log line, so the record survives outside
// runs.jsonl and the live SSE fan-out (hivecommons/crux#259).
func TestSandboxRunFailureLogsError(t *testing.T) {
	capture := &errorLogCapture{}
	yes := true
	m := NewManager(map[string]config.AgentConfig{
		"scanner": {Backend: "claude", Sandbox: &config.AgentSandboxOverride{Enabled: &yes}},
	}, slog.New(capture), ProjectContext{Org: "kubestellar", Repos: []string{"hive"}})
	m.SetSandboxConfig(config.AgentSandboxConfig{Enabled: true, Image: "agent-image", WorkspaceDir: t.TempDir()})
	launcher := &kickHealthLauncher{entered: make(chan struct{}), allow: make(chan struct{}), failBefore: true}
	m.SetSandboxLauncher(launcher)
	m.setSandboxRunnerForTest(&sandboxFakeRunner{})
	if err := m.Start(context.Background(), "scanner"); err != nil {
		t.Fatal(err)
	}
	if started, err := m.SendKickAsync("scanner", "task"); !started || err != nil {
		t.Fatalf("queue = %v, %v", started, err)
	}
	select {
	case <-launcher.entered:
	case <-time.After(sandboxStateTransitionTimeout):
		t.Fatal("launcher not reached")
	}
	close(launcher.allow)
	testutil.EventuallyValue(t, sandboxStateTransitionTimeout, func() (*crux.Process, bool) {
		status, _ := m.GetStatus("scanner")
		return status, status != nil && status.State == StateFailed
	}, "sandbox run did not fail")

	rec, ok := capture.find("sandbox run failed")
	if !ok {
		t.Fatalf("no error log line for the failed run; records: %+v", capture.records)
	}
	attrs := map[string]string{}
	rec.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	if attrs["name"] != "scanner" || attrs["repo"] != "kubestellar/hive" || !strings.Contains(attrs["error"], "launcher rejected run") {
		t.Errorf("log line attrs = %v", attrs)
	}
}

// sandboxCaptureManager is sandboxKickHealthManager with a capturing slog
// handler, so a test can assert on the manager's error log lines.
func sandboxCaptureManager(t *testing.T, capture *errorLogCapture, launcher sandbox.Launcher) *Manager {
	t.Helper()
	yes := true
	m := NewManager(map[string]config.AgentConfig{
		"scanner": {Backend: "claude", Sandbox: &config.AgentSandboxOverride{Enabled: &yes}},
	}, slog.New(capture), ProjectContext{Org: "kubestellar", Repos: []string{"hive"}})
	m.SetSandboxConfig(config.AgentSandboxConfig{Enabled: true, Image: "agent-image", WorkspaceDir: t.TempDir()})
	m.SetSandboxLauncher(launcher)
	m.setSandboxRunnerForTest(&sandboxFakeRunner{})
	if err := m.Start(context.Background(), "scanner"); err != nil {
		t.Fatal(err)
	}
	return m
}

// infraFailLauncher fails the run with an infrastructure FailReason — the
// class sandboxInfraFailureLocked handles with an early return, so the run
// never reaches the bottom of the failure path.
type infraFailLauncher struct {
	entered chan struct{}
}

func (l *infraFailLauncher) Run(ctx context.Context, spec sandbox.LaunchSpec) (sandbox.Result, error) {
	close(l.entered)
	res := sandbox.Result{FailReason: sandbox.FailReasonNodeUnhealthy, Node: "node-1", FailDetail: "container runtime is down"}
	return res, &sandbox.FailError{Reason: sandbox.FailReasonNodeUnhealthy, Node: "node-1", Message: "container runtime is down"}
}

// An infrastructure failure (a sick node) returns early from
// sandboxInfraFailureLocked, so its error log line must be written before
// that branch: a run the counter records as failed always leaves a
// server-side record, and alerting on the log line must not be blind to
// sick nodes.
func TestSandboxRunInfraFailureLogsError(t *testing.T) {
	reader := useSandboxRunTestMetrics(t)
	capture := &errorLogCapture{}
	launcher := &infraFailLauncher{entered: make(chan struct{})}
	m := sandboxCaptureManager(t, capture, launcher)
	if started, err := m.SendKickAsync("scanner", "task"); !started || err != nil {
		t.Fatalf("queue = %v, %v", started, err)
	}
	select {
	case <-launcher.entered:
	case <-time.After(sandboxStateTransitionTimeout):
		t.Fatal("launcher not reached")
	}
	testutil.Eventually(t, sandboxStateTransitionTimeout, func() bool {
		_, ok := capture.find("sandbox run failed")
		return ok
	}, "infrastructure failure left no error log line")

	rec, ok := capture.find("sandbox run failed")
	if !ok {
		t.Fatalf("no error log line for the failed run; records: %+v", capture.records)
	}
	attrs := map[string]string{}
	rec.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	if attrs["name"] != "scanner" || !strings.Contains(attrs["error"], sandbox.FailReasonNodeUnhealthy) {
		t.Errorf("log line attrs = %v", attrs)
	}
	wantSet := attribute.NewSet(
		attrKickOutcome.String(sandboxRunFailed),
		attrSandboxFailReason.String(sandbox.FailReasonNodeUnhealthy),
	)
	got := collectSandboxRunOutcomes(t, reader)
	if got[wantSet.Equivalent()] != 1 {
		t.Errorf("failed run count = %d (points %v), want 1", got[wantSet.Equivalent()], got)
	}
}

// An operator pausing an agent mid-run cancels the run's context: the run
// is counted as cancelled, not failed, and leaves no failure log line — a
// fleet-wide maintenance pause must not read as a failure spike.
func TestSandboxRunPauseMidRunCountsCancelled(t *testing.T) {
	reader := useSandboxRunTestMetrics(t)
	capture := &errorLogCapture{}
	launcher := &kickHealthLauncher{entered: make(chan struct{}), allow: make(chan struct{}), failBefore: true}
	m := sandboxCaptureManager(t, capture, launcher)
	if started, err := m.SendKickAsync("scanner", "task"); !started || err != nil {
		t.Fatalf("queue = %v, %v", started, err)
	}
	select {
	case <-launcher.entered:
	case <-time.After(sandboxStateTransitionTimeout):
		t.Fatal("launcher not reached")
	}
	if err := m.Pause("scanner", "test", "maintenance pause"); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	// The completion path writes the buffer line after the failure-log
	// point, so its presence means the run's outcome was classified.
	testutil.Eventually(t, sandboxStateTransitionTimeout, func() bool {
		lines, err := m.GetBufferOutput("scanner", 10)
		return err == nil && strings.Contains(strings.Join(lines, "\n"), "sandbox kick failed: context canceled")
	}, "paused run did not complete")

	wantSet := attribute.NewSet(attrKickOutcome.String(sandboxRunCancelled))
	got := collectSandboxRunOutcomes(t, reader)
	if got[wantSet.Equivalent()] != 1 {
		t.Errorf("cancelled run count = %d (points %v), want 1", got[wantSet.Equivalent()], got)
	}
	if _, ok := capture.find("sandbox run failed"); ok {
		t.Error("operator pause logged a run failure")
	}
}

// A run whose agent was removed mid-kick still completed, and its kick
// delivery was already counted as ok: the outcome must land in the counter
// even though the generation check skips the run record.
func TestSandboxRunOutcomeMetricRecordedOnRemovedAgent(t *testing.T) {
	reader := useSandboxRunTestMetrics(t)
	launcher := &kickHealthLauncher{entered: make(chan struct{}), allow: make(chan struct{}), failBefore: true}
	m := sandboxKickHealthManager(t, launcher)
	if started, err := m.SendKickAsync("scanner", "task"); !started || err != nil {
		t.Fatalf("queue = %v, %v", started, err)
	}
	select {
	case <-launcher.entered:
	case <-time.After(sandboxStateTransitionTimeout):
		t.Fatal("launcher not reached")
	}
	// Removing the agent cancels the run's context, so the run completes as
	// an operator cancel with no agent left to update.
	m.RemoveAgent("scanner")

	// Set.Equivalent has a pointer receiver, so the set needs a named local
	// before the map lookup can key off its equivalent.
	wantSet := attribute.NewSet(attrKickOutcome.String(sandboxRunCancelled))
	want := wantSet.Equivalent()
	got := testutil.EventuallyValue(t, sandboxStateTransitionTimeout, func() (int64, bool) {
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			return 0, false
		}
		for _, sm := range rm.ScopeMetrics {
			for _, mm := range sm.Metrics {
				if mm.Name != sandboxRunOutcomeMetric {
					continue
				}
				sum, ok := mm.Data.(metricdata.Sum[int64])
				if !ok {
					continue
				}
				for _, dp := range sum.DataPoints {
					if dp.Attributes.Equivalent() == want {
						return dp.Value, dp.Value == 1
					}
				}
			}
		}
		return 0, false
	}, "run on the removed agent was not counted")
	if got != 1 {
		t.Errorf("cancelled run count = %d, want 1", got)
	}
}
