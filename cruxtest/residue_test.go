package cruxtest_test

import (
	"testing"

	"github.com/hivecommons/crux/cruxtest"
)

// The residue tests close the below-floor functions the gate baselined
// (crux#595): NewRingBuffer, which only other packages' suites called.
// Recorder.Methods is covered in recorder_test.go, with the Recorder's
// other tests.

func TestNewRingBuffer(t *testing.T) {
	rb := cruxtest.NewRingBuffer(2)
	rb.Write("one")
	rb.Write("two")
	rb.Write("three")
	if got := rb.Last(2); len(got) != 2 || got[0] != "two" || got[1] != "three" {
		t.Errorf("Last(2) = %v, want [two three]", got)
	}
	if got := rb.Count(); got != 2 {
		t.Errorf("Count() = %d, want 2", got)
	}
}
