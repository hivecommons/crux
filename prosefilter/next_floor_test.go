package prosefilter

import (
	"encoding/json"
	"testing"
)

// Next-floor residue for the prosefilter package (crux#595): rewriteTree's
// string-array arm. A tracked key whose value is an array of strings has
// every element filtered; a mixed array is left alone — the filter never
// rewrites a value it cannot fully understand.

func TestStripAIAttributionJSONArrayOfStrings(t *testing.T) {
	keys := Keys{"body": Prose}
	in := []byte(`{"body":["Summary\n\n🤖 Generated with [Claude Code](https://claude.com/claude-code)\n\nCo-authored-by: dana <4+dana@users.noreply.github.com>","plain"],"n":1}`)
	out, st := StripAIAttributionJSON(in, keys)
	if st.Fields != 1 || st.Attributions != 1 {
		t.Fatalf("stats = %+v, want one field and one line", st)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("output is not JSON: %v", err)
	}
	body, ok := got["body"].([]any)
	if !ok || len(body) != 2 {
		t.Fatalf("body = %#v, want the two-element array back", got["body"])
	}
	if body[0] != "Summary\n\nCo-authored-by: dana <4+dana@users.noreply.github.com>" || body[1] != "plain" {
		t.Fatalf("body = %#v, want the AI line stripped from the first element only", body)
	}
}

func TestStripAIAttributionJSONMixedArrayIsLeftAlone(t *testing.T) {
	keys := Keys{"body": Prose}
	in := []byte(`{"body":["🤖 Generated with [Claude Code](https://claude.com/claude-code)",5]}`)
	out, st := StripAIAttributionJSON(in, keys)
	if string(out) != string(in) || st != (Stats{}) {
		t.Fatalf("a mixed array must be returned unchanged, got %s %+v", out, st)
	}
}
