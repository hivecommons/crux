package agent

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Shared agent pool instruments (hivecommons/crux#583). A pool eviction ends
// an agent's CLI session — killing its tmux session and marking the agent
// stopped — and until this counter existed the only traces it left were one
// stderr line and a marker string in the archived kick log, so an operator
// watching the documented signals could not tell an agent evicted because the
// Hub was unreachable from any other stopped agent. Like the kick instruments
// (agent/kick_metrics.go), these are created on the global MeterProvider,
// which is OTel's delegating no-op until a host registers an SDK provider,
// so recording costs nothing by default and starts exporting once one is set.
//
// Attributes are bounded enums only: the eviction's cause. Never agent names
// or free-text renewal errors.
const (
	sharedPoolEvictionsMetric = "crux.agent.shared_pool.evictions"

	// sharedPoolEvictionLeaseLost: the Hub answered that it no longer knows
	// the lease, so the slot was reclaimed under the agent.
	sharedPoolEvictionLeaseLost = "lease_lost"
	// sharedPoolEvictionRenewalFailed: renewals kept failing for
	// sharedPoolRenewGrace, typically a Hub outage or network partition.
	sharedPoolEvictionRenewalFailed = "renewal_failed"
	// sharedPoolEvictionIdle: the pool reclaimed an idle agent's slot, by the
	// watcher's idle path or at the end of a turn.
	sharedPoolEvictionIdle = "idle"
	// sharedPoolEvictionOperatorStopped: an operator stop ended the session
	// and returned the lease, like a sandbox run cancelled by an operator it
	// is counted separately so maintenance does not read as pool churn.
	sharedPoolEvictionOperatorStopped = "operator_stopped"
)

var attrSharedPoolEvictionCause = attribute.Key("cause")

// sharedPoolMetrics holds the pool's eviction instrument.
type sharedPoolMetrics struct {
	evictions metric.Int64Counter
}

func newSharedPoolMetrics(meter metric.Meter) sharedPoolMetrics {
	// Instrument constructors only fail on an invalid name; the name is a
	// constant here, and the returned instrument is a usable no-op either way.
	evictions, _ := meter.Int64Counter(sharedPoolEvictionsMetric,
		metric.WithDescription("Shared agent pool CLI session evictions, by cause."))
	return sharedPoolMetrics{evictions: evictions}
}

// globalSharedPoolMetrics is a var (not a plain OnceValue binding) so tests
// can swap in a ManualReader-backed provider, the same way the sandbox run
// metrics are tested.
var globalSharedPoolMetrics = sync.OnceValue(func() sharedPoolMetrics {
	return newSharedPoolMetrics(otel.Meter(spanInstrumentationName))
})

// recordSharedPoolEviction records one pool eviction of an agent's CLI session.
func recordSharedPoolEviction(cause string) {
	globalSharedPoolMetrics().evictions.Add(context.Background(), 1,
		metric.WithAttributes(attrSharedPoolEvictionCause.String(cause)))
}
