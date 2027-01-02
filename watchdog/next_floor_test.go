package watchdog

import (
	"context"
	"testing"
	"time"
)

// Next-floor residue for the watchdog package (crux#595):
// reportObservePauseLocked's suppressed arm. A dead-at-the-cap agent under
// observe mode produces the same would-pause verdict on every sweep; the
// second verdict inside the relog window must take the limiter's early
// return and write nothing.

func TestObserveModeWouldPauseReportedOncePerWindow(t *testing.T) {
	fleet := newFakeFleet("a1")
	fleet.setObs("a1", deadObs())
	clock := newFakeClock()
	alerter := newFakeAlerter()
	s := fastSettings()
	s.Mode = ModeObserve
	s.CrashLoopAfter = 2
	r := newTestReconciler(t, s, fleet, alerter, clock)

	// Seed a record already at the cap, as a heal-mode run would have left it.
	r.mu.Lock()
	r.recordLocked("a1").Failures = 2
	r.mu.Unlock()

	r.Tick(context.Background())
	r.Tick(context.Background())
	clock.Advance(10 * time.Second)
	r.Tick(context.Background())

	if fleet.pauseCount() != 0 {
		t.Fatal("observe mode must never pause")
	}
	if got := len(alerter.auditsFor(auditActionPause + observedSuffix)); got != 1 {
		t.Fatalf("three sweeps of one dead-at-the-cap agent wrote %d would-pause audits, want 1", got)
	}
}
