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
