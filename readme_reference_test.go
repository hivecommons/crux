// README reference-drift checks (crux#285, re-proposing the check crux#177
// sketched before the cutover in hivecommons/hive#23890 made this repository
// the source of truth).
//
// README.md hand-copies facts from the Go code that ships next to it: the
// crux.Runtime role table, the Commands table, the backend sentence, the
// `crux serve` flag row and the repository paths it names in prose. Nothing
// compared the two, so each of those drifted on its own schedule (#110,
// #150, #165, #166, #167, #168, #268, #270). These tests are that
// comparison: the four checks #177 listed plus the serve-flag check #270
// asked for, each re-deriving its fact from the code (reflection for the
// interface, the config list, and go/ast for the CLI sources) so a method,
// verb, backend, serve flag or path that appears in the code fails CI here
// until the README follows.
//
// The checks are one-directional on purpose (code → README). The README is
// free to document more than the code forces it to; what it may not do is
// fall behind it.

package crux_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/agent"
	"github.com/hivecommons/crux/cli"
	"github.com/hivecommons/crux/config"
)

// readme returns README.md from the module root the test runs from,
// skipping when the file is not present (these checks describe the
// repository, not the module; a tree that carries the package without the
// README has nothing to check).
func readme(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Skipf("README.md not present next to the test: %v", err)
	}
	return string(b)
}

// parseGoFile parses one of this module's source files, relative to the
// module root the test runs from.
func parseGoFile(t *testing.T, path string) *ast.File {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parsing %s: %v", path, err)
	}
	return f
}

// TestReadmeNamesEveryRuntimeMethod is #177's item 1: a method of an
// interface embedded in crux.Runtime that README.md does not name.
// Reflection walks the full method set — promoted methods included — so a
// method added to any embedded interface fails here until the role table
// under "What crux exposes" follows.
func TestReadmeNamesEveryRuntimeMethod(t *testing.T) {
	body := readme(t)
	rt := reflect.TypeOf((*crux.Runtime)(nil)).Elem()
	var missing []string
	for i := 0; i < rt.NumMethod(); i++ {
		name := rt.Method(i).Name
		// Word-bounded, so `PauseBy` cannot pass by being a prefix of the
		// documented `PauseByCause`.
		if !wordIn(name, body) {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		t.Errorf("crux.Runtime methods not named in README.md (role table under \"What crux exposes\"): %s",
			strings.Join(missing, ", "))
	}
}

// TestReadmeListsEveryCLIBackend is #177's item 4: an entry in
// config.CLIBackends that README.md never names. #268 was exactly this
// drift (the README said sixteen backends while the list shipped
// twenty-four); the README now defers to the list, and this test holds it
// to that.
func TestReadmeListsEveryCLIBackend(t *testing.T) {
	body := readme(t)
	var missing []string
	for _, b := range config.CLIBackends {
		// Case-insensitive: the README's sentence names Claude, Copilot and
		// friends capitalized and the rest in backticks.
		if !regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(b) + `\b`).MatchString(body) {
			missing = append(missing, b)
		}
	}
	if len(missing) > 0 {
		t.Errorf("config.CLIBackends entries not named in README.md: %s", strings.Join(missing, ", "))
	}
}

// TestReadmeDocumentsEveryCommand is #177's item 2: a verb dispatched in
// cli/cli.go that the README's Commands table has no row for (#167 found
// eight such verbs at once). The verb set is the dispatch switch's case
// literals plus the three subcommand constants declared outside it, so a
// verb added anywhere fails here until the table grows its row. help and
// its -h/--help forms are usage, not commands; the README covers them in
// prose under the table.
func TestReadmeDocumentsEveryCommand(t *testing.T) {
	body := readme(t)
	// `crux <verb>` in backticks, anywhere in the README: the Commands
	// table rows, plus the prose that walks the same verbs.
	documented := map[string]bool{}
	for _, m := range regexp.MustCompile("`crux ([a-z][a-z-]*)").FindAllStringSubmatch(body, -1) {
		documented[m[1]] = true
	}
	usageForms := map[string]bool{"help": true, "-h": true, "--help": true}
	verbs := append(dispatchVerbs(t),
		agent.AgyTurnSubcommand, agent.ClaudeTurnSubcommand, cli.JobBridgeCommand)
	var missing []string
	for _, v := range verbs {
		if usageForms[v] || documented[v] {
			continue
		}
		missing = append(missing, v)
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Errorf("verbs dispatched in cli/cli.go with no `crux <verb>` mention in README.md (Commands table): %s",
			strings.Join(missing, ", "))
	}
}

// dispatchVerbs reads the string literals of the case clauses in
// (*Env).dispatch in cli/cli.go, so the test tracks the real switch rather
// than a copy of it (the same approach as cli/verbs_test.go, which keeps
// RuntimeVerbs honest).
func dispatchVerbs(t *testing.T) []string {
	t.Helper()
	f := parseGoFile(t, "cli/cli.go")
	var verbs []string
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "dispatch" || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			cc, ok := n.(*ast.CaseClause)
			if !ok {
				return true
			}
			for _, e := range cc.List {
				lit, ok := e.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				verbs = append(verbs, v)
			}
			return false
		})
	}
	if len(verbs) == 0 {
		t.Fatal("found no case clauses in (*Env).dispatch")
	}
	return verbs
}

