package agent

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// transcriptBlockingRunner puts a directory where the transcript goes, so the
// executor's write of it fails.
type transcriptBlockingRunner struct{ *sandboxFakeRunner }

func (r transcriptBlockingRunner) Run(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	out, err := r.sandboxFakeRunner.Run(ctx, dir, env, name, args...)
	effective := stripGitConfigArgs(args)
	if err == nil && len(effective) >= 4 && effective[0] == "clone" {
		err = os.MkdirAll(filepath.Join(effective[len(effective)-1], sandboxTranscriptRelPath), 0o770)
	}
	return out, err
}

func TestSandboxTranscriptWriteFailureIsLogged(t *testing.T) {
	var logs bytes.Buffer
	e := &SandboxExecutor{
		Runner:   transcriptBlockingRunner{&sandboxFakeRunner{}},
		Launcher: sandboxFakeLauncher{},
		Logger:   slog.New(slog.NewTextHandler(&logs, nil)),
	}
	if _, err := e.Run(context.Background(), sandboxPathsSpec(t.TempDir())); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(logs.String(), "sandbox run transcript not written") {
		t.Fatalf("logs = %q, want the unwritten transcript reported", logs.String())
	}
}

func TestUnsavedUIDMapIsLogged(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(blocker, "uid-map.json")
	var logs bytes.Buffer
	m := &Manager{uidMap: NewUIDMap(), uidMapPath: path, logger: slog.New(slog.NewTextHandler(&logs, nil))}
	m.saveUIDMap()
	for _, want := range []string{"agent UID map not saved", path} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs = %q, want %q", logs.String(), want)
		}
	}
}
