package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hivecommons/crux/config"
	"github.com/hivecommons/crux/sandbox/substratebroker"
)

// The fake runners report file.txt as the kick's only changed file, so a host
// list naming it must stop the push, at both places a broker is built.

func TestManagerSandboxForwardsHostProtectedPaths(t *testing.T) {
	for name, tc := range map[string]struct {
		paths    *[]string
		wantPush bool
	}{
		"unset":     {nil, true},
		"protected": {&[]string{"file.txt"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			runner := &sandboxFakeRunner{commits: 1}
			m := sandboxForgeManager(t, runner)
			// The guard under test lives in the push broker, so the kick must
			// be allowed to push: at the helper's ACMM level 1 the scanner
			// agent is advisory and no broker is built at all.
			m.SetACMMLevel(5)
			m.SetSandboxConfig(config.AgentSandboxConfig{Enabled: true, Image: "agent-image", WorkspaceDir: t.TempDir(), ProtectedPaths: tc.paths})
			if err := m.Start(context.Background(), "scanner"); err != nil {
				t.Fatalf("Start: %v", err)
			}
			if err := m.SendKick("scanner", "fix"); err != nil {
				t.Fatalf("SendKick: %v", err)
			}
			waitFor(t, "sandbox kick to finish", func() bool { return m.AllStatuses()["scanner"].State != StateRunning })
			if runner.pushed != tc.wantPush {
				t.Fatalf("pushed = %v, want %v", runner.pushed, tc.wantPush)
			}
			if got := m.AllStatuses()["scanner"].LastError; strings.Contains(got, "protected paths changed: file.txt") == tc.wantPush {
				t.Fatalf("LastError = %q, pushed = %v", got, runner.pushed)
			}
		})
	}
}

func TestBrokerWriterForwardsHostProtectedPaths(t *testing.T) {
	runner := &brokerRunner{}
	runner.commits, runner.revParse = 1, 1
	e := &SandboxExecutor{Runner: runner, PushEnabled: true, Minter: sandboxFakeMinter{}}
	w := brokerTestWriter(e, func(s *SandboxKickSpec) { s.ProtectedPaths = []string{"file.txt"} })
	_, err := w.Push(context.Background(), strings.NewReader(testBundle))
	if !errors.Is(err, substratebroker.ErrWriteRefused) || !strings.Contains(err.Error(), "protected paths changed: file.txt") || runner.pushed {
		t.Fatalf("err = %v, pushed = %v; want a protected path refusal", err, runner.pushed)
	}
}
