package hivecap

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"go.opentelemetry.io/otel/attribute"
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
				if len(attrs) != 1 || attrs[0].Key != attrOutcome || dp.Value != 1 {
					t.Errorf("%s point %v value=%d unexpected", met.Name, attrs, dp.Value)
				}
			}
		}
	}
	if !seen {
		t.Fatalf("metric %s not exported", policyRefreshMetric)
	}
}

func TestKnowledgeAdviseOutcome(t *testing.T) {
	cases := []struct {
		err       error
		hadPolicy bool
		want      string
	}{
		{nil, false, refreshOK},
		{nil, true, refreshOK},
		{callback.ErrNotConfigured, false, refreshNotConfigured},
		{fmt.Errorf("%w: POST /v1/knowledge/advise", callback.ErrNotConfigured), false, refreshNotConfigured},
		// The route dropped after a policy was learned: the adviser was on,
		// so that is a failure.
		{callback.ErrNotConfigured, true, refreshError},
		{fmt.Errorf("%w: POST /v1/knowledge/advise", callback.ErrUnauthorized), false, refreshError},
		{errors.New("hive down"), true, refreshError},
	}
	for _, tc := range cases {
		if got := knowledgeAdviseOutcome(tc.err, tc.hadPolicy); got != tc.want {
			t.Errorf("knowledgeAdviseOutcome(%v, %v) = %q, want %q", tc.err, tc.hadPolicy, got, tc.want)
		}
	}
}

// An advise call only happens once a policy said enabled, so every failure —
// a dropped route included — is error, never the not_configured nil seam.
func TestAdviseCallOutcome(t *testing.T) {
	if got := adviseCallOutcome(nil); got != refreshOK {
		t.Errorf("adviseCallOutcome(nil) = %q, want %q", got, refreshOK)
	}
	for _, err := range []error{callback.ErrNotConfigured, fmt.Errorf("%w: down", callback.ErrUnavailable), errors.New("hive away")} {
		if got := adviseCallOutcome(err); got != refreshError {
			t.Errorf("adviseCallOutcome(%v) = %q, want %q", err, got, refreshError)
		}
	}
}

// The counter exports one count per operation and outcome, labelled by
// exactly those two — no other attribute may leak in.
func TestKnowledgeAdviseMetricsRecordBoundedAttributes(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	m := newKnowledgeAdviseMetrics(mp.Meter(metricsInstrumentationName))

	for _, outcome := range []string{refreshOK, refreshNotConfigured, refreshError} {
		m.record(adviseOperationPolicy, outcome)
	}
	for _, outcome := range []string{refreshOK, refreshError} {
		m.record(adviseOperationAdvise, outcome)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	seen := false
	for _, sm := range rm.ScopeMetrics {
		for _, met := range sm.Metrics {
			if met.Name != knowledgeAdviseMetric {
				t.Errorf("unexpected metric %s", met.Name)
				continue
			}
			seen = true
			sum, ok := met.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s: unexpected data type %T", met.Name, met.Data)
			}
			if len(sum.DataPoints) != 5 {
				t.Fatalf("%s: %d data points, want one per operation and outcome", met.Name, len(sum.DataPoints))
			}
			for _, dp := range sum.DataPoints {
				attrs := dp.Attributes.ToSlice()
				if len(attrs) != 2 || dp.Value != 1 {
					t.Errorf("%s point %v value=%d unexpected", met.Name, attrs, dp.Value)
					continue
				}
				keys := map[attribute.Key]bool{}
				for _, a := range attrs {
					keys[a.Key] = true
				}
				if !keys[attrOutcome] || !keys[attrAdviseOperation] {
					t.Errorf("%s point %v wants exactly outcome and operation", met.Name, attrs)
				}
			}
		}
	}
	if !seen {
		t.Fatalf("metric %s not exported", knowledgeAdviseMetric)
	}
}
