package signals

import (
	"path/filepath"
	"testing"
)

// The residue test closes the below-floor function the gate baselined
// (crux#595): AgentsDir, which only other packages' suites called.

func TestAgentsDir(t *testing.T) {
	want := filepath.Join("/work", DirName, AgentsDirName)
	if got := AgentsDir("/work"); got != want {
		t.Errorf("AgentsDir(/work) = %q, want %q", got, want)
	}
}
