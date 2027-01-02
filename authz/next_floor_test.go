package authz

import (
	"fmt"
	"testing"
)

// Next-floor residue for the authz package (crux#595): NewShadow's
// non-positive capacity arm. A zero capacity must fall back to
// DefaultBufferEvents, not produce a ring that silently drops every event.

func TestNewShadowNonPositiveCapacityUsesTheDefault(t *testing.T) {
	for _, capacity := range []int{0, -3} {
		s, _ := newTestShadow(capacity)
		for i := range 3 {
			req := brokerRequest([]string{"a.go"}, testGuards)
			req.Resource.Branch = fmt.Sprintf("b%d", i)
			s.Observe(req, legacyAllow)
		}
		if got := len(s.Events()); got != 3 {
			t.Fatalf("NewShadow(%d) kept %d of 3 events, want 3 (DefaultBufferEvents ring)", capacity, got)
		}
	}
}
