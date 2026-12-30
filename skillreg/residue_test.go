package skillreg

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

// Closes crux#595's skillreg residue: Mode's default arm, logger's nil arm and
// Write's refusal and I/O-failure branches.

func TestSpecDataModeDefaultsWhenUnset(t *testing.T) {
	if got := (&SpecData{}).Mode(); got != DefaultMode {
		t.Fatalf("Mode() = %q, want %q", got, DefaultMode)
	}
	if got := (&SpecData{OperatingMode: ModeObserve}).Mode(); got != ModeObserve {
		t.Fatalf("Mode() = %q, want %q", got, ModeObserve)
	}
}

func TestLoggerNilDiscardsAndNonNilPassesThrough(t *testing.T) {
	l := logger(nil)
	if l == nil {
		t.Fatal("logger(nil) = nil")
	}
	l.Warn("must not panic")
	var buf bytes.Buffer
	own := slog.New(slog.NewTextHandler(&buf, nil))
	if logger(own) != own {
		t.Fatal("logger did not return the supplied logger")
	}
}

func TestWriteRefusesSymlinkAndNonRegularTargets(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "linked.md")); err != nil {
		t.Fatal(err)
	}
	req := WriteRequest{Name: "linked", Version: "1.0.0", Body: "b"}
	if _, err := Write(dir, req); !errors.Is(err, ErrSymlink) {
		t.Fatalf("symlink target err = %v, want ErrSymlink", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "adir.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	req.Name = "adir"
	if _, err := Write(dir, req); !errors.Is(err, ErrNotRegular) {
		t.Fatalf("directory target err = %v, want ErrNotRegular", err)
	}
}

func TestWriteSurfacesTempFileFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if _, err := Write(dir, WriteRequest{Name: "ro", Version: "1.0.0", Body: "b"}); err == nil {
		t.Fatal("Write into a read-only directory succeeded")
	}
}
