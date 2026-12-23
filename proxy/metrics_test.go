package proxy

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hivecommons/crux/agent"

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

func TestTranslatorMetricsBoundedAttributes(t *testing.T) {
	fakeProcNetTCP(t)
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	m := newTranslatorMetrics(mp.Meter(instrumentationName))
	prev := globalTranslatorMetrics
	globalTranslatorMetrics = func() translatorMetrics { return m }
	t.Cleanup(func() {
		globalTranslatorMetrics = prev
		_ = mp.Shutdown(context.Background())
	})

	p := &GitHubProxy{logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	p.uidMap = &agent.UIDMap{BaseUID: 2001, Agents: map[string]int{"quality": 2002}}
	rec := httptest.NewRecorder()
	p.inferenceTranslatorHandler().ServeHTTP(rec, translatorReq("127.0.0.1:43210", "quality"))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var counts, durations int
	for _, sm := range rm.ScopeMetrics {
		for _, mt := range sm.Metrics {
			got := map[string]string{}
			collect := func(len int, kv func(string) (string, bool)) {
				if len != 2 {
					t.Errorf("%s: %d attributes, want exactly status_class and outcome", mt.Name, len)
				}
				for _, k := range []string{"status_class", "outcome", "agent", "path", "model"} {
					if v, ok := kv(k); ok {
						got[k] = v
					}
				}
			}
			switch data := mt.Data.(type) {
			case metricdata.Sum[int64]:
				counts++
				for _, dp := range data.DataPoints {
					collect(dp.Attributes.Len(), func(k string) (string, bool) {
						v, ok := dp.Attributes.Value(attrKey(k))
						return v.AsString(), ok
					})
				}
			case metricdata.Histogram[float64]:
				durations++
				for _, dp := range data.DataPoints {
					collect(dp.Attributes.Len(), func(k string) (string, bool) {
						v, ok := dp.Attributes.Value(attrKey(k))
						return v.AsString(), ok
					})
				}
			}
			if got["status_class"] != "4xx" || got["outcome"] != outcomeUnidentifiedCaller {
				t.Errorf("%s attributes = %v, want 4xx/unidentified_caller", mt.Name, got)
			}
			for _, bad := range []string{"agent", "path", "model"} {
				if _, ok := got[bad]; ok {
					t.Errorf("%s carries forbidden attribute %q", mt.Name, bad)
				}
			}
		}
	}
	if counts != 1 || durations != 1 {
		t.Fatalf("counters = %d, histograms = %d, want 1 each", counts, durations)
	}
}

func attrKey(k string) attribute.Key { return attribute.Key(k) }

// A translator answer of 5xx marks the server span as an error; a 4xx leaves
// the status unset (OTel HTTP semconv).
func TestTranslatorServerErrorMarksSpanError(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(prev)
		_ = tp.Shutdown(context.Background())
	})

	for _, status := range []int{http.StatusBadGateway, http.StatusBadRequest} {
		h := instrumentTranslator(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
		}))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil))
	}

	spans := exp.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want 2", len(spans))
	}
	if spans[0].Status.Code != codes.Error {
		t.Errorf("502 span status = %v, want error", spans[0].Status.Code)
	}
	if spans[1].Status.Code != codes.Unset {
		t.Errorf("400 span status = %v, want unset", spans[1].Status.Code)
	}
}

// A tracing-enabled caller fronting the translator correlates with it: an
// inbound traceparent makes the server span a child of the caller's span, in
// the caller's trace. Without the header the span stays a root span, exactly
// as before (hivecommons/crux#239).
func TestTranslatorSpanContinuesCallerTrace(t *testing.T) {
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
	h := instrumentTranslator(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	remote := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{0x4c, 0xa1, 0x1e, 0x72, 0xba, 0xc0, 0x0f, 0xe5, 0x38, 0xd9, 0x47, 0x21, 0x9b, 0x6e, 0x10, 0x33},
		SpanID:     trace.SpanID{0x51, 0x2f, 0x84, 0x36, 0x9c, 0x1d, 0x27, 0xd8},
		TraceFlags: trace.FlagsSampled,
		Remote:     true,
	})
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	otel.GetTextMapPropagator().Inject(trace.ContextWithRemoteSpanContext(context.Background(), remote), propagation.HeaderCarrier(req.Header))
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

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", nil))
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
