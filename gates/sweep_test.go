package gates

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSweepExpiresGatesNobodyPolls(t *testing.T) {
	f := newFixture(t)
	due, _, _ := f.svc.Open(driver, Request{Subject: "crashed run", Timeout: time.Minute})
	f.clock.Advance(time.Second)
	f.svc.Open(driver, Request{Subject: "no rush"})
	f.svc.Open(driver, Request{Subject: "later", Timeout: time.Hour})
	f.clock.Advance(2 * time.Minute)
	f.restart()

	for pass := range 2 {
		stats, err := f.svc.Sweep()
		if err != nil || stats.Waiting != 2 || stats.OldestWait != 2*time.Minute {
			t.Fatalf("pass %d: %+v %v", pass, stats, err)
		}
	}
	if got := strings.Join(f.events, ","); got != "expired:"+due.ID {
		t.Fatalf("events = %v", got)
	}
	if _, err := os.Stat(filepath.Join(f.dir, ResolvedDirName, due.ID+".json")); err != nil {
		t.Fatalf("resolved record: %v", err)
	}
}

func TestSweepLeavesRecordedAnswerAndPassesCorruptRecord(t *testing.T) {
	f := newFixture(t)
	answered, _, _ := f.svc.Open(driver, Request{Subject: "answered", Timeout: time.Minute})
	pending := filepath.Join(f.dir, PendingDirName, answered.ID+".json")
	stale, err := os.ReadFile(pending)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Answer(operator, answered.ID, Answer{Choice: "approve"}); err != nil {
		t.Fatal(err)
	}
	// A resolution interrupted before it removed the pending copy.
	if err := os.WriteFile(pending, stale, 0o600); err != nil {
		t.Fatal(err)
	}
	due, _, _ := f.svc.Open(driver, Request{Subject: "due", Timeout: time.Minute})
	if err := os.WriteFile(filepath.Join(f.dir, PendingDirName, "gate_0bad.json"), []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Hour)

	stats, err := f.svc.Sweep()
	if err == nil || !strings.Contains(err.Error(), "corrupt") || stats.Waiting != 1 {
		t.Fatalf("sweep: %+v %v", stats, err)
	}
	if rec, err := f.svc.Get(answered.ID); err != nil || rec.Status != StatusAnswered {
		t.Fatalf("answered gate = %+v %v", rec, err)
	}
	if rec, err := f.svc.Get(due.ID); err != nil || rec.Status != StatusExpired {
		t.Fatalf("gate after the corrupt one = %+v %v", rec, err)
	}

	if err := os.RemoveAll(filepath.Join(f.dir, PendingDirName)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, PendingDirName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if stats, err := f.svc.Sweep(); err == nil || stats != (SweepStats{}) {
		t.Fatalf("sweep without a pending dir: %+v %v", stats, err)
	}
}
