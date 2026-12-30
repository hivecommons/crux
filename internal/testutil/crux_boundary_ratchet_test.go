package testutil

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// This file is the architecture ratchet for the Crux boundary
// (hivecommons/hive#13536; ported into this module by crux#645, which found
// three packages citing a gate that had stayed behind in Hive when the mirror
// was retired). Crux is crux/agent and its ring; every other package in this
// module — proxy, cli, the runtime package, the root crux package — is a
// consumer and should reach the runtime only through the exported surface
// (the crux package or crux/runtime). Two numbers measure how far the code is
// from that today, and neither may grow:
//
//  1. cruxSymbolBaseline — per importing package, the number of DISTINCT
//     `agent.<Symbol>` selectors referenced from Go files (tests included:
//     a test that builds an agent.Manager to drive a proxy handler is
//     coupling the runtime surface has to serve too) outside crux/agent's
//     own tree. A new symbol is new coupling; the way to add behaviour is to
//     widen crux.Runtime (or an equivalent exported seam in the crux
//     package), not to reach for another internal.
//  2. cruxTmuxBaseline — per package, the number of NON-TEST Go files outside
//     agent/tmux and agent/tmuxcompat that invoke tmux: a string literal
//     exactly "tmux" (exec.Command("tmux", ...), exec.LookPath("tmux"), or a
//     constant that feeds one). Every production tmux call belongs behind
//     one of those two packages; hermetic tests that drive a real tmux are
//     not the target.
//
// Both are ratchets, not targets, and both are exact: a count above its
// baseline fails, and so does a count BELOW it. When you remove a symbol or a
// tmux call site, lower the baseline in the same change (the failure names the
// new value); never raise one. Holding the baseline at the measured count is
// what stops removed coupling from quietly growing back into the headroom.
// Packages are keyed by their path relative to the module root (e.g. "proxy",
// "agent/sessionbackend"; "." is the root crux package); a package with no
// entry has a baseline of zero, so coupling in a brand-new consumer fails
// closed.
//
// Seeded at the measured counts when the ratchet was ported (crux#645), with
// exactly the AST walk below (so a re-measure is `go test ./internal/testutil
// -run TestCruxBoundaryRatchet -v`, not a grep). The root crux package's
// count is all test-side: its non-test files import nothing from crux/agent
// (crux/agent imports them), and its tests build managers and exercise the
// mode vocabulary directly. The proxy's non-test files load UID maps and
// credentials (github_proxy.go, github_proxy_identity.go) and read the
// agent-mode vocabulary (autonomy_levels.go), and its tests build managers
// and parse capabilities directly. cli constructs the manager in runtime.go;
// cruxtest is the test-construction seam (the hive-side ratchet exempted its
// ancestor the same way); runtime wires the manager and its options; paneclass
// classifies the panes the manager produces. None of those counts may grow.
var cruxSymbolBaseline = map[string]int{
	".":         24,
	"cli":       12,
	"cruxtest":  5,
	"paneclass": 4,
	"proxy":     17,
	"runtime":   17,
}

// cruxTmuxBaseline is the per-package count of non-test files that invoke
// tmux outside the funnel (agent/tmux, agent/tmuxcompat; see above). A grep
// for the word also matches comments, struct tags and the sessionbackend
// Kind enum; the AST walk here counts only invocations, which is what a
// funnel has to absorb.
//
// Empty when the ratchet was ported (crux#645): agent/tmux and
// agent/tmuxcompat are the only packages that spawn the binary, and the
// sessionbackend enum value names a backend kind, not a command. Any new
// entry here is a regression.
var cruxTmuxBaseline = map[string]int{}

const (
	cruxAgentImportPath = "github.com/hivecommons/crux/agent"
	cruxTmuxLiteral     = "tmux"
)

