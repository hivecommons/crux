package client

import (
	"context"
	"testing"
	"time"
)

// The calls below return a failing server's error to their caller instead
// of a zero answer; these are the branches the 80% next-floor report listed
// for this package (crux#595).
func TestCallsReturnTheServersFailure(t *testing.T) {
	rt, _ := failingRuntime(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := rt.Ready(ctx, 5*time.Millisecond); err == nil {
		t.Error("Ready on a server that never answers healthy = nil, want the wait's error")
	}
	if err := rt.CheckVersion(context.Background()); err == nil {
		t.Error("CheckVersion with an unreadable health check = nil, want its error")
	}
	if started, err := rt.SendKickAsync("a", "hello"); err == nil || started {
		t.Errorf("SendKickAsync = (%v, %v), want (false, the server's error)", started, err)
	}
	if content, err := rt.ReadKickLog("a", "k1"); err == nil || content != "" {
		t.Errorf("ReadKickLog = (%q, %v), want (\"\", the server's error)", content, err)
	}
}
