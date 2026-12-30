package keystore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Error branches of the secret-file write path (crux#526): a failed replace
// must be reported, must not leave the plaintext temp file behind, and must
// not take the read path down with it. The Chmod/Write/Sync/Close failures
// inside replaceFile are not reachable from outside the package — only the
// final rename and the steps around it are — so these tests drive the two
// failures a caller can actually meet.

// errEncryptFailed is the sentinel the failing provider below returns.
var errEncryptFailed = errors.New("keystore test: encrypt unavailable")

// encryptFailProvider wraps a working provider with an Encrypt that always
// fails, so WriteFileMode's seal-error return is reachable from a test.
type encryptFailProvider struct{ Provider }

func (encryptFailProvider) Encrypt(context.Context, []byte, []byte) ([]byte, error) {
	return nil, errEncryptFailed
}

// TestSecretFileRenameFailureReportsError covers the final rename of
// replaceFile: a target occupied by a non-empty directory fails the rename on
// every tier-1 platform, and the write must return that error. A regression
// that returned nil here would have a caller believe a rotated key or
// refreshed token was stored while the file still holds the old value, and —
// in legacy mode, where the temp file holds raw plaintext — a dropped cleanup
// would leave that plaintext behind in the directory.
func TestSecretFileRenameFailureReportsError(t *testing.T) {
	useProvider(t, nil) // legacy mode: the temp file holds raw plaintext
	dir := t.TempDir()
	target := filepath.Join(dir, "litellm_api_key")
	if err := os.MkdirAll(filepath.Join(target, "occupied"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(context.Background(), target, []byte("sk-live-1234")); err == nil {
		t.Fatal("write onto a non-empty directory: err = nil, want the rename failure")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Fatalf("temp file left behind after a failed replace: %s", e.Name())
		}
	}
	if _, err := os.Stat(filepath.Join(target, "occupied")); err != nil {
		t.Fatalf("target disturbed by a failed replace: %v", err)
	}
}

// TestSecretFileResealFailureStillReads covers reseal's failure branch: with
// a provider active and a legacy plaintext file inside a rewrite root whose
// directory has gone read-only, the in-place re-seal cannot write — the read
// must still succeed and return the plaintext (warn-once), never turn into a
// hard failure.
func TestSecretFileResealFailureStillReads(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("running as root — a read-only directory cannot be made to fail a write")
	}
	useProvider(t, newTestProvider(t, testKeyA))
	dir := t.TempDir()
	defer SetRewriteRootsForTest(dir)()
	path := filepath.Join(dir, "github-owner-token")
	if err := os.WriteFile(path, []byte("legacy-plain"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) // let t.TempDir clean up
	got, err := ReadFile(context.Background(), path)
	if err != nil || string(got) != "legacy-plain" {
		t.Fatalf("read with a failing re-seal = %q, %v (want the plaintext, no error)", got, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "legacy-plain" {
		t.Fatalf("file changed by a failed re-seal: %q, %v", raw, err)
	}
}

// TestSecretFileWriteSealFailure covers WriteFileMode's seal-error return: a
// provider whose Encrypt fails must fail the write, with nothing written and
// no temp file left behind.
func TestSecretFileWriteSealFailure(t *testing.T) {
	useProvider(t, &encryptFailProvider{newTestProvider(t, testKeyA)})
	dir := t.TempDir()
	path := filepath.Join(dir, "gateway_api_key")
	if err := WriteFile(context.Background(), path, []byte("sk-live-1234")); !errors.Is(err, errEncryptFailed) {
		t.Fatalf("write with a failing seal: err = %v, want the encrypt error", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file created despite seal failure: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("files left behind by a failed seal: %v", entries)
	}
}
