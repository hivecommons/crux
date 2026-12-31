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
// 403 or 503, or on crux.proxy.blocked.requests, must have a row saying what
// to do. Codes are declared across the whole proxy package — some in const
// blocks (denial_message.go, tunnel_metrics.go, plain_forward_guard.go), some
// as standalone `const DenyReason... = "..."` declarations (review_thread.go,
// reference_repos.go) — so every non-test proxy/*.go file is scanned and the
// pattern allows an optional leading const; a code declared anywhere else
// would otherwise pass unseen. The destination-guard values
// (plainForwardReason... in plain_forward_guard.go) are user-facing strings,
// not policy codes, so they contain `-`, spaces and capitals
// ("carrier-grade NAT"); the value group must allow those too.
func TestRunbookListsEveryProxyRefusalReason(t *testing.T) {
	runbook, err := os.ReadFile(filepath.Join("runbooks", "agent-not-working.md"))
	if err != nil {
		t.Fatal(err)
	}
	constant := regexp.MustCompile(`(?m)^\s*(?:const\s+)?(?:DenyReason|blockedReason|plainForwardReason)[A-Za-z]*\s*=\s*"([a-zA-Z][a-zA-Z_ -]*)"`)
	found := 0
	err = filepath.WalkDir("proxy", func(path string, d fs.DirEntry, err error) error {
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
		for _, m := range constant.FindAllSubmatch(src, -1) {
			found++
			if code := string(m[1]); !strings.Contains(string(runbook), "`"+code+"`") {
				t.Errorf("%s: reason %q is not in the refusal table of runbooks/agent-not-working.md", path, code)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found == 0 {
		t.Fatal("no reason codes found; the pattern no longer matches the sources")
	}
}

// TestRunbookListsEveryReadRelayRefusalLine keeps the sandbox read relay part
// of runbooks/agent-not-working.md complete. The per-status WARN does not name
// the agent, and a budget 429 does not write it at all, so an operator needs
// every per-request refusal line to find which agent was turned away and why.
func TestRunbookListsEveryReadRelayRefusalLine(t *testing.T) {
	runbook, err := os.ReadFile(filepath.Join("runbooks", "agent-not-working.md"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join("proxy", "sandbox_read_relay.go"))
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`logger\.(?:Info|Warn)\("(sandbox read relay: [^"]*(?:refused|exhausted|outside)[^"]*)"`)
	matches := line.FindAllSubmatch(src, -1)
	if len(matches) == 0 {
		t.Fatal("no relay refusal lines found; the pattern no longer matches the source")
	}
	for _, m := range matches {
		if msg := string(m[1]); !strings.Contains(string(runbook), "`"+msg+"`") {
			t.Errorf("relay log line %q is not in runbooks/agent-not-working.md", msg)
		}
	}
}

// TestRunbookListsEveryUnidentifiedReason keeps the attribution table in
// runbooks/agent-not-working.md complete: an unidentified agent has its writes
// refused although its mode is correct, and the logged reason is all that says why.
func TestRunbookListsEveryUnidentifiedReason(t *testing.T) {
	runbook, err := os.ReadFile(filepath.Join("runbooks", "agent-not-working.md"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join("proxy", "github_proxy_identity.go"))
	if err != nil {
		t.Fatal(err)
	}
	constant := regexp.MustCompile(`(?m)^\s*(?:const\s+)?unidentified[A-Za-z]+\s*=\s*"([a-z_]+)"`)
	matches := constant.FindAllSubmatch(src, -1)
	if len(matches) == 0 {
		t.Fatal("no unidentified reasons found; the pattern no longer matches the source")
	}
	for _, m := range matches {
		if reason := string(m[1]); !strings.Contains(string(runbook), "| `"+reason+"` |") {
			t.Errorf("unidentified reason %q has no row in runbooks/agent-not-working.md", reason)
		}
	}
}

// TestRunbookListsEveryStartFailureClass keeps the start-failure table in
// runbooks/agent-not-working.md complete: the class is the one stable,
// machine-comparable field of a failed start, so a class with no row leaves
// an operator reading `start_failure_class` off GET /v1/agents/NAME with no
// action to take. Classes are declared in process_types.go.
func TestRunbookListsEveryStartFailureClass(t *testing.T) {
	runbook, err := os.ReadFile(filepath.Join("runbooks", "agent-not-working.md"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile("process_types.go")
	if err != nil {
		t.Fatal(err)
	}
	constant := regexp.MustCompile(`(?m)^\s*StartFailure\w+\s+StartFailureClass\s*=\s*"([a-z-]+)"`)
	matches := constant.FindAllSubmatch(src, -1)
	if len(matches) == 0 {
		t.Fatal("no start-failure classes found; the pattern no longer matches the sources")
	}
	for _, m := range matches {
		if class := string(m[1]); !strings.Contains(string(runbook), "| `"+class+"` |") {
			t.Errorf("start failure class %q has no row in the start-failure table of runbooks/agent-not-working.md", class)
		}
	}
}

// TestRunbookListsEveryAuthInjectionWarn keeps runbooks/agent-not-working.md
// complete: the auth-injection WARNs say a request was forwarded without
// credentials, and an operator needs the cause and the throttle cadence.
func TestRunbookListsEveryAuthInjectionWarn(t *testing.T) {
	runbook, err := os.ReadFile(filepath.Join("runbooks", "agent-not-working.md"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join("proxy", "github_proxy_policy.go"))
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`"(proxy auth injection[^"]*forwarding without credentials[^"]*)"\)`)
	matches := line.FindAllSubmatch(src, -1)
	if len(matches) != 2 {
		t.Fatalf("found %d auth-injection WARNs, want 2; the pattern no longer matches the source", len(matches))
	}
	for _, m := range matches {
		if msg := string(m[1]); !strings.Contains(string(runbook), "`"+msg+"`") {
			t.Errorf("auth-injection WARN %q is not in runbooks/agent-not-working.md", msg)
		}
	}
}

// TestRunbookListsEveryWatchdogAlert keeps the watchdog alert table in
// runbooks/agent-not-working.md complete: each alert id the reconciler raises
// on the dashboard needs a row that tells an operator what to read and how it
// clears. Ids are built in watchdog/alert_ids.go as alertPrefix + "<kind>-".
func TestRunbookListsEveryWatchdogAlert(t *testing.T) {
	runbook, err := os.ReadFile(filepath.Join("runbooks", "agent-not-working.md"))
	if err != nil {
		t.Fatal(err)
	}
	ids, err := os.ReadFile(filepath.Join("watchdog", "alert_ids.go"))
	if err != nil {
		t.Fatal(err)
	}
	consts, err := os.ReadFile(filepath.Join("watchdog", "reconciler.go"))
	if err != nil {
		t.Fatal(err)
	}
	prefix := regexp.MustCompile(`(?m)^\s*alertPrefix\s*=\s*"([a-z-]+)"`).FindSubmatch(consts)
	if prefix == nil {
		t.Fatal("alertPrefix not found in watchdog/reconciler.go; the pattern no longer matches the source")
	}
	kinds := regexp.MustCompile(`alertPrefix \+ "([a-z-]+)"`).FindAllSubmatch(ids, -1)
	if len(kinds) == 0 {
		t.Fatal("no alert ids found in watchdog/alert_ids.go; the pattern no longer matches the source")
	}
	for _, m := range kinds {
		if id := string(prefix[1]) + string(m[1]); !strings.Contains(string(runbook), "| `"+id+"` |") {
			t.Errorf("watchdog alert %q has no row in the watchdog alert table of runbooks/agent-not-working.md", id)
		}
	}
}

// TestRunbookListsEveryBackgroundLoop keeps the `background` row of
// runbooks/agent-not-working.md complete: the row enumerates the server's
// background loops and reads as exhaustive, so a loop missing from it is one
// an operator cannot map from a stale-loop 503 (`background loop <name>
// stale`) to what losing it means (#680). Names are the backgroundLoops
// slice in serve/families.go, the loops startBackground starts and Health
// reports; the slice is the source, so a loop added there goes red here
// until the runbook follows.
func TestRunbookListsEveryBackgroundLoop(t *testing.T) {
	runbook, err := os.ReadFile(filepath.Join("runbooks", "agent-not-working.md"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join("serve", "families.go"))
	if err != nil {
		t.Fatal(err)
	}
	decl := regexp.MustCompile(`(?s)var backgroundLoops = \[\]string\{(.*?)\}`).FindSubmatch(src)
	if decl == nil {
		t.Fatal("backgroundLoops not found in serve/families.go; the pattern no longer matches the source")
	}
	names := regexp.MustCompile(`"([A-Za-z]+)"`).FindAllSubmatch(decl[1], -1)
	if len(names) == 0 {
		t.Fatal("no background loop names found in backgroundLoops; the pattern no longer matches the source")
	}
	for _, m := range names {
		if loop := string(m[1]); !strings.Contains(string(runbook), "`"+loop+"`") {
			t.Errorf("background loop %q is not named in the `background` row of runbooks/agent-not-working.md", loop)
		}
	}
}
