package proxy

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// Tunnel and MITM request instruments (hivecommons/crux#242). The proxy's
// egress path — CONNECT tunnels, transparent (iptables-redirected) TLS,
// MITM'd requests and plain HTTP forwards — is the single egress leg for
// every agent's GitHub/API traffic, but it exported no counters, durations or
// spans: operators could read the logs yet see no refusal or failure rates on
// a dashboard, and the per-agent blocked-request tally lived only in memory
// to dedupe WARN logs. Like the inference translator's (proxy/metrics.go)
// these sit on the global providers, which are OTel's delegating no-ops
// until a host registers an SDK provider, so recording costs nothing by
// default.
//
// Attributes are bounded: a fixed leg kind, a fixed outcome enum and — on
// dial or client-TLS failures — the existing error-class enums
// (classifyDialError, classifyClientTLSError). The blocked-request counter
// carries a fixed denial-reason enum (the DenyReason* and
// plainForwardReason* codes plus the labels below). Never an agent name,
// host, SNI, path or URL.
const (
	tunnelDurationMetric = "crux.proxy.tunnel.duration"
	tunnelCountMetric    = "crux.proxy.tunnel.requests"
	blockedCountMetric   = "crux.proxy.blocked.requests"
)

// Egress leg kind: a fixed enum for the "kind" attribute. connect and
// transparent record one leg per inbound connection (tunnel, intercepted
// relay or refusal); mitm records one leg per request relayed on an
// intercepted connection; plain_forward one per forwarded plain HTTP request.
const (
	tunnelKindConnect      = "connect"
	tunnelKindTransparent  = "transparent"
	tunnelKindMITMRequest  = "mitm"
	tunnelKindPlainForward = "plain_forward"
)

// Outcome of one egress leg: a fixed enum for the "outcome" attribute.
const (
	tunnelOutcomeEstablished        = "established"
	tunnelOutcomeOK                 = "ok"
	tunnelOutcomeBlocked            = "blocked"
	tunnelOutcomeRefused            = "refused"
	tunnelOutcomeUpstreamDialFailed = "upstream_dial_failed"
	tunnelOutcomeTLSHandshakeFailed = "tls_handshake_failed"
	tunnelOutcomeForgeFailed        = "forge_failed"
	tunnelOutcomeClientError        = "client_error"
	tunnelOutcomeUpstreamError      = "upstream_error"
	tunnelOutcomeRateLimited        = "rate_limited"
)

// Denial reasons for the blocked-request counter beyond the DenyReason* and
// plainForwardReason* enums already fixed elsewhere: the refusals that had no
// code of their own. Bounded by construction — every caller passes one of
// these or an existing enum constant, never free text.
const (
	blockedReasonEgressPolicy = "egress_policy"
	blockedReasonSNIRefusal   = "sni_refused"
	blockedReasonRelayTarget  = "relay_target"
	blockedReasonPushGuard    = "push_guard"
	blockedReasonUnspecified  = "unspecified"
)

var (
	attrTunnelKind    = attribute.Key("kind")
	attrBlockedReason = attribute.Key("reason")
)

// attrErrorClass is shared with the gateway metrics
// (inference_gateway_metrics.go): one attribute key per semantic, package-wide.

type tunnelMetrics struct {
	duration metric.Float64Histogram
	requests metric.Int64Counter
	blocked  metric.Int64Counter
}

func newTunnelMetrics(meter metric.Meter) tunnelMetrics {
	// Instrument constructors only fail on an invalid name or unit; both are
	// constants here, and the returned instrument is a usable no-op either way.
	duration, _ := meter.Float64Histogram(tunnelDurationMetric,
		metric.WithUnit("s"),
		metric.WithDescription("Time the proxy spent on one egress leg: a tunnel, a MITM'd request or a plain forward."))
	requests, _ := meter.Int64Counter(tunnelCountMetric,
		metric.WithDescription("Proxy egress legs by kind and outcome: CONNECT tunnels, transparent TLS, MITM'd requests and plain forwards."))
	blocked, _ := meter.Int64Counter(blockedCountMetric,
		metric.WithDescription("Proxy requests refused by a policy gate, by denial reason."))
	return tunnelMetrics{duration: duration, requests: requests, blocked: blocked}
}

var globalTunnelMetrics = sync.OnceValue(func() tunnelMetrics {
	return newTunnelMetrics(otel.Meter(instrumentationName))
})

// recordBlockedRequest exports one policy refusal (#242): until now the
// per-agent blocked-request tally existed only in memory, to dedupe WARN
// logs, so policy-denial rates were invisible to dashboards.
func recordBlockedRequest(reason string) {
	if reason == "" {
		reason = blockedReasonUnspecified
	}
	globalTunnelMetrics().blocked.Add(context.Background(), 1,
		metric.WithAttributes(attrBlockedReason.String(reason)))
}

// tunnelResult carries how an egress leg ended from the leaf that decided it
// back to the handler that spanned the connection, so one connection records
// exactly one leg. The zero outcome means the default (the caller initializes
// it); leaves set it only on failure.
type tunnelResult struct {
	outcome  string
	errClass string
}

func (r *tunnelResult) set(outcome string) { r.outcome = outcome }

func (r *tunnelResult) setClass(outcome, errClass string) {
	r.outcome, r.errClass = outcome, errClass
}

// tunnelSpan is one server span over an egress leg, rooted like the inference
// translator's so an agent-side failure can be correlated with the proxy leg.
// finish ends the span and records the duration and count instruments; it is
// idempotent, so a hand-off cannot double-record.
type tunnelSpan struct {
	ctx   context.Context
	span  trace.Span
	kind  string
	start time.Time
	ended bool
}

func startTunnelSpan(name, kind string) *tunnelSpan {
	ctx, span := otel.Tracer(instrumentationName).Start(context.Background(), name,
		trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(attrTunnelKind.String(kind)))
	return &tunnelSpan{ctx: ctx, span: span, kind: kind, start: time.Now()}
}

// tunnelOutcomeIsError reports which outcomes mark the span an error: proxy-
// or upstream-side failures. A refusal or a block is the policy working as
// configured, and a client error is the caller's, so those leave the status
// unset (OTel HTTP semconv: 4xx is the client's fault, not the server's).
func tunnelOutcomeIsError(outcome string) bool {
	switch outcome {
	case tunnelOutcomeUpstreamDialFailed, tunnelOutcomeTLSHandshakeFailed,
		tunnelOutcomeForgeFailed, tunnelOutcomeUpstreamError:
		return true
	}
	return false
}

func (s *tunnelSpan) finish(outcome, errClass string) {
	if s == nil || s.ended {
		return
	}
	s.ended = true
	attrs := []attribute.KeyValue{
		attrTunnelKind.String(s.kind),
		attrOutcome.String(outcome),
	}
	if errClass != "" {
		attrs = append(attrs, attrErrorClass.String(errClass))
	}
	if tunnelOutcomeIsError(outcome) {
		s.span.SetStatus(codes.Error, "")
	}
	s.span.SetAttributes(attrs...)
	s.span.End()
	m := globalTunnelMetrics()
	opt := metric.WithAttributes(attrs...)
	m.duration.Record(s.ctx, time.Since(s.start).Seconds(), opt)
	m.requests.Add(s.ctx, 1, opt)
}
