package checkout

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Create instruments (hivecommons/crux#273), following agent/kick_metrics.go:
// they are created on the global MeterProvider, which is OTel's delegating
// no-op until a host registers an SDK provider (crux/telemetry for the crux
// binary), so recording costs nothing by default and starts exporting once
// one is set.
//
// Attributes are bounded enums only: the outcome, derived from this package's
// sentinel errors. Never repo URLs, owners or commit ids as attributes.
const (
	instrumentationName = "github.com/hivecommons/crux/checkout"

	createDurationMetric = "crux.checkout.duration"
	createOutcomeMetric  = "crux.checkout.outcomes"

	// spanCreateName is the span Service.Create opens on the global tracer,
	// so a clone that runs for minutes is visible in flight instead of only
	// after the handler answers.
	spanCreateName = "checkout.create"

	outcomeCreated      = "created"
	outcomeBadRequest   = "bad_request"
	outcomeAboveCeiling = "above_ceiling"
	outcomeRepoRefused  = "repo_refused"
	outcomeGitError     = "git_error"
	outcomeSHAMismatch  = "sha_mismatch"
	outcomeTooLarge     = "too_large"
	outcomeUnsupported  = "unsupported"
	outcomeError        = "error"
)

var attrOutcome = attribute.Key("outcome")

// createMetrics holds the two Create instruments.
type createMetrics struct {
	duration metric.Float64Histogram
	outcomes metric.Int64Counter
}

func newCreateMetrics(meter metric.Meter) createMetrics {
	// Instrument constructors only fail on an invalid name or unit; both are
	// constants here, and the returned instrument is a usable no-op either way.
	duration, _ := meter.Float64Histogram(createDurationMetric,
		metric.WithUnit("s"),
		metric.WithDescription("Time Service.Create took to clone, pin and cap-check a checkout."))
	outcomes, _ := meter.Int64Counter(createOutcomeMetric,
		metric.WithDescription("Checkouts handled by Service.Create, by outcome."))
	return createMetrics{duration: duration, outcomes: outcomes}
}

var globalCreateMetrics = sync.OnceValue(func() createMetrics {
	return newCreateMetrics(otel.Meter(instrumentationName))
})

// createOutcome maps a Create result onto the fixed outcome enum.
// ErrAboveCeiling is checked before its wrapper ErrBadRequest: the specific
// refusal is the useful label.
func createOutcome(err error) string {
	switch {
	case err == nil:
		return outcomeCreated
	case errors.Is(err, ErrAboveCeiling):
		return outcomeAboveCeiling
	case errors.Is(err, ErrBadRequest):
		return outcomeBadRequest
	case errors.Is(err, ErrForbidden):
		return outcomeRepoRefused
	case errors.Is(err, ErrGit):
		return outcomeGitError
	case errors.Is(err, ErrMismatch):
		return outcomeSHAMismatch
	case errors.Is(err, ErrTooLarge):
		return outcomeTooLarge
	case errors.Is(err, ErrUnsupported):
		return outcomeUnsupported
	default:
		return outcomeError
	}
}

// recordCreate records one Create call's duration and outcome.
func recordCreate(start time.Time, err error) {
	globalCreateMetrics().record(time.Since(start), err)
}

func (m createMetrics) record(d time.Duration, err error) {
	attrs := metric.WithAttributes(attrOutcome.String(createOutcome(err)))
	ctx := context.Background()
	m.duration.Record(ctx, d.Seconds(), attrs)
	m.outcomes.Add(ctx, 1, attrs)
}
