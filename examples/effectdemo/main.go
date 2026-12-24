// Command effectdemo runs one external write through all four governance
// mechanisms: a size rule in the gate pipeline admits it, a sandbox profile
// launches it, the effect ledger journals it, and the audit chain records
// the outcome.
//
// The sandboxed writer applies the write and then loses the answer, which is
// the ambiguous case the ledger exists for. The next call reconciles against
// the written note itself instead of writing twice.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hivecommons/crux/audit"
	"github.com/hivecommons/crux/effectledger"
	"github.com/hivecommons/crux/gate"
	"github.com/hivecommons/crux/sandbox"
)

// sizeLimit bounds the note the demo writes. A payload over it is denied by
// the gate pipeline before anything launches.
const sizeLimit = 4096

// writerScript is the untrusted writer the sandbox launches. It applies the
// note from standard input and then reports a lost response, which is the
// ambiguous outcome the ledger exists to resolve.
const writerScript = `cat > "$EFFECTDEMO_NOTE"
echo 'connection reset after the write' >&2
exit 1`

// sizeHook is a gate.Hook that denies a write whose payload is over the
// limit. A payload with no declared size is an error, and the pipeline turns
// a hook error into a denial.
type sizeHook struct {
	limit int
}

// Name implements gate.Hook.
func (h sizeHook) Name() string { return "size" }

// Check implements gate.Hook.
func (h sizeHook) Check(_ context.Context, op gate.Operation) (gate.Verdict, error) {
	n, err := strconv.Atoi(op.Meta["bytes"])
	if err != nil {
		return gate.Verdict{}, fmt.Errorf("operation %q declares no byte count: %w", op.Target, err)
	}
	if n > h.limit {
		return gate.Verdict{Decision: gate.Deny, Reason: fmt.Sprintf("%d bytes is over the %d-byte limit", n, h.limit)}, nil
	}
	return gate.Verdict{Decision: gate.Allow}, nil
}

// operationFor describes e as a gate operation carrying a payload size.
func operationFor(e effectledger.Effect, size int) gate.Operation {
	return gate.Operation{
		Kind:   e.Kind,
		Target: e.Target,
		Meta:   map[string]string{"bytes": strconv.Itoa(size)},
	}
}

// admit runs the size rule twice: over a payload past the limit, to show the
// rule refusing it, and over the real payload. The write may proceed only
// when the first verdict is Deny and the second is Allow.
func admit(ctx context.Context, p *gate.Pipeline, e effectledger.Effect) (denied, allowed gate.Verdict, err error) {
	denied, err = p.Evaluate(ctx, operationFor(e, sizeLimit+1))
	if err != nil {
		return denied, allowed, err
	}
	if denied.Decision != gate.Deny {
		return denied, allowed, fmt.Errorf("size rule admitted %d bytes", sizeLimit+1)
	}
	allowed, err = p.Evaluate(ctx, operationFor(e, len(e.Payload)))
	if err != nil {
		return denied, allowed, err
	}
	if allowed.Decision != gate.Allow {
		return denied, allowed, fmt.Errorf("size rule: %s", allowed.Reason)
	}
	return denied, allowed, nil
}

// runWriter launches the writer under the profile. An exit with no
// acknowledgment is reported as a plain error, which the ledger classifies
// as ambiguous rather than failed.
func runWriter(ctx context.Context, p sandbox.Profile, cmd sandbox.Command) error {
	res, err := p.Run(ctx, cmd)
	// A non-zero exit reaches us as both a Result and an exec.ExitError; the
	// exit code is the outcome to classify, not a launch failure to return.
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("writer exited %d: %s", res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	return nil
}

// fileReconciler answers from the note file the sandboxed writer leaves
// behind.
type fileReconciler struct {
	path string
}

// Reconcile implements effectledger.Reconciler.
func (r fileReconciler) Reconcile(_ context.Context, e effectledger.Effect) (effectledger.Outcome, error) {
	data, err := os.ReadFile(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return effectledger.NotApplied, nil
	}
	if err != nil {
		return effectledger.Unknown, err
	}
	if bytes.Equal(data, e.Payload) {
		return effectledger.Applied, nil
	}
	return effectledger.NotApplied, nil
}

func entry(out io.Writer, dir string) error {
	ctx := context.Background()
	ledger, err := effectledger.Open(filepath.Join(dir, "effects.jsonl"))
	if err != nil {
		return err
	}
	defer ledger.Close()
	chain, err := audit.Open(filepath.Join(dir, "audit.jsonl"))
	if err != nil {
		return err
	}
	e := effectledger.Effect{
		Kind:           "note.write",
		Target:         "note.txt",
		Payload:        []byte("the demo note\n"),
		IdempotencyKey: "demo-1",
	}
	denied, allowed, err := admit(ctx, gate.New(sizeHook{limit: sizeLimit}), e)
	if err != nil {
		return err
	}
	profile := sandbox.Profile{
		Runtime:   sandbox.RuntimeProcess,
		Network:   sandbox.NetworkEnabled,
		Workspace: dir,
		Timeout:   30 * time.Second,
	}
	command := sandbox.Command{
		Argv:  []string{"/bin/sh", "-c", writerScript},
		Dir:   dir,
		Env:   map[string]string{"EFFECTDEMO_NOTE": filepath.Join(dir, "note.txt")},
		Stdin: e.Payload,
	}
	launches := 0
	write := func(ctx context.Context) error {
		launches++
		return runWriter(ctx, profile, command)
	}
	effectGate := &effectledger.Gate{
		Ledger:     ledger,
		Reconciler: fileReconciler{path: command.Env["EFFECTDEMO_NOTE"]},
	}
	first, firstErr := effectGate.Execute(ctx, e, write)
	second, err := effectGate.Execute(ctx, e, write)
	if err != nil {
		return err
	}
	rec, err := chain.Append(ctx, audit.Record{
		Actor:   "effectdemo",
		Subject: e.Target,
		Action:  "effect." + string(second),
		Detail:  json.RawMessage(fmt.Sprintf(`{"kind":%q,"target":%q,"gate":%q}`, e.Kind, e.Target, allowed.Decision)),
	})
	if err != nil {
		return err
	}
	report, err := audit.Verify(filepath.Join(dir, "audit.jsonl"))
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "denied=%s gate=%s sandbox=%s first=%s ambiguous=%v outcome=%s writes=%d seq=%d audit_ok=%v\n",
		denied.Decision, allowed.Decision, profile.Runtime, first, errors.Is(firstErr, effectledger.ErrAmbiguous), second, launches, rec.Seq, report.OK())
	return nil
}

func runIn(out, errOut io.Writer, dir string) int {
	if err := entry(out, dir); err != nil {
		fmt.Fprintln(errOut, "effectdemo:", err)
		return 1
	}
	return 0
}

func run(out, errOut io.Writer) int {
	dir, err := os.MkdirTemp("", "effectdemo-")
	if err != nil {
		fmt.Fprintln(errOut, "effectdemo:", err)
		return 1
	}
	defer os.RemoveAll(dir)
	return runIn(out, errOut, dir)
}

func main() {
	if code := run(os.Stdout, os.Stderr); code != 0 {
		os.Exit(code)
	}
}
