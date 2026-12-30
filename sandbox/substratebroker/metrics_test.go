package substratebroker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// useTestTracer routes the broker tracer at an in-memory exporter for the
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

	var reg Registry
	h := newTestHandler(t, &reg, nil)
	const secret = "s3cret-token"
	for _, tc := range []struct{ method, target string }{
		{http.MethodPost, PushPath + "?repo=" + testRepo + "&branch=" + testBranch},
		{http.MethodGet, PullsPath},
		{http.MethodPost, "/other/" + secret},
		{http.MethodPost, PullsPath},
	} {
		req := httptest.NewRequest(tc.method, tc.target, strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+secret)
		h.ServeHTTP(httptest.NewRecorder(), req)
	}

	allowed := map[attribute.Key]map[string]bool{
		attrRoute:       {routePush: true, routePulls: true, routeUnknown: true},
		attrStatusClass: {statusClass2xx: true, statusClass4xx: true, statusClass5xx: true},
		attrCode: {codeNone: true, codeBadRequest: true, codeUnauthorized: true, codeForbidden: true, codeNotFound: true,
			codeMethodNotAllow: true, codeTooLarge: true, codeUnprocessable: true, codeUnavailable: true, codeOther: true},
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var points int
	for _, sm := range rm.ScopeMetrics {
		for _, mt := range sm.Metrics {
			var sets []attribute.Set
			switch data := mt.Data.(type) {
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
					t.Errorf("%s: attribute set %v has %d keys, want %d", mt.Name, set.ToSlice(), set.Len(), len(allowed))
				}
				for _, kv := range set.ToSlice() {
					if !allowed[kv.Key][kv.Value.AsString()] {
						t.Errorf("%s: unbounded attribute %s=%q", mt.Name, kv.Key, kv.Value.AsString())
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
// still propagate (hivecommons/crux#600).
func TestPanickingHandlerIsRecordedAs5xx(t *testing.T) {
	exp := useTestTracer(t)
	reader := useTestMetrics(t)

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		serveInstrumented(httptest.NewRecorder(),
			httptest.NewRequest(http.MethodPost, PushPath, nil),
			func(http.ResponseWriter, *http.Request) { panic("boom") })
	}()
	if recovered != "boom" {
		t.Fatalf("recovered = %v, want the handler's panic re-raised", recovered)
	}
	if got := collectStatusClasses(t, reader); len(got) != 1 || got[0] != statusClass5xx {
		t.Errorf("status classes = %v, want [%s]", got, statusClass5xx)
	}
	spans := exp.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("spans = %d, want the panicking request's span ended", len(spans))
	}
	if spans[0].Status.Code != codes.Error {
		t.Errorf("span status = %v, want error", spans[0].Status.Code)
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
