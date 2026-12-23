package agent

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

// Queued-kick instruments (hivecommons/crux#241). They mirror the SendKick
// instruments in kick_metrics.go: created on the global MeterProvider, which
// is OTel's delegating no-op until a host registers an SDK provider
// (crux/telemetry for the crux binary, pkg/tracing for hive), so recording
// costs nothing by default and starts exporting once one is set.
//
// The depth and oldest-wait gauges observe the live per-agent FIFOs through a
// registry of kick queues; a queue joins it in initLocked. Attributes are
// bounded enums only, reusing kick_metrics.go's agent.role and outcome keys:
// never kick IDs, caller messages or free text.

const (
	kickQueueDepthMetric   = "crux.agent.kick_queue.depth"
	kickQueueOldestMetric  = "crux.agent.kick_queue.oldest_wait"
	kickQueueWaitMetric    = "crux.agent.kick_queue.wait_time"
	kickQueueOutcomeMetric = "crux.agent.kick_queue.outcomes"

	// Fixed reasons for the queued-kick outcome counter: how a kick left the
	// queue. Callers' error strings never become attribute values.
	kickQueueReasonDelivered    = "delivered"
	kickQueueReasonCompleted    = "completed"
	kickQueueReasonQueueFull    = "queue_full"
	kickQueueReasonWaitTimeout  = "wait_timeout"
	kickQueueReasonTurnTimeout  = "turn_timeout"
	kickQueueReasonDeliverError = "deliver_error"
)

// kickQueueSnapshot is one agent's queue state at collection time.
type kickQueueSnapshot struct {
	role       string
	depth      int
	oldestWait time.Duration
}

// kickQueueMetrics holds the queued-kick instruments. The gauges are created
// alongside the histogram and counter so one constructor wires them all to
// the same meter.
type kickQueueMetrics struct {
	wait     metric.Float64Histogram
	outcomes metric.Int64Counter
}

// newKickQueueMetrics creates the queued-kick instruments on meter.
// snapshots feeds the depth and oldest-wait gauges; it returns nothing while
// no kick waits anywhere.
func newKickQueueMetrics(meter metric.Meter, snapshots func() []kickQueueSnapshot) kickQueueMetrics {
	// Instrument constructors only fail on an invalid name or unit; both are
	// constants here, and the returned instrument is a usable no-op either way.
	wait, _ := meter.Float64Histogram(kickQueueWaitMetric,
		metric.WithUnit("s"),
		metric.WithDescription("Time a queued kick waited from enqueue to delivery, by agent role."))
	outcomes, _ := meter.Int64Counter(kickQueueOutcomeMetric,
		metric.WithDescription("Queued kicks by agent role and reason they left the queue."))
	_, _ = meter.Float64ObservableGauge(kickQueueDepthMetric,
		metric.WithUnit("1"),
		metric.WithDescription("Kicks waiting undelivered, by agent role."),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			for _, s := range snapshots() {
				o.Observe(float64(s.depth), metric.WithAttributes(attrKickRole.String(s.role)))
			}
			return nil
		}))
	_, _ = meter.Float64ObservableGauge(kickQueueOldestMetric,
		metric.WithUnit("s"),
		metric.WithDescription("Age of the oldest kick still waiting, by agent role."),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			for _, s := range snapshots() {
				if s.oldestWait > 0 {
					o.Observe(s.oldestWait.Seconds(), metric.WithAttributes(attrKickRole.String(s.role)))
				}
			}
			return nil
		}))
	return kickQueueMetrics{wait: wait, outcomes: outcomes}
}

// kickQueueRegistry lists the live kick queues so the global gauges can
// observe them. A queue joins under its own mutex (initLocked); the snapshot
// walk copies the list under the registry mutex and only then takes each
// queue's mutex, so the two never nest.
var kickQueueRegistry = struct {
	mu     sync.Mutex
	queues []*kickQueue
}{}

// registerKickQueueForMetrics adds q to the gauge registry. It is called
// with q.mu held (initLocked), so it must not create instruments: see
// lockForEnqueue.
func registerKickQueueForMetrics(q *kickQueue) {
	kickQueueRegistry.mu.Lock()
	kickQueueRegistry.queues = append(kickQueueRegistry.queues, q)
	kickQueueRegistry.mu.Unlock()
}

// ensureKickQueueMetrics creates the global queued-kick instruments if they
// do not exist yet.
func ensureKickQueueMetrics() { _ = globalKickQueueMetrics() }

// lockForEnqueue creates the instruments, then locks q and initialises it.
// The order matters. The OTel SDK runs the gauge callbacks while it holds
// its pipeline mutex, and those callbacks take q.mu. Creating an instrument
// takes the same pipeline mutex. Creating instruments with q.mu held could
// therefore deadlock against a metric collection. The caller unlocks q.mu.
func (q *kickQueue) lockForEnqueue(ensureInstruments func()) {
	ensureInstruments()
	q.mu.Lock()
	q.initLocked()
}

var globalKickQueueMetrics = sync.OnceValue(func() kickQueueMetrics {
	return newKickQueueMetrics(otel.Meter(spanInstrumentationName), kickQueueRegistrySnapshots)
})

// kickQueueRegistrySnapshots reads every registered queue's per-agent state.
func kickQueueRegistrySnapshots() []kickQueueSnapshot {
	kickQueueRegistry.mu.Lock()
	queues := append([]*kickQueue(nil), kickQueueRegistry.queues...)
	kickQueueRegistry.mu.Unlock()
	now := time.Now()
	var out []kickQueueSnapshot
	for _, q := range queues {
		out = q.appendSnapshots(out, now)
	}
	return out
}

// appendSnapshots adds one snapshot per agent with kicks waiting. Called from
// the gauge callback, so it takes q.mu without any other mutex held.
func (q *kickQueue) appendSnapshots(out []kickQueueSnapshot, now time.Time) []kickQueueSnapshot {
	q.mu.Lock()
	defer q.mu.Unlock()
	for name, items := range q.pending {
		if len(items) == 0 {
			continue
		}
		s := kickQueueSnapshot{role: name, depth: len(items)}
		if st := q.statuses[items[0].id]; st != nil && !st.QueuedAt.IsZero() {
			s.oldestWait = now.Sub(st.QueuedAt)
		}
		out = append(out, s)
	}
	return out
}

// recordKickQueueOutcome counts one queued kick leaving the queue for reason.
func recordKickQueueOutcome(role, reason string) {
	globalKickQueueMetrics().recordOutcome(role, reason)
}

// recordKickQueueWait records how long a delivered kick waited.
func recordKickQueueWait(role string, waited time.Duration) {
	globalKickQueueMetrics().recordWait(role, waited)
}

func (k kickQueueMetrics) recordOutcome(role, reason string) {
	k.outcomes.Add(context.Background(), 1,
		metric.WithAttributes(attrKickRole.String(role), attrKickOutcome.String(reason)))
}

func (k kickQueueMetrics) recordWait(role string, waited time.Duration) {
	k.wait.Record(context.Background(), waited.Seconds(),
		metric.WithAttributes(attrKickRole.String(role)))
}
