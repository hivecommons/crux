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
// (hivecommons/hive#13536). It is a port of hive's
// src/internal/testutil/crux_boundary_ratchet_test.go, which stayed behind in
// the hive repository when this module's published-copy mirror was retired
// (hivecommons/hive#23890) and therefore walked hive's consumers, never the
// packages in here (crux#645). crux/agent is the runtime's implementation:
// the manager, kick files, engine adapters and the tmux funnel. Every other
// package in this module is a consumer and should reach it only through the
// exported runtime surface (the root crux package, crux/runtime). Two numbers
// measure how far the code is from that today, and neither may grow:
//
//  1. cruxSymbolBaseline — per package, the number of DISTINCT
//     `agent.<Symbol>` selectors referenced from Go files (tests included:
//     a test that builds an agent.Manager to drive a handler is coupling the
//     runtime surface has to serve too) outside the agent tree. A new symbol
//     is new coupling; the way to add behaviour is to widen the root crux
//     package (or crux/runtime), not to reach for another internal.
//  2. cruxTmuxBaseline — per package, the number of NON-TEST Go files outside
//     agent/tmux and agent/tmuxcompat that name the tmux binary: a string
//     literal exactly "tmux" (exec.Command("tmux", ...), exec.LookPath("tmux"),
//     or a constant that feeds one). Every production tmux call belongs behind
//     one of those two packages; hermetic tests that drive a real tmux are not
//     the target. One literal shape is deliberately not counted: a constant
//     declaration whose explicit type is a named type (`KindTmux Kind = "tmux"`)
//     names a typed enum value — agent/sessionbackend's backend selector —
//     never an argv[0] hoisted for exec.Command. An untyped `const bin =
//     "tmux"` and an explicitly string-typed `const tmuxCmd string = "tmux"`
//     are both hoists and both count.
//
// Both are ratchets, not targets, and both are exact: a count above its
// baseline fails, and so does a count BELOW it. When you remove a symbol or a
// tmux call site, lower the baseline in the same change (the failure names the
// new value); never raise one. Holding the baseline at the measured count is
// what stops removed coupling from quietly growing back into the headroom.
// Packages are keyed by their path relative to the module root (e.g. "proxy",
// "cli"); the root package is keyed "crux". A package with no entry has a
// baseline of zero, so coupling in a brand-new consumer fails closed.
//
// The baselines were seeded at the measured counts when the ratchet was
// ported into this module (crux#645), with exactly the AST walk below (so a
// re-measure is `go test ./internal/testutil -run TestCruxBoundaryRatchet
// -v`, not a grep). What the seed counts name, per package: proxy's are the
// GitHub proxy's identity, autonomy-level, UID-map and linear-credential
// wiring — the coupling the missing gate let grow; cli's are the manager its
// runtime.go constructs; runtime's are the host wiring the Runtime seam
// injects; cruxtest's are the test-construction leaf; paneclass' are the
// pane-classification vocabulary; crux's are the root package's own
// alias-contract tests, which verify the surface against the internals it
// re-exports and so are not expected to reach 0 — a new symbol there is
// still new coupling and still fails.
var cruxSymbolBaseline = map[string]int{
	"proxy":     17,
	"runtime":   17,
	"crux":      24,
	"cli":       12,
	"cruxtest":  5,
	"paneclass": 4,
}

// cruxTmuxBaseline is the per-package count of non-test files that name the
// tmux binary outside agent/tmux and agent/tmuxcompat (see above). Empty at
// the port: every production tmux call in the module already goes through
// the funnel, and the only other exact-"tmux" literal outside the two
// exempt trees is agent/sessionbackend's KindTmux enum value, which the
// detector skips by shape. Any new entry here is a regression: a production
// tmux call belongs behind the funnel.
var cruxTmuxBaseline = map[string]int{}

const (
	cruxAgentImportPath = "github.com/hivecommons/crux/agent"
	cruxTmuxLiteral     = "tmux"
)

// cruxBoundaryRoot is the module root, relative to this package's directory
// (internal/testutil). Everything in the module except the agent tree is a
// consumer of crux/agent, so the whole module is walked and the per-counter
// exemptions below decide what each file counts towards.
var cruxBoundaryRoot = filepath.Join("..", "..")

// cruxInsidePrefixes are the agent tree itself, relative to the module root.
// Files under it are the thing being protected, not consumers, so they carry
// no agent.<Symbol> count of their own (an import of crux/agent from inside
// the runtime is not coupling to measure).
var cruxInsidePrefixes = []string{"agent"}

