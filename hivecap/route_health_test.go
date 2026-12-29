package hivecap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux/api/callback"
)

// refusingRoutes refuses the route calls of the agents it lists.
type refusingRoutes struct {
	*hostDirect
	refuse map[string]error
}

func (h refusingRoutes) SetInferenceRoute(ctx context.Context, agent string, route callback.InferenceRoute) error {
	if err := h.refuse[agent]; err != nil {
		return err
	}
	return h.hostDirect.SetInferenceRoute(ctx, agent, route)
}

func (h refusingRoutes) ClearInferenceRoute(ctx context.Context, agent string) error {
	if err := h.refuse[agent]; err != nil {
		return err
	}
	return h.hostDirect.ClearInferenceRoute(ctx, agent)
}

// A refused route stays reported while other agents' pushes succeed, and is
// logged once per episode rather than once per retry.
func TestRouteFailureEpisodes(t *testing.T) {
	ctx := context.Background()
	h := refusingRoutes{hostDirect: newHostDirect(), refuse: map[string]error{"a": callback.ErrForbidden}}
	r := NewInferenceRoutes(h, time.Second)
	var logs strings.Builder
	r.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	lines := func(level string) int { return strings.Count(logs.String(), "level="+level) }
	failing := func() int { n, _, _ := r.Failing(); return n }

	r.Set("a", "litellm", "m")
	r.Set("b", "litellm", "m")
	r.flush(ctx)
	r.flush(ctx)
	if n, err := r.Pending(); n != 1 || !errors.Is(err, callback.ErrForbidden) || failing() != 1 {
		t.Fatalf("Pending = %d, %v; failing = %d", n, err, failing())
	}
	if lines("WARN") != 1 || !strings.Contains(logs.String(), "agent=a") {
		t.Fatalf("want one warning for a:\n%s", logs.String())
	}

	delete(h.refuse, "a")
	r.flush(ctx)
	if failing() != 0 || lines("INFO") != 1 {
		t.Fatalf("failing = %d after recovery:\n%s", failing(), logs.String())
	}

	// A hive without the capability: the clear the manager sends for every
	// non-inference agent is not a failure, a route it cannot take is.
	h.refuse["b"] = callback.ErrNotConfigured
	r.Clear("b")
	r.flush(ctx)
	if failing() != 0 || lines("WARN") != 1 {
		t.Fatalf("not_configured clear reported: failing = %d\n%s", failing(), logs.String())
	}
	r.Set("b", "litellm", "m")
	r.flush(ctx)
	if failing() != 1 || lines("WARN") != 2 {
		t.Fatalf("not_configured set not reported: failing = %d\n%s", failing(), logs.String())
	}
}

func TestRoutePushCutShortByShutdownIsNotAFailure(t *testing.T) {
	h := newHostDirect()
	h.setRouteFail(context.Canceled)
	r := NewInferenceRoutes(h, time.Second)
	r.Set("a", "litellm", "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.flush(ctx)
	if n, _, err := r.Failing(); n != 0 {
		t.Fatalf("Failing = %d, %v", n, err)
	}
}

func TestWatchInferenceRoutesRaisesAfterGraceAndClears(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h := newHostDirect()
	h.setRouteFail(errors.New("proxy down"))
	r := NewInferenceRoutes(h, time.Second)
	r.Set("a", "litellm", "")
	r.flush(ctx)

	rep := &watchReporter{seen: make(chan struct{}, 8)}
	done := make(chan struct{})
	go func() { WatchInferenceRoutes(ctx, r, time.Millisecond, time.Hour, rep); close(done) }()
	defer func() { cancel(); <-done }()

	select {
	case <-rep.seen:
		t.Fatal("observed within the grace period")
	case <-time.After(20 * time.Millisecond):
	}
	since := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	r.mu.Lock()
	r.failures["a"] = routeFailure{since: since, err: r.failures["a"].err}
	r.mu.Unlock()
	<-rep.seen
	h.setRouteFail(nil)
	r.flush(ctx)
	<-rep.seen

	rep.mu.Lock()
	defer rep.mu.Unlock()
	id := callback.ConditionClassUnavailable + "/" + WatchInferenceRoutesConditionKey
	want := id + ": hive inference routes undelivered, affected agents may be refused inference or follow a stale route [error=proxy down failing_routes=1 since=2026-01-02T03:04:05Z]"
	if len(rep.observed) != 1 || rep.observed[0] != want || len(rep.cleared) != 1 || rep.cleared[0] != id {
		t.Fatalf("observed %v cleared %v", rep.observed, rep.cleared)
	}
}

func TestRoutePushOutcome(t *testing.T) {
	for want, err := range map[string]error{
		pushDelivered:     nil,
		pushNotConfigured: fmt.Errorf("%w: PUT", callback.ErrNotConfigured),
		pushUnavailable:   fmt.Errorf("%w: PUT", callback.ErrUnavailable),
		pushRefused:       fmt.Errorf("%w: PUT", callback.ErrForbidden),
	} {
		if got := routePushOutcome(err); got != want {
			t.Errorf("routePushOutcome(%v) = %q, want %q", err, got, want)
		}
	}
}
