package lanes

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/hivecommons/crux/logscrub"
	"github.com/nats-io/nats.go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Lane operation instruments (hivecommons/crux#252). They are created on the
// global MeterProvider, which is OTel's delegating no-op until a host
// registers an SDK provider (crux/telemetry for the crux binary), so recording
// costs nothing by default.
//
// Attributes are bounded enums only: the operation, the outcome, and the lane
// ID when it is one of the broker's configured lanes (laneUnknown otherwise,
// so caller input never becomes a label). Never project, group, receipt,
// message ID or free text.
const (
	instrumentationName = "github.com/hivecommons/crux/lanes"

	opDurationMetric   = "crux.lanes.operation.duration"
	opOutcomeMetric    = "crux.lanes.operations"
	pendingGaugeMetric = "crux.lanes.pending"

	laneUnknown = "unknown"

	opPublish = "publish"
	opReplay  = "replay"
	opClaim   = "claim"
	opAck     = "ack"
	opNack    = "nack"
	opRenew   = "renew"
	opRecover = "recover"

	outcomeOK          = "ok"
	outcomeEmpty       = "empty"
	outcomeInvalid     = "invalid"
	outcomeForbidden   = "forbidden"
	outcomeConflict    = "conflict"
	outcomeCursor      = "cursor"
	outcomeStale       = "stale"
	outcomeCapacity    = "capacity"
	outcomeUnavailable = "unavailable"
	outcomeCancelled   = "cancelled"
	outcomeTimeout     = "timeout"
	outcomeError       = "error"
)

var (
	attrOperation = attribute.Key("lane.operation")
	attrLane      = attribute.Key("lane.id")
	attrOutcome   = attribute.Key("outcome")
)

type laneMetrics struct {
	duration metric.Float64Histogram
	outcomes metric.Int64Counter
}

func newLaneMetrics(meter metric.Meter) laneMetrics {
	// Constructors only fail on an invalid name or unit; both are constants,
	// and the returned instrument is a usable no-op either way.
	duration, _ := meter.Float64Histogram(opDurationMetric,
		metric.WithUnit("s"),
		metric.WithDescription("Time a lane broker operation took, by operation, lane and outcome."))
	outcomes, _ := meter.Int64Counter(opOutcomeMetric,
		metric.WithDescription("Lane broker operations, by operation, lane and outcome."))
	return laneMetrics{duration: duration, outcomes: outcomes}
}

var globalLaneMetrics = sync.OnceValue(func() laneMetrics {
	return newLaneMetrics(otel.Meter(instrumentationName))
})

// operationOutcome maps a broker result onto the fixed outcome enum.
func operationOutcome(err error) string {
	switch {
	case err == nil:
		return outcomeOK
	case errors.Is(err, ErrEmpty):
		return outcomeEmpty
	case errors.Is(err, ErrInvalid):
		return outcomeInvalid
	case errors.Is(err, ErrForbidden):
		return outcomeForbidden
	case errors.Is(err, ErrConflict):
		return outcomeConflict
	case errors.Is(err, ErrCursor):
		return outcomeCursor
	case errors.Is(err, ErrStale):
		return outcomeStale
	case errors.Is(err, ErrCapacity):
		return outcomeCapacity
	case errors.Is(err, ErrUnavailable):
		return outcomeUnavailable
	case errors.Is(err, context.Canceled):
		return outcomeCancelled
	case errors.Is(err, context.DeadlineExceeded):
		return outcomeTimeout
	default:
		return outcomeError
	}
}

// laneLabel returns lane when it is configured on this broker, so an
// unauthenticated or mistyped lane ID cannot mint a new time series.
func (b *Broker) laneLabel(lane string) string {
	if _, ok := b.registry[lane]; ok {
		return lane
	}
	return laneUnknown
}

