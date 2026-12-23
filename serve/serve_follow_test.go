package serve

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/api"

	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// useTestFollowGaps routes the follow gap counter at a manual reader for the
// test's lifetime.
func useTestFollowGaps(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	c, err := mp.Meter(instrumentationName).Int64Counter(followGapMetric)
	if err != nil {
		t.Fatal(err)
	}
	prev := globalFollowGaps
	globalFollowGaps = func() metric.Int64Counter { return c }
	t.Cleanup(func() {
		globalFollowGaps = prev
		_ = mp.Shutdown(context.Background())
	})
	return reader
}

// followGapCounts reads the gap counter as cause -> count.
func followGapCounts(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	out := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != followGapMetric {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				cause, _ := dp.Attributes.Value(attrCause)
				out[cause.AsString()] += dp.Value
			}
		}
	}
	return out
}

func TestFollowLogsByOffsetMarksARingWrap(t *testing.T) {
	reader := useTestFollowGaps(t)
	// A 4-line ring: the follower read up to position 2, then six lines
	// arrive before the next poll, so "c" and "d" are overwritten.
	buf := crux.NewRingBuffer(4)
	buf.Write("a")
	buf.Write("b")
	fake := newFakeRuntime()
	fake.add("fixer", "f1", crux.StateRunning)
	rt := &seqRuntime{fakeRuntime: fake, buf: buf, script: [][]string{{"c", "d", "e", "f", "g", "h"}, {"i"}}}
	s := startServerRuntime(t, fake, rt, "", false, 10*time.Millisecond)

	got := followRecords(t, s, "follow=1", 3)
	want := []string{
		logRecord("a", "b"),
		api.EventLog + `|{"agent":"fixer","lines":["e","f","g","h"],"gap":{"cause":"ring_wrapped","lines":2}}`,
		logRecord("i"),
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("follow records:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if n := followGapCounts(t, reader); n[api.LogGapRingWrapped] != 1 || len(n) != 1 {
		t.Fatalf("gap counter = %v, want one %s", n, api.LogGapRingWrapped)
	}
}

func TestFollowLogsMarksALostWindowOverlap(t *testing.T) {
	reader := useTestFollowGaps(t)
	s := startServer(t, "", false)
	s.rt.add("fixer", "f1", crux.StateRunning)
	// The writer outran the polled window: {"x","y"} shares nothing with
	// {"a","b"}, then the stream is contiguous again.
	s.rt.buffer["fixer"] = [][]string{{"a", "b"}, {"x", "y"}, {"y", "z"}}

	got := followRecords(t, s, "follow=1", 3)
	want := []string{
		logRecord("a", "b"),
		api.EventLog + `|{"agent":"fixer","lines":["x","y"],"gap":{"cause":"window_overlap_lost"}}`,
		logRecord("z"),
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("follow records:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if n := followGapCounts(t, reader); n[api.LogGapWindowOverlapLost] != 1 || len(n) != 1 {
		t.Fatalf("gap counter = %v, want one %s", n, api.LogGapWindowOverlapLost)
	}
}

func TestNoteGapWarnsWithoutLineContent(t *testing.T) {
	reader := useTestFollowGaps(t)
	var logs bytes.Buffer
	s := &Server{Logger: slog.New(slog.NewTextHandler(&logs, nil))}
	s.noteGap(context.Background(), "fixer", &api.LogGap{Cause: api.LogGapRingWrapped, Lines: 7})
	out := logs.String()
	for _, want := range []string{"level=WARN", "agent=fixer", "cause=ring_wrapped", "lines=7"} {
		if !strings.Contains(out, want) {
			t.Errorf("log %q lacks %q", out, want)
		}
	}
	if n := followGapCounts(t, reader); n[api.LogGapRingWrapped] != 1 {
		t.Fatalf("gap counter = %v", n)
	}
}
