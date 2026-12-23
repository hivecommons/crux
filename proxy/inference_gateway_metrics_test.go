package proxy

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/hivecommons/crux/inferencehealth"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// gatewayTestMeter swaps the package's global gateway fault instruments for a
// manual reader, mirroring the tunnel metrics test.
func gatewayTestMeter(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	m := newGatewayMetrics(mp.Meter(instrumentationName))
	prev := globalGatewayMetrics
	globalGatewayMetrics = func() gatewayMetrics { return m }
	t.Cleanup(func() {
		globalGatewayMetrics = prev
		_ = mp.Shutdown(context.Background())
	})
	return reader
}

// gatewayPoint is one collected data point: a counter value or the current
// gauge value, with its attributes.
type gatewayPoint struct {
	metric string
	attrs  map[string]string
	value  int64
}

func collectGatewayPoints(t *testing.T, reader *sdkmetric.ManualReader) []gatewayPoint {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var pts []gatewayPoint
	for _, sm := range rm.ScopeMetrics {
		for _, mt := range sm.Metrics {
			switch data := mt.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range data.DataPoints {
					pts = append(pts, gatewayPoint{metric: mt.Name, attrs: gatewayAttrsOf(dp.Attributes), value: dp.Value})
				}
			case metricdata.Gauge[int64]:
				for _, dp := range data.DataPoints {
					pts = append(pts, gatewayPoint{metric: mt.Name, attrs: gatewayAttrsOf(dp.Attributes), value: dp.Value})
				}
			}
		}
	}
	return pts
}

func gatewayAttrsOf(set attribute.Set) map[string]string {
	out := map[string]string{}
	for _, kv := range set.ToSlice() {
		out[string(kv.Key)] = kv.Value.AsString()
	}
	return out
}

// TestGatewayFaultMetrics checks that every gateway fault the health store
// records also bumps the fault counter by the fault's error class, marks the
// gateway failing, and clears that mark on recovery — and that the attributes
// stay bounded to the gateway name and error class, never the endpoint,
// host, detail text or agent.
func TestGatewayFaultMetrics(t *testing.T) {
	reader := gatewayTestMeter(t)
	p := &GitHubProxy{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), gatewayHealth: inferencehealth.NewStore()}
	at := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	p.recordGatewayFault("litellm", "https://litellm.internal/v1", &net.DNSError{Err: "no such host", Name: "litellm.internal"}, at)
	if got := p.gatewayHealth.Snapshot(); len(got) != 1 || got[0].ErrorClass != inferencehealth.ClassDNS {
		t.Fatalf("snapshot after transport fault = %+v, want one dns fault", got)
	}

	p.recordGatewayHTTPFault("litellm", "https://litellm.internal/v1", 429, "spending limit hit", at)
	if got := p.gatewayHealth.Snapshot(); len(got) != 1 || got[0].ErrorClass != inferencehealth.ClassBudget {
		t.Fatalf("snapshot after HTTP fault = %+v, want one budget fault", got)
	}

	p.recordGatewayRecovery("litellm")
	if got := p.gatewayHealth.Snapshot(); len(got) != 0 {
		t.Fatalf("snapshot after recovery = %+v, want empty", got)
	}

	pts := collectGatewayPoints(t, reader)
	counts := map[string]int64{}
	gauge := map[string]int64{}
	for _, pt := range pts {
		for _, bad := range []string{"endpoint", "host", "detail", "agent", "url", "model"} {
			if _, ok := pt.attrs[bad]; ok {
				t.Errorf("%s carries forbidden attribute %q", pt.metric, bad)
			}
		}
		for _, v := range pt.attrs {
			if v == "https://litellm.internal/v1" || v == "litellm.internal" || v == "spending limit hit" {
				t.Errorf("%s carries unbounded attribute value %q", pt.metric, v)
			}
		}
		switch pt.metric {
		case gatewayErrorsMetric:
			if len(pt.attrs) != 2 {
				t.Errorf("%s attributes = %v, want exactly gateway and error_class", gatewayErrorsMetric, pt.attrs)
			}
			counts[pt.attrs["error_class"]] += pt.value
		case gatewayFailingMetric:
			if len(pt.attrs) != 1 {
				t.Errorf("%s attributes = %v, want exactly gateway", gatewayFailingMetric, pt.attrs)
			}
			gauge[pt.attrs["gateway"]] = pt.value
		default:
			t.Errorf("unexpected metric %q", pt.metric)
		}
	}
	if counts[inferencehealth.ClassDNS] != 1 || counts[inferencehealth.ClassBudget] != 1 {
		t.Errorf("fault counts = %v, want dns=1 budget=1", counts)
	}
	if len(counts) != 2 {
		t.Errorf("fault classes = %v, want exactly dns and budget", counts)
	}
	if gauge["litellm"] != 0 {
		t.Errorf("failing gauge after recovery = %v, want litellm=0", gauge)
	}
}

// TestGatewayFaultMetricsFailingGauge checks the gauge reads 1 while the
// gateway is still failing, and that a fault without a backend name lands on
// the unknown gateway rather than an empty label. A nil health store must not
// panic: the counter is independent of the snapshot.
func TestGatewayFaultMetricsFailingGauge(t *testing.T) {
	reader := gatewayTestMeter(t)
	p := &GitHubProxy{logger: slog.New(slog.NewTextHandler(io.Discard, nil))} // nil gatewayHealth
	p.recordGatewayFault("", "https://vllm.internal/v1", errors.New("connection refused"), time.Now())

	pts := collectGatewayPoints(t, reader)
	var failing, faults int
	for _, pt := range pts {
		switch pt.metric {
		case gatewayFailingMetric:
			failing++
			if pt.attrs["gateway"] != gatewayNameUnknown || pt.value != 1 {
				t.Errorf("failing gauge = %v=%d, want %s=1", pt.attrs, pt.value, gatewayNameUnknown)
			}
		case gatewayErrorsMetric:
			faults++
			if pt.attrs["gateway"] != gatewayNameUnknown || pt.attrs["error_class"] != inferencehealth.ClassConnect || pt.value != 1 {
				t.Errorf("fault counter = %v=%d, want gateway=%s error_class=%s value=1",
					pt.attrs, pt.value, gatewayNameUnknown, inferencehealth.ClassConnect)
			}
		}
	}
	if failing != 1 || faults != 1 {
		t.Fatalf("gauge points = %d, counter points = %d, want 1 each", failing, faults)
	}
}
