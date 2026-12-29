package taskmcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// useTestTracer routes the taskmcp tracer at an in-memory exporter for the
// test's lifetime. beginObservation resolves otel.Tracer per request, so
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

func TestBoundedMethodAndTool(t *testing.T) {
	for _, tc := range []struct{ method, want string }{
		{"initialize", "initialize"},
		{"ping", "ping"},
		{"tools/list", "tools/list"},
		{methodToolsCall, methodToolsCall},
		{"notifications/initialized", methodNotification},
		{"notifications/cancelled", methodNotification},
		{"bogus", methodOther},
		{"", methodOther},
	} {
		if got := boundedMethod(tc.method); got != tc.want {
			t.Errorf("boundedMethod(%q) = %q, want %q", tc.method, got, tc.want)
		}
	}
	for _, tc := range []struct{ tool, want string }{
		{ToolTaskContext, ToolTaskContext},
		{ToolRelatedWork, ToolRelatedWork},
		{ToolCIHealth, ToolCIHealth},
		{ToolContextBundle, ToolContextBundle},
		{ToolRepoConventions, ToolRepoConventions},
		{ToolDependencies, ToolDependencies},
		{ToolHistory, ToolHistory},
		{ToolKnowledge, ToolKnowledge},
		{"bogus", toolOther},
		{"", toolOther},
	} {
		if got := boundedTool(tc.tool); got != tc.want {
			t.Errorf("boundedTool(%q) = %q, want %q", tc.tool, got, tc.want)
		}
	}
}

func TestRequestMetricsKeyedByMethodAndTool(t *testing.T) {
	reader := useTestMetrics(t)
	h := NewHandler(fakeProvider{scope: Scope{TaskID: "t1", Repo: "owner/repo", Number: 7}})

	serveRPC(t, h, `{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	// A notification-only POST is answered 202 and still counted.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, EndpointPath, strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("notification status = %d, want 202", rec.Code)
	}
	serveRPC(t, h, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"task_context","arguments":{"repo":"owner/repo"}}}`)
	serveRPC(t, h, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"no_such_tool","arguments":{}}}`)
	serveRPC(t, h, `{"jsonrpc":"2.0","id":5,"method":"bogus"}`)
	serveRPC(t, h, `{`)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	requests := map[string]int64{}
	failed := map[string]int64{}
	durations := 0
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range data.DataPoints {
					method, _ := dp.Attributes.Value(attrMethod)
					key := method.AsString()
					if tool, ok := dp.Attributes.Value(attrTool); ok {
						if dp.Attributes.Len() != 2 {
							t.Errorf("attributes = %v, want exactly method and tool", dp.Attributes)
						}
						key += "/" + tool.AsString()
					} else if dp.Attributes.Len() != 1 {
						t.Errorf("attributes = %v, want exactly method", dp.Attributes)
					}
					switch m.Name {
					case requestCountMetric:
						requests[key] = dp.Value
					case requestErrorsMetric:
						failed[key] = dp.Value
					default:
						t.Errorf("unexpected counter %q", m.Name)
					}
				}
			case metricdata.Histogram[float64]:
				if m.Name != requestDurationMetric || m.Unit != "s" {
					t.Errorf("unexpected histogram %q unit %q", m.Name, m.Unit)
				}
				durations += len(data.DataPoints)
			}
		}
	}
	wantRequests := map[string]int64{
		"initialize":              1,
		methodNotification:        1,
		"tools/call/task_context": 1,
		"tools/call/" + toolOther: 1,
		methodOther:               2, // unknown method + parse error
	}
	wantFailed := map[string]int64{
		"tools/call/" + toolOther: 1, // unknown tool
		methodOther:               2, // method not found + parse error
	}
	if len(requests) != len(wantRequests) {
		t.Errorf("request points = %v, want %v", requests, wantRequests)
	}
	if len(failed) != len(wantFailed) {
		t.Errorf("error points = %v, want %v", failed, wantFailed)
	}
	for k, v := range wantRequests {
		if requests[k] != v {
			t.Errorf("requests[%s] = %d, want %d (all: %v)", k, requests[k], v, requests)
		}
	}
	for k, v := range wantFailed {
		if failed[k] != v {
			t.Errorf("failed[%s] = %d, want %d (all: %v)", k, failed[k], v, failed)
		}
	}
	if durations != 2 {
		t.Errorf("duration points = %d, want one per tools/call", durations)
	}
}

// A scope refusal answers the client with refusal data, not an rpc error, so
// without the observation marking it, it would count as a success: the
// failure the finding is about would stay client-only.
func TestScopeRefusalCountedAsFailure(t *testing.T) {
	reader := useTestMetrics(t)
	var buf bytes.Buffer
	h := NewHandler(fakeProvider{scopeErr: RefusalError{Err: fmt.Errorf("%w: outside lease", ErrForbidden), Data: RefusalData{Code: "outside_lease_scope", LeaseID: "lease-1"}}})
	h.Logger = slog.New(slog.NewTextHandler(&buf, nil))

	resp := serveRPC(t, h, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"related_work","arguments":{}}}`)
	if resp.Error != nil {
		t.Fatalf("refusal must answer as data, not an rpc error: %#v", resp.Error)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	var refused int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != requestErrorsMetric {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				method, _ := dp.Attributes.Value(attrMethod)
				tool, _ := dp.Attributes.Value(attrTool)
				if method.AsString() == methodToolsCall && tool.AsString() == ToolRelatedWork {
					refused = dp.Value
				}
			}
		}
	}
	if refused != 1 {
		t.Errorf("refused tools/call error points = %d, want 1", refused)
	}
	out := buf.String()
	if !strings.Contains(out, "taskmcp: tool call refused") || !strings.Contains(out, "outside_lease_scope") {
		t.Errorf("refusal log = %q, want the refusal code named", out)
	}
	// The runbook promises the scrubbed reason, not only the typed code.
	if !strings.Contains(out, "outside lease") {
		t.Errorf("refusal log = %q, want the refusal reason named", out)
	}
}

