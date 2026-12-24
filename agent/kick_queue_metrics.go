package agent

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

// Queued-kick instruments (hivecommons/crux#241). They mirror kick_metrics.go:
// created on the global MeterProvider, which is OTel's delegating no-op until
// a host registers an SDK provider (crux/telemetry for the crux binary,
// pkg/tracing for hive), so recording costs nothing by default and starts
// exporting once one is set. kick_metrics.go covers the synchronous SendKick
// path; these cover the queued path — kicks that wait in an agent's FIFO
// (EnqueueKick, kick_queue.go) because the agent is busy or the sandbox
// concurrency cap is reached.
//
// Attributes are bounded enums only, reusing the kick attribute keys: the
// agent role (a configured agent name) and, on the outcome counter, a fixed
// reason enum. Never kick IDs, run ids or free text.
const (
	queuedKickDepthMetric      = "crux.agent.kick_queue.depth"
	queuedKickOldestWaitMetric = "crux.agent.kick_queue.oldest_wait"
	queuedKickWaitMetric       = "crux.agent.kick_queue.wait_time"
	queuedKickOutcomeMetric    = "crux.agent.kick_queue.outcomes"

	// Queued-kick outcome reasons. The full enum; nothing else may be
	// recorded as an outcome attribute.
	queuedKickDelivered    = "delivered"     // the prompt reached the agent
	queuedKickCompleted    = "completed"     // its turn ended and was classified
	queuedKickQueueFull    = "queue_full"    // EnqueueKick refused: FIFO at capacity
	queuedKickWaitTimeout  = "wait_timeout"  // the agent never became idle
	queuedKickTurnTimeout  = "turn_timeout"  // the delivered turn never ended
	queuedKickDeliverError = "deliver_error" // delivery itself failed
)

// queuedKickSnapshot is one agent's queue state, observed by the gauges.
type queuedKickSnapshot struct {
	role string
	// depth is how many kicks wait, undelivered, for the agent.
	depth int
	// oldestWait is how long the oldest waiting kick has waited.
	oldestWait time.Duration
}

// queuedKickMetrics holds the queued-kick instruments the queue records
// through: the enqueue-to-delivery wait histogram and the outcome counter.
// The depth and oldest-wait gauges are observable, fed by the callback
// registered in newQueuedKickMetrics, so they live only in that closure.
type queuedKickMetrics struct {
	wait     metric.Float64Histogram
	outcomes metric.Int64Counter
}

func newQueuedKickMetrics(meter metric.Meter, snapshots func() []queuedKickSnapshot) queuedKickMetrics {
	// Instrument constructors only fail on an invalid name or unit; both are
	// constants here, and the returned instrument is a usable no-op either way.
	depth, _ := meter.Int64ObservableGauge(queuedKickDepthMetric,
		metric.WithDescription("Kicks waiting, undelivered, in an agent's kick queue."))
	oldest, _ := meter.Float64ObservableGauge(queuedKickOldestWaitMetric,
		metric.WithUnit("s"),
		metric.WithDescription("How long the oldest undelivered kick has waited in an agent's kick queue."))
	wait, _ := meter.Float64Histogram(queuedKickWaitMetric,
		metric.WithUnit("s"),
		metric.WithDescription("Time queued kicks waited from enqueue to delivery."))
	outcomes, _ := meter.Int64Counter(queuedKickOutcomeMetric,
		metric.WithDescription("Queued kicks by agent role and outcome."))
	_, _ = meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		for _, s := range snapshots() {
			attrs := metric.WithAttributes(attrKickRole.String(s.role))
			o.ObserveInt64(depth, int64(s.depth), attrs)
			if s.depth > 0 {
				o.ObserveFloat64(oldest, s.oldestWait.Seconds(), attrs)
			}
		}
		return nil
	}, depth, oldest)
	return queuedKickMetrics{wait: wait, outcomes: outcomes}
}

// recordOutcome counts one queued kick that reached the given outcome.
func (k queuedKickMetrics) recordOutcome(role, outcome string) {
	k.outcomes.Add(context.Background(), 1,
		metric.WithAttributes(attrKickRole.String(role), attrKickOutcome.String(outcome)))
}

// recordWait records how long one delivered kick waited in the queue.
func (k queuedKickMetrics) recordWait(role string, wait time.Duration) {
	k.wait.Record(context.Background(), wait.Seconds(),
		metric.WithAttributes(attrKickRole.String(role)))
}

// kickQueueRegistry backs the global gauges: every queue that has taken at
// least one kick registers itself here (observeKickQueue). A sync.Map because
// registration runs while the caller may hold m.mu (the sandbox concurrency
// cap queues an over-cap kick with m.mu held), while the gauge callback walks
// the registry and then locks each queue's own mutex — a plain mutex shared
// by both sides could order those two locks against each other.
var kickQueueRegistry sync.Map // map[*kickQueue]struct{}

// observeKickQueue registers q as a snapshot source for the global depth
// gauges and makes sure the instruments exist. Idempotent; never call it with
// q.mu held.
func observeKickQueue(q *kickQueue) {
	kickQueueRegistry.Store(q, struct{}{})
	_ = globalQueuedKickMetrics()
}

// globalQueuedKickMetrics builds the queued-kick instruments on the global
// meter, with the registry as their snapshot source.
var globalQueuedKickMetrics = sync.OnceValue(func() queuedKickMetrics {
	return newQueuedKickMetrics(otel.Meter(spanInstrumentationName), registeredKickQueueSnapshots)
})

// registeredKickQueueSnapshots collects the per-agent queue state from every
// registered queue. The registry is walked first and each queue snapshot read
// after, so no registry lock is held while a queue's mutex is taken.
func registeredKickQueueSnapshots() []queuedKickSnapshot {
	var queues []*kickQueue
	kickQueueRegistry.Range(func(k, _ any) bool {
		queues = append(queues, k.(*kickQueue))
		return true
	})
	var out []queuedKickSnapshot
	for _, q := range queues {
		out = append(out, q.snapshot()...)
	}
	return out
}

// recordQueuedKickOutcome counts one settled or rejected queued kick.
func recordQueuedKickOutcome(role, outcome string) {
	globalQueuedKickMetrics().recordOutcome(role, outcome)
}

// recordQueuedKickWait records how long a delivered kick waited in queue.
func recordQueuedKickWait(role string, wait time.Duration) {
	globalQueuedKickMetrics().recordWait(role, wait)
}
