package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPermissionsWatcher_AntigravityOnboardingState(t *testing.T) {
	resetPermWarnDedupe()
	dir := t.TempDir()
	geminiRoot := filepath.Join(dir, ".gemini")
	cacheDir := filepath.Join(geminiRoot, "antigravity-cli", "cache")
	onboarding := filepath.Join(cacheDir, agyOnboardingStateBase)

	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(onboarding, []byte(`{"theme":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	origW, origG := WatchedHomeDirs, GooseLogsDir
	WatchedHomeDirs = []string{geminiRoot}
	GooseLogsDir = filepath.Join(dir, "goose", "logs")
	t.Cleanup(func() { WatchedHomeDirs = origW; GooseLogsDir = origG })

	ensureWatchedDirs(discardLogger())
	fixPermissions(discardLogger())

	fi, err := os.Stat(onboarding)
	if err != nil {
		t.Fatalf("stat onboarding: %v", err)
	}
	if fi.Mode().Perm()&0o040 == 0 {
		t.Fatalf("agy onboarding state left at %v — the next agent UID will see first-run onboarding", fi.Mode().Perm())
	}
	if fi.Mode().Perm()&0o020 != 0 {
		t.Errorf("agy onboarding state granted group write (%v); read is all the fleet needs", fi.Mode().Perm())
	}
}
