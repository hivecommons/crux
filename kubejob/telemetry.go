package kubejob

import (
	"context"
	"log/slog"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Instruments for what the launcher does about sick nodes (hivecommons/crux#488):
// the retry on another node and the job_never_started breaker. They are
// recorded here, not through Options.OnEvent, so a launcher nobody listens to
// is counted too. They are created on the global MeterProvider, a no-op until
// a host registers one. No node, Job or agent names: fail_reason is the only
// attribute, and it takes the two retryable sandbox.FailReason values.
const (
	instrumentationName = "github.com/hivecommons/crux/kubejob"

	nodeRetriesMetric       = "crux.sandbox.job.node_retries"
	breakerTripsMetric      = "crux.sandbox.job.node_breaker.trips"
	breakerAvoidancesMetric = "crux.sandbox.job.node_breaker.avoidances"
)

var attrFailReason = attribute.Key("fail_reason")

type nodeMetrics struct {
	retries    metric.Int64Counter
	trips      metric.Int64Counter
	avoidances metric.Int64Counter
}

func newNodeMetrics(meter metric.Meter) nodeMetrics {
	// Instrument constructors only fail on an invalid name; these are
	// constants, and the returned instrument is a usable no-op either way.
	retries, _ := meter.Int64Counter(nodeRetriesMetric,
		metric.WithDescription("Job attempts retried on another node, by the failed attempt's reason."))
	trips, _ := meter.Int64Counter(breakerTripsMetric,
		metric.WithDescription("Nodes tripped by the job_never_started breaker."))
	avoidances, _ := meter.Int64Counter(breakerAvoidancesMetric,
		metric.WithDescription("Tripped nodes excluded from a launch's placement, one per node per launch."))
	return nodeMetrics{retries: retries, trips: trips, avoidances: avoidances}
}

// globalNodeMetrics is a var so tests can swap in a ManualReader-backed provider.
var globalNodeMetrics = sync.OnceValue(func() nodeMetrics {
	return newNodeMetrics(otel.Meter(instrumentationName))
})

func (m nodeMetrics) retried(failReason string) {
	m.retries.Add(context.Background(), 1, metric.WithAttributes(attrFailReason.String(failReason)))
}

func (m nodeMetrics) tripped() { m.trips.Add(context.Background(), 1) }

func (m nodeMetrics) avoided() { m.avoidances.Add(context.Background(), 1) }

// log is where the launcher's records go: Options.Logger, else the default.
func (l *Launcher) log() *slog.Logger {
	if l.Options.Logger != nil {
		return l.Options.Logger
	}
	return slog.Default()
}