// cruxTmuxExemptPrefixes are the trees that may spawn the tmux binary,
// relative to the module root: the funnel and its compatibility client.
// Files under them are not counted by the tmux rule.
var cruxTmuxExemptPrefixes = []string{"agent/tmux", "agent/tmuxcompat"}

// cruxInside reports whether rel (a module-relative directory) is one of
// prefixes or nested under one.
func cruxInside(rel string, prefixes []string) bool {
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
// names the baseline to lower. It is a parse of every .go file in the module
// with no type-checking, so it runs in a second or two and is fully
// deterministic.
func TestCruxBoundaryRatchet(t *testing.T) {
	m := measureCruxBoundary(t)
	if m.files == 0 {
		t.Fatalf("no .go files found under %s — is the test running from internal/testutil?", cruxBoundaryRoot)
	}

	var failures []string

	for _, pkg := range sortedSetKeys(mapKeysAsSet(m.symbols)) {
		t.Logf("agent.<Symbol> references: %-24s %3d", pkg, len(m.symbols[pkg]))
	}
	for _, pkg := range sortedSetKeys(mapKeysAsSet(m.tmuxFiles)) {
		t.Logf("tmux-invoking files:       %-24s %3d", pkg, len(m.tmuxFiles[pkg]))
	}

	for _, pkg := range sortedKeysUnion(cruxSymbolBaseline, mapKeysAsSet(m.symbols)) {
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

	for _, pkg := range sortedKeysUnion(cruxTmuxBaseline, mapKeysAsSet(m.tmuxFiles)) {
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
		t.Fatalf("Crux boundary ratchet (crux#645, hivecommons/hive#13536):\n\n%s\n"+
			"New agent.<Symbol> references belong on the exported runtime surface (the root crux package or crux/runtime); "+
			"new tmux calls belong inside agent/tmux or agent/tmuxcompat. Remove the coupling, or move an existing "+
			"reference out so the count does not grow. A baseline above the measured count must be lowered to it in the same change.",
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

// measureCruxBoundary parses every .go file in the module (skipping testdata,
// dot-directories and nothing else) and records, per package, the distinct
// agent.<Symbol> selectors outside the agent tree and the non-test files that
// name the tmux binary outside the funnel's two packages.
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
		rel := cruxRelPath(path)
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
		pkg := cruxPkgKey(rel)
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("parsing %s: %w", path, err)
		}
		if !cruxInside(filepath.ToSlash(filepath.Dir(rel)), cruxInsidePrefixes) {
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
		if !strings.HasSuffix(d.Name(), "_test.go") &&
			!cruxInside(filepath.ToSlash(filepath.Dir(rel)), cruxTmuxExemptPrefixes) &&
			cruxInvokesTmux(file) {
			m.tmuxFiles[pkg] = append(m.tmuxFiles[pkg], filepath.ToSlash(rel))
		}
		return nil
	}))
	if err != nil {
		t.Fatalf("walking %s: %v", cruxBoundaryRoot, err)
	}
	return m
}

// cruxRelPath returns path relative to the module root.
func cruxRelPath(path string) string {
	rel, err := filepath.Rel(cruxBoundaryRoot, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}

// cruxPkgKey keys a file's package for the baseline tables: its directory
// relative to the module root, with the root package named "crux" (its import
// path's last element).
func cruxPkgKey(rel string) string {
	dir := filepath.ToSlash(filepath.Dir(rel))
	if dir == "." {
		return "crux"
	}
	return dir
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
// Comments and prose mentioning tmux do not count, and neither does a
// constant declaration whose explicit type is a named type: `KindTmux Kind =
// "tmux"` names a typed enum value (a backend selector), not a command name.
// An untyped `const bin = "tmux"` and a `const tmuxCmd string = "tmux"` hoist
// are exactly what this detector exists to catch, so both count. Struct tags
// never match: their literal is the whole tag (`json:"tmux"`), not the bare
// word.
func cruxInvokesTmux(file *ast.File) bool {
	ignored := cruxTypedConstLiterals(file)
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		if found {
			return false
		}
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING || ignored[lit] {
			return true
		}
		if v, err := strconv.Unquote(lit.Value); err == nil && v == cruxTmuxLiteral {
			found = true
		}
		return true
	})
	return found
}

// cruxTypedConstLiterals returns the string literals that are the values of
// constant declarations whose explicit type is a named type (enum kinds:
// `KindTmux Kind = "tmux"`). Such a literal is a value of that type, never an
// argv[0]. A constant hoisted with the predeclared string type (`const
// tmuxCmd string = "tmux"`) is not exempt: it names the binary as plainly as
// an untyped hoist, so it still counts.
func cruxTypedConstLiterals(file *ast.File) map[*ast.BasicLit]bool {
	ignored := map[*ast.BasicLit]bool{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || vs.Type == nil || cruxPredeclaredString(vs.Type) {
				continue
			}
			for _, v := range vs.Values {
				if lit, ok := v.(*ast.BasicLit); ok {
					ignored[lit] = true
				}
			}
		}
	}
	return ignored
}

