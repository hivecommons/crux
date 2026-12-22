package crux_test

import (
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/agent"
	"github.com/hivecommons/crux/cli"
	"github.com/hivecommons/crux/config"
)

// readme_reference_test.go is the README reference-drift gate (#285, after
// #177). README.md hand-copies facts from the Go code, and nothing compared
// the two, so each fact drifted on its own cadence (#110, #150, #165, #166,
// #167, #168, #268, #270). Each test here pins one fact to its source of
// truth, so a change that adds a method, verb, flag or backend updates the
// README in the same PR instead of drifting until someone files an issue:
//
//   - the crux.Runtime role table  <- the interfaces runtime.go embeds in Runtime
//   - the Commands table           <- the verbs Env.dispatch routes (cli/cli.go)
//   - the `crux serve` flag row    <- the flags cmdServe registers (cli/serve.go)
//   - the backend lists            <- config.CLIBackends and the launch partition
//   - the paths README.md names    <- the repository tree

// readme reads README.md with the fenced code blocks blanked, so the
// extraction below never sees the shell and YAML examples.
func readme(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	return regexp.MustCompile("(?s)```.*?```").ReplaceAllString(string(raw), "")
}

// functionBody returns the lines of the function in file whose declaration
// starts with signature, up to (not including) its closing brace. Go only
// closes a top-level function at a brace in column 0, so nested blocks and
// function literals cannot end the scan early.
func functionBody(t *testing.T, file, signature string) []string {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	var body []string
	inBody := false
	for _, line := range strings.Split(string(raw), "\n") {
		if !inBody {
			if strings.HasPrefix(line, signature) {
				inBody = true
			}
			continue
		}
		if line == "}" {
			return body
		}
		body = append(body, line)
	}
	if !inBody {
		t.Fatalf("%s no longer declares a function starting %q; update readme_reference_test.go", file, signature)
	}
	return body
}

// runtimeRoles are the interfaces crux.Runtime composes, keyed by the row
// label the README role table uses. If Runtime gains or loses an embedded
// interface, the union check at the end of TestREADMERoleTableMatchesRuntime
// fails first and points here (and at the README table).
var runtimeRoles = []struct {
	name string
	typ  reflect.Type
}{
	{"Lifecycle", reflect.TypeOf((*crux.Lifecycle)(nil)).Elem()},
	{"Observer", reflect.TypeOf((*crux.Observer)(nil)).Elem()},
	{"Kicker", reflect.TypeOf((*crux.Kicker)(nil)).Elem()},
	{"Definitions", reflect.TypeOf((*crux.Definitions)(nil)).Elem()},
	{"Fleet", reflect.TypeOf((*crux.Fleet)(nil)).Elem()},
	{"Credentials", reflect.TypeOf((*crux.Credentials)(nil)).Elem()},
	{"Resumer", reflect.TypeOf((*crux.Resumer)(nil)).Elem()},
	{"Supervisor", reflect.TypeOf((*crux.Supervisor)(nil)).Elem()},
	{"Restorer", reflect.TypeOf((*crux.Restorer)(nil)).Elem()},
	{"Background", reflect.TypeOf((*crux.Background)(nil)).Elem()},
	{"Authorizer", reflect.TypeOf((*crux.Authorizer)(nil)).Elem()},
}

func interfaceMethodNames(typ reflect.Type) map[string]bool {
	names := make(map[string]bool, typ.NumMethod())
	for i := 0; i < typ.NumMethod(); i++ {
		names[typ.Method(i).Name] = true
	}
	return names
}

