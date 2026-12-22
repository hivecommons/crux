package watchdog

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Watchdog action instruments (hivecommons/crux#265). The reconciler's
// actions — restarts, crash-loop escalations, liveness transitions — existed
// only as slog lines, so an operator could not answer "how many agents did
// the watchdog restart this hour?" without scraping and parsing logs, and the
// most operationally interesting lines are Info level, which the server's
// WARN default does not emit at all. Like the kick instruments
// (agent/kick_metrics.go), these are created on the global MeterProvider,
// which is OTel's delegating no-op until a host registers an SDK provider
// (crux/telemetry for the crux binary, pkg/tracing for hive), so recording
// costs nothing by default and starts exporting once one is set.
//
// Attributes are bounded enums only: the restart outcome and the PaneClass
// values of a transition. Never agent names, failure counts or free-text
// reasons.
const (
	watchdogRestartsMetric            = "crux.watchdog.restarts"
	watchdogEscalationsMetric         = "crux.watchdog.escalations"
	watchdogLivenessTransitionsMetric = "crux.watchdog.liveness.transitions"

	// Restart outcomes. wedged_timeout is counted when the reconciler
	// DETECTS a restart running past the hard timeout; the underlying
	// attempt may still return afterwards and record completed or failed
	// too, so the outcomes are signals about the restart path, not a
	// partition of attempts.
	restartOutcomeCompleted     = "completed"
	restartOutcomeFailed        = "failed"
	restartOutcomeWedgedTimeout = "wedged_timeout"

	// instrumentationName is the metric scope for this package, mirroring
	// agent/spanInstrumentationName.
	instrumentationName = "github.com/hivecommons/crux/watchdog"
)

var (
	attrRestartOutcome = attribute.Key("outcome")
	attrTransitionFrom = attribute.Key("from")
	attrTransitionTo   = attribute.Key("to")
)

// watchdogMetrics holds the reconciler's action instruments.
type watchdogMetrics struct {
	restarts    metric.Int64Counter
	escalations metric.Int64Counter
	transitions metric.Int64Counter
}

func newWatchdogMetrics(meter metric.Meter) watchdogMetrics {
	// Instrument constructors only fail on an invalid name; the names are
	// constants here, and the returned instrument is a usable no-op either way.
	restarts, _ := meter.Int64Counter(watchdogRestartsMetric,
		metric.WithDescription("Watchdog restart attempts by outcome: completed, failed, or detected wedged past the hard timeout."))
	escalations, _ := meter.Int64Counter(watchdogEscalationsMetric,
		metric.WithDescription("Crash-loop escalations to an operator pause."))
	transitions, _ := meter.Int64Counter(watchdogLivenessTransitionsMetric,
		metric.WithDescription("Agent liveness class transitions, by previous and new pane class."))
	return watchdogMetrics{restarts: restarts, escalations: escalations, transitions: transitions}
}

// globalWatchdogMetrics is a var (not a plain OnceValue binding) so tests can
// swap in a ManualReader-backed provider, the same way the sandbox run
// metrics are tested.
var globalWatchdogMetrics = sync.OnceValue(func() watchdogMetrics {
	return newWatchdogMetrics(otel.Meter(instrumentationName))
})

// recordRestartOutcome records one restart attempt's outcome.
func recordRestartOutcome(outcome string) {
	globalWatchdogMetrics().restarts.Add(context.Background(), 1,
		metric.WithAttributes(attrRestartOutcome.String(outcome)))
}

// recordCrashLoopEscalation records one crash-loop escalation to an operator
// pause. Only taken escalations count: observe mode reports the would-be
// pause, it does not take it.
func recordCrashLoopEscalation() {
	globalWatchdogMetrics().escalations.Add(context.Background(), 1)
}

// recordLivenessTransition records one pane-class transition. from must be a
// classified state; the caller skips an agent's first classification, whose
// previous class is the zero value and not part of the PaneClass vocabulary.
func recordLivenessTransition(from, to PaneClass) {
	globalWatchdogMetrics().transitions.Add(context.Background(), 1,
		metric.WithAttributes(attrTransitionFrom.String(string(from)), attrTransitionTo.String(string(to))))
}
