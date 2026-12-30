package prosefilter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// hivecommons/hive#26730: a tool or a model does not sign off a commit; only
// the committer does. These cover the identity matcher both trailer rules
// share and the sign-off removal a hive-composed message applies.

func TestAITrailerMatcher(t *testing.T) {
	tools := []string{
		"Claude Opus 5.5 <noreply@anthropic.com>",
		"claude sonnet 4 <someone@example.com>",
		"Claude Code",
		"CLAUDE CODE <x@example.com>",
		"Claude <noreply@anthropic.com>",
		"Anthropic <team@example.com>",
		"Copilot <223556219+Copilot@users.noreply.github.com>",
		"GitHub Copilot",
		"somebody <198982749+copilot-swe-agent[bot]@users.noreply.github.com>",
		"Codex <codex@openai.com>",
		"OpenAI Codex",
		"OpenAI",
		"Gemini <gemini@example.com>",
		"Gemini CLI",
		"Goose",
		"Cursor Agent <cursoragent@cursor.com>",
	}
	people := []string{
		"Claude Dupont <claude.dupont@example.com>",
		"Claude <claude@example.com>",
		"Gemini Rossi <gemini.rossi@example.com>",
		"Dana Copilot <dana@example.com>",
		"Codex Smith <codex.smith@openai.com>",
		"Ada Goose <ada@example.com>",
		"Sam Anthropic <sam@anthropic.com>",
		"octo <123+octo@users.noreply.github.com>",
		"claudette <7+claudette@users.noreply.github.com>",
	}
	for _, kind := range []string{"Co-authored-by: ", "Signed-off-by: ", "  signed-OFF-by:  ", "CO-AUTHORED-BY:"} {
		for _, id := range tools {
			if line := kind + id; !isLaneAttributionLine(line) {
				t.Errorf("%q is not matched as an AI tool trailer", line)
			}
		}
		for _, id := range people {
			if line := kind + id; isLaneAttributionLine(line) {
				t.Errorf("%q is a person's trailer and was matched", line)
			}
		}
	}
	if IsAISignoffLine("Co-authored-by: Claude Code <noreply@anthropic.com>") {
		t.Error("IsAISignoffLine matched a Co-authored-by")
	}
	if IsAIAttributionLine("Signed-off-by: Claude Code <noreply@anthropic.com>") {
		t.Error("IsAIAttributionLine matched a Signed-off-by: only the lane and squash rules may")
	}
	// A sign-off followed by a blank line reaches the predicate with the
	// newline a "find all" match drank (branchSignoffs); it is still a tool's
	// sign-off, and a person's is still not (hivecommons/hive#28036).
	if !IsAISignoffLine("Signed-off-by: Claude Code <noreply@anthropic.com>\n") {
		t.Error("IsAISignoffLine refused a sign-off line that keeps its newline")
	}
	if IsAISignoffLine("Signed-off-by: Claude Dupont <claude.dupont@example.com>\n") {
		t.Error("IsAISignoffLine matched a person's sign-off with its newline")
	}
}

func TestStripAISignoffsKeepsPeople(t *testing.T) {
	in := "fix: a\n\nWhy.\n\n" +
		"Signed-off-by: Claude Opus 5.5 <noreply@anthropic.com>\n\n" +
		"Signed-off-by: Claude Code\n" +
		"Signed-off-by: Claude Dupont <claude.dupont@example.com>\n" +
		"Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>\n" +
		"Signed-off-by: octo <123+octo@users.noreply.github.com>\n"
	wantLines := []string{"Signed-off-by: Claude Opus 5.5 <noreply@anthropic.com>", "Signed-off-by: Claude Code"}
	if got := AISignoffLines(in); !reflect.DeepEqual(got, wantLines) {
		t.Fatalf("AISignoffLines = %q, want %q", got, wantLines)
	}
	got, n := StripAISignoffs(in)
	want := "fix: a\n\nWhy.\n\n" +
		"Signed-off-by: Claude Dupont <claude.dupont@example.com>\n" +
		"Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>\n" +
		"Signed-off-by: octo <123+octo@users.noreply.github.com>\n"
	if n != 2 || got != want {
		t.Fatalf("StripAISignoffs removed %d lines and left:\n%q\nwant:\n%q", n, got, want)
	}
	if lines := AIAttributionLines(in); !reflect.DeepEqual(lines, []string{"Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"}) {
		t.Fatalf("AIAttributionLines = %q", lines)
	}
	clean := "fix: b\n\nSigned-off-by: octo <123+octo@users.noreply.github.com>\n"
	if got, n := StripAISignoffs(clean); n != 0 || got != clean {
		t.Fatalf("a message with nothing to remove changed: %d, %q", n, got)
	}
}

