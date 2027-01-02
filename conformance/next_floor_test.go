package conformance_test

import (
	"strings"
	"testing"

	"github.com/hivecommons/crux/conformance"
)

// Next-floor residue for the conformance package (crux#595): idNumber's
// non-numeric fallback. A requirement ID that is not "R<number>" must sort
// after every numbered one (the 1<<30 sentinel) rather than fail the report.

func TestWriteMarkdownSortsANonNumericIDLast(t *testing.T) {
	rep := conformance.Report{
		Backend:         "test",
		ContractVersion: "test",
		Results: []conformance.Result{
			{Requirement: conformance.Requirement{ID: "R9", Title: "numbered"}},
			{Requirement: conformance.Requirement{ID: "zz-extension", Title: "not numbered"}},
			{Requirement: conformance.Requirement{ID: "R2", Title: "numbered"}},
		},
	}
	var b strings.Builder
	if err := rep.WriteMarkdown(&b); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(lines) != 7 { // header, blank, table head, separator, three rows
		t.Fatalf("got %d lines, want 7", len(lines))
	}
	if !strings.HasPrefix(lines[4], "| R2 |") || !strings.HasPrefix(lines[5], "| R9 |") {
		t.Fatalf("numbered rows out of order: %q then %q", lines[4], lines[5])
	}
	if !strings.HasPrefix(lines[len(lines)-1], "| zz-extension |") {
		t.Fatalf("non-numeric ID must sort last: %q", lines[len(lines)-1])
	}
}
