package substratebridge

import (
	"net/http"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// Bridge request instruments (hivecommons/crux#175), following
// api/callback/metrics.go. They sit on the global providers, which are OTel's
// delegating no-ops until a host registers an SDK provider, so nothing is
// exported by default.
//
// Attributes are bounded enums only: the surface (bridge or kick), the route
// kind, the status class and a refusal code derived from the status. Never the
// URL path, the bearer token or a body.
const (
	instrumentationName = "github.com/hivecommons/crux/sandbox/substratebridge"

	requestDurationMetric = "crux.substratebridge.request.duration"
	requestCountMetric    = "crux.substratebridge.requests"

	surfaceBridge = "bridge"
	surfaceKick   = "kick"

	routeHealth       = "health"
	routeWorkspacePut = "workspace_put"
	routeWorkspaceGet = "workspace_get"
	routeRun          = "run"
	routeStop         = "stop"
	routeDone         = "done"
	routeUnknown      = "unknown"

	codeNone         = "none"
	codeBadRequest   = "bad_request"
	codeUnauthorized = "unauthorized"
	codeNotFound     = "not_found"
	codeConflict     = "conflict"
	codeInternal     = "internal"
	codeOther        = "other"

	statusClass2xx = "2xx"
	statusClass4xx = "4xx"
	statusClass5xx = "5xx"
)

var (
	attrSurface     = attribute.Key("surface")
	attrRoute       = attribute.Key("route")
	attrStatusClass = attribute.Key("status_class")
	attrCode        = attribute.Key("code")
)

type requestMetrics struct {
	duration metric.Float64Histogram
	requests metric.Int64Counter
}

func newRequestMetrics(meter metric.Meter) requestMetrics {
	// Instrument constructors only fail on an invalid name or unit; both are
	// constants here, and the returned instrument is a usable no-op either way.
	duration, _ := meter.Float64Histogram(requestDurationMetric,
		metric.WithUnit("s"),
		metric.WithDescription("Time the substrate bridge took to answer a request."))
	requests, _ := meter.Int64Counter(requestCountMetric,
		metric.WithDescription("Substrate bridge requests, by surface, route, status class and refusal code."))
	return requestMetrics{duration: duration, requests: requests}
}

var globalRequestMetrics = sync.OnceValue(func() requestMetrics {
	return newRequestMetrics(otel.Meter(instrumentationName))
})

// statusRecorder captures what a handler answered.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (w *statusRecorder) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusRecorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// Flush keeps the run stream's http.Flusher assertion working.
func (w *statusRecorder) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func statusClass(status int) string {
	switch {
	case status >= 500:
		return statusClass5xx
	case status >= 400:
		return statusClass4xx
	default:
		return statusClass2xx
	}
}

// refusalCode maps a status onto the fixed refusal code enum.
func refusalCode(status int) string {
	switch status {
	case http.StatusBadRequest:
		return codeBadRequest
	case http.StatusUnauthorized:
		return codeUnauthorized
	case http.StatusNotFound:
		return codeNotFound
	case http.StatusConflict:
		return codeConflict
	case http.StatusInternalServerError:
		return codeInternal
	}
	if status >= 400 {
		return codeOther
	}
	return codeNone
}

// route names the request's route kind from a fixed set, never the raw path.
func route(r *http.Request) string {
	switch {
	case r.URL.Path == PathHealth && r.Method == http.MethodGet:
		return routeHealth
	case r.URL.Path == PathWorkspace && r.Method == http.MethodPut:
		return routeWorkspacePut
	case r.URL.Path == PathWorkspace && r.Method == http.MethodGet:
		return routeWorkspaceGet
	case r.URL.Path == PathRun && r.Method == http.MethodPost:
		return routeRun
	case r.URL.Path == PathStop && r.Method == http.MethodPost:
		return routeStop
	case r.URL.Path == PathDone && r.Method == http.MethodPost:
		return routeDone
	default:
		return routeUnknown
	}
}

// serveInstrumented records one request's duration, count and span around next.
func serveInstrumented(surface string, w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
	start := time.Now()
	kind := route(r)
	// Correlate with the caller's trace (hivecommons/crux#599): extract the
	// W3C trace context (traceparent, baggage) from the inbound headers
	// before starting the server span, so a tracing-enabled caller's request
	// and the bridge's span land in one trace — the mirror of the Inject the
	// host-side bridge clients (sandbox/substrate_client.go, kubejob/copy.go)
	// write into every bridge request. A no-op without a traceparent header
	// or a registered propagator: the span stays a root span exactly as
	// before.
	rctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
	ctx, span := otel.Tracer(instrumentationName).Start(rctx, surface, trace.WithSpanKind(trace.SpanKindServer))
	rec := &statusRecorder{ResponseWriter: w}
	// A handler panic unwinds through here (net/http recovers it further up),
	// so the span and the counters are recorded in a defer and the request is
	// counted as a 5xx, as serve/metrics.go does; the panic then continues
	// untouched so net/http keeps aborting the connection.
	returned := false
	defer func() {
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		panicked := !returned
		if panicked {
			status = http.StatusInternalServerError
		}
		code := refusalCode(status)
		attrs := []attribute.KeyValue{
			attrSurface.String(surface),
			attrRoute.String(kind),
			attrStatusClass.String(statusClass(status)),
			attrCode.String(code),
		}
		if panicked {
			span.SetStatus(codes.Error, "handler panic")
		} else if status >= http.StatusInternalServerError {
			span.SetStatus(codes.Error, code)
		}
		span.SetName(surface + "." + kind)
		span.SetAttributes(attrs...)
		span.End()

		opt := metric.WithAttributes(attrs...)
		m := globalRequestMetrics()
		m.duration.Record(ctx, time.Since(start).Seconds(), opt)
		m.requests.Add(ctx, 1, opt)
	}()
	next(rec, r.WithContext(ctx))
	returned = true
}