// creditLineTable is Hive's testdata/ai-credit-lines.txt. The shell copy of the
// matcher and the tests that hold it to this one stay in the hive repository.
var creditLineTable = filepath.Join("testdata", "ai-credit-lines.txt")

// Every spelling in the shared table gets the verdict it names
// (hivecommons/hive#28004).
func TestAICreditLineTable(t *testing.T) {
	data, err := os.ReadFile(creditLineTable)
	if err != nil {
		t.Fatal(err)
	}
	rows := 0
	for _, row := range strings.Split(string(data), "\n") {
		kind, line, ok := strings.Cut(row, "|")
		if !ok || strings.HasPrefix(row, "#") {
			continue
		}
		rows++
		if got := IsAIAttributionLine(line); got != (kind == "tool") {
			t.Errorf("IsAIAttributionLine(%q) = %v, the table says %s", line, got, kind)
		}
	}
	if rows < 60 {
		t.Fatalf("read only %d rows from the table", rows)
	}
}

// The squash message's sign-off scan hands over a match that ends in the
// blank lines after it.
func TestAILinesMatchWithTrailingNewlines(t *testing.T) {
	const tail = "\n\n"
	if !IsAISignoffLine("Signed-off-by: Claude Opus 5.5 <noreply@anthropic.com>" + tail) {
		t.Error("a tool's sign-off with trailing newlines did not match")
	}
	if !IsAIAttributionLine("Assisted-by: Claude" + tail) {
		t.Error("a credit line with trailing newlines did not match")
	}
	if IsAISignoffLine("Signed-off-by: Claude Dupont <claude.dupont@example.com>" + tail) {
		t.Error("a person's sign-off matched")
	}
}

// The strip functions, not only the line predicate, remove every tool row of
// the shared table and leave every person row: each row is the only credit in
// its message, so a pre-check that skips the message fails here
// (hivecommons/hive#28004).
func TestAICreditLineTableStrips(t *testing.T) {
	data, err := os.ReadFile(creditLineTable)
	if err != nil {
		t.Fatal(err)
	}
	const subject = "fix: a\n\nWhy."
	rows := 0
	for _, row := range strings.Split(string(data), "\n") {
		kind, line, ok := strings.Cut(row, "|")
		if !ok || strings.HasPrefix(row, "#") {
			continue
		}
		rows++
		in := subject + "\n\n" + line
		want, removed := in, 0
		if kind == "tool" {
			want, removed = subject, 1
		}
		for name, strip := range map[string]func(string) (string, int){
			"StripAIAttribution":   StripAIAttribution,
			"StripLaneAttribution": StripLaneAttribution,
		} {
			if got, n := strip(in); got != want || n != removed {
				t.Errorf("%s(%q) = %q, %d; want %q, %d", name, in, got, n, want, removed)
			}
		}
		if got := len(AIAttributionLines(in)); got != removed {
			t.Errorf("AIAttributionLines(%q) lists %d lines, want %d", in, got, removed)
		}
		body, err := json.Marshal(map[string]string{"body": in})
		if err != nil {
			t.Fatal(err)
		}
		out, st := StripAIAttributionJSON(body, Keys{"body": Prose})
		var doc map[string]string
		if err := json.Unmarshal(out, &doc); err != nil {
			t.Fatal(err)
		}
		if doc["body"] != want || st.Attributions != removed {
			t.Errorf("StripAIAttributionJSON(%q) = %q, %d; want %q, %d", in, doc["body"], st.Attributions, want, removed)
		}
	}
	if rows < 60 {
		t.Fatalf("read only %d rows from the table", rows)
	}
}
