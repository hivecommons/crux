package crux

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestBackendAuthRunbookCoversEveryStatus holds the recovery runbook to the
// statuses an operator can actually see: one with no remedy row leaves them
// guessing during an outage. The runbook lives in this repository
// (runbooks/backend-auth-recovery.md), so a missing file is a failure, not a
// skip — the repository that owns the statuses owns their remedy rows.
func TestBackendAuthRunbookCoversEveryStatus(t *testing.T) {
	src, err := os.ReadFile("backend_auth.go")
	if err != nil {
		t.Fatal(err)
	}
	statuses := regexp.MustCompile(`(?m)^\s*BackendAuth\w+\s*=\s*"([^"]+)"`).FindAllStringSubmatch(string(src), -1)
	if len(statuses) == 0 {
		t.Fatal("no backend-auth statuses found in backend_auth.go")
	}
	runbook := filepath.Join("runbooks", "backend-auth-recovery.md")
	doc, err := os.ReadFile(runbook)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range statuses {
		if m[1] == BackendAuthOK {
			continue
		}
		if !strings.Contains(string(doc), "\n| `"+m[1]+"` |") {
			t.Errorf("runbook has no remedy row for backendAuthStatus %q", m[1])
		}
	}
	// The runbook is written for a crux embedder, not the hive fleet: a curl
	// against the hive dashboard's /api/status has no place in it, and one
	// that appears must at least carry the dashboard token.
	for _, line := range strings.Split(string(doc), "\n") {
		if strings.HasPrefix(line, "curl ") && strings.Contains(line, "/api/status") &&
			!strings.Contains(line, "Authorization: Bearer") {
			t.Errorf("runbook command sends no dashboard token: %s", line)
		}
	}
}