// A tracing-enabled caller correlates with the endpoint: its inbound
// traceparent makes the tools/call span a child of the caller's span, in the
// caller's trace. Without the header the span stays a root span, and no other
// method gets a span at all.
func TestToolCallSpanContinuesCallerTrace(t *testing.T) {
	exp := useTestTracer(t)
	useTestPropagator(t)
	h := NewHandler(fakeProvider{scope: Scope{TaskID: "t1", Repo: "owner/repo", Number: 7}})
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"task_context","arguments":{"repo":"owner/repo"}}}`

	req := httptest.NewRequest(http.MethodPost, EndpointPath, strings.NewReader(body))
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
	if spans[0].SpanKind != trace.SpanKindServer {
		t.Errorf("span kind = %v, want server", spans[0].SpanKind)
	}
	if spans[0].Status.Code != codes.Unset {
		t.Errorf("span status = %v, want unset for a successful call", spans[0].Status.Code)
	}
	attrs := map[string]string{}
	for _, kv := range spans[0].Attributes {
		attrs[string(kv.Key)] = kv.Value.Emit()
	}
	if attrs["method"] != methodToolsCall || attrs["tool"] != ToolTaskContext || len(attrs) != 2 {
		t.Errorf("span attributes = %v, want exactly method and tool", attrs)
	}

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, EndpointPath, strings.NewReader(body)))
	spans = exp.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want 2", len(spans))
	}
	if spans[1].Parent.IsValid() {
		t.Errorf("span without traceparent has parent %s, want a root span", spans[1].Parent.SpanID())
	}

	// Only tools/call gets a span; other methods are counted without one.
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, EndpointPath, strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"initialize"}`)))
	if spans = exp.GetSpans(); len(spans) != 2 {
		t.Errorf("spans = %d, want initialize to add none", len(spans))
	}

	// A failing and a refused call both mark the span as an error; a refusal
	// without a typed code falls back to "unspecified". The status
	// description is scrubbed like the WARN record: provider error text can
	// be credential-shaped (TestHandlerLogsFailuresNotSuccesses) and must
	// not reach a tracing backend in clear text either. Assembled at runtime
	// so the literal never resembles a real credential to repository
	// scanners.
	token := "gh" + "p_" + strings.Repeat("a", 30)
	hFail := NewHandler(fakeProvider{contextErr: errors.New("scope failed for " + token)})
	hFail.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, EndpointPath, strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"task_context","arguments":{}}}`)))
	h2 := NewHandler(fakeProvider{scopeErr: RefusalError{Err: ErrForbidden}})
	h2.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, EndpointPath, strings.NewReader(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"task_context","arguments":{}}}`)))
	spans = exp.GetSpans()
	if len(spans) != 4 {
		t.Fatalf("spans = %d, want 4", len(spans))
	}
	for _, sp := range spans[2:] {
		if sp.Status.Code != codes.Error {
			t.Errorf("span %q status = %v, want error", sp.Name, sp.Status.Code)
		}
		if strings.Contains(sp.Status.Description, token) {
			t.Errorf("span %q status description = %q, credential-shaped text leaked", sp.Name, sp.Status.Description)
		}
	}
	if desc := spans[2].Status.Description; !strings.Contains(desc, "scope failed for") {
		t.Errorf("failing span status description = %q, want the scrubbed message kept", desc)
	}
	if desc := spans[3].Status.Description; !strings.Contains(desc, "scope refusal:") {
		t.Errorf("refused span status description = %q, want the refusal named", desc)
	}
}

func TestHandlerLogsFailuresNotSuccesses(t *testing.T) {
	// Assembled at runtime so the literal never resembles a real credential
	// to repository scanners.
	token := "gh" + "p_" + strings.Repeat("a", 30)

	var buf bytes.Buffer
	h := NewHandler(fakeProvider{scopeErr: errors.New("scope failed for " + token)})
	h.Logger = slog.New(slog.NewTextHandler(&buf, nil))

	serveRPC(t, h, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"related_work","arguments":{}}}`)
	out := buf.String()
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "taskmcp: rpc error") {
		t.Errorf("log = %q, want a WARN rpc error record", out)
	}
	if !strings.Contains(out, "method=tools/call") || !strings.Contains(out, "tool=related_work") {
		t.Errorf("log = %q, want the method and the tool named", out)
	}
	if strings.Contains(out, token) {
		t.Error("credential-shaped error text leaked into the log")
	}

	buf.Reset()
	h2 := NewHandler(fakeProvider{scope: Scope{TaskID: "t1", Repo: "owner/repo", Number: 7}})
	h2.Logger = slog.New(slog.NewTextHandler(&buf, nil))
	serveRPC(t, h2, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"task_context","arguments":{"repo":"owner/repo"}}}`)
	serveRPC(t, h2, `{"jsonrpc":"2.0","id":3,"method":"initialize"}`)
	if out := buf.String(); out != "" {
		t.Errorf("log = %q, want nothing for successful requests", out)
	}
}
