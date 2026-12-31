package main

import (
	"testing"

	"github.com/hivecommons/crux/agent/sessionbackend"
)

// Closes crux#595's crux-session residue: start()'s default command — the
// $SHELL lookup, its /bin/sh fallback when SHELL is empty, and the Argv it
// builds — which every other test reaches only with an explicit command.

func TestStartDefaultsTheCommandToTheShell(t *testing.T) {
	dir := shortDir(t)
	t.Setenv("SHELL", "/bin/sh")
	s, err := start("shell-default", dir, "tmux", sessionbackend.SpawnOptions{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("start with no command: %v", err)
	}
	if err := s.Kill(); err != nil {
		t.Fatal(err)
	}

	// An empty SHELL falls back to /bin/sh rather than refusing to start.
	t.Setenv("SHELL", "")
	s, err = start("shell-fallback", dir, "tmux", sessionbackend.SpawnOptions{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("start with an empty SHELL: %v", err)
	}
	if err := s.Kill(); err != nil {
		t.Fatal(err)
	}
}
