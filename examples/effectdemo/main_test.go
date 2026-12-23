package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hivecommons/crux/effectledger"
	"github.com/hivecommons/crux/gate"
	"github.com/hivecommons/crux/sandbox"
)

func TestEntry(t *testing.T) {
	var out bytes.Buffer
	if err := entry(&out, t.TempDir()); err != nil {
		t.Fatalf("entry: %v", err)
	}
	want := "denied=Deny gate=Allow sandbox=process first=Unknown ambiguous=true outcome=Applied writes=1 seq=1 audit_ok=true\n"
	if out.String() != want {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}
}

func TestEntrySurfacesOpenError(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := entry(&bytes.Buffer{}, blocker); err == nil {
		t.Fatal("entry accepted a file as its directory")
	}
}

func TestEntrySurfacesAuditOpenError(t *testing.T) {
	dir := t.TempDir()
	// The ledger directory exists, but the audit path is a directory.
	if err := os.Mkdir(filepath.Join(dir, "audit.jsonl"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := entry(&bytes.Buffer{}, dir); err == nil || !strings.Contains(err.Error(), "audit") {
		t.Fatalf("entry error = %v", err)
	}
}

func TestSizeHook(t *testing.T) {
	h := sizeHook{limit: 10}
	ctx := context.Background()
	over := gate.Operation{Target: "note/x", Meta: map[string]string{"bytes": "11"}}
	v, err := h.Check(ctx, over)
	if err != nil || v.Decision != gate.Deny {
		t.Fatalf("over the limit: verdict=%v err=%v", v.Decision, err)
	}
	at := gate.Operation{Target: "note/x", Meta: map[string]string{"bytes": "10"}}
	v, err = h.Check(ctx, at)
	if err != nil || v.Decision != gate.Allow {
		t.Fatalf("at the limit: verdict=%v err=%v", v.Decision, err)
	}
	if _, err := h.Check(ctx, gate.Operation{Target: "note/x"}); err == nil {
		t.Fatal("a payload with no declared size passed")
	}
}

// vanishingHook denies the first check and stops being addressable for the
// second, so the pipeline reports an invalid hook mid-flight.
type vanishingHook struct{ calls int }

func (h *vanishingHook) Name() string {
	h.calls++
	if h.calls > 1 {
		return ""
	}
	return "size"
}

func (h *vanishingHook) Check(context.Context, gate.Operation) (gate.Verdict, error) {
	return gate.Verdict{Decision: gate.Deny}, nil
}

func TestAdmit(t *testing.T) {
	ctx := context.Background()
	e := effectledger.Effect{Kind: "note.write", Target: "note/x", Payload: []byte("x")}
	denied, allowed, err := admit(ctx, gate.New(sizeHook{limit: sizeLimit}), e)
	if err != nil || denied.Decision != gate.Deny || allowed.Decision != gate.Allow {
		t.Fatalf("admit: denied=%v allowed=%v err=%v", denied.Decision, allowed.Decision, err)
	}
	// A pipeline with no hooks admits everything, so the oversized payload is
	// no longer refused and admit fails.
	if _, _, err := admit(ctx, gate.New(), e); err == nil {
		t.Fatal("an unrefused oversized payload passed")
	}
	// A rule that refuses every payload denies the real one too.
	if _, _, err := admit(ctx, gate.New(sizeHook{limit: -1}), e); err == nil {
		t.Fatal("a refused payload passed")
	}
	// An invalid pipeline fails the first evaluation.
	if _, _, err := admit(ctx, gate.New(nil), e); err == nil {
		t.Fatal("an invalid pipeline passed")
	}
	// A pipeline that goes invalid between the two evaluations fails the
	// second one.
	if _, _, err := admit(ctx, gate.New(&vanishingHook{}), e); err == nil {
		t.Fatal("a pipeline that turned invalid passed")
	}
}

func TestRunWriter(t *testing.T) {
	dir := t.TempDir()
	profile := sandbox.Profile{
		Runtime:   sandbox.RuntimeProcess,
		Network:   sandbox.NetworkEnabled,
		Workspace: dir,
	}
	command := sandbox.Command{
		Argv:  []string{"/bin/sh", "-c", `cat > "$EFFECTDEMO_NOTE"`},
		Dir:   dir,
		Env:   map[string]string{"EFFECTDEMO_NOTE": filepath.Join(dir, "note.txt")},
		Stdin: []byte("x"),
	}
	if err := runWriter(context.Background(), profile, command); err != nil {
		t.Fatalf("runWriter: %v", err)
	}
	note, err := os.ReadFile(filepath.Join(dir, "note.txt"))
	if err != nil || string(note) != "x" {
		t.Fatalf("note = %q err = %v", note, err)
	}
	// A non-zero exit is reported as a plain error, which the ledger
	// classifies as ambiguous rather than failed.
	failing := sandbox.Command{Argv: []string{"/bin/sh", "-c", "exit 1"}, Dir: dir}
	if err := runWriter(context.Background(), profile, failing); err == nil || !strings.Contains(err.Error(), "exited 1") {
		t.Fatalf("failing run: err=%v", err)
	}
	// A profile the runner refuses produces the same plain error.
	invalid := sandbox.Profile{Runtime: sandbox.RuntimeProcess, Network: sandbox.NetworkDisabled}
	if err := runWriter(context.Background(), invalid, command); err == nil {
		t.Fatal("an invalid profile passed")
	}
}

func TestFileReconciler(t *testing.T) {
	dir := t.TempDir()
	note := filepath.Join(dir, "note.txt")
	r := fileReconciler{path: note}
	ctx := context.Background()
	e := effectledger.Effect{Payload: []byte("x")}
	if out, err := r.Reconcile(ctx, e); err != nil || out != effectledger.NotApplied {
		t.Fatalf("missing note: out=%v err=%v", out, err)
	}
	if err := os.WriteFile(note, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if out, err := r.Reconcile(ctx, e); err != nil || out != effectledger.Applied {
		t.Fatalf("matching note: out=%v err=%v", out, err)
	}
	other := effectledger.Effect{Payload: []byte("y")}
	if out, err := r.Reconcile(ctx, other); err != nil || out != effectledger.NotApplied {
		t.Fatalf("different note: out=%v err=%v", out, err)
	}
	// A path that cannot be read at all is an error, not a verdict.
	blocked := fileReconciler{path: dir}
	if _, err := blocked.Reconcile(ctx, effectledger.Effect{}); err == nil {
		t.Fatal("reading a directory passed")
	}
}

func TestRun(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(&out, &errOut); code != 0 {
		t.Fatalf("run = %d, stderr = %q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "outcome=Applied") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestRunTempDirFailure(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	t.Setenv("TMPDIR", blocker)
	var out, errOut bytes.Buffer
	if code := run(&out, &errOut); code != 1 || errOut.Len() == 0 {
		t.Fatalf("run = %d, stderr = %q", code, errOut.String())
	}
}

func TestMainReturnsOnSuccess(t *testing.T) {
	main()
}

func TestRunInSurfacesEntryError(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	var out, errOut bytes.Buffer
	if code := runIn(&out, &errOut, blocker); code != 1 || errOut.Len() == 0 {
		t.Fatalf("runIn = %d, stderr = %q", code, errOut.String())
	}
}
