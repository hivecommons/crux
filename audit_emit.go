package crux

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// ErrorAuditSink is an AuditSink that can also report a failed write
// (hivecommons/crux#481). It is optional: a sink that implements only Record
// keeps working, and its records count as written because it has no way to
// say otherwise.
type ErrorAuditSink interface {
	AuditSink

	// RecordErr does what Record does and returns why the record was not
	// written. An emitter calls one of the two, never both. The contract is
	// Record's: safe for concurrent use and must not block, so a sink that
	// writes asynchronously reports an earlier write's failure on a later
	// call.
	RecordErr(actor, action, agentName string, fields map[string]any) error
}

// ErrNoAuditSink is what a forwarding ErrorAuditSink returns when it has no
// durable sink to forward to. EmitAudit counts it as no_sink, not a failure.
var ErrNoAuditSink = errors.New("no durable audit sink")

// Audit emit instrument. It sits on the global MeterProvider, OTel's
// delegating no-op until a host registers an SDK provider. The only attribute
// is the outcome: actor, action and agent name are caller-defined strings and
// would be unbounded.
const (
	auditInstrumentationName = "github.com/hivecommons/crux"

	auditRecordsMetric = "crux.audit.records"

	auditRecorded = "recorded"
	auditFailed   = "failed"
	auditNoSink   = "no_sink"

	// auditWarnInterval bounds how often a failing sink leaves a log record.
	auditWarnInterval = time.Minute
)

var attrAuditOutcome = attribute.Key("outcome")

func newAuditRecords(meter metric.Meter) metric.Int64Counter {
	// The constructor only fails on an invalid name; it is a constant here,
	// and the returned instrument is a usable no-op either way.
	records, _ := meter.Int64Counter(auditRecordsMetric,
		metric.WithDescription("Audit records emitted, by outcome."))
	return records
}

var globalAuditRecords = sync.OnceValue(func() metric.Int64Counter {
	return newAuditRecords(otel.Meter(auditInstrumentationName))
})

// auditWarnLimiter lets the first write failure be logged at once and later
// ones once per auditWarnInterval. The interval is not reset by a success, so
// a sink that fails intermittently cannot flood the log either.
type auditWarnLimiter struct {
	mu         sync.Mutex
	last       time.Time
	suppressed int
}

// allow reports whether a failure at now should be logged and, when it
// should, how many failures went unlogged since the last one that was.
func (l *auditWarnLimiter) allow(now time.Time) (suppressed int, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.last.IsZero() && now.Sub(l.last) < auditWarnInterval {
		l.suppressed++
		return 0, false
	}
	suppressed, l.suppressed, l.last = l.suppressed, 0, now
	return suppressed, true
}

var auditWarnings = &auditWarnLimiter{}

// EmitAudit hands one record to sink and makes the outcome observable: it
// counts it on crux.audit.records and logs a rate-limited Warn when an
// ErrorAuditSink reports a failed write. It returns nothing, because audit
// recording must never fail the operation being audited. A nil sink drops the
// record (counted as no_sink); a nil logger means slog.Default.
func EmitAudit(logger *slog.Logger, sink AuditSink, actor, action, agentName string, fields map[string]any) {
	var err error
	switch s := sink.(type) {
	case nil:
		err = ErrNoAuditSink
	case ErrorAuditSink:
		err = s.RecordErr(actor, action, agentName, fields)
	default:
		s.Record(actor, action, agentName, fields)
	}

	outcome := auditRecorded
	switch {
	case errors.Is(err, ErrNoAuditSink):
		outcome = auditNoSink
	case err != nil:
		outcome = auditFailed
	}
	globalAuditRecords().Add(context.Background(), 1, metric.WithAttributes(attrAuditOutcome.String(outcome)))

	if outcome != auditFailed {
		return
	}
	suppressed, ok := auditWarnings.allow(time.Now())
	if !ok {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	// fields is left out: it is the record's content, not the failure's.
	logger.Warn("audit record not written", "action", action, "agent", agentName, "err", err, "suppressed", suppressed)
}
