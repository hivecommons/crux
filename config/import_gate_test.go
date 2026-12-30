// The stdlib-only leaf gate (crux#550). docs/MODULE.md's package table
// states the contract for this package:
//
//	crux/config | the configuration leaf: config.AgentConfig and the other
//	              YAML-shaped types, stdlib only
//
// and nothing enforced it: config grew imports of crux/api, crux/keystore
// and crux/sandbox, so every one of the ~370 consumers of the YAML-shaped
// types transitively linked the keystore sealed-secret machinery and the
// whole sandbox substrate stack, and the documented property was silently
// false. This test is the enforcement: it parses every non-test source file
// of this package and fails on any import of another package in this
// module, the same approach readme_reference_test.go takes for the factual
// tables README.md states. It is deliberately source-level (go/parser, not
// `go list -deps`) so it sees every file in the directory regardless of
// build constraints, and so it stays hermetic: no toolchain call, no
// network, nothing but the standard library.
package config

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestConfigIsStdlibOnlyLeaf fails when a non-test file in this package
// imports any github.com/hivecommons/crux/... package. config is the most
// imported package in the module; widening it re-couples every consumer to
// the imported package's transitive closure (the crux#550 finding), so the
// import belongs behind a hook the wider package installs (see
// SetSecretFileReader, SetOpenShellPreflight) or in the consumer, not here.
func TestConfigIsStdlibOnlyLeaf(t *testing.T) {
	module := modulePath(t)
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("%s: parse: %v", name, err)
		}
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if path == module || strings.HasPrefix(path, module+"/") {
				pos := fset.Position(imp.Pos())
				t.Errorf("%s:%d: import %q: crux/config is the stdlib-only leaf (docs/MODULE.md); move the dependency behind a hook this package's callers install (crux#550), or into the caller", name, pos.Line, path)
			}
		}
	}
}

// TestModuleDocClaimsStdlibLeaf keeps the gate and the document it enforces
// from drifting apart: if docs/MODULE.md stops describing crux/config as
// stdlib-only, the claim this package is gated on has moved and the gate
// must move with it — silently keeping one while dropping the other is how
// the drift went unnoticed the first time.
func TestModuleDocClaimsStdlibLeaf(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "docs", "MODULE.md"))
	if err != nil {
		t.Skipf("docs/MODULE.md not present next to the package: %v", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, "`crux/config`") && strings.Contains(line, "stdlib only") {
			return
		}
	}
	t.Errorf("docs/MODULE.md no longer states that `crux/config` is stdlib only; update the gate in import_gate_test.go with the claim that replaced it")
}

// modulePath reads the module path from ../go.mod (tests run with the
// package directory as the working directory), so the gate follows the
// module's own declaration instead of a hardcoded copy.
func modulePath(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "go.mod"))
	if err != nil {
		t.Fatalf("read ../go.mod: %v", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if fields := strings.Fields(line); len(fields) == 2 && fields[0] == "module" {
			return fields[1]
		}
	}
	t.Fatalf("../go.mod declares no module path")
	return ""
}
