package cmdguard

import "testing"

// Next-floor residue for the cmdguard package (crux#595): firstIsShell's
// empty-words arm. A here-string or heredoc marker can open before any
// command word has been read; with nothing in front of it there is no shell
// to feed, so the body must not be recorded as a nested shell command.

func TestParseHereMarkerBeforeAnyCommandWord(t *testing.T) {
	p, err := parse(`<<< 'sudo ls'`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(p.subs) != 0 {
		t.Fatalf("a here-string with no command word recorded %d nested shell commands, want 0", len(p.subs))
	}
	// The same marker after a shell word still feeds the body, as the
	// existing tests assert; this is the contrast that makes the empty
	// front matter.
	q, err := parse(`bash <<< 'sudo ls'`)
	if err != nil || len(q.subs) != 1 {
		t.Fatalf("bash <<< 'sudo ls': %+v %v, want one nested shell command", q, err)
	}
}