// cruxBoundaryRoot is the tree the ratchet walks, relative to this package's
// directory (internal/testutil): the whole module. Hidden directories and
// testdata are skipped by ratchetWalk and the fn below; crux/agent's own
// tree is the thing being protected and is skipped package by package (an
// import of crux/agent from inside the runtime is not coupling to measure).
var cruxBoundaryRoot = filepath.Join("..", "..")

// cruxInsidePrefixes are the trees the symbol counter skips, relative to the
// module root: crux/agent itself. Files under them are the implementation,
// not consumers.
var cruxInsidePrefixes = []string{"agent"}

// cruxTmuxInsidePrefixes are the trees the tmux counter skips, relative to
// the module root: the tmux funnel. Files under them are the one place
// allowed to spawn the binary.
var cruxTmuxInsidePrefixes = []string{"agent/tmux", "agent/tmuxcompat"}

// cruxInsidePrefix reports whether rel (a module-root-relative package path)
// is one of prefixes or nested under one.
func cruxInsidePrefix(rel string, prefixes []string) bool {
	for _, p := range prefixes {
		if rel == p || strings.HasPrefix(rel, p+"/") {
			return true
		}
	}
	return false
}

type cruxMeasurement struct {
	// symbols maps package → distinct agent.<Symbol> names referenced.
	symbols map[string]map[string]bool
	// tmuxFiles maps package → files that invoke tmux.
	tmuxFiles map[string][]string
	files     int
}

// TestCruxBoundaryRatchet fails when either coupling count differs from its
// recorded baseline: above it names the offending symbols or files, below it
// names the baseline to lower. It is a parse of every non-test Go file in the
// module with no type-checking, so it runs in a second or two and is fully
// deterministic.
func TestCruxBoundaryRatchet(t *testing.T) {
	m := measureCruxBoundary(t)
	if m.files == 0 {
		t.Fatalf("no non-test .go files found under %s — is the test running from internal/testutil?", cruxBoundaryRoot)
	}

	var failures []string

	for _, pkg := range sortedSetKeys(mapKeysOfSetsAsSet(m.symbols)) {
		t.Logf("agent.<Symbol> references: %-16s %3d", pkg, len(m.symbols[pkg]))
	}
	for _, pkg := range sortedSetKeys(mapKeysOfSlicesAsSet(m.tmuxFiles)) {
		t.Logf("tmux-invoking files:       %-16s %3d", pkg, len(m.tmuxFiles[pkg]))
	}

	for _, pkg := range sortedKeysUnion(cruxSymbolBaseline, mapKeysOfSetsAsSet(m.symbols)) {
		got := len(m.symbols[pkg])
		want := cruxSymbolBaseline[pkg]
		switch {
		case got > want:
			failures = append(failures, fmt.Sprintf(
				"%s references %d distinct agent.<Symbol> identifiers, above its baseline of %d:\n%s",
				pkg, got, want, indentList(sortedSetKeys(m.symbols[pkg]))))
		case got < want:
			failures = append(failures, cruxStaleBaseline("cruxSymbolBaseline", pkg, want, got))
		}
	}

	for _, pkg := range sortedKeysUnion(cruxTmuxBaseline, mapKeysOfSlicesAsSet(m.tmuxFiles)) {
		files := m.tmuxFiles[pkg]
		got := len(files)
		want := cruxTmuxBaseline[pkg]
		switch {
		case got > want:
			sort.Strings(files)
			failures = append(failures, fmt.Sprintf(
				"%s has %d non-test files invoking tmux, above its baseline of %d:\n%s",
				pkg, got, want, indentList(files)))
		case got < want:
			failures = append(failures, cruxStaleBaseline("cruxTmuxBaseline", pkg, want, got))
		}
	}

	if len(failures) > 0 {
		t.Fatalf("Crux boundary ratchet (crux#645, ported from hivecommons/hive#13536):\n\n%s\n"+
			"New agent.<Symbol> references belong on the exported runtime surface (the crux package); new tmux calls belong "+
			"inside agent/tmux or agent/tmuxcompat. Remove the coupling, or move an existing reference out so the count does not grow. "+
			"A baseline above the measured count must be lowered to it in the same change.",
			strings.Join(failures, "\n\n"))
	}
}

