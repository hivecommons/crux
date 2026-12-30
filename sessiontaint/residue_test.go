package sessiontaint

import "testing"

// The residue tests close the below-floor branches the gate baselined
// (crux#595): recoverQuiet's panic arm, and originOrDefault's empty arm.

func TestRecoverQuietAbsorbsAPanic(t *testing.T) {
	o := New(Options{Enabled: true})
	before := func() uint64 {
		o.mu.Lock()
		defer o.mu.Unlock()
		return o.panics
	}()
	if before != 0 {
		t.Fatalf("panics starts at %d", before)
	}
	func() {
		defer o.recoverQuiet()
		panic("boom")
	}()
	if after := func() uint64 {
		o.mu.Lock()
		defer o.mu.Unlock()
		return o.panics
	}(); after != 1 {
		t.Fatalf("panics after a recovered panic = %d, want 1", after)
	}
}

func TestOriginOrDefault(t *testing.T) {
	if got := originOrDefault(""); got != unspecifiedOrigin {
		t.Errorf("originOrDefault(\"\") = %q, want %q", got, unspecifiedOrigin)
	}
	if got := originOrDefault("relay"); got != "relay" {
		t.Errorf("originOrDefault(relay) = %q", got)
	}
}
