package agent

import (
	"context"
	"errors"
	"strings"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/hivecommons/crux/sandbox"
)

// Sandbox run instruments (hivecommons/crux#259). The kick counters measure
// SendKick delivery only; a sandboxed agent's real outcome completes
// asynchronously when its run ends, and nothing counted it. This counter is
// recorded once per completed run in the manager's run-completion path, so
// fleet-wide failure, timeout and publish-withheld rates exist as telemetry
// instead of only inside per-agent runs.jsonl files.
//
// Like the kick instruments, they are created on the global MeterProvider,
// which is OTel's delegating no-op until a host registers an SDK provider
// (crux/telemetry for the crux binary, pkg/tracing for hive), so recording
// costs nothing by default and starts exporting once one is set.
//
// Attributes are bounded enums only: the outcome, the timeout phase (on
// timed-out runs), the launcher's failure reason (on failed and timed-out
// runs that carry one, #488) and the publish disposition (when the run
// produced one). Never agent names, repo names, node names, issue/PR numbers,
// run ids or free text.
const (
	sandboxRunOutcomeMetric = "crux.sandbox.runs"

	sandboxRunSucceeded = "succeeded"
	sandboxRunTimedOut  = "timed_out"
	sandboxRunFailed    = "failed"
	sandboxRunCancelled = "cancelled"

	// sandboxPublishWithheldLabel is suffixed Label because the package
	// already has a sandboxPublishWithheld func (the human-readable reason
	// a run's commits were withheld) in sandbox_executor_publish.go.
	sandboxPublishPushed        = "pushed"
	sandboxPublishWithheldLabel = "pr_withheld"
	sandboxPublishRefused       = "pr_refused"

	// sandboxTimeoutPhaseOther collapses any TimeoutPhase the label projection
	// below does not know, so the timeout_phase attribute stays a bounded enum
	// even if a new phase wording ships before this list grows.
	sandboxTimeoutPhaseOther = "other"
	// sandboxFailReasonOther does the same for a FailReason the fail_reason
	// projection does not know.
	sandboxFailReasonOther = "other"
)

var (
	attrSandboxTimeoutPhase = attribute.Key("timeout_phase")
	attrSandboxFailReason   = attribute.Key("fail_reason")
	attrSandboxPublish      = attribute.Key("publish")
)

// sandboxRunMetrics holds the run outcome instrument.
type sandboxRunMetrics struct {
	outcomes metric.Int64Counter
}

func newSandboxRunMetrics(meter metric.Meter) sandboxRunMetrics {
	// Instrument constructors only fail on an invalid name; the name is a
	// constant here, and the returned instrument is a usable no-op either way.
	outcomes, _ := meter.Int64Counter(sandboxRunOutcomeMetric,
		metric.WithDescription("Completed sandbox runs by outcome, timeout phase, failure reason and publish disposition."))
	return sandboxRunMetrics{outcomes: outcomes}
}

// globalSandboxRunMetrics is a var (not a plain OnceValue binding) so tests can
// swap in a ManualReader-backed provider, the same way serve's request metrics
// are tested.
var globalSandboxRunMetrics = sync.OnceValue(func() sandboxRunMetrics {
	return newSandboxRunMetrics(otel.Meter(spanInstrumentationName))
})

// recordSandboxRunOutcome records one completed sandbox run. cancelled marks a
// run ended by an operator — a resume that cancelled the in-flight kick, or a
// pause, stop, removal or relaunch that cancelled the run's context — which
// the run record on disk deliberately skips (or, for a superseded agent,
// cannot write).
func recordSandboxRunOutcome(res SandboxKickResult, err error, cancelled bool) {
	globalSandboxRunMetrics().record(res, err, cancelled)
}

// sandboxRunOutcome maps a completed run onto the fixed outcome enum.
func sandboxRunOutcome(res SandboxKickResult, err error, cancelled bool) string {
	switch {
	case err == nil:
		return sandboxRunSucceeded
	case cancelled:
		return sandboxRunCancelled
	case res.TimedOut:
		return sandboxRunTimedOut
	default:
		return sandboxRunFailed
	}
}

// sandboxRunTimeoutPhaseLabel projects a run's TimeoutPhase onto the bounded
// timeout_phase label. TimeoutPhase itself is free text on the scheduling path
// (it embeds the scheduler's message), so only the fixed phase wordings pass
// through; the empty phase a timeout without one carries reads as the running
// phase, matching buildSandboxRun's own default.
func sandboxRunTimeoutPhaseLabel(phase string) string {
	switch {
	case phase == "" || phase == "running agent":
		return "running agent"
	case phase == "setting up then running agent",
		phase == "preparing workspace",
		phase == "verifying (publish gate)",
		phase == "publishing":
		return phase
	case strings.HasPrefix(phase, "scheduling"):
		return "scheduling"
	default:
		return sandboxTimeoutPhaseOther
	}
}

// sandboxRunFailReasonLabel projects a launcher's FailReason onto the fixed
// sandbox.FailReason enum. "" when the launcher reported none: the agent ran,
// or the failure is not one the launcher classifies.
func sandboxRunFailReasonLabel(reason string) string {
	switch reason {
	case "",
		sandbox.FailReasonNodeUnhealthy,
		sandbox.FailReasonWaitingForNode,
		sandbox.FailReasonJobNeverStarted,
		sandbox.FailReasonJobStartStalled,
		sandbox.FailReasonSetupFailed:
		return reason
	default:
		return sandboxFailReasonOther
	}
}

// sandboxRunPublish maps a run's publish disposition onto its fixed enum. ""
// when the run produced no publish signal: nothing to push, push not enabled,
// or it ended before the publish step. A review-only kick that made commits
// is not in that list: the executor withholds them (PRWithheld set, nil
// error), so it records pr_withheld like any other withheld run.
func sandboxRunPublish(res SandboxKickResult, err error) string {
	switch {
	case errors.Is(err, ErrSandboxTargetPRRefused):
		return sandboxPublishRefused
	case res.PRWithheld != "":
		return sandboxPublishWithheldLabel
	case res.PR != nil && res.PR.Number > 0, res.Broker != nil && res.Broker.Pushed:
		return sandboxPublishPushed
	default:
		return ""
	}
}

func (sm sandboxRunMetrics) record(res SandboxKickResult, err error, cancelled bool) {
	outcome := sandboxRunOutcome(res, err, cancelled)
	attrs := []attribute.KeyValue{attrKickOutcome.String(outcome)}
	if outcome == sandboxRunTimedOut {
		attrs = append(attrs, attrSandboxTimeoutPhase.String(sandboxRunTimeoutPhaseLabel(res.TimeoutPhase)))
	}
	if outcome == sandboxRunFailed || outcome == sandboxRunTimedOut {
		if reason := sandboxRunFailReasonLabel(res.Sandbox.FailReason); reason != "" {
			attrs = append(attrs, attrSandboxFailReason.String(reason))
		}
	}
	if publish := sandboxRunPublish(res, err); publish != "" {
		attrs = append(attrs, attrSandboxPublish.String(publish))
	}
	sm.outcomes.Add(context.Background(), 1, metric.WithAttributes(attrs...))
}