// cruxStaleBaseline is the failure for a baseline above the measured count.
// The ratchet fails closed on it so headroom left by removed coupling cannot
// be silently re-used by a later change.
func cruxStaleBaseline(table, pkg string, want, got int) string {
	return fmt.Sprintf("%s[%q] is %d but the measured count is %d: lower it to %d in "+
		"internal/testutil/crux_boundary_ratchet_test.go (delete the entry when it reaches 0)",
		table, pkg, want, got, got)
}

// measureCruxBoundary parses every non-test Go file in the module (skipping
// crux/agent's own tree, the tmux funnel, hidden directories and testdata)
// and records, per package, the distinct agent.<Symbol> selectors and the
// files that invoke tmux. Test files are parsed too — the symbol counter
// counts them, the tmux counter does not.
func measureCruxBoundary(t *testing.T) cruxMeasurement {
	t.Helper()
	m := cruxMeasurement{
		symbols:   map[string]map[string]bool{},
		tmuxFiles: map[string][]string{},
	}
	fset := token.NewFileSet()
	err := filepath.WalkDir(cruxBoundaryRoot, ratchetWalk(cruxBoundaryRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := cruxRelPath(cruxBoundaryRoot, path)
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		m.files++
		pkg := filepath.ToSlash(filepath.Dir(rel))
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("parsing %s: %w", path, err)
		}
		if !cruxInsidePrefix(pkg, cruxInsidePrefixes) {
			if alias := cruxAgentAlias(file); alias != "" {
				set := m.symbols[pkg]
				if set == nil {
					set = map[string]bool{}
					m.symbols[pkg] = set
				}
				for sym := range cruxSelectorsOf(file, alias) {
					set[sym] = true
				}
			}
		}
		if !strings.HasSuffix(d.Name(), "_test.go") && !cruxInsidePrefix(pkg, cruxTmuxInsidePrefixes) && cruxInvokesTmux(file) {
			m.tmuxFiles[pkg] = append(m.tmuxFiles[pkg], filepath.ToSlash(rel))
		}
		return nil
	}))
	if err != nil {
		t.Fatalf("walking %s: %v", cruxBoundaryRoot, err)
	}
	return m
}

// cruxRelPath returns path relative to the module root, given that root is
// cruxBoundaryRoot (../..). Files in the module's root package key their
// package as ".".
func cruxRelPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}

// cruxAgentAlias returns the local name under which file imports crux/agent,
// or "" when it does not. A dot or blank import contributes no selectors and
// is reported as "" too; neither occurs today.
func cruxAgentAlias(file *ast.File) string {
	for _, spec := range file.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		if err != nil || p != cruxAgentImportPath {
			continue
		}
		if spec.Name == nil {
			return "agent"
		}
		if spec.Name.Name == "." || spec.Name.Name == "_" {
			return ""
		}
		return spec.Name.Name
	}
	return ""
}

// cruxSelectorsOf collects the distinct <alias>.<Sel> identifiers in file.
// Without type information a local variable shadowing the alias would be
// miscounted; the package is never shadowed in practice and a false positive
// only makes the ratchet stricter.
func cruxSelectorsOf(file *ast.File, alias string) map[string]bool {
	out := map[string]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); ok && id.Name == alias {
			out[sel.Sel.Name] = true
		}
		return true
	})
	return out
}

