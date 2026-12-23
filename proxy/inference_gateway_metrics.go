package proxy

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/hivecommons/crux/inferencehealth"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Inference gateway fault instruments (hivecommons/crux#266). The health
// snapshot (inferencehealth.Store) keeps exactly one record per gateway — the
// last error's class, status and detail — so fault counts and rates were
// invisible: an operator could see that a gateway was failing right now, but
// not whether it failed twice today or two hundred times, and a transient
// fault that cleared between snapshots left no trace. These instruments sit,
// like the translator's (proxy/metrics.go), on the global providers, which are
// OTel's delegating no-ops until a host registers an SDK provider, so
// recording costs nothing by default. The snapshot itself stays the
// stdlib-only leaf's business; only the counting lives here.
//
// Attributes are bounded: the gateway name as configured (the route backend,
// a small fixed set from config, mirroring how agent.role is bounded in the
// kick instruments; gatewayNameUnknown when a fault arrives without one) and
// the error class from inferencehealth's closed enum. Never an endpoint URL,
// host, detail text or token.
const (
	gatewayErrorsMetric  = "crux.inference.gateway.errors"
	gatewayFailingMetric = "crux.inference.gateway.failing"

	gatewayNameUnknown = "unknown"
)

var (
	attrGateway    = attribute.Key("gateway")
	attrErrorClass = attribute.Key("error_class")
)

type gatewayMetrics struct {
	errors  metric.Int64Counter
	failing metric.Int64Gauge
}

func newGatewayMetrics(meter metric.Meter) gatewayMetrics {
	// Instrument constructors only fail on an invalid name or unit; both are
	// constants here, and the returned instrument is a usable no-op either way.
	errors, _ := meter.Int64Counter(gatewayErrorsMetric,
		metric.WithDescription("Inference gateway faults recorded by the proxy, by gateway and error class."))
	failing, _ := meter.Int64Gauge(gatewayFailingMetric,
		metric.WithDescription("1 while the named inference gateway is currently failing, 0 once it recovers."))
	return gatewayMetrics{errors: errors, failing: failing}
}

var globalGatewayMetrics = sync.OnceValue(func() gatewayMetrics {
	return newGatewayMetrics(otel.Meter(instrumentationName))
})

// boundedGatewayName maps a route backend onto the gateway attribute.
func boundedGatewayName(name string) string {
	if v := strings.TrimSpace(name); v != "" {
		return v
	}
	return gatewayNameUnknown
}

// countGatewayFault bumps the fault counter and marks the gateway failing.
func countGatewayFault(name, class string) {
	if strings.TrimSpace(class) == "" {
		class = inferencehealth.ClassOther
	}
	m := globalGatewayMetrics()
	ctx := context.Background()
	m.errors.Add(ctx, 1,
		metric.WithAttributes(attrGateway.String(boundedGatewayName(name)), attrErrorClass.String(class)))
	m.failing.Record(ctx, 1, metric.WithAttributes(attrGateway.String(boundedGatewayName(name))))
}

// countGatewayRecovery marks the gateway healthy again, so "currently
// failing" is derivable from metrics alone, matching the snapshot's
// semantics.
func countGatewayRecovery(name string) {
	globalGatewayMetrics().failing.Record(context.Background(), 0,
		metric.WithAttributes(attrGateway.String(boundedGatewayName(name))))
}

// recordGatewayFault records an upstream transport fault (DNS, connect,
// timeout) into the health snapshot and counts it. A nil error is not a
// fault, mirroring the store's own guard.
func (p *GitHubProxy) recordGatewayFault(backend, endpoint string, err error, at time.Time) {
	if err == nil {
		return
	}
	class, _ := inferencehealth.ClassifyError(err)
	countGatewayFault(backend, class)
	if p.gatewayHealth != nil {
		p.gatewayHealth.RecordEndpointError(backend, endpoint, err, at)
	}
}

// recordGatewayHTTPFault records an upstream error response into the health
// snapshot and counts it by the status's error class.
func (p *GitHubProxy) recordGatewayHTTPFault(backend, endpoint string, status int, detail string, at time.Time) {
	countGatewayFault(backend, inferencehealth.ClassifyHTTPStatus(status))
	if p.gatewayHealth != nil {
		p.gatewayHealth.RecordEndpointHTTPError(backend, endpoint, status, detail, at)
	}
}

// recordGatewayRecovery clears the gateway's health snapshot on a successful
// inference call and marks it healthy in the metrics.
func (p *GitHubProxy) recordGatewayRecovery(backend string) {
	countGatewayRecovery(backend)
	if p.gatewayHealth != nil {
		p.gatewayHealth.Clear(backend)
	}
}
