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
// The release-version checks (#541) guard a fact no code derives: the
// README's Status line is the single source for "current release", the
// install examples and the integration guide's pin rule restate that
// number, and the claim itself must name a tag the repository carries.
// #541 found every one of those spots saying v0.7.0 while the last tag
// was v0.6.0, so every install path the README fronted was a dead end.
//
// The checks are one-directional on purpose (code → README). The README is
// free to document more than the code forces it to; what it may not do is
// fall behind it.

package crux_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/hivecommons/crux"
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

// TestReadmeDocumentsEveryCommand is #177's item 2: a verb routed in
// cli/cli.go that the README's Commands table has no row for (#167 found
// eight such verbs at once). The verb set is derived from the routing code
// itself, both the dispatch switch and the verbs Env.Run routes ahead of
// it, so a verb added to either fails here until the table grows its row.
// help and its -h/--help forms are usage, not commands; the README covers
// them in prose under the table.
func TestReadmeDocumentsEveryCommand(t *testing.T) {
	body := readme(t)
	// `crux <verb>` in backticks, anywhere in the README: the Commands
	// table rows, plus the prose that walks the same verbs.
	documented := map[string]bool{}
	for _, m := range regexp.MustCompile("`crux ([a-z][a-z-]*)").FindAllStringSubmatch(body, -1) {
		documented[m[1]] = true
	}
	usageForms := map[string]bool{"help": true, "-h": true, "--help": true}
	var missing []string
	for _, v := range routedVerbs(t) {
		if usageForms[v] || documented[v] {
			continue
		}
		missing = append(missing, v)
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		// Run and dispatch may both name a verb; report it once.
		t.Errorf("verbs routed in cli/cli.go with no `crux <verb>` mention in README.md (Commands table): %s",
			strings.Join(slices.Compact(missing), ", "))
	}
}

// routedVerbs reads the verbs cli/cli.go routes: those (*Env).Run peels off
// before the dispatch switch by testing rest[0] (#365), and those
// (*Env).dispatch switches on by name. Reading the real routing rather than
// a copy of it is the same approach as cli/verbs_test.go, which keeps
// RuntimeVerbs honest.
func routedVerbs(t *testing.T) []string {
	t.Helper()
	f := parseGoFile(t, "cli/cli.go")
	// The expression each routing function compares the verb through.
	verbExpr := map[string]string{"Run": "rest[0]", "dispatch": "name"}
	var verbs []string
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || fn.Body == nil || verbExpr[fn.Name.Name] == "" {
			continue
		}
		operand := verbExpr[fn.Name.Name]
		delete(verbExpr, fn.Name.Name)
		isVerb := func(e ast.Expr) bool { return e != nil && types.ExprString(e) == operand }
		found := 0
		add := func(e ast.Expr) {
			verbs = append(verbs, stringConstant(t, e))
			found++
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.BinaryExpr:
				if n.Op == token.EQL && isVerb(n.X) {
					add(n.Y)
				}
			case *ast.SwitchStmt:
				if !isVerb(n.Tag) {
					break
				}
				for _, stmt := range n.Body.List {
					for _, e := range stmt.(*ast.CaseClause).List {
						add(e)
					}
				}
			}
			return true
		})
		if found == 0 {
			t.Fatalf("found no verbs compared with %s in (*Env).%s", operand, fn.Name.Name)
		}
	}
	if len(verbExpr) > 0 {
		t.Fatalf("routing functions not found in cli/cli.go: %v", verbExpr)
	}
	return verbs
}

