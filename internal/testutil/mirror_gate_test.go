package testutil

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// This file is the module-wide drift gate for hand-mirrored declarations
// (crux#692). A declaration copied from another package and kept equal "by
// comment" drifts silently: no compile error, no test failure, no CI signal
// when one copy changes and the other does not (the connectors regexp, the
// .bob dirname, the CRUX_LOG_LEVEL parser and the login-streak threshold all
// were such copies before crux#692 deduplicated them). api/mirror_parity_test.go
// already keeps its own file's "mirrors crux.X" types honest; this gate
// generalises that fail-closed accounting to every non-test Go file.
//
// Every comment that claims a sync — see mirrorClaimRe — must be registered
// in mirrorSites under "<path>:<declaration>", naming the test that asserts
// the two stay equal; or, for a counterpart this module cannot load (a hive
// package, a shell script, another repository), "outside: <why>"; or, where
// the wording describes a parallel rather than a copy that must stay equal,
// "not a copy: <why>". A new
// sync claim without an entry fails, and so does an entry whose claim is
// gone, so the table is exact. The way out of an entry is to delete the copy
// — use the canonical declaration where an import path allows it — not to
// reword the comment.

// mirrorClaimRe matches comment text that claims a declaration is kept equal
// to another by hand. It is deliberately narrower than every use of the word
// "mirror": a comment saying a value "mirrors the RFC" or a regexp "must
// match the whole line" describes behaviour, not a copy.
var mirrorClaimRe = regexp.MustCompile(`(?i)\bkept in (?:sync|step)\b|\bkeep(?: \w+)? in (?:sync|step)\b|\bkept numerically equal\b|\bmirrors (?:the )?\w+\.\w+|\bmirrors the \w+ package\b|\bmust match [a-z]\w*\.[A-Z]\w*`)

// mirrorSites registers every sync claim in non-test source: the key is the
// file (relative to the module root) and the declaration the claim sits on,
// the value the test that asserts the sync, "outside: <reason>" for a
// counterpart no test in this module can read, or "not a copy: <reason>".
var mirrorSites = map[string]string{
	// api's wire types copy root-package types; the parity table checks each
	// carries every field of its original.
	"api/runtime.go:PauseCausation":       "TestMirrorsCarryEveryCruxField",
	"api/runtime.go:KickDispatch":         "TestMirrorsCarryEveryCruxField",
	"api/runtime.go:KickLogInfo":          "TestMirrorsCarryEveryCruxField",
	"api/runtime.go:ResumeHandle":         "TestMirrorsCarryEveryCruxField",
	"api/runtime.go:StartFailureSnapshot": "TestMirrorsCarryEveryCruxField",
	"api/runtime.go:RestartEvent":         "TestMirrorsCarryEveryCruxField",
	"api/runtime.go:KickRecord":           "TestMirrorsCarryEveryCruxField",
	"api/runtime.go:Condition":            "TestMirrorsCarryEveryCruxField",
	"api/runtime.go:KickOutcome":          "TestMirrorsCarryEveryCruxField",
	"api/runtime.go:PauseTransition":      "TestMirrorsCarryEveryCruxField",
	"api/runtime.go:TrajectoryAgent":      "TestTrajectoryAgentCarriesEveryAgentViewField",
	// Wire shapes of a Supervisor method's multiple results: serve fills each
	// field from the call's results, so a changed result list fails to build.
	"api/runtime.go:RestartTelemetry": "not a copy: serve/families.go fills it from the method's results, so a signature change is a compile error",
	"api/runtime.go:ProviderBackoff":  "not a copy: serve/families.go fills it from the method's results, so a signature change is a compile error",
	"api/runtime.go:Capabilities":     "not a copy: serve/families.go fills it from the method's results, so a signature change is a compile error",
	"api/runtime.go:Invocation":       "not a copy: serve/families.go fills it from the method's results, so a signature change is a compile error",

	"config/inference_resilience.go:DefaultInferenceToolResultMaxBytes":  "TestToolResultDefaultsAgree",
	"agent/sessionbackend/pluk.go:plukWatchEnv":                          "outside: pluk's FORWARDED_WATCH_ENV (hivecommons/pluk src/attach.ts); TestSpawnPlukWatchEnv pins this side",
	"copilot_models.go:copilotCLIAcceptedModels":                         "outside: hive's pkg/dashboard copilotPinnedCLIModels; hive's TestCopilotPinnedCLIModelsMatchCrux parses this declaration",
	"agent/claude_credential_bridge.go:Manager.rebridgeClaudeCredential": "outside: hive's pkg/fleetreport/slogfeed claudeCredentialRebridged matches this log message",
	"agent/kick_logs.go:sanitizeKickLogComponent":                        "outside: hive's dashboard.sanitizeLogFilename",
	"agent/manager_agent_identity.go:agentIdentityReservedNames":         "outside: hive's src/pkg/config reservedAgentNames, which this module cannot import",
	"agent/manager_thrash.go:blockedActionMarkers":                       "outside: hive's bin/git-credential-hive.sh and the deployed proxy's deny text",
	"project.go:ProjectContext":                                          "outside: hive's governor.bob.session_prefix config key, which the host copies in",
	"proxy/github_proxy.go:GitHubProxy":                                  "outside: hive's entrypoint.sh HIVE_PROXY_ADVISORY_OK, the same environment variable read here",
	"agent/headless_credentials.go:HeadlessCredentialSources":            "not a copy: BobAPIKey is a resolver the caller passes in, the same func Manager.bobAPIKey calls",
	"config/bob_api_key.go:BobConfig.ResolveAPIKey":                      "not a copy: bob's key lookup follows the same file-then-env order as LiteLLM's by design; each is pinned by its own tests",
	"kubejob/kubejob_types.go:Resources":                                 "not a copy: a YAML-facing subset of corev1.ResourceRequirements with string quantities, converted explicitly",
	"proxy/inference_auth.go:itoaStatus":                                 "not a copy: a local helper written in the style of another file's, with no value to keep equal",
	"runtime/runtime.go:sourceFleet.QueuedWork":                          "not a copy: the same advisory-tier rule as agent.WatchdogFleet, read off the agent's config",
	"agent/usersession_publish_request.go:userSessionOutboundDir":        "not a copy: follows usersession_inbox.go's write-then-rename file protocol; no shared value",
}

