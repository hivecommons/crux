package substratebroker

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

// Broker request instruments (hivecommons/crux#175), following
// api/callback/metrics.go. They sit on the global providers, which are OTel's
// delegating no-ops until a host registers an SDK provider, so nothing is
// exported by default.
//
// Attributes are bounded enums only: the route kind, the status class and a
// refusal code derived from the status. Never the URL path or query (they
// carry the repo and branch), the bearer token or a body.
const (
	instrumentationName = "github.com/hivecommons/crux/sandbox/substratebroker"

	requestDurationMetric = "crux.substratebroker.request.duration"
	requestCountMetric    = "crux.substratebroker.requests"

	routePush    = "push"
	routePulls   = "pulls"
	routeUnknown = "unknown"

	codeNone           = "none"
	codeBadRequest     = "bad_request"
	codeUnauthorized   = "unauthorized"
	codeForbidden      = "forbidden"
	codeNotFound       = "not_found"
	codeMethodNotAllow = "method_not_allowed"
	codeTooLarge       = "too_large"
	codeUnprocessable  = "unprocessable"
	codeUnavailable    = "unavailable"
	codeOther          = "other"

	statusClass2xx = "2xx"
	statusClass4xx = "4xx"
	statusClass5xx = "5xx"
)

var (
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
		metric.WithDescription("Time the substrate broker took to answer a request."))
	requests, _ := meter.Int64Counter(requestCountMetric,
		metric.WithDescription("Substrate broker requests, by route, status class and refusal code."))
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
	case http.StatusForbidden:
		return codeForbidden
	case http.StatusNotFound:
		return codeNotFound
	case http.StatusMethodNotAllowed:
		return codeMethodNotAllow
	case http.StatusRequestEntityTooLarge:
		return codeTooLarge
	case http.StatusUnprocessableEntity:
		return codeUnprocessable
	case http.StatusServiceUnavailable:
		return codeUnavailable
	}
	if status >= 400 {
		return codeOther
	}
	return codeNone
}

// route names the request's route kind from a fixed set, never the raw path.
func route(r *http.Request) string {
	switch r.URL.Path {
	case PushPath:
		return routePush
	case PullsPath:
		return routePulls
	default:
		return routeUnknown
	}
}

// serveInstrumented records one request's duration, count and span around next.
func serveInstrumented(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
	start := time.Now()
	kind := route(r)
	// Correlate with the caller's trace (hivecommons/crux#239, #598):
	// extract the W3C trace context (traceparent, baggage) from the inbound
	// headers before starting the server span, so a tracing-enabled caller's
	// request and the broker's span land in one trace. A no-op without a
	// traceparent header or a registered propagator: the span stays a root
	// span exactly as before.
	rctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
	ctx, span := otel.Tracer(instrumentationName).Start(rctx, "broker", trace.WithSpanKind(trace.SpanKindServer))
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
			attrRoute.String(kind),
			attrStatusClass.String(statusClass(status)),
			attrCode.String(code),
		}
		if panicked {
			span.SetStatus(codes.Error, "handler panic")
		} else if status >= http.StatusInternalServerError {
			span.SetStatus(codes.Error, code)
		}
		span.SetName("broker." + kind)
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
