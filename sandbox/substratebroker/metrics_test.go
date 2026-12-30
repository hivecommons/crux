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
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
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

// useTestPropagator registers the same composite propagator telemetry.Init
// does, so extraction runs as it does once a host enables tracing.
func useTestPropagator(t *testing.T) {
	t.Helper()
	prev := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	t.Cleanup(func() { otel.SetTextMapPropagator(prev) })
}

// remoteParent builds a sampled remote span context and a request carrying
// it as a W3C traceparent header, the way a tracing-enabled caller does.
func remoteParent(t *testing.T, req *http.Request) trace.SpanContext {
	t.Helper()
	remote := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{0x4c, 0xa1, 0x1e, 0x72, 0xba, 0xc0, 0x0f, 0xe5, 0x38, 0xd9, 0x47, 0x21, 0x9b, 0x6e, 0x10, 0x33},
		SpanID:     trace.SpanID{0x51, 0x2f, 0x84, 0x36, 0x9c, 0x1d, 0x27, 0xd8},
		TraceFlags: trace.FlagsSampled,
		Remote:     true,
	})
	otel.GetTextMapPropagator().Inject(trace.ContextWithRemoteSpanContext(context.Background(), remote), propagation.HeaderCarrier(req.Header))
	return remote
}

// A tracing-enabled caller correlates with the substrate broker: its inbound
// traceparent makes the server span a child of the caller's span, in the
// caller's trace. Without the header the span stays a root span, exactly as
// before (hivecommons/crux#239, #598).
func TestServerSpanContinuesCallerTrace(t *testing.T) {
	exp := useTestTracer(t)
	useTestPropagator(t)
	var reg Registry
	h := newTestHandler(t, &reg, nil)

	req := httptest.NewRequest(http.MethodGet, PullsPath, nil)
	remote := remoteParent(t, req)
	h.ServeHTTP(httptest.NewRecorder(), req)

	spans := exp.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("spans = %d, want 1", len(spans))
	}
	if got := spans[0].SpanContext.TraceID(); got != remote.TraceID() {
		t.Errorf("span trace ID = %s, want the caller's %s", got, remote.TraceID())
	}
	if got := spans[0].Parent.SpanID(); got != remote.SpanID() {
		t.Errorf("span parent = %s, want the caller's %s", got, remote.SpanID())
	}

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, PullsPath, nil))
	spans = exp.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want 2", len(spans))
	}
	if spans[1].Parent.IsValid() {
		t.Errorf("span without traceparent has parent %s, want a root span", spans[1].Parent.SpanID())
	}
	if spans[1].SpanContext.TraceID() == remote.TraceID() {
		t.Error("span without traceparent shares the caller's trace, want its own root trace")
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