// mirrorGateTestName is the test that owns the accounting; listing it makes a
// registered test name that is not this module's a failure of its own.
const mirrorGateTestName = "TestEveryMirrorClaimIsRegistered"

func TestEveryMirrorClaimIsRegistered(t *testing.T) {
	found := measureMirrorClaims(t, cruxBoundaryRoot)
	tests := moduleTestNames(t, cruxBoundaryRoot)
	var keys []string
	for k := range found {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, ok := mirrorSites[k]; !ok {
			t.Errorf("%s claims a hand-kept sync (%q) that no parity check covers: "+
				"use the canonical declaration instead of a copy, or register the site in "+
				"mirrorSites with the test that asserts the sync (crux#692)", k, found[k])
		}
	}
	for k, v := range mirrorSites {
		if _, ok := found[k]; !ok {
			t.Errorf("mirrorSites[%q] is stale: no sync claim is left there; delete the entry", k)
		}
		switch {
		case strings.HasPrefix(v, "outside: ") && len(v) > len("outside: "),
			strings.HasPrefix(v, "not a copy: ") && len(v) > len("not a copy: "):
		case strings.HasPrefix(v, "Test"):
			if !tests[v] {
				t.Errorf("mirrorSites[%q] names %s, which is not a test in this module", k, v)
			}
		default:
			t.Errorf("mirrorSites[%q] = %q: want a Test name, \"outside: <reason>\" or \"not a copy: <reason>\"", k, v)
		}
	}
	if !tests[mirrorGateTestName] {
		t.Errorf("moduleTestNames did not find %s itself", mirrorGateTestName)
	}
}

// TestMirrorClaimDetection pins what the gate counts and the declaration it
// attributes each claim to, on a fixture module.
func TestMirrorClaimDetection(t *testing.T) {
	root := t.TempDir()
	src := `package p

// a is kept in sync with q.A by hand.
const a = 1

const (
	// b mirrors the q package's B.
	b = 2
	// c mirrors the RFC's backoff ladder; not a copy.
	c = 3
)

// F must match the whole line, which is behaviour, not a copy.
func F() {
	// keep them in sync
	_ = 0
}

// T mirrors q.T.
type T struct{}
`
	writeFixture(t, root, "p/p.go", src)
	writeFixture(t, root, "p/p_test.go", "package p\n\n// x is kept in sync with y.\nfunc TestX(t *testing.T) {}\n")
	writeFixture(t, root, "p/testdata/t.go", "package t\n\n// z is kept in sync with w.\nconst z = 0\n")
	got := measureMirrorClaims(t, root)
	want := []string{"p/p.go:F", "p/p.go:T", "p/p.go:a", "p/p.go:b"}
	var keys []string
	for k := range got {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Fatalf("claims = %v, want %v", keys, want)
	}
	if names := moduleTestNames(t, root); !names["TestX"] {
		t.Fatalf("moduleTestNames = %v, want TestX", names)
	}
}

