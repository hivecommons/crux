package cruxtest_test

import (
	"testing"

	"github.com/hivecommons/crux/cruxtest"
)

// The residue tests close the below-floor functions the gate baselined
// (crux#595): Recorder.Methods and NewRingBuffer, which only other
// packages' suites called.

func TestRecorderMethods(t *testing.T) {
	r := cruxtest.NewRecorder()
	r.AgentHasValidCredential("a1")
	r.RecordAudit("restart", "a1", nil)
	r.AgentHasValidCredential("a2")
	got := r.Methods()
	want := []string{"AgentHasValidCredential", "RecordAudit", "AgentHasValidCredential"}
	if len(got) != len(want) {
		t.Fatalf("Methods() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Methods() = %v, want %v", got, want)
		}
	}
	if m := cruxtest.NewRecorder().Methods(); len(m) != 0 {
		t.Errorf("Methods() on a fresh recorder = %v, want empty", m)
	}
}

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