// cruxInvokesTmux reports whether file contains a string literal whose value
// is exactly "tmux" — the argv[0] of every exec.Command / exec.LookPath call
// that drives tmux, whether written inline or hoisted into a constant.
// Comments, prose and struct tags mentioning tmux do not count, and neither
// does a TYPED constant's value (agent/sessionbackend's KindTmux): that names
// a backend kind in an enum, not the binary a call spawns.
func cruxInvokesTmux(file *ast.File) bool {
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		if found {
			return false
		}
		switch v := n.(type) {
		case *ast.ValueSpec:
			// Skip the values of a typed spec (an enum member); an untyped
			// hoist such as `const bin = "tmux"` still counts.
			return v.Type == nil
		case *ast.BasicLit:
			if v.Kind == token.STRING {
				if s, err := strconv.Unquote(v.Value); err == nil && s == cruxTmuxLiteral {
					found = true
				}
			}
		}
		return true
	})
	return found
}

func mapKeysOfSetsAsSet(m map[string]map[string]bool) map[string]bool {
	set := make(map[string]bool, len(m))
	for k := range m {
		set[k] = true
	}
	return set
}

func mapKeysOfSlicesAsSet(m map[string][]string) map[string]bool {
	set := make(map[string]bool, len(m))
	for k := range m {
		set[k] = true
	}
	return set
}

// sortedKeysUnion returns the sorted union of the baseline's packages and
// the measured ones, so a package that appears on either side is checked.
func sortedKeysUnion(baseline map[string]int, measured map[string]bool) []string {
	set := make(map[string]bool, len(baseline)+len(measured))
	for k := range baseline {
		set[k] = true
	}
	for k := range measured {
		set[k] = true
	}
	return sortedSetKeys(set)
}

func sortedSetKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func indentList(items []string) string {
	var b strings.Builder
	for _, it := range items {
		fmt.Fprintf(&b, "    %s\n", it)
	}
	return b.String()
}

// TestCruxBoundaryDetectors pins the two detectors on small sources so a
// refactor of the walk cannot silently stop counting.
func TestCruxBoundaryDetectors(t *testing.T) {
	parse := func(src string) *ast.File {
		t.Helper()
		f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		return f
	}

	aliased := parse(`package x
import ag "github.com/hivecommons/crux/agent"
var _ = ag.Manager{}
func f(a *ag.AgentProcess) { _ = a; _ = ag.StateRunning; _ = ag.Manager{} }
`)
	if got := cruxAgentAlias(aliased); got != "ag" {
		t.Fatalf("alias = %q, want ag", got)
	}
	if got := sortedSetKeys(cruxSelectorsOf(aliased, "ag")); strings.Join(got, ",") != "AgentProcess,Manager,StateRunning" {
		t.Fatalf("selectors = %v", got)
	}

	plain := parse(`package x
import "github.com/hivecommons/crux/agent"
var _ = agent.Manager{}
`)
	if got := cruxAgentAlias(plain); got != "agent" {
		t.Fatalf("alias = %q, want agent", got)
	}
	if got := cruxAgentAlias(parse(`package x
import "os"
var _ = os.Args
`)); got != "" {
		t.Fatalf("alias for non-importer = %q, want empty", got)
	}

	if !cruxInvokesTmux(parse(`package x
import "os/exec"
var _ = exec.Command("tmux", "ls")
`)) {
		t.Fatal("exec.Command(\"tmux\") not detected")
	}
	if !cruxInvokesTmux(parse(`package x
const bin = "tmux"
`)) {
		t.Fatal("hoisted \"tmux\" constant not detected")
	}
	if cruxInvokesTmux(parse(`package x
// tmux is mentioned in a comment and in prose only.
var msg = "tmux session missing"
`)) {
		t.Fatal("prose mention of tmux must not count as an invocation")
	}
	if cruxInvokesTmux(parse(`package x
type Kind string
const KindTmux Kind = "tmux"
`)) {
		t.Fatal("a typed enum member naming the tmux backend is not an invocation")
	}

	if got := cruxStaleBaseline("cruxSymbolBaseline", "proxy", 21, 20); !strings.Contains(got, `cruxSymbolBaseline["proxy"] is 21`) || !strings.Contains(got, "lower it to 20") {
		t.Fatalf("stale-baseline message = %q", got)
	}
}
