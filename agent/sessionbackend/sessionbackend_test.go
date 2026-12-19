package sessionbackend

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestSelectDefaultsToTmux(t *testing.T) {
	t.Setenv(EnvVar, "")
	b, err := Select()
	if err != nil || b.Kind() != KindTmux {
		t.Fatalf("Select() = %v, %v; want tmux", b, err)
	}
	if _, err := New("bogus"); err == nil {
		t.Fatal("New(bogus) succeeded, want error")
	}
}

func TestEncodePasteGating(t *testing.T) {
	if got := encodePaste("hi", false); got != "hi" {
		t.Fatalf("unbracketed paste = %q, want plain (markers leak literally)", got)
	}
	got := encodePaste("a\x1b[201~b", true)
	if got != "\x1b[200~ab\x1b[201~" {
		t.Fatalf("bracketed paste = %q, want markers with embedded end stripped", got)
	}
}

// conformance is the contract both backends must pass (crux#209):
// spawn/capture/send/wait-idle/kill, incl. alt-screen output.
func conformance(t *testing.T, b Backend) {
	t.Helper()
	s, err := b.Spawn(SpawnOptions{Argv: []string{"sh", "-c",
		"printf 'hello-backend\\n'; read line; printf 'got:%s\\n' \"$line\"; sleep 30"}})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	defer s.Kill()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.WaitIdle(ctx, 300*time.Millisecond); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	out, err := s.Capture()
	if err != nil || !strings.Contains(out, "hello-backend") {
		t.Fatalf("Capture = %q, %v; want hello-backend", out, err)
	}
	if err := s.Send("ping"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if err := s.SendKeys("Enter"); err != nil {
		t.Fatalf("SendKeys: %v", err)
	}
	if err := s.WaitIdle(ctx, 300*time.Millisecond); err != nil {
		t.Fatalf("WaitIdle after send: %v", err)
	}
	out, _ = s.Capture()
	if !strings.Contains(out, "got:ping") {
		t.Fatalf("Capture after send = %q; want got:ping (paste markers must not leak)", out)
	}
	if err := s.Kill(); err != nil {
		t.Fatalf("Kill: %v", err)
	}
}

func TestTmuxConformance(t *testing.T) {
	conformance(t, NewTmux())
}

func TestLibghosttySelection(t *testing.T) {
	b, err := New("libghostty")
	if err != nil {
		// Default build: opt-in backend must refuse cleanly, not panic.
		if !strings.Contains(err.Error(), "libghostty") {
			t.Fatalf("New(libghostty) error = %v", err)
		}
		t.Skipf("libghostty not built in: %v", err)
	}
	conformance(t, b)
}
