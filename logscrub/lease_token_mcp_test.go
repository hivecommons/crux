package logscrub_test

import (
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux/logscrub"
	"github.com/hivecommons/crux/taskmcp"
)

// These tests mint a real launch token through taskmcp.MintLeaseToken, so
// they live in the external test package: taskmcp imports logscrub to scrub
// its failure log records (crux#466), and an in-package test importing
// taskmcp would close the cycle logscrub -> taskmcp -> logscrub that
// golangci-lint's typecheck reports. The literal-token tests stay in
// lease_token_test.go.

// mintTestLeaseToken mints a real task MCP launch token, the same shape the
// agent manager types into a Claude agent's pane.
func mintTestLeaseToken(t *testing.T) string {
	t.Helper()
	tok, _, err := taskmcp.MintLeaseToken([]byte("lease-secret"), taskmcp.LeaseTokenClaims{
		TaskID: "task-1", Identity: "reviewer", Repo: "owner/repo", Number: 7,
		ExpiresAt: time.Now().Add(time.Hour),
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// redactionMarker is what a masked token becomes, derived through the
// exported API (a lone literal token redacts to exactly the marker) so this
// file cannot drift from the in-package constant it replaces.
var redactionMarker = logscrub.RedactLeaseTokens("hive_mcp_v1.cGF5bG9hZDE.c2lnbmF0dXJlMQ")

// assertNoLeaseTokenPiece fails when any 8-character run of the token's body
// survives in got: wherever a line break falls inside the token, no piece of
// it may remain in clear text.
func assertNoLeaseTokenPiece(t *testing.T, label, got, tok string) {
	t.Helper()
	flat := strings.NewReplacer("\n", "", "\r", "").Replace(got)
	body := strings.TrimPrefix(tok, taskmcp.LeaseTokenPrefix)
	for i := 0; i+8 <= len(body); i++ {
		if strings.Contains(flat, body[i:i+8]) {
			t.Fatalf("%s: token piece %q survives in %q", label, body[i:i+8], got)
		}
	}
}

func wrapAtWidth(s string, width int) []string {
	var rows []string
	for s != "" {
		n := width
		if n > len(s) {
			n = len(s)
		}
		rows = append(rows, s[:n])
		s = s[n:]
	}
	return rows
}

func TestRedactLeaseTokensMasksWholeTokenAnywhere(t *testing.T) {
	tok := mintTestLeaseToken(t)
	for _, in := range []string{
		tok,
		"token=" + tok,
		"url?a=1&token=" + tok + `"}}}'`,
		"lease " + tok + " was revoked",
		tok + "\nnext line",
	} {
		got := logscrub.RedactLeaseTokens(in)
		assertNoLeaseTokenPiece(t, in, got, tok)
		if !strings.Contains(got, redactionMarker) {
			t.Fatalf("RedactLeaseTokens(%q) = %q, want a redaction marker", in, got)
		}
	}
}

// A pane wraps the launch line at its width, so the token can be split at any
// column, and a summary window can open on any row of the wrapped line. Every
// combination must come out masked.
func TestRedactPaneTokensMasksWrappedLaunchToken(t *testing.T) {
	tok := mintTestLeaseToken(t)
	line := `$ claude --model claude-sonnet-5 --mcp-config '{"mcpServers":{"hive-task":{"type":"http","url":"http://127.0.0.1:3002/api/contribute/mcp?number=7&repo=owner%2Frepo&task_id=task-1&token=` + tok + `"}}}'`
	suffix := "\nerror: unknown option\n" + "$ "
	for width := 8; width <= len(line); width += 7 {
		rows := wrapAtWidth(line, width)
		full := strings.Join(rows, "\n") + suffix
		assertNoLeaseTokenPiece(t, "width", logscrub.RedactPaneTokens(full), tok)
		for start := range rows {
			window := strings.Join(rows[start:], "\n") + suffix
			assertNoLeaseTokenPiece(t, "window", logscrub.RedactPaneTokens(window), tok)
		}
	}
}

// An excerpt whose top opens inside the token still ends with the --mcp-config
// document's closing `"}}}'`; that remainder must be masked too.
func TestRedactLeaseTokensMasksTokenCutAtExcerptTop(t *testing.T) {
	tok := mintTestLeaseToken(t)
	for _, cut := range []int{len(tok) / 3, len(tok) / 2, len(tok) - 10} {
		if cut <= len(taskmcp.LeaseTokenPrefix)+2 {
			continue
		}
		excerpt := "  " + tok[cut:] + `"}}}'` + "\nprompt$ "
		got := logscrub.RedactLeaseTokens(excerpt)
		assertNoLeaseTokenPiece(t, "excerpt", got, tok)
		if !strings.Contains(got, redactionMarker) {
			t.Fatalf("cut %d: %q was not masked", cut, excerpt)
		}
		if !strings.HasSuffix(got, "\nprompt$ ") {
			t.Fatalf("cut %d: text after the token was eaten: %q", cut, got)
		}
	}
}

// The structured-log scrubber knows the token under its own category.
func TestScrubStringMasksLaunchToken(t *testing.T) {
	tok := mintTestLeaseToken(t)
	got := logscrub.ScrubString("launch url=http://hub/api/contribute/mcp?task_id=t&token=" + tok + " ok")
	assertNoLeaseTokenPiece(t, "ScrubString", got, tok)
	if !strings.HasSuffix(got, " ok") {
		t.Fatalf("ScrubString ate the text after the token: %q", got)
	}
}
