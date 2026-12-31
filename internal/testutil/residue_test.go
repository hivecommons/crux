package testutil

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Closes crux#595's testutil residue: RefuseInAgentPane's refusal arm — the
// print and os.Exit(2) a test binary started from a relay pane takes — which
// no in-process call can cover (it would end the test run itself). The child
// re-exec pattern is the one agent/sessionbackend's agentpane guard tests
// use; the child's counters land in the same coverage profile.

// refuseChildEnv marks TestRefuseInAgentPaneChild as a child process.
const refuseChildEnv = "CRUX_TESTUTIL_REFUSE_CHILD"

func TestRefuseInAgentPaneExitsFromAMarkedShell(t *testing.T) {
	child := exec.Command(os.Args[0], "-test.run=^TestRefuseInAgentPaneChild$")
	child.Env = append(os.Environ(), refuseChildEnv+"=1", "HIVE_AGENT_SESSION=contributor")
	out, err := child.CombinedOutput()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 2 {
		t.Fatalf("child in an agent pane: %v (exit %v), want exit 2\n%s", err, ee, out)
	}
	if msg := string(out); !strings.Contains(msg, "must not run inside a relay pane") || !strings.Contains(msg, "HIVE_AGENT_SESSION") {
		t.Fatalf("child's refusal does not name the marker:\n%s", msg)
	}
}

// TestRefuseInAgentPaneChild is TestRefuseInAgentPaneExitsFromAMarkedShell's
// child process, not a test: RefuseInAgentPane exits it before it returns.
func TestRefuseInAgentPaneChild(t *testing.T) {
	if os.Getenv(refuseChildEnv) == "" {
		t.Skip("helper process for TestRefuseInAgentPaneExitsFromAMarkedShell")
	}
	RefuseInAgentPane()
	t.Fatal("RefuseInAgentPane returned inside a marked shell")
}