// stringConstant resolves an expression in cli/cli.go to its string: a
// literal, a constant of package cli, or a constant of another package at
// the module root (agent.AgyTurnSubcommand). Anything else is fatal, so a
// verb spelled in a way this cannot read is never silently skipped.
func stringConstant(t *testing.T, e ast.Expr) string {
	t.Helper()
	dir, name := "cli", ""
	switch e := e.(type) {
	case *ast.BasicLit:
		v, err := strconv.Unquote(e.Value)
		if err != nil {
			t.Fatal(err)
		}
		return v
	case *ast.Ident:
		name = e.Name
	case *ast.SelectorExpr:
		dir, name = types.ExprString(e.X), e.Sel.Name
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		for _, decl := range parseGoFile(t, path).Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, id := range vs.Names {
					if id.Name != name || i >= len(vs.Values) {
						continue
					}
					if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						return stringConstant(t, lit)
					}
				}
			}
		}
	}
	t.Fatalf("cannot resolve verb %s in cli/cli.go to a string constant", types.ExprString(e))
	return ""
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

// currentReleaseClaim matches the README's Status line, the single source
// every other release-version restatement is held to (#541).
var currentReleaseClaim = regexp.MustCompile(`Current release: v(\d+\.\d+\.\d+)\.`)

// releaseTag matches the vX.Y.Z form a release claim may name.
var releaseTag = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// releaseClaims returns every version the pattern captures in body, and
// whether it captured any. A site the pattern no longer matches is a
// rewording these checks must follow, not a pass.
func releaseClaims(body, pattern string) ([]string, bool) {
	var versions []string
	for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(body, -1) {
		versions = append(versions, m[1])
	}
	return versions, len(versions) > 0
}

// proseSpace collapses every whitespace run, line wraps included, to single
// spaces, so a pattern can match a phrase the document wraps across lines.
func proseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// readmeCurrentRelease returns the version the README's Status section names
// as the current release. The line is required: the release-version checks
// key on it, so a reword that drops it fails here rather than disarming them.
func readmeCurrentRelease(t *testing.T, body string) string {
	t.Helper()
	m := currentReleaseClaim.FindStringSubmatch(body)
	if m == nil {
		t.Fatal(`README.md no longer states "Current release: vX.Y.Z." in its Status section — the release-version checks key on that line; restore it or update them`)
	}
	return m[1]
}

// TestReadmeCurrentReleaseRestatementsMatch is #541's comparison inside the
// README: the Status line is the single source for "current release", and
// every spot that restates the number — the container image tag, the archive
// names and the release-page comment in the Install examples — must name the
// same version. #541 found them all saying v0.7.0 while the last tag was
// v0.6.0. The integration guide and the tag itself are checked separately
// below.
func TestReadmeCurrentReleaseRestatementsMatch(t *testing.T) {
	body := proseSpace(readme(t))
	current := readmeCurrentRelease(t, body)
	for _, site := range []struct{ pattern, where string }{
		{`ghcr\.io/hivecommons/crux:(\d+\.\d+\.\d+)`, "container image tag"},
		{`crux_(\d+\.\d+\.\d+)_`, "release archive names"},
		{`from the v(\d+\.\d+\.\d+) release page`, "release-page comment"},
	} {
		claims, ok := releaseClaims(body, site.pattern)
		if !ok {
			t.Errorf("README.md no longer pins a release version in its %s — the Install examples pin the current release so a reader can copy them verbatim; keep them pinned and matching the Status line, or update this check", site.where)
			continue
		}
		for _, v := range claims {
			if v != current {
				t.Errorf("README.md %s pins %s while the Status section says the current release is v%s (#541)", site.where, v, current)
			}
		}
	}
}

