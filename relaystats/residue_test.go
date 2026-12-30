package relaystats

import "testing"

// The residue test closes the below-floor branch the gate baselined
// (crux#595): count's no-bucket arm, reached through Counts on a fresh
// reset.

func TestCountsStartAtZero(t *testing.T) {
	Reset()
	n407, n403, n503 := Counts()
	if n407 != 0 || n403 != 0 || n503 != 0 {
		t.Fatalf("counts after reset = %d %d %d, want zeros", n407, n403, n503)
	}
}
