package api

import (
	"encoding/json"
	"testing"
)

func TestLogChunkGapIsOptionalOnTheWire(t *testing.T) {
	b, _ := json.Marshal(LogChunk{Agent: "a", Lines: []string{"x"}})
	if string(b) != `{"agent":"a","lines":["x"]}` {
		t.Fatalf("contiguous chunk = %s", b)
	}
	var c LogChunk
	if err := json.Unmarshal([]byte(`{"agent":"a","lines":["x"],"gap":{"cause":"ring_wrapped","lines":3}}`), &c); err != nil {
		t.Fatal(err)
	}
	if c.Gap == nil || c.Gap.Cause != LogGapRingWrapped || c.Gap.Lines != 3 {
		t.Fatalf("gap = %+v", c.Gap)
	}
}

func TestLogGapString(t *testing.T) {
	if got := (&LogGap{Cause: LogGapRingWrapped, Lines: 3}).String(); got != "log stream skipped 3 lines (ring_wrapped)" {
		t.Errorf("counted = %q", got)
	}
	if got := (&LogGap{Cause: LogGapWindowOverlapLost}).String(); got != "log stream skipped an unknown number of lines (window_overlap_lost)" {
		t.Errorf("unknown = %q", got)
	}
}
