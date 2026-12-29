package logscrub

import (
	"strings"
	"testing"
)

// The tests that mint a real launch token through taskmcp.MintLeaseToken live
// in the external test package (lease_token_mcp_test.go): taskmcp imports
// logscrub, so an in-package test cannot import taskmcp without an import
// cycle (crux#466). The tests here drive the redactors with literal tokens,
// which needs no taskmcp.

func TestRedactLeaseTokensLeavesOrdinaryTextAlone(t *testing.T) {
	for _, s := range []string{
		"",
		"the hive_mcp_v1 prefix names a launch token",
		`{"mcpServers":{"docs":{"type":"http","url":"https://example.org/mcp"}}}`,
		"line one\nline two\n",
		"ok\r\nwindows lines\r\n",
		`config '{"a":{"b":{"c":"value"}}}'`,
		`plain words"}}}' after a quote`,
	} {
		if got := RedactLeaseTokens(s); got != s {
			t.Errorf("RedactLeaseTokens(%q) = %q, want it unchanged", s, got)
		}
	}
}

// TestRedactLeaseTokensMasksEveryTokenOnOneLine covers the single-line branch
// with two tokens in one string. A single token cannot tell FindAllStringIndex's
// -1 (all matches) from 1 (first only), so this kills the mutation that changes
// -1 to 1 and leaves the second token in clear text (#23967 mutation report).
func TestRedactLeaseTokensMasksEveryTokenOnOneLine(t *testing.T) {
	const first = "hive_mcp_v1.cGF5bG9hZDE.c2lnbmF0dXJlMQ"
	const second = "hive_mcp_v1.cGF5bG9hZDI.c2lnbmF0dXJlMg"
	in := "one " + first + " two " + second + " three"
	want := "one " + redactedLeaseToken + " two " + redactedLeaseToken + " three"
	if got := RedactLeaseTokens(in); got != want {
		t.Fatalf("RedactLeaseTokens(%q) = %q, want %q", in, got, want)
	}
}

// TestRedactLeaseTokensMasksEveryTokenAcrossLines does the same for the
// line-break branch (FindAllIndex over the joined text): two tokens, one of
// them wrapped, must both be masked. The exact output also pins the
// span-to-original-index mapping, so an off-by-one in the end index cannot
// merely shift the redaction by a byte unnoticed.
func TestRedactLeaseTokensMasksEveryTokenAcrossLines(t *testing.T) {
	const first = "hive_mcp_v1.cGF5bG9hZDE.c2lnbmF0dXJlMQ"
	const second = "hive_mcp_v1.cGF5bG9hZDI.c2lnbmF0dXJlMg"
	in := "one " + first[:12] + "\n" + first[12:] + " two " + second + " end"
	want := "one " + redactedLeaseToken + " two " + redactedLeaseToken + " end"
	if got := RedactLeaseTokens(in); got != want {
		t.Fatalf("RedactLeaseTokens(%q) = %q, want %q", in, got, want)
	}
}

// TestRedactLeaseTokensRedactsWrappedTokenExactly pins the end index of a
// wrapped token: the mapping back to the original bytes must stop at the last
// token byte, so a mutation that shifts pos[m[1]-1] by one either leaves the
// token's last character behind or eats the character that follows it
// (#23967 mutation report).
func TestRedactLeaseTokensRedactsWrappedTokenExactly(t *testing.T) {
	const tok = "hive_mcp_v1.cGF5bG9hZA.c2lnbmF0dXJl"
	in := "  " + tok[:14] + "\n" + tok[14:] + " tail"
	want := "  " + redactedLeaseToken + " tail"
	if got := RedactLeaseTokens(in); got != want {
		t.Fatalf("RedactLeaseTokens(%q) = %q, want %q", in, got, want)
	}
}
