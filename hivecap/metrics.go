package hivecap

import (
	"context"
	"errors"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/hivecommons/crux/api/callback"
)

// Policy refresh (crux#281) and inference route push (crux#498) instruments. Like the kick instruments in
// crux/agent they sit on the global providers, which are OTel's delegating
// no-ops until a host registers an SDK provider (crux/telemetry for the crux
// binary), so recording costs nothing by default and starts exporting once
// one is set.
//
// Attributes are bounded enums only: the outcome. Never the error text, which
// would turn the counter into one series per failure mode.
const (
	metricsInstrumentationName = "github.com/hivecommons/crux/hivecap"

	policyRefreshMetric = "crux.hivecap.policy.refresh"
	routePushMetric     = "crux.hivecap.inference.routes.pushes"

	refreshOK            = "ok"
	refreshNotConfigured = "not_configured"
	refreshError         = "error"

	pushDelivered     = "delivered"
	pushRefused       = "refused"
	pushNotConfigured = "not_configured"
	pushUnavailable   = "unavailable"
)

var attrOutcome = attribute.Key("outcome")

// policyMetrics holds the policy refresh instrument.
type policyMetrics struct {
	refreshes metric.Int64Counter
}

func newPolicyMetrics(meter metric.Meter) policyMetrics {
	// Instrument constructors only fail on an invalid name; the name is a
	// constant here, and the returned instrument is a usable no-op either way.
	refreshes, _ := meter.Int64Counter(policyRefreshMetric,
		metric.WithDescription("Hive policy snapshot refreshes by WatchPolicy, by outcome."))
	return policyMetrics{refreshes: refreshes}
}

var globalPolicyMetrics = sync.OnceValue(func() policyMetrics {
	return newPolicyMetrics(otel.Meter(metricsInstrumentationName))
})

// policyRefreshOutcome maps one refresh result onto the fixed outcome enum:
// ok on success; not_configured when hive answers that it has no policy
// capability and no snapshot was ever fetched (the nil seam that state stands
// in for); error for every other failure — including a capability dropped
// after a snapshot was fetched, since that snapshot is going stale.
func policyRefreshOutcome(err error, hadSnapshot bool) string {
	switch {
	case err == nil:
		return refreshOK
	case errors.Is(err, callback.ErrNotConfigured) && !hadSnapshot:
		return refreshNotConfigured
	default:
		return refreshError
	}
}

// routeMetrics holds the inference route push instrument.
type routeMetrics struct {
	pushes metric.Int64Counter
}

func newRouteMetrics(meter metric.Meter) routeMetrics {
	pushes, _ := meter.Int64Counter(routePushMetric,
		metric.WithDescription("Inference route pushes to hive by the sidecar runtime, by outcome."))
	return routeMetrics{pushes: pushes}
}

var globalRouteMetrics = sync.OnceValue(func() routeMetrics {
	return newRouteMetrics(otel.Meter(metricsInstrumentationName))
})

// routePushOutcome maps one route push result onto the fixed outcome enum;
// refused covers every answer hive itself gave that is not not_configured.
func routePushOutcome(err error) string {
	switch {
	case err == nil:
		return pushDelivered
	case errors.Is(err, callback.ErrNotConfigured):
		return pushNotConfigured
	case errors.Is(err, callback.ErrUnavailable):
		return pushUnavailable
	default:
		return pushRefused
	}
}

// recordRoutePush counts one push attempt's outcome.
func recordRoutePush(err error) {
	globalRouteMetrics().record(routePushOutcome(err))
}

func (m routeMetrics) record(outcome string) {
	m.pushes.Add(context.Background(), 1, metric.WithAttributes(attrOutcome.String(outcome)))
}

// recordPolicyRefresh counts one WatchPolicy attempt's outcome.
func recordPolicyRefresh(err error, hadSnapshot bool) {
	globalPolicyMetrics().record(policyRefreshOutcome(err, hadSnapshot))
}

func (m policyMetrics) record(outcome string) {
	m.refreshes.Add(context.Background(), 1, metric.WithAttributes(attrOutcome.String(outcome)))
}
