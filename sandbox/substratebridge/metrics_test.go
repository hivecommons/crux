package substratebridge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func useTestMetrics(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	m := newRequestMetrics(mp.Meter(instrumentationName))
	prev := globalRequestMetrics
	globalRequestMetrics = func() requestMetrics { return m }
	t.Cleanup(func() {
		globalRequestMetrics = prev
		_ = mp.Shutdown(context.Background())
	})
	return reader
}

func TestRequestMetricsAttributesStayBounded(t *testing.T) {
	reader := useTestMetrics(t)
	const secret = "s3cret-token"
	bridge := &Handler{Workspace: t.TempDir()}
	kick := &KickServer{Token: secret}

	for _, path := range []string{"/healthz", "/nope/with/" + secret, "/workspace?x=" + secret} {
		for _, h := range []http.Handler{bridge, kick} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Authorization", "Bearer wrong-"+secret)
			h.ServeHTTP(httptest.NewRecorder(), req)
		}
	}

	allowed := map[attribute.Key]map[string]bool{
		attrSurface:     {surfaceBridge: true, surfaceKick: true},
		attrRoute:       {routeHealth: true, routeWorkspacePut: true, routeWorkspaceGet: true, routeRun: true, routeStop: true, routeDone: true, routeUnknown: true},
		attrStatusClass: {statusClass2xx: true, statusClass4xx: true, statusClass5xx: true},
		attrCode:        {codeNone: true, codeBadRequest: true, codeUnauthorized: true, codeNotFound: true, codeConflict: true, codeInternal: true, codeOther: true},
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var points int
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			var sets []attribute.Set
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range data.DataPoints {
					sets = append(sets, dp.Attributes)
				}
			case metricdata.Histogram[float64]:
				for _, dp := range data.DataPoints {
					sets = append(sets, dp.Attributes)
				}
			}
			for _, set := range sets {
				points++
				if set.Len() != len(allowed) {
					t.Errorf("%s: attribute set %v has %d keys, want %d", m.Name, set.ToSlice(), set.Len(), len(allowed))
				}
				for _, kv := range set.ToSlice() {
					if !allowed[kv.Key][kv.Value.AsString()] {
						t.Errorf("%s: unbounded attribute %s=%q", m.Name, kv.Key, kv.Value.AsString())
					}
				}
			}
		}
	}
	if points == 0 {
		t.Fatal("no data points recorded")
	}
}

// A tracing-enabled caller correlates with the substrate bridge and the kick
// server: the inbound traceparent makes each server span a child of the
// caller's span, in the caller's trace — the mirror of the Inject the
// host-side bridge clients write (hivecommons/crux#599). Without the header
// the span stays a root span, exactly as before.
func TestServeSpanContinuesCallerTrace(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	prevTP := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	prevProp := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
		_ = tp.Shutdown(context.Background())
	})
	remote := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{0x4c, 0xa1, 0x1e, 0x72, 0xba, 0xc0, 0x0f, 0xe5, 0x38, 0xd9, 0x47, 0x21, 0x9b, 0x6e, 0x10, 0x33},
		SpanID:     trace.SpanID{0x51, 0x2f, 0x84, 0x36, 0x9c, 0x1d, 0x27, 0xd8},
		TraceFlags: trace.FlagsSampled,
		Remote:     true,
	})

	// Both surfaces extract: the bridge and the kick server, here on the
	// health route neither authenticates.
	handlers := []http.Handler{&Handler{Workspace: t.TempDir()}, &KickServer{Token: "test-token"}}
	for i, h := range handlers {
		req := httptest.NewRequest(http.MethodGet, PathHealth, nil)
		otel.GetTextMapPropagator().Inject(trace.ContextWithRemoteSpanContext(context.Background(), remote), propagation.HeaderCarrier(req.Header))
		h.ServeHTTP(httptest.NewRecorder(), req)

		spans := exp.GetSpans()
		if len(spans) != i+1 {
			t.Fatalf("spans = %d, want %d", len(spans), i+1)
		}
		s := spans[len(spans)-1]
		if got := s.SpanContext.TraceID(); got != remote.TraceID() {
			t.Errorf("%s: span trace ID = %s, want the caller's %s", s.Name, got, remote.TraceID())
		}
		if got := s.Parent.SpanID(); got != remote.SpanID() {
			t.Errorf("%s: span parent = %s, want the caller's %s", s.Name, got, remote.SpanID())
		}
	}

	// Without a traceparent the span stays a root span, exactly as before.
	handlers[0].ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, PathHealth, nil))
	spans := exp.GetSpans()
	if len(spans) != 3 {
		t.Fatalf("spans = %d, want 3", len(spans))
	}
	if spans[2].Parent.IsValid() {
		t.Errorf("span without traceparent has parent %s, want a root span", spans[2].Parent.SpanID())
	}
	if spans[2].SpanContext.TraceID() == remote.TraceID() {
		t.Error("span without traceparent shares the caller's trace, want its own root trace")
	}
}