// cruxPredeclaredString reports whether typ is the predeclared string type,
// plain or parenthesized — go/parser keeps a parenthesized type as an
// *ast.ParenExpr, so `const tmuxCmd (string) = "tmux"` must unwrap to the
// same hoist as the plainly written one. A named type defined from string
// (`Kind`) or a selector (`sessionbackend.Kind`) is an enum kind and stays
// exempt; the predeclared type itself is the explicit-typed hoist the
// exemption must not cover. Without type information this is a syntactic
// call: `type Cmd = string` followed by `const c Cmd = "tmux"` would slip
// past it, a documented limitation of the detector.
func cruxPredeclaredString(typ ast.Expr) bool {
	for {
		paren, ok := typ.(*ast.ParenExpr)
		if !ok {
			break
		}
		typ = paren.X
	}
	id, ok := typ.(*ast.Ident)
	return ok && id.Name == "string"
}

// mapKeysAsSet returns the keys of any map as a set, so the baseline checks
// can union baseline and measured package names without a helper per value
// type.
func mapKeysAsSet[K comparable, V any](m map[K]V) map[K]bool {
	set := make(map[K]bool, len(m))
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
	if !cruxInvokesTmux(parse(`package x
const tmuxCmd string = "tmux"
`)) {
		t.Fatal("explicitly string-typed \"tmux\" hoist not detected")
	}
	if !cruxInvokesTmux(parse(`package x
const tmuxCmd (string) = "tmux"
`)) {
		t.Fatal("parenthesized string-typed \"tmux\" hoist not detected")
	}
	if cruxInvokesTmux(parse(`package x
type Kind string
const KindTmux Kind = "tmux"
`)) {
		t.Fatal("typed enum value must not count as an invocation (agent/sessionbackend's KindTmux)")
	}
	if cruxInvokesTmux(parse(`package x
import "github.com/hivecommons/crux/agent/sessionbackend"
const KindTmux sessionbackend.Kind = "tmux"
`)) {
		t.Fatal("selector-typed enum value must not count as an invocation")
	}
	if cruxInvokesTmux(parse(`package x
// tmux is mentioned in a comment and in prose only.
var msg = "tmux session missing"
`)) {
		t.Fatal("prose mention of tmux must not count as an invocation")
	}
	if cruxInvokesTmux(parse(`package x
type T struct { Tmux string ` + "`json:\"tmux\"`" + ` }
`)) {
		t.Fatal("struct tag must not count as an invocation")
	}

	if !cruxInside("agent", cruxInsidePrefixes) || !cruxInside("agent/tmux", cruxInsidePrefixes) {
		t.Fatal("agent tree not recognised as inside")
	}
	if cruxInside("agentmode", cruxInsidePrefixes) || cruxInside("agent/tmuxy", cruxTmuxExemptPrefixes) {
		t.Fatal("prefix match must not leak past a path element boundary")
	}
	if !cruxInside("agent/tmuxcompat", cruxTmuxExemptPrefixes) || cruxInside("agent", cruxTmuxExemptPrefixes) {
		t.Fatal("tmux exemption set mismatch")
	}
	if got := cruxPkgKey("runtime.go"); got != "crux" {
		t.Fatalf("root package key = %q, want crux", got)
	}
	if got := cruxPkgKey("proxy/github_proxy.go"); got != "proxy" {
		t.Fatalf("proxy package key = %q, want proxy", got)
	}

	if got := cruxStaleBaseline("cruxSymbolBaseline", "proxy", 18, 17); !strings.Contains(got, `cruxSymbolBaseline["proxy"] is 18`) || !strings.Contains(got, "lower it to 17") {
		t.Fatalf("stale-baseline message = %q", got)
	}
}
