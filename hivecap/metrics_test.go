package hivecap

import (
	"context"
	"errors"
	"fmt"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/hivecommons/crux/api/callback"
)

func TestPolicyRefreshOutcome(t *testing.T) {
	cases := []struct {
		err         error
		hadSnapshot bool
		want        string
	}{
		{nil, false, refreshOK},
		{nil, true, refreshOK},
		{callback.ErrNotConfigured, false, refreshNotConfigured},
		{fmt.Errorf("%w: GET /v1/policy", callback.ErrNotConfigured), false, refreshNotConfigured},
		// A capability dropped after a snapshot was fetched: the snapshot is
		// going stale, so that is a failure.
		{callback.ErrNotConfigured, true, refreshError},
		{fmt.Errorf("%w: GET /v1/policy", callback.ErrUnauthorized), false, refreshError},
		{errors.New("hive down"), true, refreshError},
	}
	for _, tc := range cases {
		if got := policyRefreshOutcome(tc.err, tc.hadSnapshot); got != tc.want {
			t.Errorf("policyRefreshOutcome(%v, %v) = %q, want %q", tc.err, tc.hadSnapshot, got, tc.want)
		}
	}
}

// The counter exports one count per outcome, labelled by exactly outcome —
// no other attribute may leak in.
func TestPolicyMetricsRecordBoundedAttributes(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	m := newPolicyMetrics(mp.Meter(metricsInstrumentationName))

	m.record(refreshOK)
	m.record(refreshNotConfigured)
	m.record(refreshError)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	seen := false
	for _, sm := range rm.ScopeMetrics {
		for _, met := range sm.Metrics {
			if met.Name != policyRefreshMetric {
				t.Errorf("unexpected metric %s", met.Name)
				continue
			}
			seen = true
			sum, ok := met.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s: unexpected data type %T", met.Name, met.Data)
			}
			if len(sum.DataPoints) != 3 {
				t.Fatalf("%s: %d data points, want one per outcome", met.Name, len(sum.DataPoints))
			}
			for _, dp := range sum.DataPoints {
				attrs := dp.Attributes.ToSlice()
				if len(attrs) != 1 || attrs[0].Key != attrRefreshOutcome || dp.Value != 1 {
					t.Errorf("%s point %v value=%d unexpected", met.Name, attrs, dp.Value)
				}
			}
		}
	}
	if !seen {
		t.Fatalf("metric %s not exported", policyRefreshMetric)
	}
}
