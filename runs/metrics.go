package runs

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/hivecommons/crux/runstate"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Contained-run lifecycle instruments (hivecommons/crux#280). They are
// created on the global MeterProvider, which is OTel's delegating no-op
// until a host registers an SDK provider (crux/telemetry for the crux
// binary, pkg/tracing for hive), so recording costs nothing by default
// and starts exporting once one is set.
//
// The attributes are bounded: the runstate terminal status the run finished
// with (completed, failed, cancelled, unfinished) and the kind of a runner
// turn signal that was not written (started, step, done), never a run id,
// repo, command or free-text reason.
const (
	// instrumentationName is the instrumentation scope of the run
	// lifecycle's metrics.
	instrumentationName = "github.com/hivecommons/crux/runs"

	runsDurationMetric       = "crux.runs.duration"
	runsOutcomeMetric        = "crux.runs.outcomes"
	runsSignalFailuresMetric = "crux.runs.signal_append_failures"
	runsStateWriteMetric     = "crux.runs.state_write_failures"
)

var (
	attrRunOutcome = attribute.Key("outcome")
	attrSignalKind = attribute.Key("kind")
	attrErrorClass = attribute.Key("error_class")
	attrStateWrite = attribute.Key("status")
)

// runMetrics holds the contained-run lifecycle instruments.
type runMetrics struct {
	duration       metric.Float64Histogram
	outcomes       metric.Int64Counter
	signalFailures metric.Int64Counter
	stateFailures  metric.Int64Counter
}

func newRunMetrics(meter metric.Meter) runMetrics {
	// Instrument constructors only fail on an invalid name or unit; both are
	// constants here, and the returned instrument is a usable no-op either way.
	duration, _ := meter.Float64Histogram(runsDurationMetric,
		metric.WithUnit("s"),
		metric.WithDescription("Time a contained run took from create to finish."))
	outcomes, _ := meter.Int64Counter(runsOutcomeMetric,
		metric.WithDescription("Contained runs and step sessions by their terminal runstate status."))
	signalFailures, _ := meter.Int64Counter(runsSignalFailuresMetric,
		metric.WithDescription("Runner turn signals that could not be appended, by signal kind."))
	stateFailures, _ := meter.Int64Counter(runsStateWriteMetric,
		metric.WithDescription("Run record status writes that failed, by intended status and error class."))
	return runMetrics{duration: duration, outcomes: outcomes, signalFailures: signalFailures, stateFailures: stateFailures}
}

var globalRunMetrics = sync.OnceValue(func() runMetrics {
	return newRunMetrics(otel.Meter(instrumentationName))
})

// observe counts one terminal outcome and its create-to-finish duration.
func (m runMetrics) observe(outcome string, d time.Duration) {
	attrs := metric.WithAttributes(attrRunOutcome.String(outcome))
	ctx := context.Background()
	m.duration.Record(ctx, d.Seconds(), attrs)
	m.outcomes.Add(ctx, 1, attrs)
}

// count counts one terminal outcome whose duration is not knowable: a run
// marked unfinished by a restart, or one whose record could not be written
// back at the end.
func (m runMetrics) count(outcome string) {
	m.outcomes.Add(context.Background(), 1, metric.WithAttributes(attrRunOutcome.String(outcome)))
}

// signalFailed counts one runner turn signal that was not written.
func (m runMetrics) signalFailed(kind string) {
	m.signalFailures.Add(context.Background(), 1, metric.WithAttributes(attrSignalKind.String(kind)))
}

// stateWriteFailed counts one run record write that failed, by the status it
// meant to record ("restarted_by" for the restart link-back) and error class.
func (m runMetrics) stateWriteFailed(status, class string) {
	m.stateFailures.Add(context.Background(), 1, metric.WithAttributes(attrStateWrite.String(status), attrErrorClass.String(class)))
}

// discardLogger is what a Service without a Logger writes to, so the
// lifecycle paths never nil-check (serve.Server does the same).
var discardLogger = slog.New(slog.DiscardHandler)

// logger is the service's Logger, or the discard one when none was set.
func (s *Service) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return discardLogger
}

// finished records one run's terminal outcome where finish classified it:
// the counter and, from the record the store just wrote, the
// create-to-finish duration (a record that could not be written back is
// counted without one, and the goroutine's own elapsed time says nothing
// about a run that outlived it). It also emits the Warn line an operator
// watching `crux serve` logs needs in order to see a failing fleet without
// scraping per-run state files: a run that failed (provisioning, launch,
// timeout, teardown) or ended unfinished. Completed and cancelled runs are
// the caller's own doing and stay off the log.
func (s *Service) finished(rec runstate.Record, recErr error, id, status, reason string) {
	if recErr != nil || rec.CreatedAt.IsZero() || rec.FinishedAt == nil {
		globalRunMetrics().count(status)
	} else {
		globalRunMetrics().observe(status, rec.FinishedAt.Sub(rec.CreatedAt))
	}
	switch status {
	case runstate.StatusFailed:
		s.logger().Warn("crux runs: run failed", "run", id, "reason", reason)
	case runstate.StatusUnfinished:
		s.logger().Warn("crux runs: run left unfinished", "run", id, "reason", reason)
	}
}

// reconciled records one run the boot reconcile marked unfinished: counted
// without a duration (the run's true duration ended with the previous
// process and is not knowable) and logged, so a restart that orphaned
// in-flight runs is visible in `crux serve` logs.
func (s *Service) reconciled(rec runstate.Record) {
	globalRunMetrics().count(runstate.StatusUnfinished)
	s.logger().Warn("crux runs: run was in flight at the last shutdown; marked unfinished", "run", rec.ID, "reason", rec.Reason)
}
