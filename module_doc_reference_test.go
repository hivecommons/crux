// docs/MODULE.md drift check (crux#606).
//
// docs/MODULE.md's "What is in the module" table restates which interface
// roles crux.Runtime is made of. It once listed four of the eleven while
// README.md's CI-checked role table and runtime.go said eleven. This test
// re-derives the embedded interfaces from runtime.go with go/ast, so a role
// added to crux.Runtime fails here until the module overview follows.

package crux_test

import (
	"go/ast"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// runtimeRoles returns the interfaces embedded in crux.Runtime, in source
// order.
func runtimeRoles(t *testing.T) []string {
	t.Helper()
	f := parseGoFile(t, "runtime.go")
	var roles []string
	ast.Inspect(f, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok || ts.Name.Name != "Runtime" {
			return true
		}
		it, ok := ts.Type.(*ast.InterfaceType)
		if !ok {
			return false
		}
		for _, m := range it.Methods.List {
			if len(m.Names) != 0 {
				continue
			}
			if id, ok := m.Type.(*ast.Ident); ok {
				roles = append(roles, id.Name)
			}
		}
		return false
	})
	if len(roles) == 0 {
		t.Fatal("found no embedded interfaces in crux.Runtime in runtime.go")
	}
	return roles
}

func TestModuleDocNamesEveryRuntimeRole(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("docs", "MODULE.md"))
	if err != nil {
		t.Skipf("docs/MODULE.md not present next to the test: %v", err)
	}
	var row string
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "| `crux` |") {
			row = line
			break
		}
	}
	if row == "" {
		t.Fatal("docs/MODULE.md has no `crux` row in its package table")
	}
	var missing []string
	for _, role := range runtimeRoles(t) {
		if !strings.Contains(row, "`"+role+"`") {
			missing = append(missing, role)
		}
	}
	if len(missing) > 0 {
		t.Errorf("crux.Runtime roles not named in docs/MODULE.md's `crux` row: %s", strings.Join(missing, ", "))
	}
}
