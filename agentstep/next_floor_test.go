package agentstep

import (
	"testing"
)

// Next-floor residue for the agentstep package (crux#595): a number the
// decoder accepts but Float64 cannot represent reaches the "not a
// representable number" violation instead of panicking or passing.

func TestSchemaRejectsAnUnrepresentableNumber(t *testing.T) {
	s := mustSchema(t, `{"type": "number"}`)
	for _, raw := range []string{`1e999`, `-1e999`} {
		if got := paths(s, raw); got != "$" {
			t.Errorf("Validate(%s) violated %q, want $ (not a representable number)", raw, got)
		}
	}
}