// TestREADMERoleTableMatchesRuntime pins the README's crux.Runtime role
// table (under "### 1. `crux.Runtime`, the Go interface") to the interfaces
// runtime.go embeds in Runtime. #177 found four methods the table omitted;
// they are the kind of omission this test fails on.
func TestREADMERoleTableMatchesRuntime(t *testing.T) {
	lines := strings.Split(readme(t), "\n")
	var rows []string
	inTable := false
	for _, line := range lines {
		if !inTable {
			inTable = line == "| Role | Methods |"
			continue
		}
		if !strings.HasPrefix(line, "|") {
			break
		}
		rows = append(rows, line)
	}
	if len(rows) == 0 {
		t.Fatal("README.md has no role table headed '| Role | Methods |'; update readme_reference_test.go")
	}
	rowRe := regexp.MustCompile("^\\| `([A-Za-z0-9_]+)` \\|(.*)\\|$")
	nameRe := regexp.MustCompile("`([A-Za-z0-9_]+)`")
	readmeNames := make(map[string]map[string]bool)
	for _, row := range rows {
		m := rowRe.FindStringSubmatch(row)
		if m == nil {
			continue // the |---|---| separator
		}
		names := make(map[string]bool)
		for _, n := range nameRe.FindAllStringSubmatch(m[2], -1) {
			names[n[1]] = true
		}
		readmeNames[m[1]] = names
	}
	known := make(map[string]bool)
	for _, role := range runtimeRoles {
		known[role.name] = true
	}
	for role := range readmeNames {
		if !known[role] {
			t.Errorf("README role table row %q matches no interface embedded in crux.Runtime (runtime.go)", role)
		}
	}
	for _, role := range runtimeRoles {
		code := interfaceMethodNames(role.typ)
		documented := readmeNames[role.name]
		for name := range code {
			if !documented[name] {
				t.Errorf("README role table: runtime.go %s.%s is not in the README row for %s — add it", role.name, name, role.name)
			}
		}
		for name := range documented {
			if !code[name] {
				t.Errorf("README role table: the README row for %s names %s, which runtime.go's %s no longer declares — remove it", role.name, name, role.name)
			}
		}
	}
	// The roles must compose exactly crux.Runtime's method set, so a new
	// embedded interface fails here (as an uncovered Runtime method) rather
	// than passing silently undocumented, and an un-embedded role fails on
	// the other direction.
	union := make(map[string]bool)
	for _, role := range runtimeRoles {
		for name := range interfaceMethodNames(role.typ) {
			union[name] = true
		}
	}
	runtimeMethods := interfaceMethodNames(reflect.TypeOf((*crux.Runtime)(nil)).Elem())
	for name := range runtimeMethods {
		if !union[name] {
			t.Errorf("crux.Runtime has method %s that no role in runtimeRoles covers — a new embedded interface? add it to runtimeRoles and the README role table", name)
		}
	}
	for name := range union {
		if !runtimeMethods[name] {
			t.Errorf("role method %s is not on crux.Runtime — a role was removed from Runtime's embed list?", name)
		}
	}
}

// dispatchVerbConstants resolves the non-literal case labels of Env.dispatch
// to the constants cli.go dispatches on, so this test cannot drift from them.
var dispatchVerbConstants = map[string]string{
	"agent.AgyTurnSubcommand":    agent.AgyTurnSubcommand,
	"agent.ClaudeTurnSubcommand": agent.ClaudeTurnSubcommand,
}

// verbsExemptFromCommandsTable are dispatched but deliberately have no
// Commands table row: help (and its spellings) is documented in prose as
// `crux <command> help`.
var verbsExemptFromCommandsTable = map[string]bool{
	"help":   true,
	"-h":     true,
	"--help": true,
}

// verbsDocumentedOutsideDispatch fill Commands table rows for verbs that
// never reach Env.dispatch: --version is a global flag parsed in Run, and
// job-bridge short-circuits in Run before dispatch.
var verbsDocumentedOutsideDispatch = map[string]bool{
	"--version":          true,
	cli.JobBridgeCommand: true,
}

// dispatchedVerbs extracts the verb set Env.dispatch routes, from the case
// labels of its switch.
func dispatchedVerbs(t *testing.T) map[string]bool {
	t.Helper()
	caseRe := regexp.MustCompile(`^\s*case (.*):$`)
	verbs := make(map[string]bool)
	for _, line := range functionBody(t, "cli/cli.go", "func (e *Env) dispatch(") {
		m := caseRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		for _, item := range strings.Split(m[1], ",") {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			var verb string
			if strings.HasPrefix(item, `"`) {
				v, err := strconv.Unquote(item)
				if err != nil {
					t.Fatalf("unquote case label %q in cli/cli.go: %v", item, err)
				}
				verb = v
			} else {
				v, ok := dispatchVerbConstants[item]
				if !ok {
					t.Fatalf("cli/cli.go dispatch has case label %q this test cannot resolve; add it to dispatchVerbConstants", item)
				}
				verb = v
			}
			verbs[verb] = true
		}
	}
	if len(verbs) == 0 {
		t.Fatal("cli/cli.go Env.dispatch routes no verbs; update readme_reference_test.go")
	}
	return verbs
}

