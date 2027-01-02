package keystore

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
)

// Next-floor residue for the keystore package (crux#595): ReadString's
// read-failure arm. A missing file must come back as fs.ErrNotExist so a
// caller keeps its "not configured" branch, with no plaintext to trim.

func TestReadStringReportsAMissingFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "not-there")
	got, err := ReadString(context.Background(), missing)
	if got != "" {
		t.Fatalf("ReadString(missing) = %q, want empty", got)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ReadString(missing) = %v, want fs.ErrNotExist", err)
	}
}
