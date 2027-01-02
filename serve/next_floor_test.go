package serve

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hivecommons/crux/cruxtest"
)

// Next-floor residue for the serve package (crux#595): the caller helpers'
// unauthenticated fallback. A request context that never passed authenticate
// — a handler invoked outside the routed surface — is the operator, the same
// default the unix-socket transport establishes.

func TestCallersDefaultToTheOperatorWithoutAuthenticate(t *testing.T) {
	srv := New(cruxtest.NewRecorder())
	// A bare request carries no Principal; both helpers must fall back to
	// the operator rather than answer as an unnamed project.
	r := httptest.NewRequest(http.MethodGet, "/runs/run_x", nil)
	rc := srv.runsCaller(r)
	if !rc.Operator || rc.Name != DefaultOperatorName {
		t.Fatalf("runsCaller = %+v, want the default operator", rc)
	}
	gc := srv.gatesCaller(r)
	if !gc.Operator || gc.Principal != KindOperator+":"+DefaultOperatorName {
		t.Fatalf("gatesCaller = %+v, want the default operator", gc)
	}
}
