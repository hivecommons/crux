//go:build !linux

package agent

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestOpenEntry_FileWithoutReadBit pins openEntry's write-open fallback: a
// file whose owner read bit is missing but whose owner write bit is present
// is opened for write by its owner, and the descriptor still stats and
// chmods the same inode, so pinEntry's descriptor discipline is preserved.
// On Linux the same shape is covered by the untagged suite through O_PATH.
func TestOpenEntry_FileWithoutReadBit(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permission bits")
	}
	entry := filepath.Join(t.TempDir(), "entry")
	if err := os.WriteFile(entry, []byte("x"), 0o600); err != nil {
		t.Fatalf("write entry: %v", err)
	}
	if err := os.Chmod(entry, 0o200); err != nil {
		t.Fatalf("chmod entry: %v", err)
	}
	f, err := openEntry(entry)
	if err != nil {
		t.Fatalf("openEntry on a write-only file: %v", err)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		t.Fatalf("stat pinned descriptor: %v", err)
	}
	if !fi.Mode().IsRegular() {
		t.Fatalf("pinned mode = %v, want a regular file", fi.Mode())
	}
	if err := entryChmod(f, 0o660); err != nil {
		t.Fatalf("chmod through pinned descriptor: %v", err)
	}
	info, err := os.Stat(entry)
	if err != nil {
		t.Fatalf("stat entry: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o660 {
		t.Fatalf("file mode = %v, want 0660", got)
	}
}

// TestPinUnopenableEntry_PinsDirWithoutReadBit pins the parent-relative
// fallback for the entries no open flag can pin: a directory without its
// owner read bit cannot be opened at all (a write open of a directory fails
// with EISDIR), so it is pinned through a descriptor on its parent and
// chmod/chown act by name relative to that descriptor. The chmod keeps the
// setgid and sticky bits a directory repair must preserve.
func TestPinUnopenableEntry_PinsDirWithoutReadBit(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permission bits")
	}
	root := t.TempDir()
	entry := filepath.Join(root, "entry")
	if err := os.Mkdir(entry, 0o700); err != nil {
		t.Fatalf("mkdir entry: %v", err)
	}
	if err := os.Chmod(entry, os.ModeSetgid|os.ModeSticky); err != nil {
		t.Fatalf("chmod entry: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(entry, 0o700) })
	fi, err := os.Lstat(entry)
	if err != nil {
		t.Fatalf("lstat entry: %v", err)
	}
	walked, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		t.Skip("no syscall.Stat_t on this platform")
	}
	f, mode, chmod, chown, ok := pinUnopenableEntry(entry, fi, walked)
	if !ok {
		t.Fatal("pinUnopenableEntry declined a directory without its owner read bit")
	}
	defer func() { _ = f.Close() }()
	if mode&os.ModeDir == 0 || mode.Perm() != 0 {
		t.Fatalf("mode = %v, want an unreadable directory", mode)
	}
	if mode&os.ModeSetgid == 0 || mode&os.ModeSticky == 0 {
		t.Fatalf("mode = %v, want the setgid and sticky bits kept", mode)
	}
	// chown before chmod, the order fixEntry uses: darwin clears the setgid
	// bit on any chown by a non-root caller, directories included, so a
	// chmod followed by a chown would lose the bit this test checks.
	if err := chown(os.Getuid(), os.Getgid()); err != nil {
		t.Fatalf("chown through pinned parent: %v", err)
	}
	if err := chmod(0o770 | os.ModeSetgid | os.ModeSticky); err != nil {
		t.Fatalf("chmod through pinned parent: %v", err)
	}
	info, err := os.Stat(entry)
	if err != nil {
		t.Fatalf("stat entry: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o770 {
		t.Fatalf("dir mode = %v, want 0770", got)
	}
	if info.Mode()&os.ModeSetgid == 0 || info.Mode()&os.ModeSticky == 0 {
		t.Fatalf("dir mode = %v, want setgid and sticky kept", info.Mode())
	}
}

// TestPinUnopenableEntry_RefusesReplacedName covers the inode-match
// discipline of the parent-relative pin: a name that no longer holds the
// inode Walk reported — swapped for a symlink, swapped for another entry, or
// gone entirely — is refused, never followed and never repaired by path.
func TestPinUnopenableEntry_RefusesReplacedName(t *testing.T) {
	root := t.TempDir()

	// A symlink planted where the entry was: the pinning fstatat reports
	// the link itself, and the link is refused by kind before any change.
	link := filepath.Join(root, "link")
	target := filepath.Join(root, "target")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	if err := os.WriteFile(link, []byte("x"), 0o600); err != nil {
		t.Fatalf("write link: %v", err)
	}
	// Created while link's inode is live, so other can never reuse it.
	other := filepath.Join(root, "other")
	if err := os.WriteFile(other, []byte("y"), 0o600); err != nil {
		t.Fatalf("write other: %v", err)
	}
	fi, err := os.Lstat(link)
	if err != nil {
		t.Fatalf("lstat link: %v", err)
	}
	walked, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		t.Skip("no syscall.Stat_t on this platform")
	}
	if err := os.Remove(link); err != nil {
		t.Fatalf("remove link: %v", err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink link: %v", err)
	}
	if _, _, _, _, ok := pinUnopenableEntry(link, fi, walked); ok {
		t.Fatal("pinUnopenableEntry pinned a name replaced by a symlink")
	}

	// A different entry swapped in: same kind, different inode — refused.
	if err := os.Remove(link); err != nil {
		t.Fatalf("remove symlink: %v", err)
	}
	if err := os.Rename(other, link); err != nil {
		t.Fatalf("rename other onto link: %v", err)
	}
	if _, _, _, _, ok := pinUnopenableEntry(link, fi, walked); ok {
		t.Fatal("pinUnopenableEntry pinned a name replaced by another entry")
	}

	// An entry that vanished after Walk: the pinning fstatat fails.
	gone := filepath.Join(root, "gone")
	if err := os.WriteFile(gone, []byte("x"), 0o600); err != nil {
		t.Fatalf("write gone: %v", err)
	}
	gfi, err := os.Lstat(gone)
	if err != nil {
		t.Fatalf("lstat gone: %v", err)
	}
	gwalked, gok := gfi.Sys().(*syscall.Stat_t)
	if !gok {
		t.Skip("no syscall.Stat_t on this platform")
	}
	if err := os.Remove(gone); err != nil {
		t.Fatalf("remove gone: %v", err)
	}
	if _, _, _, _, ok := pinUnopenableEntry(gone, gfi, gwalked); ok {
		t.Fatal("pinUnopenableEntry pinned a name that no longer exists")
	}

	// A bare name with no directory component: nothing relative to pin.
	if _, _, _, _, ok := pinUnopenableEntry("bare", gfi, gwalked); ok {
		t.Fatal("pinUnopenableEntry pinned a bare name")
	}
}
