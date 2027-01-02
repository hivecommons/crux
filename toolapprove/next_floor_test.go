package toolapprove

import "testing"

// Next-floor residue for the toolapprove package (crux#595): IsLocalWrite's
// miss arm and charge's over-budget arm.

func TestIsLocalWriteRefusesANonEditorTool(t *testing.T) {
	for _, tool := range []string{"Read", "Grep", "bash", "", "web_search"} {
		if IsLocalWrite(tool) {
			t.Errorf("IsLocalWrite(%q) = true, want false", tool)
		}
	}
	// The name is normalized before the match, so a padded editor still
	// answers true — the contrast that makes the misses above meaningful.
	if !IsLocalWrite("  Write ") {
		t.Error("IsLocalWrite must trim and lowercase its input")
	}
}

// charge spends the shell-work budget: once a call pushes it negative the
// analysis is over budget and every later charge reports it.
func TestChargeFlagsTheOverBoundBudget(t *testing.T) {
	a := &rmAnalysis{budget: 4}
	if !a.charge(3) {
		t.Fatal("3 of 4 bytes must leave budget")
	}
	if a.charge(2) {
		t.Fatal("5 of 4 bytes must be over bound")
	}
	if !a.overBound {
		t.Fatal("the over-bound flag must latch once the budget goes negative")
	}
	if a.charge(0) {
		t.Fatal("a spent budget stays over bound even for a zero charge")
	}
}
