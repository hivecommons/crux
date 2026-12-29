package hivecap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/api/callback"
)

// An undelivered inference route costs its agent model access while the
// callback endpoint may still read as reachable (a 403 or not_configured is
// hive answering), so the pusher says so itself (crux#498): a warning per
// failure episode, Failing for the health route, WatchInferenceRoutes for a
// condition, and the crux.hivecap.inference.routes.pushes counter.

// WatchInferenceRoutesConditionKey is the condition key WatchInferenceRoutes
// reports under, with class callback.ConditionClassUnavailable.
const WatchInferenceRoutesConditionKey = "inference_routes"

// routeFailure is one agent's running failure episode.
type routeFailure struct {
	since time.Time
	err   error
}

// Failing reports how many agents' routes hive refused or could not be sent
// on the last attempt, with the start and latest error of the oldest such
// episode. Unlike Pending it leaves out routes that are only waiting to be
// pushed, so it reads zero while a healthy resync is in flight.
func (r *InferenceRoutes) Failing() (int, time.Time, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failingLocked()
}

func (r *InferenceRoutes) failingLocked() (int, time.Time, error) {
	var oldest routeFailure
	for _, f := range r.failures {
		if oldest.err == nil || f.since.Before(oldest.since) {
			oldest = f
		}
	}
	return len(r.failures), oldest.since, oldest.err
}

// record folds one push's outcome into agent's failure episode, logging only
// when an episode starts and when it ends in a delivery.
func (r *InferenceRoutes) record(agent string, route *callback.InferenceRoute, err error) {
	recordRoutePush(err)
	// A hive without the capability has no route table, so a clear it cannot
	// take leaves nothing behind. The manager clears every agent that is not
	// on an inference backend, so counting these would report all of them.
	nothingToClear := route == nil && errors.Is(err, callback.ErrNotConfigured)

	r.mu.Lock()
	f, failing := r.failures[agent]
	switch {
	case err == nil || nothingToClear:
		delete(r.failures, agent)
	case failing:
		f.err = err
		r.failures[agent] = f
	default:
		r.failures[agent] = routeFailure{since: time.Now(), err: err}
	}
	r.mu.Unlock()

	action := "set"
	if route == nil {
		action = "clear"
	}
	switch {
	case err == nil && failing:
		r.logger().Info("hive inference route delivered after failures",
			"agent", agent, "action", action, "failed_for", time.Since(f.since).Truncate(time.Second))
	case err != nil && !failing && !nothingToClear:
		r.logger().Warn("hive inference route push failed; retrying, and until hive takes it the agent's inference traffic may be refused or follow a stale route",
			"agent", agent, "action", action, "error", err.Error())
	}
}

func (r *InferenceRoutes) logger() *slog.Logger {
	if r.Logger != nil {
		return r.Logger
	}
	return slog.Default()
}

// WatchInferenceRoutes samples r every interval until ctx ends and observes
// callback.ConditionClassUnavailable under WatchInferenceRoutesConditionKey
// once a route has been failing for grace, clearing it when none is failing.
// Non-positive interval selects DefaultWatchInterval and non-positive grace
// DefaultRouteResync.
func WatchInferenceRoutes(ctx context.Context, r *InferenceRoutes, interval, grace time.Duration, reporter crux.ConditionReporter) {
	if r == nil || r.caps == nil || reporter == nil {
		return
	}
	if interval <= 0 {
		interval = DefaultWatchInterval
	}
	if grace <= 0 {
		grace = DefaultRouteResync
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	raised := false
	for {
		n, since, err := r.Failing()
		switch {
		case !raised && n > 0 && time.Since(since) >= grace:
			raised = true
			reporter.Observe(callback.ConditionClassUnavailable, WatchInferenceRoutesConditionKey,
				"hive inference routes undelivered, affected agents may be refused inference or follow a stale route",
				fmt.Sprintf("error=%v failing_routes=%d since=%s", err, n, since.UTC().Format(time.RFC3339)))
		case raised && n == 0:
			raised = false
			reporter.Clear(callback.ConditionClassUnavailable, WatchInferenceRoutesConditionKey)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
