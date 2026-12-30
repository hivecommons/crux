package agentsmd

import (
	"strings"
	"testing"
)

// The residue test closes the below-floor function the gate baselined
// (crux#595): ForContributor, which only other packages' suites called.

func TestForContributor(t *testing.T) {
	kick := "house rules\n\n" + injectionPrecedence + "\n\nmore text"
	got := ForContributor(kick)
	if !strings.Contains(got, contributorWriteGateClause) {
		t.Errorf("rewritten kick lacks the contributor write-gate clause: %q", got)
	}
	if strings.Contains(got, inPodWriteGateClause) {
		t.Errorf("rewritten kick still names the in-pod path: %q", got)
	}
	if !strings.Contains(got, "house rules") || !strings.Contains(got, "more text") {
		t.Errorf("rewritten kick lost surrounding text: %q", got)
	}
	// A kick with no precedence statement passes through unchanged.
	if got := ForContributor("plain"); got != "plain" {
		t.Errorf("ForContributor(plain) = %q", got)
	}
}
