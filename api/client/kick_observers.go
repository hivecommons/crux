package client

import (
	"sync"
	"time"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/api"
)

// kickObserverBuffer is how many undelivered events one fan-out observer may
// fall behind by before further events for it are dropped (the in-process
// runtime's bound, agent/kick_observer.go).
const kickObserverBuffer = 256

// Compile-time proof the sidecar runtime offers fan-out observers, so
// crux.AddLegacyKickObserver fans out in both modes (crux#683).
var _ crux.KickObserverRegistry = (*Runtime)(nil)

// kickObserverSet is the client's fan-out registry. Each observer owns a
// buffered channel drained by its own goroutine, so one observer sees events
// in stream order and a slow one never blocks the stream or the others. It
// rides the same event stream as SetKickObserver and is independent of it.
type kickObserverSet struct {
	mu   sync.Mutex
	next int
	subs map[int]chan crux.KickEvent
}

func (s *kickObserverSet) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.subs)
}

// AddKickObserver registers fn for every kick event the server relays
// (api.EventKick: the events its single-slot kick observer receives) and
// returns its remover; see crux.KickObserverRegistry. The event stream runs
// while any observer is registered. KickID is not carried over the wire and
// is always "". Calling the remover more than once is safe.
func (r *Runtime) AddKickObserver(fn func(crux.KickEvent)) (remove func()) {
	if fn == nil {
		return func() {}
	}
	s := &r.kickObservers
	ch := make(chan crux.KickEvent, kickObserverBuffer)
	s.mu.Lock()
	if s.subs == nil {
		s.subs = make(map[int]chan crux.KickEvent)
	}
	id := s.next
	s.next++
	s.subs[id] = ch
	s.mu.Unlock()

	go func() {
		for ev := range ch {
			fn(ev)
		}
	}()
	r.syncStream()

	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			delete(s.subs, id)
			s.mu.Unlock()
			close(ch)
			r.syncStream()
		})
	}
}

// emitKickEvent fans one relayed kick event out to every registered observer
// without blocking.
func (r *Runtime) emitKickEvent(ev api.Event) {
	at := ev.Time
	if at.IsZero() {
		at = time.Now()
	}
	kev := crux.KickEvent{Agent: ev.Agent, Event: ev.State, Detail: ev.Detail, At: at}
	s := &r.kickObservers
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ch := range s.subs {
		select {
		case ch <- kev:
		default:
			r.logger().Warn("crux client: kick observer is behind; event dropped",
				"agent", kev.Agent, "event", kev.Event)
		}
	}
}
