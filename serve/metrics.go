package serve

import (
	"context"
	"log/slog"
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

// Serve request instruments (hivecommons/crux#126). Like the callback API's
// they sit on the global providers, which are OTel's delegating no-ops until a
// host registers an SDK provider, so recording costs nothing by default.
//
// Attributes are bounded: the HTTP method (standard set, else _OTHER), the mux
// route pattern (for example "GET /v1/agents/{name}", never the concrete path or
// an agent name; routeUnmatched when no route matched) and the status class.
// Never a path, token or body.
const (
	instrumentationName = "github.com/hivecommons/crux/serve"

	requestDurationMetric   = "crux.serve.request.duration"
	requestCountMetric      = "crux.serve.requests"
	authRejectionMetric     = "crux.serve.auth.rejections"
	droppedSubscriberMetric = "crux.serve.events.subscribers.dropped"

	routeUnmatched = "unmatched"

	statusClass1xx = "1xx"
	statusClass2xx = "2xx"
	statusClass3xx = "3xx"
	statusClass4xx = "4xx"
	statusClass5xx = "5xx"

	methodOther = "_OTHER"
)

// Why authenticate refused a request: a fixed enum, so the rejection counter's
// reason attribute stays bounded.
const (
	rejectProjectForbidden  = "project_forbidden"
	rejectNoTokenConfigured = "no_token_configured" // #nosec G101 -- rejection-reason label, not a credential
	rejectInvalidToken      = "missing_or_invalid_token"
)

var (
	attrReason      = attribute.Key("reason")
	attrMethod      = attribute.Key("method")
	attrRoute       = attribute.Key("route")
	attrStatusClass = attribute.Key("status_class")
)

// requestMetrics holds the serve request and auth rejection instruments, and
// the events-subscriber drop counter.
type requestMetrics struct {
	duration metric.Float64Histogram
	requests metric.Int64Counter
	// rejections counts requests authenticate refused with a 401. They never
	// reach instrument, which sits inside authenticate.
	rejections metric.Int64Counter
	// droppedSubscribers counts /v1/events subscribers dropped for lagging
	// past the event buffer (serve/events.go publish). The drop ends the stream
	// mid-2xx, so the request metrics record a success and this counter is
	// the only metric trace.
	droppedSubscribers metric.Int64Counter
}

func newRequestMetrics(meter metric.Meter) requestMetrics {
	// Instrument constructors only fail on an invalid name or unit; both are
	// constants here, and the returned instrument is a usable no-op either way.
	duration, _ := meter.Float64Histogram(requestDurationMetric,
		metric.WithUnit("s"),
		metric.WithDescription("Time crux serve took to answer a request."))
	requests, _ := meter.Int64Counter(requestCountMetric,
		metric.WithDescription("crux serve requests, by method, route pattern and status class."))
	rejections, _ := meter.Int64Counter(authRejectionMetric,
		metric.WithDescription("crux serve requests refused by authentication, by reason."))
	droppedSubscribers, _ := meter.Int64Counter(droppedSubscriberMetric,
		metric.WithDescription("crux serve /v1/events subscribers dropped for lagging past the event buffer."))
	return requestMetrics{duration: duration, requests: requests, rejections: rejections, droppedSubscribers: droppedSubscribers}
}

var globalRequestMetrics = sync.OnceValue(func() requestMetrics {
	return newRequestMetrics(otel.Meter(instrumentationName))
})

// statusRecorder captures the status a handler answered.
type statusRecorder struct {
	http.ResponseWriter
	status int
	// errMsg is the handler's message for a 5xx answer, left by writeError
	// so instrument's log line can carry the cause the client saw. Empty
	// for every other answer.
	errMsg string
}

// serverErrorRecorder is a ResponseWriter that keeps the handler's message
// for a 5xx answer; statusRecorder (and flushRecorder over it) implements it.
type serverErrorRecorder interface {
	recordServerError(msg string)
}

// recordServerError remembers the message of the first 5xx answer, matching
// the first-status-wins rule of WriteHeader: what the client saw is what
// gets logged.
func (w *statusRecorder) recordServerError(msg string) {
	if w.errMsg == "" {
		w.errMsg = msg
	}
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

// flushRecorder is a statusRecorder over a writer that can stream. The stream
// handlers type-assert http.Flusher and refuse a writer without one, so the
// wrapper must offer Flush only when the wrapped writer does.
type flushRecorder struct {
	*statusRecorder
	http.Flusher
}

func statusClass(status int) string {
	switch {
	case status >= 500:
		return statusClass5xx
	case status >= 400:
		return statusClass4xx
	case status >= 300:
		return statusClass3xx
	case status >= 200:
		return statusClass2xx
	default:
		return statusClass1xx
	}
}

// boundedMethod maps a client-supplied method onto the standard set, and
// everything else onto _OTHER, as OTel HTTP semconv does for
// http.request.method.
func boundedMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodOptions, http.MethodConnect, http.MethodTrace:
		return method
	default:
		return methodOther
	}
}

