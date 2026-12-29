package kubejob

import (
	"bytes"
	"context"
	"log/slog"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux/sandbox"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// One launch that avoids a tripped node, then trips a second one and retries,
// counts each and logs to Options.Logger. Nothing listens on OnEvent: the
// counters must not depend on it (hivecommons/crux#488).
func TestNodeRetryAndBreakerAreCountedAndLogged(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	m := newNodeMetrics(mp.Meter(instrumentationName))
	prev := globalNodeMetrics
	globalNodeMetrics = func() nodeMetrics { return m }
	t.Cleanup(func() {
		globalNodeMetrics = prev
		_ = mp.Shutdown(context.Background())
	})

	api := newFakeAPI()
	api.statuses = []string{statusPending}
	api.podLists = []string{sickPod, sickPod, sickPod, strings.ReplaceAll(runningPod, "node-a", "node-b")}
	api.podNodes = []string{"node-b"}
	api.onJobGet = func() {
		if api.jobCreations == 2 {
			api.statuses = []string{statusComplete}
		}
	}
	srv := httptest.NewServer(api.handler(t))
	defer srv.Close()
	var logs bytes.Buffer
	l := newLauncher(srv, Options{StartGrace: 2 * time.Minute, Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	l.Now = steppingClock()
	for range nodeBreakerThreshold {
		l.Breaker.RecordNeverStarted("node-sick", l.now())
	}
	for range nodeBreakerThreshold - 1 {
		l.Breaker.RecordNeverStarted("node-a", l.now())
	}

	if _, err := l.Run(context.Background(), specFor(preflightWorkspace)); err != nil {
		t.Fatalf("Run: %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, md := range sm.Metrics {
			sum, ok := md.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s: unexpected data type %T", md.Name, md.Data)
			}
			for _, dp := range sum.DataPoints {
				got[md.Name+"{"+dp.Attributes.Encoded(attribute.DefaultEncoder())+"}"] += dp.Value
			}
		}
	}
	want := map[string]int64{
		nodeRetriesMetric + "{fail_reason=" + sandbox.FailReasonJobNeverStarted + "}": 1,
		breakerTripsMetric + "{}":      1,
		breakerAvoidancesMetric + "{}": 1,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("metrics = %v, want %v", got, want)
	}
	if !strings.Contains(logs.String(), "tripped the job_never_started breaker") {
		t.Errorf("Options.Logger did not receive the launcher's warnings: %q", logs.String())
	}
}
