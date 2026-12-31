package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Closes crux#595's effectdemo residue: main's failure arm — the os.Exit(1)
// a failed run takes — which no in-process call can cover (it would end the
// test run itself). The child re-exec pattern is the one the tmuxcompat and
// sessionbackend suites use; the child's counters land in the same coverage
// profile.

// exitChildEnv marks a child that should run main to its failure.
const exitChildEnv = "EFFECTDEMO_TEST_EXIT_CHILD"

// TestMain lets the test binary stand in for the effectdemo program.
func TestMain(m *testing.M) {
	if os.Getenv(exitChildEnv) == "1" {
		main() // exits 1: the temp dir cannot be created
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestMainExitsOnAFailedRun(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	child := exec.Command(os.Args[0])
	child.Env = append(os.Environ(), exitChildEnv+"=1", "TMPDIR="+blocker)
	out, err := child.CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 1 {
		t.Fatalf("main on a failed run: %v (exit %v), want exit 1\n%s", err, ee, out)
	}
}
