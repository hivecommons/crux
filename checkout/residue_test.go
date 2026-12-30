package checkout

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The tests in this file close the per-function coverage residue the gate
// recorded for this package (crux#587, crux#595): the exported helpers other
// packages' suites call, and the failure branches inside Delete, newID and
// appendIndex that the round-trip tests never reach.

func TestExportedAllowlistHelpers(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://github.com/org/repo":         true,
		"file:///srv/git/repo.git":            true,
		"https://user:pw@github.com/org/repo": false,
		"https://github.com/org/repo?x=1":     false,
		"ssh://github.com/org/repo":           false,
		"https://github.com/org/../repo":      false,
	} {
		err := ValidateRepoURL(raw)
		if (err == nil) != ok {
			t.Errorf("ValidateRepoURL(%q) = %v, want ok=%v", raw, err, ok)
		}
		if err != nil && !errors.Is(err, ErrBadRequest) {
			t.Errorf("ValidateRepoURL(%q) = %v, want ErrBadRequest", raw, err)
		}
	}
	for _, c := range []struct {
		repo, prefix string
		want         bool
	}{
		{"https://h/org/x", "https://h/org", true},
		{"https://h/org.git", "https://h/org", true},
		{"https://h/org", "https://h/org", true},
		{"https://h/org-evil/x", "https://h/org", false},
		{"https://h/dir/x", "https://h/dir/", true},
		{"https://other/org/x", "https://h/org", false},
	} {
		if got := PrefixMatches(c.repo, c.prefix); got != c.want {
			t.Errorf("PrefixMatches(%q, %q) = %v, want %v", c.repo, c.prefix, got, c.want)
		}
	}
}

func TestCanUseIsTheOwnershipRule(t *testing.T) {
	rec := Record{Owner: "atlas"}
	for _, c := range []struct {
		caller   string
		operator bool
		want     bool
	}{
		{"atlas", false, true},
		{"beacon", false, false},
		{"beacon", true, true},
		{"", false, false},
		{"", true, true},
	} {
		if got := CanUse(rec, c.caller, c.operator); got != c.want || got != CanDelete(rec, c.caller, c.operator) {
			t.Errorf("CanUse(%q, operator=%v) = %v, want %v (and equal to CanDelete)", c.caller, c.operator, got, c.want)
		}
	}
}

func TestNewIDReportsEntropyFailure(t *testing.T) {
	orig := readRandom
	t.Cleanup(func() { readRandom = orig })
	readRandom = func([]byte) (int, error) { return 0, errors.New("entropy unavailable") }
	if id, err := newID(); err == nil || id != "" {
		t.Fatalf("newID with a failing source = %q, %v", id, err)
	}
	readRandom = orig
	id, err := newID()
	if err != nil || !ValidID(id) {
		t.Fatalf("newID = %q, %v", id, err)
	}
}

// failingWriter accepts the open but fails every write, the shape of a full
// or vanished disk under index.jsonl.
type failingWriter struct{ closed bool }

func (w *failingWriter) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }
func (w *failingWriter) Close() error              { w.closed = true; return nil }

func TestAppendIndexFailures(t *testing.T) {
	dir := t.TempDir()
	w := &failingWriter{}
	st := &store{dir: dir, openIndex: func(string, int, os.FileMode) (io.WriteCloser, error) { return w, nil }}
	if err := st.appendIndex(indexEntry{Op: "create", ID: "chk_0123456789ab"}); err == nil || !strings.Contains(err.Error(), "no space") {
		t.Fatalf("appendIndex over a failing write = %v", err)
	}
	if !w.closed {
		t.Fatal("appendIndex must close the file after a failed write")
	}
	// A time json cannot encode (year outside 0..9999) fails before any open.
	opened := false
	st.openIndex = func(string, int, os.FileMode) (io.WriteCloser, error) { opened = true; return w, nil }
	if err := st.appendIndex(indexEntry{Op: "create", At: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}); err == nil || opened {
		t.Fatalf("appendIndex of an unencodable entry = %v (opened=%v)", err, opened)
	}
	// The default opener writes a line to Dir/index.jsonl.
	if err := (&store{dir: dir}).appendIndex(indexEntry{Op: "delete", ID: "chk_0123456789ab"}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, IndexName)); err != nil || !strings.Contains(string(data), `"op":"delete"`) {
		t.Fatalf("index = %q, %v", data, err)
	}
}

func TestDeleteSurfacesRemovalFailures(t *testing.T) {
	ctx := context.Background()
	const id = "chk_0123456789ab"
	newSvc := func(t *testing.T, git Runner) *Service {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "checkouts")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		svc, err := New(Config{Dir: dir, Git: git})
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}

	// The worktree cannot be removed: no source clone to ask git, and a path
	// the filesystem refuses. Delete reports ErrGit and keeps the record.
	svc := newSvc(t, nil)
	if err := svc.store.put(Record{ID: id, Path: "bad\x00path"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, id, "x"); !errors.Is(err, ErrGit) {
		t.Fatalf("Delete over an unremovable worktree = %v, want ErrGit", err)
	}
	if _, err := svc.Get(id); err != nil {
		t.Fatalf("record must survive a failed worktree removal: %v", err)
	}

	// The worktree goes but the record cannot: by the time Delete removes it
	// the record path is a non-empty directory. The error is returned rather
	// than a success (and no delete line is written to the index).
	var st *store
	svc = newSvc(t, func(_ context.Context, _, _ string, args ...string) ([]byte, error) {
		if len(args) > 1 && args[0] == "worktree" && args[1] == "remove" {
			p := st.recordPath(id)
			if err := os.Remove(p); err != nil {
				return nil, err
			}
			if err := os.MkdirAll(filepath.Join(p, "child"), 0o700); err != nil {
				return nil, err
			}
		}
		return nil, nil
	})
	st = svc.store
	if err := st.put(Record{ID: id, Path: filepath.Join(t.TempDir(), "tree"), Source: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, id, "x"); err == nil {
		t.Fatal("Delete must report a record that could not be removed")
	}
	if _, err := os.Stat(filepath.Join(svc.cfg.Dir, IndexName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("no delete may be indexed after a failed record removal: %v", err)
	}
}
