package substratebridge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// useTestTracer routes the bridge tracer at an in-memory exporter for the
// test's lifetime. serveInstrumented resolves otel.Tracer per request, so
// swapping the global provider is enough.
func useTestTracer(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(prev)
		_ = tp.Shutdown(context.Background())
	})
	return exp
}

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

// net/http recovers a handler panic above serveInstrumented, so the span and
// the counters must be recorded while the panic unwinds, and the panic must
// still propagate (hivecommons/crux#600). Both surfaces route through the
// same serveInstrumented.
func TestPanickingHandlerIsRecordedAs5xx(t *testing.T) {
	exp := useTestTracer(t)
	reader := useTestMetrics(t)

	for _, surface := range []string{surfaceBridge, surfaceKick} {
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			serveInstrumented(surface, httptest.NewRecorder(),
				httptest.NewRequest(http.MethodGet, PathHealth, nil),
				func(http.ResponseWriter, *http.Request) { panic("boom") })
		}()
		if recovered != "boom" {
			t.Fatalf("%s: recovered = %v, want the handler's panic re-raised", surface, recovered)
		}
	}
	classes := collectStatusClasses(t, reader)
	if len(classes) != 2 {
		t.Fatalf("status classes = %v, want one 5xx point per surface", classes)
	}
	for _, class := range classes {
		if class != statusClass5xx {
			t.Errorf("status class = %q, want %q", class, statusClass5xx)
		}
	}
	spans := exp.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want both surfaces' panicking requests ended", len(spans))
	}
	for _, span := range spans {
		if span.Status.Code != codes.Error {
			t.Errorf("span status = %v, want error", span.Status.Code)
		}
	}
}

func collectStatusClasses(t *testing.T, reader *sdkmetric.ManualReader) []string {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var classes []string
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
				for _, dp := range sum.DataPoints {
					class, _ := dp.Attributes.Value(attrStatusClass)
					classes = append(classes, class.AsString())
				}
			}
		}
	}
	return classes
}
