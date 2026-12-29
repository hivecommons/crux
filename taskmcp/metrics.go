package taskmcp

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hivecommons/crux/logscrub"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// Task MCP request instruments (hivecommons/crux#462). Like the Serve API's
// (serve/metrics.go) they sit on the global providers, which are OTel's
// delegating no-ops until a host registers an SDK provider, so recording
// costs nothing by default — and, before this file, a failed tools/call left
// nothing behind at all: the cause existed only in the response body and was
// gone when the client disconnected.
//
// Attributes are bounded: the JSON-RPC method is mapped onto the fixed set
// this handler answers (every notification collapses to one value, anything
// it does not answer onto "other"), and the tool name onto the fixed enum
// this package declares, so a client cannot widen label cardinality. Never a
// token, a body or a path; the log record's error text and the span status
// description are scrubbed through logscrub, as telemetry/slog.go scrubs
// exported records, so no sink sees a credential another masks.
const (
	instrumentationName = "github.com/hivecommons/crux/taskmcp"

	requestCountMetric    = "crux.taskmcp.requests"
	requestErrorsMetric   = "crux.taskmcp.errors"
	requestDurationMetric = "crux.taskmcp.call.duration"

	// methodToolsCall is the one method that runs a tool; only it gets a
	// span, a duration and the tool attribute.
	methodToolsCall    = "tools/call"
	methodNotification = "notification"
	methodOther        = "other"
	toolOther          = "other"

	refusalCodeUnspecified = "unspecified"
)

var (
	attrMethod = attribute.Key("method")
	attrTool   = attribute.Key("tool")
)

// requestMetrics holds the endpoint's request, error and call-duration
// instruments.
type requestMetrics struct {
	requests metric.Int64Counter
	// errors counts requests the client was answered with a failure for:
	// an rpc error, or a scope refusal returned as refusal data rather than
	// as an error.
	errors   metric.Int64Counter
	duration metric.Float64Histogram
}

func newRequestMetrics(meter metric.Meter) requestMetrics {
	// Instrument constructors only fail on an invalid name or unit; both are
	// constants here, and the returned instrument is a usable no-op either way.
	requests, _ := meter.Int64Counter(requestCountMetric,
		metric.WithDescription("task MCP requests, by JSON-RPC method and tool."))
	errors, _ := meter.Int64Counter(requestErrorsMetric,
		metric.WithDescription("task MCP requests answered with a failure — rpc errors and scope refusals — by JSON-RPC method and tool."))
	duration, _ := meter.Float64Histogram(requestDurationMetric,
		metric.WithUnit("s"),
		metric.WithDescription("Time the task MCP endpoint took to answer a tools/call."))
	return requestMetrics{requests: requests, errors: errors, duration: duration}
}

var globalRequestMetrics = sync.OnceValue(func() requestMetrics {
	return newRequestMetrics(otel.Meter(instrumentationName))
})

// boundedMethod maps a client-supplied JSON-RPC method onto the fixed set
// this handler answers; every notification collapses to one value and
// anything else onto "other", so the counters' method attribute stays
// bounded the way serve/metrics.go bounds the HTTP method.
func boundedMethod(method string) string {
	switch method {
	case "initialize", "ping", "tools/list", methodToolsCall:
		return method
	}
	if strings.HasPrefix(method, "notifications/") {
		return methodNotification
	}
	return methodOther
}

// boundedTool maps a client-supplied tool name onto the fixed enum this
// package declares; a name outside it — including the empty name of a
// request whose params never carried one — is "other".
func boundedTool(tool string) string {
	switch tool {
	case ToolTaskContext, ToolRelatedWork, ToolCIHealth, ToolContextBundle,
		ToolRepoConventions, ToolDependencies, ToolHistory, ToolKnowledge:
		return tool
	}
	return toolOther
}

// observation is one request's instrumentation state: when it started, the
// context to record on (the tools/call span's, when there is one), the tool
// name callTool records once the params name one, and the refusal a scope
// check answered with — returned to the client as data, not as an rpc error,
// and invisible to the error paths without it.
type observation struct {
	start time.Time
	ctx   context.Context
	span  trace.Span
	tool  string
	// refused marks a scope refusal; refusalCode is its typed code and
	// refusalReason the reason text the client was answered with.
	refused       bool
	refusalCode   string
	refusalReason string
}

// setTool records the tool a tools/call named, for the error and duration
// attributes and the failure log record.
func (o *observation) setTool(tool string) {
	if o != nil {
		o.tool = tool
	}
}

