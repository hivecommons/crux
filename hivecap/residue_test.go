package hivecap

import (
	"testing"
	"time"

	"github.com/hivecommons/crux/api/callback"
)

// The residue tests close the below-floor functions the gate baselined
// (crux#595): RecordWithCache (never called by this package's suite), and
// the KnowledgeAdviser ttl and logger defaults.

func TestUsageSinkRecordWithCache(t *testing.T) {
	// A nil sink must be a no-op, not a panic.
	UsageSink{}.RecordWithCache("a", "m", 1, 2, 3, 4)

	d := &direct{}
	s := New(d, 0)
	s.Usage.RecordWithCache("a", "m", 1, 2, 3, 4)
	if len(d.usage) != 1 {
		t.Fatalf("usage records = %d, want 1", len(d.usage))
	}
	rec := d.usage[0]
	if rec.Kind != callback.UsageKindGatewayCache || rec.Agent != "a" || rec.Model != "m" ||
		rec.InputTokens != 1 || rec.OutputTokens != 2 || rec.CacheRead != 3 || rec.CacheCreation != 4 {
		t.Errorf("usage record = %+v", rec)
	}
}

func TestKnowledgeAdviserTTLAndLoggerDefaults(t *testing.T) {
	k := NewKnowledgeAdviser(nil, nil, 0)
	if got := k.ttl(); got != DefaultKnowledgePolicyTTL {
		t.Errorf("ttl with TTL unset = %v, want %v", got, DefaultKnowledgePolicyTTL)
	}
	if got := k.logger(); got == nil {
		t.Error("logger with Logger unset = nil, want slog.Default()")
	}
	k.TTL = time.Minute
	if got := k.ttl(); got != time.Minute {
		t.Errorf("ttl with TTL set = %v, want 1m", got)
	}
}
