package callback

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Next-floor residue for the callback package (crux#595): the arms the
// routed surface cannot reach — a transport error that is not a *url.Error,
// a clear-inference-route request with no agent segment, and an end-effect
// request whose body is not JSON.

func TestRedactURLErrorPassesANonURLErrorThrough(t *testing.T) {
	plain := errors.New("connection refused")
	if got := redactURLError(plain); !errors.Is(got, plain) {
		t.Fatalf("redactURLError(plain) = %v, want the same error", got)
	}
}

func TestHandleClearInferenceRouteRequiresAnAgent(t *testing.T) {
	s := NewServer(&fakeCaps{}, "")
	// A request that never matched the route pattern carries no agent
	// segment; the handler must refuse it rather than clear every route.
	w := httptest.NewRecorder()
	s.handleClearInferenceRoute(w, httptest.NewRequest(http.MethodDelete, "/routes", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("empty agent: status = %d, want 400", w.Code)
	}
	if !strings.Contains(w.Body.String(), CodeBadRequest) {
		t.Fatalf("empty agent: body = %s, want code %s", w.Body.String(), CodeBadRequest)
	}
}

func TestHandleEndEffectRefusesABodyThatIsNotJSON(t *testing.T) {
	s := NewServer(&fakeCaps{}, "")
	w := httptest.NewRecorder()
	s.handleEndEffect(w, httptest.NewRequest(http.MethodPost, "/effects/e1/end", strings.NewReader("not json")))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("malformed body: status = %d, want 400", w.Code)
	}
	if !strings.Contains(w.Body.String(), "invalid JSON body") {
		t.Fatalf("malformed body: body = %s, want the invalid-JSON message", w.Body.String())
	}
}