// setRefusal records that the scope check refused the call, with the typed
// code and the reason text the client was answered with.
func (o *observation) setRefusal(code, reason string) {
	if o != nil {
		o.refused = true
		o.refusalCode = code
		o.refusalReason = reason
	}
}

// logger returns the handler's logger, or a discarding one, mirroring the
// callback server's optional Logger.
func (h *Handler) logger() *slog.Logger {
	if h.Logger != nil {
		return h.Logger
	}
	return slog.New(slog.DiscardHandler)
}

// beginObservation starts one request's instrumentation. A tools/call also
// starts a server span continued from the caller's W3C trace context
// (traceparent, baggage) — the same extraction crux serve's instrument does
// (hivecommons/crux#239) — and returns a request whose context carries the
// span, so provider work joins the caller's trace. No header, no registered
// propagator or a different method: no span, and the request is counted
// exactly as before.
func (h *Handler) beginObservation(r *http.Request, method string) (*http.Request, *observation) {
	obs := &observation{start: time.Now(), ctx: r.Context()}
	if method != methodToolsCall {
		return r, obs
	}
	rctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
	ctx, span := otel.Tracer(instrumentationName).Start(rctx, methodToolsCall, trace.WithSpanKind(trace.SpanKindServer))
	obs.span = span
	obs.ctx = ctx
	return r.WithContext(ctx), obs
}

// endObservation records the request: the request counter, and for a
// tools/call the duration histogram and the span's end. A request the client
// was answered with a failure — an rpc error, or a scope refusal returned as
// refusal data — is counted in the error counter and leaves one WARN record
// naming the method, the tool and the scrubbed error text — a refusal's
// reason, an rpc error's message — so the failure no longer exists only in
// the client's copy of the response. The span's status description carries
// the same text, scrubbed the same way, so neither sink sees a credential
// the other masks. A nil obs records nothing.
func (h *Handler) endObservation(obs *observation, method string, rpcErr *rpcError) {
	if obs == nil {
		return
	}
	bounded := boundedMethod(method)
	attrs := []attribute.KeyValue{attrMethod.String(bounded)}
	logAttrs := []any{"method", bounded}
	if method == methodToolsCall {
		tool := boundedTool(obs.tool)
		attrs = append(attrs, attrTool.String(tool))
		logAttrs = append(logAttrs, "tool", tool)
	}
	opts := metric.WithAttributes(attrs...)
	m := globalRequestMetrics()
	m.requests.Add(obs.ctx, 1, opts)
	if method == methodToolsCall {
		m.duration.Record(obs.ctx, time.Since(obs.start).Seconds(), opts)
	}
	if obs.span != nil {
		switch {
		case rpcErr != nil:
			obs.span.SetStatus(codes.Error, logscrub.ScrubString(rpcErr.Message))
		case obs.refused:
			obs.span.SetStatus(codes.Error, "scope refusal: "+logscrub.ScrubString(refusalCodeOrDefault(obs.refusalCode)+" "+obs.refusalReason))
		}
		obs.span.SetAttributes(attrs...)
		obs.span.End()
	}
	if rpcErr == nil && !obs.refused {
		return
	}
	m.errors.Add(obs.ctx, 1, opts)
	if rpcErr != nil {
		logAttrs = append(logAttrs, "code", rpcErr.Code, "err", logscrub.ScrubString(rpcErr.Message))
		h.logger().Warn("taskmcp: rpc error", logAttrs...)
		return
	}
	logAttrs = append(logAttrs, "code", refusalCodeOrDefault(obs.refusalCode), "err", logscrub.ScrubString(obs.refusalReason))
	h.logger().Warn("taskmcp: tool call refused", logAttrs...)
}

// observeFailure records a request whose body never yielded a valid JSON-RPC
// request: no span and no duration, only the counters and the failure log.
// A parse error leaves even the method unread, and a partially decoded one
// cannot be trusted, so the request counts as "other".
func (h *Handler) observeFailure(r *http.Request, rpcErr *rpcError) {
	h.endObservation(&observation{start: time.Now(), ctx: r.Context()}, "", rpcErr)
}

// refusalCodeOrDefault returns a refusal's typed code, or "unspecified" when
// the provider sent none.
func refusalCodeOrDefault(code string) string {
	if code == "" {
		return refusalCodeUnspecified
	}
	return code
}
