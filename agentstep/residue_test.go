package agentstep

import (
	"encoding/json"
	"testing"
	"time"
)

// The residue tests close the below-floor branches the gate baselined
// (crux#595): Host.scrub and Host.now with their hooks set, and typeName's
// null, boolean, object and fallback arms.

func TestHostScrubUsesTheHook(t *testing.T) {
	h := Host{Scrub: func(s string) string { return "scrubbed:" + s }}
	if got := h.scrub("secret"); got != "scrubbed:secret" {
		t.Fatalf("scrub with hook = %q", got)
	}
}

func TestHostNowUsesTheHook(t *testing.T) {
	fixed := time.Date(2026, 12, 30, 12, 0, 0, 0, time.FixedZone("half", 1800))
	h := Host{Now: func() time.Time { return fixed }}
	if got := h.now(); !got.Equal(fixed.UTC()) {
		t.Fatalf("now with hook = %v, want %v", got, fixed.UTC())
	}
}

func TestTypeNameResidueArms(t *testing.T) {
	for _, tc := range []struct {
		v    any
		want string
	}{
		{nil, "null"},
		{true, "boolean"},
		{false, "boolean"},
		{map[string]any{}, "object"},
		{map[string]any{"a": 1}, "object"},
		{json.Number("1.5"), "number"},
		{make(chan int), "chan int"},
	} {
		if got := typeName(tc.v); got != tc.want {
			t.Errorf("typeName(%#v) = %q, want %q", tc.v, got, tc.want)
		}
	}
}
