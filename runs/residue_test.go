package runs

import (
	"errors"
	"io/fs"
	"syscall"
	"testing"

	"github.com/hivecommons/crux/signals"
)

// The residue tests close the below-floor branches the gate baselined
// (crux#595): signalErrorClass's permission, no-space and unknown classes,
// and Step's unknown-run error. signalDone's marshal-failure branch stays
// baselined: SignalDoneData's fields are all marshalable, so the branch is
// unreachable without a seam.

func TestSignalErrorClass(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{signals.ErrCorrupt, "corrupt"},
		{fs.ErrPermission, "permission"},
		{syscall.ENOSPC, "no_space"},
		{errors.New("something else"), "other"},
		{nil, "other"},
	} {
		if got := signalErrorClass(tc.err); got != tc.want {
			t.Errorf("signalErrorClass(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestStepUnknownRun(t *testing.T) {
	f := newFixture(t, &fakeLauncher{})
	if _, err := f.svc.Step("no-such-run", 1); err == nil {
		t.Fatal("Step on an unknown run succeeded")
	}
}
