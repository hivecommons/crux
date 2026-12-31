package sandbox

// Own-suite calls for the functions the per-function coverage gate scored
// 0% because only their callers' suites exercised them (crux#595, residue
// recorded by crux#594's first run).

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/hivecommons/crux/sandbox/substratebridge"
)

// Health and Config are the SDK adapters beside Sandboxes and Exec; the
// launcher's own suite drives a fake client, so only the constructor test
// built the real one. grpc.NewClient does not dial until the first RPC
// (TestNewOpenShellSDKClientBuildsLazyClient), so both service getters are
// reachable hermetically.
func TestOpenShellSDKClientHealthAndConfig(t *testing.T) {
	c, err := newOpenShellSDKClient(OpenShellOptions{GatewayURL: "127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Health() == nil {
		t.Error("Health() = nil, want the SDK health service")
	}
	if c.Config() == nil {
		t.Error("Config() = nil, want the SDK config service")
	}
}

// ReplaceWorkspace is the Job runtime's copy-transport pull path; this
// package's suite only reached the identical substrateReplaceDir through
// the bridge's Pull. Pin the wrapper: a good stream swaps the tree whole,
// a bad one leaves the workspace untouched.
func TestReplaceWorkspaceSwapsTheTreeInWhole(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "nested", "new.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	var packed bytes.Buffer
	if err := substratebridge.Pack(src, &packed); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := os.WriteFile(filepath.Join(dst, "stale.txt"), []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceWorkspace(&packed, dst); err != nil {
		t.Fatalf("ReplaceWorkspace: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "nested", "new.txt")); err != nil || string(b) != "new" {
		t.Fatalf("nested/new.txt = %q, %v; want the packed tree", b, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "stale.txt")); !os.IsNotExist(err) {
		t.Fatalf("stale.txt survived the swap: %v", err)
	}
	if err := ReplaceWorkspace(bytes.NewReader(nil), dst); err == nil {
		t.Fatal("ReplaceWorkspace accepted an empty stream")
	}
	if b, err := os.ReadFile(filepath.Join(dst, "nested", "new.txt")); err != nil || string(b) != "new" {
		t.Fatalf("failed replace changed the workspace: %q, %v", b, err)
	}
}

// Finished is the dashboard-facing read of Done; the viewer's suite lives
// above this package.
func TestSubstrateActorInfoFinished(t *testing.T) {
	if !(SubstrateActorInfo{Done: true}).Finished() {
		t.Error("Finished() = false for a done actor")
	}
	if (SubstrateActorInfo{}).Finished() {
		t.Error("Finished() = true for an actor the launcher still holds")
	}
}
