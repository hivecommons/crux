package rossoctl

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// The tests in this file close the per-function coverage residue the gate
// recorded for rossoctl (crux#587, crux#595): helpers that only other
// packages' suites called, and the branches this suite did not reach.

func TestNewBackendFromEnvReadsTheEnvironment(t *testing.T) {
	s := harness(t, func(w http.ResponseWriter, _ *http.Request, id, _ string) { answer(w, id, "ok") })
	t.Setenv(ControlURLEnv, s.URL)
	t.Setenv(HarnessURLEnv, s.URL)
	t.Setenv(TokenEnv, "control-token")
	b, err := NewBackendFromEnv(nil) // nil getenv exercises the osGetenv fallback
	if err != nil {
		t.Fatal(err)
	}
	if b == nil {
		t.Fatal("NewBackendFromEnv(nil) built no backend")
	}
	t.Setenv(TokenEnv, "")
	if _, err := NewBackendFromEnv(nil); err == nil {
		t.Fatal("NewBackendFromEnv(nil) accepted an environment with no token")
	}
}

func TestRegisterIsOnceOnly(t *testing.T) {
	// TestRegisteredBackendFailsClosed (backend_test.go, compiled before
	// this file) has already registered the backend name through
	// RegisterWith, and Register's contract is once-only: RegisterBackend
	// panics on a duplicate. Calling Register here exercises its body and
	// must end in that panic, not a silent second registration.
	defer func() {
		if recover() == nil {
			t.Fatal("Register accepted a second registration of " + BackendName)
		}
	}()
	Register()
}

func TestObserverHelpersAnswerForKnownAgentsOnly(t *testing.T) {
	rt := pilot(t, harness(t, func(w http.ResponseWriter, _ *http.Request, id, _ string) { answer(w, id, "ok") }))
	if got := rt.ResolveAgent("quality"); got != "quality" {
		t.Errorf("ResolveAgent(known) = %q, want %q", got, "quality")
	}
	if got := rt.ResolveAgent("missing"); got != "" {
		t.Errorf("ResolveAgent(unknown) = %q, want empty", got)
	}
	want := "# source: transcript\n# backend: moca " + MocaVersion + "\n"
	if got := rt.FullLogHeader("quality"); got != want {
		t.Errorf("FullLogHeader(known) = %q, want %q", got, want)
	}
	if got := rt.FullLogHeader("missing"); got != "" {
		t.Errorf("FullLogHeader(unknown) = %q, want empty", got)
	}
	if err := rt.ResetRestartCount("missing"); err == nil {
		t.Error("ResetRestartCount(unknown) succeeded")
	}
	err := rt.ResetRestartCount("quality")
	if err == nil || !strings.Contains(err.Error(), "no resident process") {
		t.Errorf("ResetRestartCount(known) = %v, want the no-resident-process error", err)
	}
}

func TestRestartWithBootstrapRestartsAndKicks(t *testing.T) {
	rt := pilot(t, harness(t, func(w http.ResponseWriter, _ *http.Request, id, prompt string) { answer(w, id, "boot: "+prompt) }))
	ctx := context.Background()
	if err := rt.Start(ctx, "quality"); err != nil {
		t.Fatal(err)
	}
	if err := rt.RestartWithBootstrap(ctx, "quality", "try again"); err != nil {
		t.Fatalf("RestartWithBootstrap: %v", err)
	}
	text, err := rt.CaptureFullLog("quality")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "try again") {
		t.Errorf("bootstrap kick's transcript = %q, want the bootstrap prompt", text)
	}
	if err := rt.RestartWithBootstrap(ctx, "missing", "x"); err == nil {
		t.Error("RestartWithBootstrap accepted an unknown agent")
	} else if !strings.Contains(err.Error(), "unknown moca agent") {
		t.Errorf("RestartWithBootstrap(unknown) = %v", err)
	}
	rt.Pause("quality", "test", "paused")
	if err := rt.RestartWithBootstrap(ctx, "quality", "x"); err == nil || !strings.Contains(err.Error(), "is paused") {
		t.Errorf("RestartWithBootstrap(paused) = %v, want the paused error", err)
	}
}