// TestReadmeDocumentsEveryServeFlag is the #270 comparison: a flag
// registered by `crux serve` in cli/serve.go that the README's `crux serve`
// row does not list. #270 found four such flags, one of which silently
// disables the pinned-checkout service.
func TestReadmeDocumentsEveryServeFlag(t *testing.T) {
	body := readme(t)
	// Every --flag token the README carries, as a set: exact tokens, so
	// --token cannot pass for --token-env.
	documented := map[string]bool{}
	for _, f := range regexp.MustCompile(`--[A-Za-z0-9][A-Za-z0-9-]*`).FindAllString(body, -1) {
		documented[f] = true
	}
	var missing []string
	for _, name := range serveFlagNames(t) {
		if !documented["--"+name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Errorf("crux serve flags registered in cli/serve.go but not named in README.md: %s",
			strings.Join(missing, ", "))
	}
}

// serveFlagNames reads the flag names (*Env).cmdServe registers on its flag
// set. A registration is a call on the flag set whose name argument is a
// string literal: the first argument for the value-returning forms
// (fs.Int64("name", …)), the second for the *Var forms that take the
// destination first (fs.StringVar(&v, "name", …)). The default value and
// the usage string are never the name: a *Var call's first argument is the
// destination, and a value-returning call's name leads.
func serveFlagNames(t *testing.T) []string {
	t.Helper()
	f := parseGoFile(t, "cli/serve.go")
	flagName := func(call *ast.CallExpr) (string, bool) {
		unquote := func(e ast.Expr) (string, bool) {
			lit, ok := e.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return "", false
			}
			v, err := strconv.Unquote(lit.Value)
			return v, err == nil
		}
		// Value-returning forms lead with the name.
		if v, ok := unquote(call.Args[0]); ok {
			return v, true
		}
		// *Var forms: (destination, name, default, usage).
		if len(call.Args) > 1 {
			return unquote(call.Args[1])
		}
		return "", false
	}
	var names []string
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "cmdServe" || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); !ok || id.Name != "fs" {
				return true
			}
			if name, ok := flagName(call); ok {
				names = append(names, name)
			}
			return true
		})
	}
	if len(names) == 0 {
		t.Fatal("found no flag registrations in (*Env).cmdServe")
	}
	return names
}

// TestReadmeNamesExistingPaths is #177's item 3: a repository path named in
// README.md that does not exist in the tree. Candidates are the README's
// relative markdown link targets and the path-shaped backticked tokens in
// its prose. Fenced code blocks are skipped (they are commands to run, and
// their paths — /run/crux, defs/scout.yaml — belong to the reader's
// machine), and so is any path anchored to another repository by an
// external link (hive's src/docs/design/crux.md, pkg/defsrc.AgentDefinition).
func TestReadmeNamesExistingPaths(t *testing.T) {
	readme(t) // skip first when the README is not here
	prose := stripFencedBlocks(readme(t))
	prose = regexp.MustCompile(`\[[^\]]*\]\((?:https?://|mailto:|#)[^)]*\)`).ReplaceAllString(prose, "")

	var missing []string
	check := func(path, where string) {
		if _, err := os.Stat(path); err != nil {
			missing = append(missing, path+" ("+where+")")
		}
	}

	// Relative markdown link targets, anchor stripped.
	for _, m := range regexp.MustCompile(`\]\(([^)\s]+)\)`).FindAllStringSubmatch(prose, -1) {
		target := m[1]
		if strings.Contains(target, "://") || strings.HasPrefix(target, "#") {
			continue
		}
		check(strings.SplitN(target, "#", 2)[0], "link")
	}

	// Backticked tokens that look like repository paths: no spaces or
	// shell expansions, and either a source-file extension or a first
	// segment that exists in the tree (which also lets package dirs like
	// `api/client` and `serve/` be checked while hive's
	// `hive.kubestellar.io/v1` and `github.com/...` import paths are not).
	for _, m := range regexp.MustCompile("`([^`\n]+)`").FindAllStringSubmatch(prose, -1) {
		token := m[1]
		if !strings.Contains(token, "/") || !regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]*)*/$|^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)+$`).MatchString(token) {
			continue
		}
		first := strings.SplitN(token, "/", 2)[0]
		if !sourceExtension(token) {
			if _, err := os.Stat(first); err != nil {
				continue
			}
		}
		check(token, "prose")
	}

	if len(missing) > 0 {
		sort.Strings(missing)
		t.Errorf("paths named in README.md that do not exist in this tree: %s", strings.Join(missing, ", "))
	}
}

// sourceExtension reports whether path ends in a file extension this
// repository's sources and docs use, so `docs/foo.md` is always checked
// even while a hypothetical renamed docs directory no longer matches the
// first-segment rule.
func sourceExtension(path string) bool {
	switch {
	case strings.HasSuffix(path, ".go"),
		strings.HasSuffix(path, ".md"),
		strings.HasSuffix(path, ".sh"),
		strings.HasSuffix(path, ".conf"),
		strings.HasSuffix(path, ".yaml"),
		strings.HasSuffix(path, ".yml"),
		strings.HasSuffix(path, ".json"),
		strings.HasSuffix(path, ".txt"):
		return true
	}
	return false
}

// stripFencedBlocks removes ```-fenced code blocks: their contents are
// commands and examples for the reader, not claims about this tree.
func stripFencedBlocks(s string) string {
	var out []string
	inFence := false
	for _, line := range strings.Split(s, "\n") {
		if strings.HasPrefix(line, "```") {
			inFence = !inFence
			continue
		}
		if !inFence {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// wordIn reports whether name appears in body as a whole word.
func wordIn(name, body string) bool {
	return regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`).MatchString(body)
}