func writeFixture(t *testing.T, root, rel, src string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}

// measureMirrorClaims returns, keyed "<path>:<declaration>", the first
// matching claim text of every sync claim in root's non-test Go files
// (testdata and dot-directories skipped).
func measureMirrorClaims(t *testing.T, root string) map[string]string {
	t.Helper()
	found := map[string]string{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, ratchetWalk(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("parsing %s: %w", path, err)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		decls := namedRanges(file)
		for _, cg := range file.Comments {
			claim := mirrorClaimRe.FindString(strings.Join(strings.Fields(cg.Text()), " "))
			if claim == "" {
				continue
			}
			key := filepath.ToSlash(rel) + ":" + declFor(decls, cg)
			if _, dup := found[key]; !dup {
				found[key] = claim
			}
		}
		return nil
	}))
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}
	return found
}

// namedRange is a declaration's extent, doc comment included.
type namedRange struct {
	name       string
	start, end token.Pos
}

// namedRanges lists the functions, types and values a file declares, at any
// depth, with the extent each covers including its doc comment.
func namedRanges(file *ast.File) []namedRange {
	var out []namedRange
	add := func(name string, doc *ast.CommentGroup, n ast.Node) {
		start := n.Pos()
		if doc != nil && doc.Pos() < start {
			start = doc.Pos()
		}
		out = append(out, namedRange{name: name, start: start, end: n.End()})
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch d := n.(type) {
		case *ast.FuncDecl:
			name := d.Name.Name
			if d.Recv != nil && len(d.Recv.List) > 0 {
				name = recvName(d.Recv.List[0].Type) + "." + name
			}
			add(name, d.Doc, d)
		case *ast.GenDecl:
			if len(d.Specs) == 1 && d.Doc != nil {
				// A one-spec declaration's comment is the GenDecl's doc.
				switch s := d.Specs[0].(type) {
				case *ast.TypeSpec:
					add(s.Name.Name, d.Doc, d)
				case *ast.ValueSpec:
					add(s.Names[0].Name, d.Doc, d)
				}
			}
		case *ast.TypeSpec:
			add(d.Name.Name, d.Doc, d)
		case *ast.ValueSpec:
			add(d.Names[0].Name, d.Doc, d)
		}
		return true
	})
	return out
}

// declFor names the declaration a comment belongs to: the smallest one whose
// extent holds it, else the first that starts after it, else the file.
func declFor(decls []namedRange, cg *ast.CommentGroup) string {
	best, next := -1, -1
	for i, d := range decls {
		if d.start <= cg.Pos() && cg.End() <= d.end {
			if best < 0 || d.end-d.start < decls[best].end-decls[best].start {
				best = i
			}
		} else if d.start >= cg.End() && (next < 0 || d.start < decls[next].start) {
			next = i
		}
	}
	switch {
	case best >= 0:
		return decls[best].name
	case next >= 0:
		return decls[next].name
	}
	return "(file)"
}

func recvName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.StarExpr:
		return recvName(x.X)
	case *ast.IndexExpr:
		return recvName(x.X)
	case *ast.IndexListExpr:
		return recvName(x.X)
	case *ast.Ident:
		return x.Name
	}
	return "?"
}

var testFuncRe = regexp.MustCompile(`(?m)^func (Test\w+)\(`)

// moduleTestNames is every top-level Test function declared in root's
// _test.go files, so a registered parity test that is renamed or deleted
// fails the gate instead of leaving the entry vouching for nothing.
func moduleTestNames(t *testing.T, root string) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	err := filepath.WalkDir(root, ratchetWalk(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range testFuncRe.FindAllStringSubmatch(string(src), -1) {
			names[m[1]] = true
		}
		return nil
	}))
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}
	return names
}