// observe records one operation. Call it deferred with the named error result:
//
//	defer b.observe(opPublish, lane, time.Now(), &err)
func (b *Broker) observe(operation, lane string, start time.Time, err *error) {
	m := b.metrics
	if m.outcomes == nil {
		// A Broker built without Open (tests) records on the global meter.
		m = globalLaneMetrics()
	}
	m.record(operation, b.laneLabel(lane), time.Since(start), *err)
}

func (m laneMetrics) record(operation, lane string, d time.Duration, err error) {
	attrs := metric.WithAttributes(attrOperation.String(operation), attrLane.String(lane),
		attrOutcome.String(operationOutcome(err)))
	ctx := context.Background()
	m.duration.Record(ctx, d.Seconds(), attrs)
	m.outcomes.Add(ctx, 1, attrs)
}

// registerPendingGauge exposes the queue-depth signal hivecommons/crux#252
// asked for: leases held but not yet acknowledged, per lane. The callback
// derives the count from the durable group state at collection time, so it
// survives broker restarts and stays correct across replicas instead of
// tracking a process-local delta. Only configured lanes are observed, and
// lane.id stays the sole attribute, so caller input never adds a series.
// Constructor and registration errors are dropped as in newLaneMetrics: they
// only arise from an invalid instrument name, which is a constant here.
func (b *Broker) registerPendingGauge(meter metric.Meter) {
	gauge, err := meter.Int64ObservableGauge(pendingGaugeMetric,
		metric.WithUnit("{lease}"),
		metric.WithDescription("Lane leases held but not acknowledged, by lane, summed over the lane's delivery groups."))
	if err != nil {
		return
	}
	reg, err := meter.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
		ctx, cancel := context.WithTimeout(ctx, b.cfg.Timeout)
		defer cancel()
		now := b.now().UTC()
		for _, lane := range b.cfg.Lanes {
			pending, ok := b.lanePending(ctx, lane.ID, lane.Groups, now)
			// A lane whose group state cannot be read is omitted for this
			// collection: reporting zero would pass a broken or busy queue
			// off as an empty one.
			if ok {
				o.ObserveInt64(gauge, pending, metric.WithAttributes(attrLane.String(lane.ID)))
			}
		}
		return nil
	}, gauge)
	if err != nil {
		return
	}
	b.pendingGauge = reg
}

// connectionHandlers log NATS disconnects, reconnects and async errors. With
// MaxReconnects(-1) an outage of any length is otherwise absorbed silently.
// Lines carry status and error only, never the server URL: NATS URLs can embed
// credentials, and the async error text is scrubbed. nats.go keeps only the
// last handler of each kind, so the broker's handlers chain whatever the
// caller set instead of replacing it. The logger is read per event, so a
// SetLogger after Open redirects connection logging too.
func connectionHandlers(logger func() *slog.Logger, callerOptions ...nats.Option) []nats.Option {
	var caller nats.Options
	for _, option := range callerOptions {
		if option != nil {
			_ = option(&caller)
		}
	}
	return []nats.Option{
		nats.DisconnectErrHandler(func(nc *nats.Conn, err error) {
			if err == nil {
				// A deliberate Close also disconnects; nothing to report.
				return
			}
			logger().Warn("lanes: broker connection lost; reconnecting", "status", "disconnected", "error", err)
			if caller.DisconnectedErrCB != nil {
				caller.DisconnectedErrCB(nc, err)
			} else if caller.DisconnectedCB != nil {
				caller.DisconnectedCB(nc)
			}
		}),
		nats.ReconnectHandler(func(nc *nats.Conn) {
			logger().Info("lanes: broker connection restored", "status", "reconnected")
			if caller.ReconnectedCB != nil {
				caller.ReconnectedCB(nc)
			}
		}),
		nats.ErrorHandler(func(nc *nats.Conn, sub *nats.Subscription, err error) {
			logger().Warn("lanes: broker error", "status", "async_error", "error", logscrub.ScrubString(err.Error()))
			if caller.AsyncErrorCB != nil {
				caller.AsyncErrorCB(nc, sub, err)
			}
		}),
	}
}
