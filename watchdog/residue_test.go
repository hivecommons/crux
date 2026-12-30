package watchdog

import "testing"

// The residue tests close the below-floor branches the gate baselined
// (crux#595): auditActionFor's acting arm, and audit's nil-alerter arm
// (the alerter-set arm is exercised alongside it).

func TestAuditActionFor(t *testing.T) {
	for _, tc := range []struct {
		acting bool
		want   string
	}{
		{true, "restart"},
		{false, "restart" + observedSuffix},
	} {
		if got := auditActionFor("restart", tc.acting); got != tc.want {
			t.Errorf("auditActionFor(restart, %v) = %q, want %q", tc.acting, got, tc.want)
		}
	}
}

func TestAuditWritesWhenAnAlerterExists(t *testing.T) {
	alerter := newFakeAlerter()
	r := newTestReconciler(t, Settings{Mode: ModeObserve}, newFakeFleet("a1"), alerter, newFakeClock())
	r.audit("restart", "three crashes", "a1")
	entries := alerter.auditsFor("restart")
	if len(entries) != 1 {
		t.Fatalf("audit entries = %+v, want one", alerter.audits)
	}
	if entries[0].agent != "a1" || entries[0].detail != "three crashes" || entries[0].user != auditUser {
		t.Errorf("audit entry = %+v", entries[0])
	}
}

func TestAuditWithoutAnAlerterIsQuiet(t *testing.T) {
	// A literal nil Alerter, not a nil *fakeAlerter: a typed nil would
	// reach the AuditLog call and panic on the receiver's mutex.
	r := New(Settings{Mode: ModeObserve}, newFakeFleet("a1"), nil, testLogger())
	r.audit("restart", "three crashes", "a1")
}
