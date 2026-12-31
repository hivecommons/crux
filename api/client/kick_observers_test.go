package client

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/api"
)

// kickStreamServer serves an event stream that relays one kick event per
// connection, then waits for the client to hang up. Each connection gets the
// next event of a running sequence, so a reconnect brings new events.
func kickStreamServer(t *testing.T) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	seq := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seq++
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"type\":\"agent.kick\",\"agent\":\"scanner\",\"state\":\"" + crux.KickEventDelivered + "\",\"detail\":\"governor\"}\n\n"))
		_, _ = w.Write([]byte("data: {\"type\":\"agent.state\",\"agent\":\"scanner\",\"state\":\"running\"}\n\n"))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func waitFor(t *testing.T, ch <-chan string, want string) {
	t.Helper()
	select {
	case got := <-ch:
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %q", want)
	}
}

// TestAddLegacyKickObserverFansOutOnSidecar is crux#683: two consumers
// registering through crux.AddLegacyKickObserver on a sidecar runtime both
// receive the relayed kick events, and removing one leaves the other (and
// the single slot) receiving.
func TestAddLegacyKickObserverFansOutOnSidecar(t *testing.T) {
	ts := kickStreamServer(t)
	rt, err := New(ts.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	rt.retry = 5 * time.Millisecond
	var _ crux.KickObserverRegistry = rt

	slot := make(chan string, 64)
	rt.SetKickObserver(func(agent, event, _ string) { slot <- agent + "/" + event })
	first := make(chan string, 64)
	removeFirst := crux.AddLegacyKickObserver(rt, func(agent, event, detail string) {
		first <- agent + "/" + event + "/" + detail
	})
	second := make(chan string, 64)
	removeSecond := crux.AddLegacyKickObserver(rt, func(agent, event, detail string) {
		second <- agent + "/" + event + "/" + detail
	})

	want := "scanner/" + crux.KickEventDelivered + "/governor"
	waitFor(t, first, want)
	waitFor(t, second, want)
	waitFor(t, slot, "scanner/"+crux.KickEventDelivered)

	removeFirst()
	removeFirst() // idempotent
	// Drain anything queued before the removal, then the other observers
	// must keep receiving on later reconnects.
	for len(second) > 0 {
		<-second
	}
	waitFor(t, second, want)
	waitFor(t, slot, "scanner/"+crux.KickEventDelivered)

	removeSecond()
	if rt.kickObservers.len() != 0 {
		t.Fatalf("observers left: %d", rt.kickObservers.len())
	}
	rt.mu.Lock()
	running := rt.cancelEvents != nil
	rt.mu.Unlock()
	if !running {
		t.Fatal("stream stopped while the single slot is still set")
	}
	rt.SetKickObserver(nil)
	rt.mu.Lock()
	running = rt.cancelEvents != nil
	rt.mu.Unlock()
	if running {
		t.Fatal("stream still running after every observer was cleared")
	}
}

// TestAddKickObserverAloneDrivesTheStream checks a fan-out observer by
// itself starts and, on removal, stops the event stream, gets the event's
// time, and that a nil observer is a no-op.
func TestAddKickObserverAloneDrivesTheStream(t *testing.T) {
	ts := kickStreamServer(t)
	rt, err := New(ts.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	rt.retry = 5 * time.Millisecond
	rt.AddKickObserver(nil)()
	if rt.kickObservers.len() != 0 {
		t.Fatal("nil observer registered")
	}
	got := make(chan crux.KickEvent, 64)
	remove := rt.AddKickObserver(func(ev crux.KickEvent) { got <- ev })
	select {
	case ev := <-got:
		if ev.Agent != "scanner" || ev.Event != crux.KickEventDelivered || ev.Detail != "governor" || ev.At.IsZero() {
			t.Fatalf("event %+v", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for a kick event")
	}
	remove()
	rt.mu.Lock()
	running := rt.cancelEvents != nil
	rt.mu.Unlock()
	if running {
		t.Fatal("stream still running after the last observer was removed")
	}
}

// TestKickObserverBehindDropsEvents checks an observer whose buffer is full
// has further events dropped instead of blocking the stream.
func TestKickObserverBehindDropsEvents(t *testing.T) {
	rt, err := New(kickStreamServer(t).URL, "")
	if err != nil {
		t.Fatal(err)
	}
	rt.retry = time.Hour
	block := make(chan struct{})
	remove := rt.AddKickObserver(func(crux.KickEvent) { <-block })
	defer remove()
	defer close(block)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 2*kickObserverBuffer; i++ {
			rt.emitKickEvent(api.Event{Type: api.EventKick, Agent: "a", State: crux.KickEventDelivered})
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("emit blocked on a slow observer")
	}
}
