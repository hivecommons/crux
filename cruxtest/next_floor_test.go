package cruxtest_test

import (
	"testing"

	"github.com/hivecommons/crux/cruxtest"
)

// Next-floor residue for the cruxtest package (crux#595): copyProcess's nil
// arm. A recorder slot holding a nil process must copy to a nil entry, not
// panic — AllStatuses sweeps every slot the test populated.

func TestAllStatusesCopiesANilProcessWithoutPanicking(t *testing.T) {
	r := cruxtest.NewRecorder()
	r.Procs["gone"] = nil
	out := r.AllStatuses()
	if p, ok := out["gone"]; !ok || p != nil {
		t.Fatalf("AllStatuses()[gone] = %v, %t, want nil, true", p, ok)
	}
}
