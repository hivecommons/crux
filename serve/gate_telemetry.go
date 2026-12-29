package serve

import (
	"context"
	"sync"
	"time"

	crux "github.com/hivecommons/crux"
	"github.com/hivecommons/crux/gates"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Human-gate telemetry and the expiry sweep (hivecommons/crux#473). The
// instruments sit on the global MeterProvider like the request metrics, so
// they cost nothing until a host registers an SDK provider. The only
// attribute is status, answered or expired: never a gate id, subject, run,
// principal, answer or note. Log lines carry the gate id, the status and,
// on open, the timeout.
const (
	gatesOutcomeMetric    = "crux.gates.outcomes"
	gatesWaitMetric       = "crux.gates.wait.duration"
	gatesWaitingMetric    = "crux.gates.waiting"
	gatesOldestWaitMetric = "crux.gates.oldest_wait"

	// gateSweepLoop is the expiry sweep's name on Health.BackgroundLoops.
	gateSweepLoop = "GateExpirySweep"
	// defaultGateSweepInterval bounds how long an unpolled gate stays
	// waiting past its timeout.
	defaultGateSweepInterval = 30 * time.Second
)

var attrGateStatus = attribute.Key("status")

type gateMetrics struct {
	outcomes   metric.Int64Counter
	wait       metric.Float64Histogram
	waiting    metric.Int64Gauge
	oldestWait metric.Float64Gauge
}

func newGateMetrics(meter metric.Meter) gateMetrics {
	// Instrument constructors only fail on an invalid name or unit; both are
	// constants here, and the returned instrument is a usable no-op either way.
	outcomes, _ := meter.Int64Counter(gatesOutcomeMetric,
		metric.WithDescription("Human gates resolved, by answered or expired."))
	// People answer in minutes to days; the SDK's default boundaries stop
	// at under three hours in seconds.
	wait, _ := meter.Float64Histogram(gatesWaitMetric,
		metric.WithUnit("s"),
		metric.WithDescription("Time a human gate took from open to answer or expiry."),
		metric.WithExplicitBucketBoundaries(1, 10, 30, 60, 300, 900, 1800, 3600, 7200, 14400, 28800, 86400, 172800, 604800))
	waiting, _ := meter.Int64Gauge(gatesWaitingMetric,
		metric.WithDescription("Human gates waiting for an answer at the last expiry sweep."))
	oldestWait, _ := meter.Float64Gauge(gatesOldestWaitMetric,
		metric.WithUnit("s"),
		metric.WithDescription("Age of the oldest waiting human gate at the last expiry sweep."))
	return gateMetrics{outcomes: outcomes, wait: wait, waiting: waiting, oldestWait: oldestWait}
}

var globalGateMetrics = sync.OnceValue(func() gateMetrics {
	return newGateMetrics(otel.Meter(instrumentationName))
})

// resolved counts one gate resolution and how long the gate had waited.
func (m gateMetrics) resolved(status string, opened time.Time, at *time.Time) {
	attrs := metric.WithAttributes(attrGateStatus.String(status))
	ctx := context.Background()
	m.outcomes.Add(ctx, 1, attrs)
	if at != nil {
		m.wait.Record(ctx, at.Sub(opened).Seconds(), attrs)
	}
}

// observeGate records one durable gate change. An expiry is a Warn: the run
// the gate held is blocked and nobody came, and the line must reach the log
// with no events subscriber attached.
func (s *Server) observeGate(op string, rec gates.Record) {
	switch op {
	case gates.OpOpened:
		s.Logger.Info("crux serve: gate opened", "gate", rec.ID, "timeout", rec.Timeout)
	case gates.OpAnswered:
		globalGateMetrics().resolved(gates.StatusAnswered, rec.OpenedAt, rec.AnsweredAt)
		s.Logger.Info("crux serve: gate answered", "gate", rec.ID, "status", rec.Status)
	case gates.OpExpired:
		globalGateMetrics().resolved(gates.StatusExpired, rec.OpenedAt, rec.ExpiredAt)
		s.Logger.Warn("crux serve: gate expired with no answer", "gate", rec.ID, "status", rec.Status)
	}
}

// startGateSweep expires overdue gates now and then on every interval until
// ctx ends or the returned stop is called; stop waits for the loop. The
// gate observer must already be installed, so that the first sweep reports
// the gates that fell due while no server was running.
func (s *Server) startGateSweep(ctx context.Context) (stop func()) {
	if s.Gates == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.beatGateSweep(s.now())
	go func() {
		defer close(done)
		ticker := time.NewTicker(s.gateSweepInterval)
		defer ticker.Stop()
		var lastErr string
		for ctx.Err() == nil {
			lastErr = s.sweepGates(lastErr)
			s.beatGateSweep(s.now())
			select {
			case <-ctx.Done():
			case <-ticker.C:
			}
		}
	}()
	return func() {
		cancel()
		<-done
		s.beatGateSweep(time.Time{})
	}
}

// sweepGates runs one pass and returns its error text. A failure is logged
// only when it differs from the previous pass's, so one bad record does not
// write a line every interval.
func (s *Server) sweepGates(lastErr string) string {
	stats, err := s.Gates.Sweep()
	// Zero stats beside an error mean the gates could not be listed, which
	// is not the same as none waiting.
	if err == nil || stats != (gates.SweepStats{}) {
		m := globalGateMetrics()
		m.waiting.Record(context.Background(), int64(stats.Waiting))
		m.oldestWait.Record(context.Background(), stats.OldestWait.Seconds())
	}
	if err == nil {
		return ""
	}
	if msg := err.Error(); msg != lastErr {
		s.Logger.Warn("crux serve: gate expiry sweep", "err", msg)
		return msg
	}
	return lastErr
}

// beatGateSweep records the sweep's progress; the zero time means it is not
// running.
func (s *Server) beatGateSweep(at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gateSweptAt = at
}

// gateSweepStatus is the sweep's heartbeat while it runs.
func (s *Server) gateSweepStatus() (crux.BackgroundLoopStatus, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return crux.BackgroundLoopStatus{Name: gateSweepLoop, LastTick: s.gateSweptAt, Interval: s.gateSweepInterval}, !s.gateSweptAt.IsZero()
}
