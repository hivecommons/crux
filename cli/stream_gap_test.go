package cli

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hivecommons/crux"
)

// pollWatch reports each buffer read stream makes on a channel, so a test can
// wait for a tick's poll to finish before it mutates the buffer again.
// Receiving a tick does not prove the poll ran: without the wait, a step can
// write while the previous poll is still reading and wrap the ring past lines
// that poll should have returned.
type pollWatch struct {
	crux.Runtime
	polled chan struct{}
}

func (p *pollWatch) GetBufferOutput(name string, n int) ([]string, error) {
	defer func() { p.polled <- struct{}{} }()
	return p.Runtime.GetBufferOutput(name, n)
}

// seqPollWatch is a pollWatch that also serves by offset, so stream still
// takes its by-offset path when the wrapped runtime does.
type seqPollWatch struct{ pollWatch }

func (p *seqPollWatch) GetBufferSince(name string, seq uint64) ([]string, uint64, error) {
	defer func() { p.polled <- struct{}{} }()
	return p.Runtime.(crux.BufferSinceReader).GetBufferSince(name, seq)
}

// streamStderr runs stream over rt, ticking once per step (each step runs
// before its tick), and returns stdout and stderr.
func streamStderr(t *testing.T, rt crux.Runtime, steps ...func()) (stdout, stderr string) {
	t.Helper()
	h := newHarness(t)
	watch := pollWatch{Runtime: rt, polled: make(chan struct{})}
	if _, ok := rt.(crux.BufferSinceReader); ok {
		rt = &seqPollWatch{watch}
	} else {
		rt = &watch
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		h.env.stream(ctx, rt, "alpha", time.Hour)
		close(done)
	}()
	for _, step := range steps {
		step()
		h.ticks <- time.Time{}
		<-watch.polled
	}
	h.ticks <- time.Time{}
	<-watch.polled
	cancel()
	<-done
	return h.stdout.String(), h.stderr.String()
}

func TestStreamByOffsetNotesARingWrap(t *testing.T) {
	buf := crux.NewRingBuffer(4)
	rt := &seqRuntime{buf: buf}
	out, errOut := streamStderr(t, rt,
		func() { buf.Write("a") },
		func() {
			for _, l := range []string{"b", "c", "d", "e", "f", "g"} {
				buf.Write(l)
			}
		},
	)
	if strings.Join(strings.Fields(out), ",") != "a,d,e,f,g" {
		t.Fatalf("stdout = %q", out)
	}
	if errOut != "crux: output alpha: log stream skipped 2 lines (ring_wrapped)\n" {
		t.Fatalf("stderr = %q", errOut)
	}
}

// windowRuntime answers GetBufferOutput from a script of windows, one per
// call, repeating the last.
type windowRuntime struct {
	crux.Runtime
	mu      sync.Mutex
	windows [][]string
}

func (w *windowRuntime) GetBufferOutput(string, int) ([]string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	cur := w.windows[0]
	if len(w.windows) > 1 {
		w.windows = w.windows[1:]
	}
	return cur, nil
}

func TestStreamByWindowNotesALostOverlap(t *testing.T) {
	rt := &windowRuntime{windows: [][]string{{"a", "b"}, {"x", "y"}}}
	out, errOut := streamStderr(t, rt, func() {})
	if strings.Join(strings.Fields(out), ",") != "a,b,x,y" {
		t.Fatalf("stdout = %q", out)
	}
	if errOut != "crux: output alpha: log stream skipped an unknown number of lines (window_overlap_lost)\n" {
		t.Fatalf("stderr = %q", errOut)
	}
}
