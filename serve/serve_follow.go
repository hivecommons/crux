package serve

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/api"
	"github.com/hivecommons/crux/internal/streamtail"
)

// followWindow is how many ring-buffer lines each follow poll asks for when
// the runtime cannot hand out lines by sequence number.
const followWindow = 200

// followGapMetric counts follow streams that lost lines between two chunks,
// by cause (api.LogGapRingWrapped or api.LogGapWindowOverlapLost). Like the
// request instruments it is a no-op until a host registers a meter provider.
const followGapMetric = "crux.serve.logs.follow.gaps"

var attrCause = attribute.Key("cause")

var globalFollowGaps = sync.OnceValue(func() metric.Int64Counter {
	// The name is a constant, so this cannot fail; the returned counter is a
	// usable no-op either way.
	c, _ := otel.Meter(instrumentationName).Int64Counter(followGapMetric,
		metric.WithDescription("crux serve log follow streams that skipped lines, by cause."))
	return c
})

// noteGap records one gap on a follow stream: a Warn log and the counter.
// It names the count and cause, never line content.
func (s *Server) noteGap(ctx context.Context, name string, gap *api.LogGap) {
	s.Logger.Warn("crux serve: log follower fell behind, lines skipped",
		"agent", name, "cause", gap.Cause, "lines", gap.Lines)
	globalFollowGaps().Add(ctx, 1, metric.WithAttributes(attrCause.String(gap.Cause)))
}

// followLogs sends the last replay ring-buffer lines, then streams new ones
// as api.EventLog records until the client goes away or the runtime stops
// answering.
func (s *Server) followLogs(w http.ResponseWriter, r *http.Request, name string, replay int) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		s.writeError(w, http.StatusInternalServerError, api.CodeRuntime, "streaming is not supported on this connection")
		return
	}
	since, bySeq := s.Runtime.(crux.BufferSinceReader)
	var seq uint64
	var prev []string
	var err error
	// prev stays the whole first read so the first window poll diffs against
	// all of it, not only the replayed tail.
	if bySeq {
		prev, seq, err = since.GetBufferSince(name, 0)
	} else {
		prev, err = s.Runtime.GetBufferOutput(name, max(followWindow, replay))
	}
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, api.CodeRuntime, fmt.Sprintf("logs %s: %v", name, err))
		return
	}
	s.startStream(w)
	flusher.Flush()
	if initial := lastLines(prev, replay); len(initial) > 0 {
		if api.WriteEvent(w, api.EventLog, api.LogChunk{Agent: name, Lines: initial}) != nil {
			return
		}
		flusher.Flush()
	}
	ticker := time.NewTicker(s.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if bySeq {
				fresh, next, err := since.GetBufferSince(name, seq)
				if err != nil {
					_ = api.WriteEvent(w, api.EventState, api.Event{Time: s.now(), Type: api.EventState, Agent: name, Detail: err.Error()})
					flusher.Flush()
					return
				}
				chunk := api.LogChunk{Agent: name, Lines: fresh}
				if skipped := streamtail.SeqGap(seq, next, len(fresh)); skipped > 0 {
					chunk.Gap = &api.LogGap{Cause: api.LogGapRingWrapped, Lines: skipped}
					s.noteGap(r.Context(), name, chunk.Gap)
				}
				seq = next
				if len(fresh) > 0 {
					if api.WriteEvent(w, api.EventLog, chunk) != nil {
						return
					}
					flusher.Flush()
				}
				continue
			}
			cur, err := s.Runtime.GetBufferOutput(name, followWindow)
			if err != nil {
				_ = api.WriteEvent(w, api.EventState, api.Event{Time: s.now(), Type: api.EventState, Agent: name, Detail: err.Error()})
				flusher.Flush()
				return
			}
			fresh, lost := streamtail.FreshGap(prev, cur)
			chunk := api.LogChunk{Agent: name, Lines: fresh}
			if lost {
				chunk.Gap = &api.LogGap{Cause: api.LogGapWindowOverlapLost}
				s.noteGap(r.Context(), name, chunk.Gap)
			}
			if len(fresh) > 0 {
				if api.WriteEvent(w, api.EventLog, chunk) != nil {
					return
				}
				flusher.Flush()
			}
			prev = cur
		}
	}
}

// lastLines is the last n of lines (all of them when there are fewer).
func lastLines(lines []string, n int) []string {
	if len(lines) <= n {
		return lines
	}
	return lines[len(lines)-n:]
}
