package crux

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestSignalsRunbookListsEveryInstrument keeps runbooks/signals.md complete:
// an instrument missing from it is one an operator cannot act on. Instrument
// names are read from the non-test sources as string literals of the form
// "crux.<area>.<name>".
func TestSignalsRunbookListsEveryInstrument(t *testing.T) {
	runbook, err := os.ReadFile(filepath.Join("runbooks", "signals.md"))
	if err != nil {
		t.Fatal(err)
	}
	literal := regexp.MustCompile(`"(crux(?:\.[a-z0-9_]+){2,})"`)
	found := 0
	err = filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range literal.FindAllSubmatch(src, -1) {
			found++
			if name := string(m[1]); !strings.Contains(string(runbook), "| `"+name+"` |") {
				t.Errorf("%s: %s has no row in the runbooks/signals.md instrument table", path, name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found == 0 {
		t.Fatal("no instrument names found; the pattern no longer matches the sources")
	}
}

// TestRunbookListsEveryProxyRefusalReason keeps the refusal table in
// runbooks/agent-not-working.md complete: a reason code an operator sees on a
// 403 or on crux.proxy.blocked.requests must have a row saying what to do.
func TestRunbookListsEveryProxyRefusalReason(t *testing.T) {
	runbook, err := os.ReadFile(filepath.Join("runbooks", "agent-not-working.md"))
	if err != nil {
		t.Fatal(err)
	}
	constant := regexp.MustCompile(`(?m)^\s*(?:DenyReason|blockedReason)[A-Za-z]*\s*=\s*"([a-z_]+)"`)
	found := 0
	for _, path := range []string{
		filepath.Join("proxy", "denial_message.go"),
		filepath.Join("proxy", "tunnel_metrics.go"),
	} {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range constant.FindAllSubmatch(src, -1) {
			found++
			if code := string(m[1]); !strings.Contains(string(runbook), "`"+code+"`") {
				t.Errorf("%s: reason %q is not in the refusal table of runbooks/agent-not-working.md", path, code)
			}
		}
	}
	if found == 0 {
		t.Fatal("no reason codes found; the pattern no longer matches the sources")
	}
}
