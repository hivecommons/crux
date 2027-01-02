package taskmcp

import (
	"testing"
	"time"
)

// Next-floor residue for the taskmcp package (crux#595): withinWindow's
// degenerate inputs. A zero timestamp and a non-positive window are both
// outside every window, so a malformed or unconfigured neighbour is never
// reported as recent.

func TestWithinWindowRefusesDegenerateInputs(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	if withinWindow(time.Time{}, time.Hour, now) {
		t.Fatal("a zero timestamp must be outside the window")
	}
	if withinWindow(now, 0, now) {
		t.Fatal("a non-positive window must exclude everything")
	}
	if withinWindow(now, -time.Minute, now) {
		t.Fatal("a negative window must exclude everything")
	}
	// Contrast: a timestamp inside a real window is accepted.
	if !withinWindow(now.Add(-time.Minute), time.Hour, now) {
		t.Fatal("a timestamp one minute ago is inside a one-hour window")
	}
}