// TestIntegrationGuideCurrentReleaseMatchesReadme holds the integration
// guide's pin rule to the README's Status line. #541 found the guide telling
// drivers to pin v0.7.0, a version no tag carried, so its own `go get`
// failed. The floor release is deliberately not compared: it names the
// oldest tag a driver may build against, not what is current.
func TestIntegrationGuideCurrentReleaseMatchesReadme(t *testing.T) {
	current := readmeCurrentRelease(t, proseSpace(readme(t)))
	b, err := os.ReadFile("docs/work-services-integration-guide.md")
	if err != nil {
		t.Skipf("integration guide not present next to the test: %v", err)
	}
	guide := proseSpace(string(b))
	for _, site := range []struct{ pattern, where string }{
		{`current release is \*\*v(\d+\.\d+\.\d+)\*\*`, "current-release sentence"},
		{`pins v(\d+\.\d+\.\d+) or later`, "pin rule"},
		{`crux@v(\d+\.\d+\.\d+)`, "go get pin"},
	} {
		claims, ok := releaseClaims(guide, site.pattern)
		if !ok {
			t.Errorf("docs/work-services-integration-guide.md no longer names a release version in its %s — it tells a driver what to pin; keep it naming the README's current release, or update this check", site.where)
			continue
		}
		for _, v := range claims {
			if v != current {
				t.Errorf("docs/work-services-integration-guide.md %s says v%s while the README's Status section says the current release is v%s (#541)", site.where, v, current)
			}
		}
	}
}

// TestReadmeCurrentReleaseIsTagged is #541's root comparison: the version the
// README claims as the current release must be a tag this repository
// carries. Every install path the README fronts names that version — image
// tag, release page, archives — and #541 found all of them pointing at
// v0.7.0 while no v0.7.0 tag, release, image or formula existed; the ROADMAP
// and the API-CHANGELOG deliberately record a coming release's changelog
// section ahead of its tag, and the README must not turn that into a
// shipped-release claim. The comparison is only sound against the complete
// tag set, so it runs in a full checkout and skips a shallow one (which
// carries at most the tags its fetch brought — release.yml's pre-release
// lane sees only the tag it is cutting, while the README at that commit
// still names the previous release by design) and a tree with no git at
// all. The CI lane that gates this check fetches the full history (ci.yml's
// build job).
func TestReadmeCurrentReleaseIsTagged(t *testing.T) {
	current := "v" + readmeCurrentRelease(t, proseSpace(readme(t)))
	shallow, err := exec.Command("git", "rev-parse", "--is-shallow-repository").Output()
	if err != nil {
		t.Skipf("cannot ask git whether this checkout is shallow: %v", err)
	}
	if strings.TrimSpace(string(shallow)) == "true" {
		t.Skip("this checkout is shallow, so it does not carry the full tag set; nothing sound to compare the README's claim against")
	}
	out, err := exec.Command("git", "tag", "--list", "v*").Output()
	if err != nil {
		t.Skipf("cannot list this checkout's tags: %v", err)
	}
	var tags []string
	for _, tag := range strings.Fields(string(out)) {
		if releaseTag.MatchString(tag) {
			tags = append(tags, tag)
		}
	}
	if len(tags) == 0 {
		t.Skip("this checkout carries no release tags (source archive or fresh history); nothing to compare the README's claim against")
	}
	if !slices.Contains(tags, current) {
		t.Errorf("README.md says the current release is %s but this repository carries no such tag (latest tag: %s) — name the last tagged release, or cut the tag before claiming it (#541)", current, latestReleaseTag(tags))
	}
}

// latestReleaseTag returns the numerically highest tag, for the message
// above: lexical order would call v0.10.0 older than v0.2.0. Every input
// matches releaseTag, so the segment parses cannot fail.
func latestReleaseTag(tags []string) string {
	latest := ""
	for _, tag := range tags {
		if releaseTagLess(latest, tag) {
			latest = tag
		}
	}
	return latest
}

// releaseTagLess compares two vX.Y.Z tags by numeric segment; the empty
// string is less than any tag, so latestReleaseTag can seed with it.
func releaseTagLess(a, b string) bool {
	if a == "" {
		return true
	}
	segment := func(tag string, i int) int {
		n, _ := strconv.Atoi(strings.Split(strings.TrimPrefix(tag, "v"), ".")[i])
		return n
	}
	for i := range 3 {
		if segment(a, i) != segment(b, i) {
			return segment(a, i) < segment(b, i)
		}
	}
	return false
}
