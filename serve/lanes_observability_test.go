package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hivecommons/crux/api"
)

// The lane broker is a dependency the health endpoint must surface: a dead
// NATS used to leave `crux serve` green while every lane request failed
// (#26096). The Lanes field carries the connection state, and — same
// contract as the tmux check (crux#288) — the route itself answers 503
// while the broker is down, so health must not answer 200 for half the API
// surface.
func TestHealthReportsLaneBrokerConnection(t *testing.T) {
	s, _, _ := laneAPIFixture(t)
	get := func() (api.Health, int) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, api.PathHealth, nil)
		req.Header.Set("Authorization", "Bearer "+s.Token)
		s.Handler().ServeHTTP(rec, req)
		var h api.Health
		if err := json.Unmarshal(rec.Body.Bytes(), &h); err != nil {
			t.Fatalf("decode health: %v (%s)", err, rec.Body.String())
		}
		return h, rec.Code
	}
	h, code := get()
	if h.Lanes == nil || !h.Lanes.Connected || h.Lanes.State != "connected" {
		t.Fatalf("health lanes: %+v", h.Lanes)
	}
	if code != http.StatusOK {
		t.Fatalf("health status with a live broker = %d, want 200", code)
	}
	s.Lanes.Close()
	h, codeAfter := get()
	if h.Lanes == nil || h.Lanes.Connected || h.Lanes.State != "closed" {
		t.Fatalf("health lanes after broker close: %+v", h.Lanes)
	}
	if codeAfter != http.StatusServiceUnavailable {
		t.Fatalf("health status after broker close = %d, want 503", codeAfter)
	}
}

// The client message is sanitized by design; the underlying cause must
// survive on the server side, or a CAS conflict storm is indistinguishable
// from a broker outage (#26096).
func TestWriteLaneErrorLogsUnderlyingCause(t *testing.T) {
	s, clients, _ := laneAPIFixture(t)
	var logged bytes.Buffer
	s.Logger = slogTo(&logged)
	// outsider holds no work capability on the exchange lane, so the claim
	// is refused with ErrForbidden and mapped to a generic 403 message.
	_, err := clients["outsider"].ClaimLane(context.Background(), "exchange", "workers")
	requireLaneStatus(t, err, http.StatusForbidden)
	if text := logged.String(); !strings.Contains(text, "lane request failed") || !strings.Contains(text, "lane capability denied") {
		t.Fatalf("underlying lane error not logged: %s", text)
	}
}