// readmeCommandRows extracts the verbs of the Commands table's rows
// (`| `crux verb …` | …` under "## Commands").
func readmeCommandRows(t *testing.T) map[string]bool {
	t.Helper()
	// The verb stops at the closing backtick, not just at whitespace, so
	// `crux ps` yields "ps" and not "ps`".
	rowRe := regexp.MustCompile("^\\| `crux ([^` ]+)")
	rows := make(map[string]bool)
	inSection := false
	for _, line := range strings.Split(readme(t), "\n") {
		if strings.HasPrefix(line, "## ") {
			inSection = line == "## Commands"
			continue
		}
		if !inSection {
			continue
		}
		if m := rowRe.FindStringSubmatch(line); m != nil {
			rows[m[1]] = true
		}
	}
	if len(rows) == 0 {
		t.Fatal("README.md has no '## Commands' table rows; update readme_reference_test.go")
	}
	return rows
}

// TestREADMECommandsTableMatchesDispatch pins the README's Commands table to
// the verbs Env.dispatch routes. #167 found eight subcommands the table
// omitted; they are the kind of omission this test fails on.
func TestREADMECommandsTableMatchesDispatch(t *testing.T) {
	verbs := dispatchedVerbs(t)
	rows := readmeCommandRows(t)
	for verb := range verbs {
		if verbsExemptFromCommandsTable[verb] || rows[verb] {
			continue
		}
		t.Errorf("Commands table: cli/cli.go dispatches %q but README.md has no `crux %s` row — add it", verb, verb)
	}
	for verb := range rows {
		if verbs[verb] || verbsDocumentedOutsideDispatch[verb] {
			continue
		}
		t.Errorf("Commands table: README.md has a `crux %s` row but cli/cli.go no longer dispatches it — remove or update the row", verb)
	}
}

// TestREADMEServeFlagsMatchCmdServe pins the README's `crux serve` row to
// the flags cmdServe registers. #270 found four flags the row omitted, one
// of which silently disables the checkout service; they are the kind of
// omission this test fails on.
func TestREADMEServeFlagsMatchCmdServe(t *testing.T) {
	flagRe := regexp.MustCompile(`fs\.\w+(?:Var)?\((?:&[\w.]+,\s*)?"([a-z0-9-]+)"`)
	registered := make(map[string]bool)
	for _, line := range functionBody(t, "cli/serve.go", "func (e *Env) cmdServe(") {
		for _, m := range flagRe.FindAllStringSubmatch(line, -1) {
			registered[m[1]] = true
		}
	}
	if len(registered) == 0 {
		t.Fatal("cli/serve.go cmdServe registers no flags; update readme_reference_test.go")
	}
	row := ""
	for _, line := range strings.Split(readme(t), "\n") {
		if strings.HasPrefix(line, "| `crux serve` |") {
			row = line
			break
		}
	}
	if row == "" {
		t.Fatal("README.md has no '| `crux serve` |' row in the Commands table; update readme_reference_test.go")
	}
	documented := make(map[string]bool)
	for _, m := range regexp.MustCompile("`--[a-z0-9-]+`").FindAllStringSubmatch(row, -1) {
		documented[strings.TrimSuffix(strings.TrimPrefix(m[0], "`--"), "`")] = true
	}
	for name := range registered {
		if !documented[name] {
			t.Errorf("crux serve flags: cli/serve.go registers --%s but the README 'crux serve' row does not list it — add it", name)
		}
	}
	for name := range documented {
		if !registered[name] {
			t.Errorf("crux serve flags: the README 'crux serve' row lists --%s but cli/serve.go does not register it — remove it", name)
		}
	}
}

