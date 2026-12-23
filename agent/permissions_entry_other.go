//go:build !linux

package agent

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// openEntry pins path with a descriptor that refuses to follow a symlink.
// O_PATH and /proc/self/fd are Linux-only, so an entry without its owner
// read bit — the very state the watcher exists to repair — cannot be opened
// for reading here. A file that still has its owner write bit is opened by
// its owner with O_WRONLY instead: the descriptor supports f.Stat, f.Chmod
// and f.Chown exactly as a read-only one does, so pinEntry's inode-pinning
// discipline (CWE-59 / CWE-367) is preserved. Directories cannot take that
// path (a write open of a directory fails with EISDIR) and fall through to
// pinUnopenableEntry. O_NONBLOCK keeps a FIFO under a watched root from
// stalling the watcher in open(2); pinEntry discards non-regular entries
// afterwards.
func openEntry(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		return f, err
	}
	w, werr := os.OpenFile(path, os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if werr == nil {
		return w, nil
	}
	return f, err
}

func entryChmod(f *os.File, mode os.FileMode) error {
	return f.Chmod(mode)
}

func entryChown(f *os.File, uid, gid int) error {
	return f.Chown(uid, gid)
}

// pinUnopenableEntry pins an entry openEntry could not open for want of its
// own permission bits: without O_PATH, a directory missing its owner read
// bit (or a file missing both read and write) cannot be opened at all. The
// entry is pinned relative to a descriptor on its parent directory instead:
// fstatat with AT_SYMLINK_NOFOLLOW confirms the name still names the inode
// Walk saw (same device and inode number, same kind, never a symlink), and
// every change goes through fchmodat/fchownat on that same parent descriptor
// with AT_SYMLINK_NOFOLLOW, so a symlink planted at the name is refused at
// change time and a swapped name cannot redirect the change outside the
// pinned parent (CWE-59 / CWE-367 — the closest this platform comes to
// O_PATH pinning). The returned descriptor is the parent's; closing it drops
// the pin.
func pinUnopenableEntry(path string, fi os.FileInfo, walked *syscall.Stat_t) (f *os.File, mode os.FileMode, chmod func(os.FileMode) error, chown func(int, int) error, ok bool) {
	dir, name := filepath.Split(path)
	if dir == "" || name == "" || name == "." || name == ".." {
		return nil, 0, nil, nil, false
	}
	parent, err := os.OpenFile(filepath.Clean(dir), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, nil, nil, false
	}
	var st unix.Stat_t
	if err := unix.Fstatat(int(parent.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		_ = parent.Close()
		return nil, 0, nil, nil, false
	}
	raw := uint32(st.Mode)
	isDir := raw&syscall.S_IFMT == syscall.S_IFDIR
	if raw&syscall.S_IFMT == syscall.S_IFLNK || isDir != fi.IsDir() || (!isDir && raw&syscall.S_IFMT != syscall.S_IFREG) ||
		uint64(st.Dev) != uint64(walked.Dev) || uint64(st.Ino) != uint64(walked.Ino) {
		_ = parent.Close()
		return nil, 0, nil, nil, false
	}
	return parent, entryFileMode(raw),
		func(m os.FileMode) error {
			return atPathError("chmod", path, unix.Fchmodat(int(parent.Fd()), name, atStatMode(m), unix.AT_SYMLINK_NOFOLLOW))
		},
		func(uid, gid int) error {
			return atPathError("chown", path, unix.Fchownat(int(parent.Fd()), name, uid, gid, unix.AT_SYMLINK_NOFOLLOW))
		},
		true
}

// entryFileMode reports a raw st_mode the way os.FileInfo.Mode would, for
// the bits fixEntry's arms read: perm, setgid and sticky (which a directory
// repair must keep) and the directory bit.
func entryFileMode(raw uint32) os.FileMode {
	m := os.FileMode(raw & 0o777)
	if raw&syscall.S_IFMT == syscall.S_IFDIR {
		m |= os.ModeDir
	}
	if raw&syscall.S_ISGID != 0 {
		m |= os.ModeSetgid
	}
	if raw&syscall.S_ISVTX != 0 {
		m |= os.ModeSticky
	}
	return m
}

// atStatMode converts the os.FileMode fixEntry's chmod arms pass (perm bits
// plus the setgid/sticky a directory repair keeps) to the raw st_mode bits
// an *at() chmod takes.
func atStatMode(m os.FileMode) uint32 {
	raw := uint32(m.Perm())
	if m&os.ModeSetgid != 0 {
		raw |= syscall.S_ISGID
	}
	if m&os.ModeSticky != 0 {
		raw |= syscall.S_ISVTX
	}
	return raw
}

// atPathError wraps a failed *at() change so it names the entry's own path
// with the same op a descriptor-based f.Chmod/f.Chown would report, keeping
// warnDeduper's error text stable across the two pinning strategies for one
// entry.
func atPathError(op, path string, err error) error {
	if err == nil {
		return nil
	}
	return &os.PathError{Op: op, Path: path, Err: err}
}
