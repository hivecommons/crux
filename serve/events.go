// Event streaming for crux serve: the /v1/events handler, subscriber
// bookkeeping and the state-diff publisher. Split from serve.go to keep that
// file under the 800-line limit.

package serve

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/api"
)

// handleEvents streams runtime events until the client goes away. A
// subscriber that lags subscriberBuffer events behind is dropped by publish,
// which closes its channel and ends this loop like a clean end of stream;
// a consumer that must not miss events re-syncs via GET /v1/agents when its
// stream ends.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		s.writeError(w, http.StatusInternalServerError, api.CodeRuntime, "streaming is not supported on this connection")
		return
	}
	ch := s.subscribe()
	defer s.unsubscribe(ch)
	s.startStream(w)
	flusher.Flush()
	keepalive := time.NewTicker(s.PollInterval * 15)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if api.WriteEvent(w, ev.Type, ev) != nil {
				return
			}
			flusher.Flush()
		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// ---- events ----

func (s *Server) subscribe() chan api.Event {
	ch := make(chan api.Event, subscriberBuffer)
	s.mu.Lock()
	s.subscribers[ch] = struct{}{}
	s.mu.Unlock()
	return ch
}

func (s *Server) unsubscribe(ch chan api.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.subscribers[ch]; ok {
		delete(s.subscribers, ch)
		close(ch)
	}
}

// publish stamps ev and fans it out. A subscriber whose buffer is full is
// dropped (its channel closed, which ends its stream) rather than allowed to
// stall the runtime's callbacks. The drop happens mid-stream, after a 200
// was already sent, so request metrics record a successful request: the one
// Warn line and the dropped-subscriber counter are the only trace.
func (s *Server) publish(ev api.Event) {
	if ev.Time.IsZero() {
		ev.Time = s.now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.subscribers {
		select {
		case ch <- ev:
		default:
			delete(s.subscribers, ch)
			close(ch)
			// No client identity or address exists to log — only how far the
			// subscriber could lag and how many remain.
			s.Logger.Warn("crux serve: dropping slow events subscriber",
				"buffer", subscriberBuffer, "remaining", len(s.subscribers))
			recordDroppedSubscriber()
		}
	}
}

// watchStates polls AllStatuses and publishes an EventState for every agent
// whose state differs from the last poll, which is how crashes, restarts
// and pauses the API did not cause reach subscribers.
func (s *Server) watchStates(ctx context.Context) {
	ticker := time.NewTicker(s.PollInterval)
	defer ticker.Stop()
	s.diffStates(false)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.diffStates(true)
		}
	}
}

// diffStates records the current states and, when publishChanges is set,
// publishes the transitions since the previous call. The first call seeds
// the table silently so a fresh subscriber is not told about history.
func (s *Server) diffStates(publishChanges bool) {
	statuses := s.Runtime.AllStatuses()
	var changes []api.Event
	s.mu.Lock()
	seen := make(map[string]bool, len(statuses))
	for name, p := range statuses {
		if p == nil {
			continue
		}
		seen[name] = true
		state := string(p.State)
		if p.Paused {
			state = string(crux.StatePaused)
		}
		if prev, ok := s.lastStates[name]; publishChanges && (!ok || prev != state) {
			changes = append(changes, api.Event{Type: api.EventState, Agent: name, State: state, Detail: p.LastRestartReason})
		}
		s.lastStates[name] = state
	}
	for name := range s.lastStates {
		if !seen[name] {
			delete(s.lastStates, name)
		}
	}
	s.mu.Unlock()
	sort.Slice(changes, func(i, j int) bool { return changes[i].Agent < changes[j].Agent })
	for _, ev := range changes {
		s.publish(ev)
	}
}
