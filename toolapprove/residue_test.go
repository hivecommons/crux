package toolapprove

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Closes crux#595's toolapprove residue: warn, closeBrace, lockPath and
// persistLocked's failure branches.

func TestRuleEngineWarnNilSafeAndLogs(t *testing.T) {
	var nilEngine *RuleEngine
	nilEngine.warn("no engine")
	(&RuleEngine{}).warn("no logger")
	var buf bytes.Buffer
	e := &RuleEngine{logger: slog.New(slog.NewTextHandler(&buf, nil))}
	e.warn("hello", "k", "v")
	if !bytes.Contains(buf.Bytes(), []byte("hello")) {
		t.Fatalf("warn did not log: %q", buf.String())
	}
}

func TestCloseBraceEscapesNestingAndUnclosed(t *testing.T) {
	for _, c := range []struct {
		src  string
		want int
	}{
		{`a}`, 1},
		{`\}x}`, 3},
		{`{a}b}`, 4},
		{`abc`, 3},
	} {
		if got := closeBrace(c.src, 0); got != c.want {
			t.Errorf("closeBrace(%q) = %d, want %d", c.src, got, c.want)
		}
	}
}

func TestLockPathFailureAndContention(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "afile")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if unlock := lockPath(filepath.Join(file, "sub", "x.lock"), 0); unlock != nil {
		t.Fatal("lock under a regular file succeeded")
	}
	if unlock := lockPath(dir, 0); unlock != nil {
		t.Fatal("lock on a directory path succeeded")
	}
	path := filepath.Join(dir, "x.lock")
	unlock := lockPath(path, time.Second)
	if unlock == nil {
		t.Fatal("first lock failed")
	}
	if second := lockPath(path, 0); second != nil {
		t.Fatal("zero-wait lock on a held path succeeded")
	}
	start := time.Now()
	if second := lockPath(path, 30*time.Millisecond); second != nil {
		t.Fatal("lock on a held path succeeded after wait")
	}
	if time.Since(start) < 30*time.Millisecond {
		t.Fatal("lockPath returned before its wait elapsed")
	}
	unlock()
	again := lockPath(path, time.Second)
	if again == nil {
		t.Fatal("lock not reacquirable after release")
	}
	again()
}

func TestPersistLockedFailureBranches(t *testing.T) {
	t.Run("mkdir", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "afile")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		in := NewInbox(filepath.Join(file, "sub", "inbox.json"))
		if err := in.persistLocked(); err == nil {
			t.Fatal("persist under a regular file succeeded")
		}
	})
	t.Run("temp", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores directory permissions")
		}
		dir := t.TempDir()
		in := NewInbox(filepath.Join(dir, "inbox.json"))
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		if err := in.persistLocked(); err == nil {
			t.Fatal("persist into a read-only directory succeeded")
		}
	})
	t.Run("rename", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "inbox.json")
		if err := os.MkdirAll(filepath.Join(target, "child"), 0o755); err != nil {
			t.Fatal(err)
		}
		in := NewInbox(target)
		if err := in.persistLocked(); err == nil {
			t.Fatal("persist over a non-empty directory succeeded")
		}
	})
	t.Run("caps", func(t *testing.T) {
		in := NewInbox(filepath.Join(t.TempDir(), "inbox.json"))
		in.ttl = 0
		now := time.Now().UTC()
		in.state.Pending = make([]PendingItem, maxInboxEntries+3)
		for k := range in.state.Pending {
			in.state.Pending[k].QueuedAt = now
		}
		in.state.Resolved = make([]ResolvedRecord, maxJournalEntries+3)
		for k := range in.state.Resolved {
			in.state.Resolved[k].ResolvedAt = now
		}
		if err := in.persistLocked(); err != nil {
			t.Fatal(err)
		}
	})
}
