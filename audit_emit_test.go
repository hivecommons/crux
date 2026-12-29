package crux

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

type plainAuditSink struct{ records int }

func (p *plainAuditSink) Record(string, string, string, map[string]any) { p.records++ }

type errAuditSink struct {
	plainAuditSink
	err   error
	calls int
}

func (e *errAuditSink) RecordErr(string, string, string, map[string]any) error {
	e.calls++
	return e.err
}

// forwardingAuditSink passes on the downstream's outcome, as serve's tee does.
type forwardingAuditSink struct {
	plainAuditSink
	next ErrorAuditSink
}

func (f *forwardingAuditSink) RecordErr(actor, action, agentName string, fields map[string]any) error {
	return f.next.RecordErr(actor, action, agentName, fields)
}

// auditOutcomes collects crux.audit.records by outcome, failing on any other
// attribute: the rest of a record is caller-defined and unbounded.
func auditOutcomes(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != auditRecordsMetric {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s is %T, want an int64 sum", m.Name, m.Data)
			}
			for _, dp := range sum.DataPoints {
				v, ok := dp.Attributes.Value(attrAuditOutcome)
				if !ok || dp.Attributes.Len() != 1 {
					t.Fatalf("attributes = %v, want outcome only", dp.Attributes.ToSlice())
				}
				out[v.AsString()] += dp.Value
			}
		}
	}
	return out
}

func TestEmitAuditCountsOutcomesAndWarnsOnFailure(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	records := newAuditRecords(mp.Meter(auditInstrumentationName))
	prevRecords, prevWarnings := globalAuditRecords, auditWarnings
	globalAuditRecords = sync.OnceValue(func() metric.Int64Counter { return records })
	auditWarnings = &auditWarnLimiter{}
	t.Cleanup(func() {
		globalAuditRecords, auditWarnings = prevRecords, prevWarnings
		_ = mp.Shutdown(context.Background())
	})

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	emit := func(sink AuditSink) {
		EmitAudit(logger, sink, "alice", AuditToolApproval, "quality", Fields("tool", "secret-field"))
	}

	plain := &plainAuditSink{}
	healthy := &errAuditSink{}
	emit(plain)
	emit(healthy)
	emit(nil)
	emit(&errAuditSink{err: ErrNoAuditSink})
	if logs.Len() != 0 {
		t.Fatalf("logged without a failed write: %s", logs.String())
	}

	broken := &errAuditSink{err: errors.New("disk full")}
	emit(broken)
	emit(&forwardingAuditSink{next: broken})

	if plain.records != 1 || healthy.calls != 1 || healthy.records != 0 {
		t.Errorf("plain.Record = %d, healthy RecordErr = %d, Record = %d; want 1, 1, 0", plain.records, healthy.calls, healthy.records)
	}
	got := auditOutcomes(t, reader)
	want := map[string]int64{auditRecorded: 2, auditNoSink: 2, auditFailed: 2}
	for outcome, n := range want {
		if got[outcome] != n {
			t.Errorf("outcome %s = %d, want %d (all: %v)", outcome, got[outcome], n, got)
		}
	}
	line := logs.String()
	if strings.Count(line, "audit record not written") != 1 {
		t.Fatalf("want one rate-limited Warn, got %q", line)
	}
	for _, s := range []string{"level=WARN", "action=tool_approval", "agent=quality", "disk full"} {
		if !strings.Contains(line, s) {
			t.Errorf("Warn %q lacks %q", line, s)
		}
	}
	if strings.Contains(line, "secret-field") {
		t.Errorf("Warn carries record fields: %q", line)
	}
}

func TestAuditWarnLimiter(t *testing.T) {
	var l auditWarnLimiter
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, ok := l.allow(start); !ok {
		t.Fatal("first failure not logged")
	}
	for range 3 {
		if _, ok := l.allow(start.Add(auditWarnInterval - time.Second)); ok {
			t.Fatal("logged again inside the interval")
		}
	}
	if suppressed, ok := l.allow(start.Add(auditWarnInterval)); !ok || suppressed != 3 {
		t.Fatalf("after the interval: suppressed=%d ok=%v, want 3 true", suppressed, ok)
	}
}