// instrument records one request's span, duration and count around next, and
// leaves one server-side log record for every 5xx answer. The span and the
// counters sit on the global providers, which are no-ops until a host
// registers an SDK provider — the stock deployment — so without the log line
// a failed request leaves nothing behind: the cause exists only in the
// response body and is gone when the client disconnects. It wraps the mux
// itself so the matched pattern is known once next returns. A nil logger
// discards.
func instrument(next http.Handler, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		// Correlate with the caller's trace (hivecommons/crux#239): extract
		// the W3C trace context (traceparent, baggage) from the inbound
		// headers before starting the server span, so a tracing-enabled
		// caller's request and crux's span land in one trace. A no-op when
		// no caller sends traceparent or no propagator is registered: the
		// span stays a root span exactly as before.
		rctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx, span := otel.Tracer(instrumentationName).Start(rctx, "serve", trace.WithSpanKind(trace.SpanKindServer))
		rec := &statusRecorder{ResponseWriter: w}
		var out http.ResponseWriter = rec
		if f, ok := w.(http.Flusher); ok {
			out = flushRecorder{rec, f}
		}
		// The mux records the matched pattern on the request it dispatches.
		req := r.WithContext(ctx)
		// A handler panic unwinds through here (net/http recovers it further
		// up), so record in a defer and count it as a 5xx; the panic then
		// continues untouched.
		returned := false
		defer func() {
			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}
			if !returned {
				status = http.StatusInternalServerError
				span.SetStatus(codes.Error, "handler panic")
			} else if status >= http.StatusInternalServerError {
				// OTel HTTP semconv: a server span is an error on 5xx only;
				// 4xx is the client's fault and stays unset.
				span.SetStatus(codes.Error, "")
			}
			route := req.Pattern
			if route == "" {
				route = routeUnmatched
			}
			attrs := []attribute.KeyValue{
				attrMethod.String(boundedMethod(r.Method)),
				attrRoute.String(route),
				attrStatusClass.String(statusClass(status)),
			}
			span.SetName(route)
			span.SetAttributes(attrs...)
			span.End()
			globalRequestMetrics().record(ctx, time.Since(start), attrs)
			// The 5xx log record is bounded like the metric attributes: the
			// route pattern (never the concrete path) and the status, plus
			// the message the handler already sent the client. 4xx is the
			// client's fault and stays out, as it does for the span.
			if status >= http.StatusInternalServerError && logger != nil {
				cause := rec.errMsg
				if !returned {
					cause = "handler panic"
				}
				logAttrs := []any{"route", route, "status", status}
				if cause != "" {
					logAttrs = append(logAttrs, "err", cause)
				}
				logger.Error("crux serve: request failed", logAttrs...)
			}
		}()
		next.ServeHTTP(out, req)
		returned = true
	})
}

// recordAuthRejection counts one 401 with only the bounded reason attribute.
func recordAuthRejection(ctx context.Context, reason string) {
	globalRequestMetrics().rejections.Add(ctx, 1, metric.WithAttributes(attrReason.String(reason)))
}

// recordDroppedSubscriber counts one /v1/events subscriber dropped for
// lagging past the buffer. publish runs on runtime callbacks with no request
// context, so it records on Background; the counter carries no attributes —
// a subscriber has no bounded identity to attach.
func recordDroppedSubscriber() {
	globalRequestMetrics().droppedSubscribers.Add(context.Background(), 1)
}

func (m requestMetrics) record(ctx context.Context, d time.Duration, attrs []attribute.KeyValue) {
	opt := metric.WithAttributes(attrs...)
	m.duration.Record(ctx, d.Seconds(), opt)
	m.requests.Add(ctx, 1, opt)
}
