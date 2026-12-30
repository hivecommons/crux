package gates

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The residue tests close the below-floor functions the gate baselined
// (crux#595): DefaultDir (never called by this package's suite), List's
// expiry-failure and sort arms, and dropStalePending's no-resolved-copy and
// failed-remove arms.

func TestDefaultDir(t *testing.T) {
	if got := DefaultDir("/work"); got != filepath.Join("/work", DirName) {
		t.Errorf("DefaultDir(/work) = %q", got)
	}
}

func TestListSortsEqualOpenedAtByID(t *testing.T) {
	f := newFixture(t)
	// The fixture clock is frozen, so both gates share an OpenedAt and the
	// sort falls through to the id tiebreak.
	if _, _, err := f.svc.Open(driver, Request{Subject: "second"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Open(driver, Request{Subject: "first"}); err != nil {
		t.Fatal(err)
	}
	recs, err := f.svc.List(ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || recs[0].ID > recs[1].ID {
		t.Fatalf("list order = %s, %s", recs[0].ID, recs[1].ID)
	}
}

func TestListReportsExpiryWriteFailure(t *testing.T) {
	f := newFixture(t)
	g, _, err := f.svc.Open(driver, Request{Subject: "quick decision", Timeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(2 * time.Minute)
	// The gate is now past its timeout, so List must resolve it to expired;
	// with a non-empty directory standing where the resolved record belongs
	// that write fails and the error must surface. The listing itself still
	// succeeds: a directory entry is not a record, so the pending copy is
	// what loads.
	resolved := f.svc.st.resolvedPath(g.ID)
	if err := os.MkdirAll(filepath.Join(resolved, "stuck"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.List(ListFilter{}); err == nil {
		t.Fatal("list with the resolved write down succeeded")
	}
}

func TestDropStalePending(t *testing.T) {
	f := newFixture(t)
	st := f.svc.st
	// No resolved copy: nothing to do, whatever the pending directory holds.
	if err := st.dropStalePending(IDPrefix + "0000000000000001"); err != nil {
		t.Fatalf("dropStalePending without a resolved copy: %v", err)
	}

	// A resolved copy whose pending file cannot be removed (a non-empty
	// directory stands where the file should be) is an error, and a restart
	// surfaces it: New refuses to come up over state it cannot clean.
	g, _, err := f.svc.Open(driver, Request{Subject: "answer me"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Answer(operator, g.ID, Answer{Choice: "approve"}); err != nil {
		t.Fatal(err)
	}
	pending := st.pendingPath(g.ID)
	if err := os.MkdirAll(filepath.Join(pending, "stuck"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := st.dropStalePending(g.ID); err == nil {
		t.Fatal("dropStalePending with an unremovable pending copy succeeded")
	}
	if _, err := New(Config{Dir: f.dir}); err == nil {
		t.Fatal("New over an unremovable pending copy succeeded")
	}
}