// backendList extracts one of the README's two hand-written backend lists:
// the engines the launch dispatch knows by name, and the bare-binary
// remainder.
func backendList(t *testing.T, text, pattern, what string) map[string]bool {
	t.Helper()
	m := regexp.MustCompile(pattern).FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("README.md no longer states %s; update the anchors in readme_reference_test.go", what)
	}
	list := make(map[string]bool)
	for _, field := range strings.Fields(m[1]) {
		list[strings.Trim(field, ",;")] = true
	}
	return list
}

// TestREADMEBackendListsMatchCLIBackends pins the README's backend
// enumerations to config.CLIBackends. #110 and #268 found shipped backends
// the README did not name, and #268 additionally found both launch lists
// stale; those are the omissions this test fails on.
func TestREADMEBackendListsMatchCLIBackends(t *testing.T) {
	text := readme(t)
	for _, backend := range config.CLIBackends {
		if !regexp.MustCompile("\\b" + regexp.QuoteMeta(backend) + "\\b").MatchString(text) {
			t.Errorf("backend %q is in config.CLIBackends but is not named anywhere in README.md — add it (config.CLIBackends is the source of truth)", backend)
		}
	}
	// The agent-package bullet splits CLIBackends into the engines the
	// launch dispatch knows by name and the bare-binary remainder; together
	// the two lists must cover CLIBackends exactly.
	knownByLaunch := backendList(t, text, `engines it knows by name \(([^)]*)\)`, "the engines the launch dispatch knows by name")
	bareBinary := backendList(t, text, `entries \(([^)]*)\)\s+launch as a bare binary`, "the bare-binary backend remainder")
	shipped := make(map[string]bool)
	for _, backend := range config.CLIBackends {
		shipped[backend] = true
	}
	for name := range knownByLaunch {
		if bareBinary[name] {
			t.Errorf("backend %q is listed in the README both as known by name and as a bare binary — pick one", name)
		}
		if !shipped[name] {
			t.Errorf("README lists %q as a backend the launch dispatch knows by name, but config.CLIBackends does not have it — remove it", name)
		}
	}
	for name := range bareBinary {
		if !shipped[name] {
			t.Errorf("README lists %q as a bare-binary backend, but config.CLIBackends does not have it — remove it", name)
		}
	}
	for _, backend := range config.CLIBackends {
		if !knownByLaunch[backend] && !bareBinary[backend] {
			t.Errorf("backend %q is in config.CLIBackends but in neither README launch list — add it to one (agent/backend_launch_cmd.go decides which)", backend)
		}
	}
}

// TestREADMEPathsExist pins every path README.md names — markdown link
// targets and inline code spans shaped like repository paths — to the
// repository tree.
func TestREADMEPathsExist(t *testing.T) {
	text := readme(t)
	for _, m := range regexp.MustCompile(`\]\(([^)]+)\)`).FindAllStringSubmatch(text, -1) {
		target := m[1]
		if i := strings.Index(target, "#"); i >= 0 {
			target = target[:i]
		}
		if target == "" || strings.HasPrefix(target, "#") || strings.Contains(target, ":") {
			continue // in-page anchors and absolute URLs
		}
		if _, err := os.Stat(target); err != nil {
			t.Errorf("README.md links to %s, which does not exist in the repository", target)
		}
	}
	// First segments that name somewhere other than this repository: src/
	// is Hive's tree (this code's pre-cutover home) and github.com/ starts
	// an import path.
	foreignRoots := map[string]bool{"src": true, "github.com": true}
	pathRe := regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)+$`)
	for _, m := range regexp.MustCompile("`([^`\n]+)`").FindAllStringSubmatch(text, -1) {
		span := m[1]
		if !pathRe.MatchString(span) {
			continue
		}
		root := strings.SplitN(span, "/", 2)[0]
		if foreignRoots[root] {
			continue
		}
		// A span claims to be a repository path when its first segment is
		// a directory here, or when it is shaped like one of this repo's
		// files (.go, .sh) or directories (trailing slash).
		rootIsDir := false
		if info, err := os.Stat(root); err == nil && info.IsDir() {
			rootIsDir = true
		}
		if !rootIsDir && !strings.HasSuffix(span, ".go") && !strings.HasSuffix(span, ".sh") && !strings.HasSuffix(span, "/") {
			continue
		}
		if _, err := os.Stat(span); err != nil {
			t.Errorf("README.md names %s, which does not exist in the repository", span)
		}
	}
}
