package upstreamproxy

import "testing"

// Next-floor residue for the upstreamproxy package (crux#595):
// redactUserinfo's no-scheme arm. A raw string without a "://" separator
// cannot carry userinfo, so it must pass through untouched.

func TestRedactUserinfoLeavesASchemelessStringAlone(t *testing.T) {
	for _, raw := range []string{"not a url at all", "/path/only", ""} {
		if got := redactUserinfo(raw); got != raw {
			t.Errorf("redactUserinfo(%q) = %q, want it unchanged", raw, got)
		}
	}
	if got := redactUserinfo("http://user:pass@host/p"); got != "http://xxxxx@host/p" {
		t.Errorf("redactUserinfo redacted %q, want the userinfo masked", got)
	}
}
