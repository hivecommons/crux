package agent

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/hivecommons/crux/internal/testutil"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// useSharedPoolTestMetrics swaps the eviction counter onto a ManualReader-
// backed provider, the way the sandbox run metrics are tested.
func useSharedPoolTestMetrics(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	m := newSharedPoolMetrics(mp.Meter(spanInstrumentationName))
	prev := globalSharedPoolMetrics
	globalSharedPoolMetrics = func() sharedPoolMetrics { return m }
	t.Cleanup(func() {
		globalSharedPoolMetrics = prev
		_ = mp.Shutdown(context.Background())
	})
	return reader
}

// collectSharedPoolEvictionCauses returns the recorded eviction counts keyed
// by cause. Every point must carry the cause attribute and nothing else.
func collectSharedPoolEvictionCauses(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	counts := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != sharedPoolEvictionsMetric {
				t.Fatalf("unexpected metric %s exported", m.Name)
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s data type %T, want a sum", m.Name, m.Data)
			}
			for _, dp := range sum.DataPoints {
				attrs := dp.Attributes.ToSlice()
				if len(attrs) != 1 || attrs[0].Key != attrSharedPoolEvictionCause {
					t.Fatalf("eviction point carries attributes %v, want exactly cause", attrs)
				}
				cause, ok := dp.Attributes.Value(attrSharedPoolEvictionCause)
				if !ok {
					t.Fatalf("eviction point carries attributes %v, want a %s attribute", attrs, attrSharedPoolEvictionCause)
				}
				counts[cause.AsString()] += dp.Value
			}
		}
	}
	return counts
}

func TestSharedPoolRenewFailureCause(t *testing.T) {
	if got := sharedPoolRenewFailureCause(fmt.Errorf("renew: %w", ErrSharedSessionLeaseNotFound)); got != sharedPoolEvictionLeaseLost {
		t.Errorf("lease not found cause = %q, want %q", got, sharedPoolEvictionLeaseLost)
	}
	if got := sharedPoolRenewFailureCause(errors.New("dial tcp: connection refused")); got != sharedPoolEvictionRenewalFailed {
		t.Errorf("grace-elapsed cause = %q, want %q", got, sharedPoolEvictionRenewalFailed)
	}
}

// Every eviction path must count on crux.agent.shared_pool.evictions with
// exactly one cause attribute — no other attribute may leak in — and a
// guarded call that does not evict must not count at all.
func TestSharedPoolEvictionsCountedByCause(t *testing.T) {
	reader := useSharedPoolTestMetrics(t)

	// A Hub that no longer knows the lease evicts through the watcher and
	// counts as lease_lost — the fleet-wide Hub-outage path.
	pool := &recordingSharedSessionPool{renewFn: func(context.Context, string) error {
		return fmt.Errorf("renew: %w", ErrSharedSessionLeaseNotFound)
	}}
	m, a := newSharedPoolManager(t, pool)
	fastSharedPoolRenew(m)
	now := time.Now()
	a.StartedAt = &now
	a.LastKick = &now
	a.poolLeaseID = "lease-lost"
	m.mu.Lock()
	m.startSharedPoolLeaseWatcherLocked(a, "scanner", "lease-lost")
	m.mu.Unlock()
	testutil.EventuallyEvery(t, 2*time.Second, time.Millisecond, func() bool {
		m.mu.RLock()
		defer m.mu.RUnlock()
		return a.State == StateStopped && a.poolLeaseID == ""
	}, "lease-not-found did not evict the session")

	// The end of a turn reclaims an idle agent's slot and counts as idle.
	a.State = StateRunning
	a.poolLeaseID = "lease-turn"
	a.KickOutcome = KickOutcome{Kind: KickOutcomeEnded, At: now, KickAt: now}
	m.evictSharedPoolSessionAfterTurn("scanner", "lease-turn", a.KickOutcome)
	if a.State != StateStopped || a.poolLeaseID != "" {
		t.Fatalf("post-turn eviction did not fire: state=%q lease=%q", a.State, a.poolLeaseID)
	}

	// An operator stop ends the session and returns the lease, and counts as
	// operator_stopped so maintenance does not read as pool churn.
	a.State = StateRunning
	a.poolLeaseID = "lease-stop"
	if err := m.Stop("scanner"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if a.State != StateStopped || a.poolLeaseID != "" {
		t.Fatalf("stop did not evict: state=%q lease=%q", a.State, a.poolLeaseID)
	}

	counts := collectSharedPoolEvictionCauses(t, reader)
	if len(counts) != 3 {
		t.Fatalf("recorded causes %v, want exactly lease_lost, idle and operator_stopped", counts)
	}
	for _, cause := range []string{sharedPoolEvictionLeaseLost, sharedPoolEvictionIdle, sharedPoolEvictionOperatorStopped} {
		if counts[cause] != 1 {
			t.Errorf("evictions with cause %q = %d, want 1", cause, counts[cause])
		}
	}
}

// Guarded eviction attempts (unknown agent, mismatched lease, stale outcome,
// kick still delivering) must leave the counter untouched.
func TestSharedPoolEvictionGuardsDoNotCount(t *testing.T) {
	reader := useSharedPoolTestMetrics(t)
	pool := &recordingSharedSessionPool{}
	m, a := newSharedPoolManager(t, pool)
	now := time.Now()
	a.StartedAt = &now
	a.LastKick = &now
	a.poolLeaseID = "lease-guard"
	a.KickOutcome = KickOutcome{Kind: KickOutcomeEnded, At: now, KickAt: now}

	m.evictSharedPoolSession("ghost", "lease-guard", sharedPoolEvictionIdle)
	m.evictSharedPoolSession("scanner", "lease-other", sharedPoolEvictionIdle)
	stale := KickOutcome{Kind: KickOutcomeEnded, At: now.Add(-time.Minute), KickAt: now.Add(-time.Minute)}
	m.evictSharedPoolSessionAfterTurn("scanner", "lease-guard", stale)
	a.kickDelivering.Store(true)
	m.evictSharedPoolSessionAfterTurn("scanner", "lease-guard", a.KickOutcome)
	a.kickDelivering.Store(false)
	if a.State != StateRunning || a.poolLeaseID != "lease-guard" {
		t.Fatalf("guarded eviction fired: state=%q lease=%q", a.State, a.poolLeaseID)
	}
	if counts := collectSharedPoolEvictionCauses(t, reader); len(counts) != 0 {
		t.Fatalf("guarded evictions counted: %v", counts)
	}
}
