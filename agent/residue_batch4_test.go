package agent

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hivecommons/crux/config"
)

// putStubOnPath writes an executable shell script named name into a fresh
// directory and puts that directory first on PATH for the test.
func putStubOnPath(t *testing.T, name, script string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// lockedChild returns a file inside a directory the test user cannot write,
// so removing the file fails with a permission error.
func lockedChild(t *testing.T) string {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory write permission checks")
	}
	dir := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(dir, "memory.json")
	if err := os.WriteFile(child, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	return child
}

func TestRemoveAgentPathPermissionFallback(t *testing.T) {
	m := quietManager()

	t.Run("no user spec returns the permission error", func(t *testing.T) {
		child := lockedChild(t)
		if err := m.removeAgentPath(child, ""); err == nil {
			t.Fatal("removeAgentPath succeeded in a read-only directory without a user spec")
		}
	})

	t.Run("su-exec failure is reported with its output", func(t *testing.T) {
		child := lockedChild(t)
		putStubOnPath(t, "su-exec", "echo 'su-exec denied'\nexit 1\n")
		err := m.removeAgentPath(child, "1001:1001")
		if err == nil || !strings.Contains(err.Error(), "as 1001:1001") || !strings.Contains(err.Error(), "su-exec denied") {
			t.Fatalf("removeAgentPath error = %v, want the su-exec failure and its output", err)
		}
	})

	t.Run("su-exec success", func(t *testing.T) {
		child := lockedChild(t)
		putStubOnPath(t, "su-exec", "[ \"$1\" = '1001:1001' ] || exit 1\nexit 0\n")
		if err := m.removeAgentPath(child, "1001:1001"); err != nil {
			t.Fatalf("removeAgentPath with a succeeding su-exec = %v", err)
		}
	})
}

func TestSeedCopilotMemorySettingEdgeCases(t *testing.T) {
	m := quietManager()
	newHome := func(t *testing.T) (home, path string) {
		t.Helper()
		home = t.TempDir()
		if err := os.Mkdir(filepath.Join(home, copilotHomeDirName), 0o700); err != nil {
			t.Fatal(err)
		}
		return home, filepath.Join(home, copilotHomeDirName, copilotSettingsFileName)
	}

	t.Run("unparseable settings are rewritten", func(t *testing.T) {
		home, path := newHome(t)
		if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		ap := &AgentProcess{Name: "scanner", UID: os.Getuid(), Config: config.AgentConfig{Backend: "copilot"}}
		m.seedCopilotMemorySetting(ap, home)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("rewritten settings do not parse: %q, %v", data, err)
		}
		if got[copilotMemorySettingKey] != false {
			t.Fatalf("%s = %v, want false", copilotMemorySettingKey, got[copilotMemorySettingKey])
		}
	})

	t.Run("write failure leaves the file alone", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root bypasses file write permission checks")
		}
		home, path := newHome(t)
		if err := os.WriteFile(path, []byte(`{"theme":"dark"}`), 0o400); err != nil {
			t.Fatal(err)
		}
		ap := &AgentProcess{Name: "scanner", Config: config.AgentConfig{Backend: "copilot"}}
		m.seedCopilotMemorySetting(ap, home)
		data, err := os.ReadFile(path)
		if err != nil || string(data) != `{"theme":"dark"}` {
			t.Fatalf("read-only settings changed: %q, %v", data, err)
		}
	})
}

func TestMergeClaudeMemoryDrainHooksEdgeCases(t *testing.T) {
	m := quietManager()

	t.Run("missing file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		m.mergeClaudeMemoryDrainHooks("scanner", path, true, true)
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("missing settings file was created: %v", err)
		}
	})

	t.Run("unreadable path", func(t *testing.T) {
		// A directory opens read-only but fails to read (EISDIR).
		path := t.TempDir()
		m.mergeClaudeMemoryDrainHooks("scanner", path, true, true)
		if info, err := os.Lstat(path); err != nil || !info.IsDir() {
			t.Fatalf("directory at the settings path changed: %v, %v", info, err)
		}
	})

	t.Run("unparseable file is left alone", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		m.mergeClaudeMemoryDrainHooks("scanner", path, true, true)
		if data, err := os.ReadFile(path); err != nil || string(data) != "not json" {
			t.Fatalf("unparseable settings changed: %q, %v", data, err)
		}
	})

	t.Run("write failure", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root bypasses file write permission checks")
		}
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(path, []byte(operatorSettings), 0o400); err != nil {
			t.Fatal(err)
		}
		m.mergeClaudeMemoryDrainHooks("scanner", path, true, true)
		if data, err := os.ReadFile(path); err != nil || string(data) != operatorSettings {
			t.Fatalf("read-only settings changed: %v", err)
		}
	})
}

func TestCavemanScriptFailures(t *testing.T) {
	putStubOnPath(t, "node", "echo 'node exploded' >&2\nexit 1\n")
	home := t.TempDir()
	t.Setenv("HOME", home)

	if err := dropBrokenCavemanRegistration(home, t.TempDir(), ""); err == nil ||
		!strings.Contains(err.Error(), "drop broken caveman registration") ||
		!strings.Contains(err.Error(), "node exploded") {
		t.Fatalf("dropBrokenCavemanRegistration error = %v, want the wrapped node failure", err)
	}

	var logs bytes.Buffer
	m := &Manager{logger: slog.New(slog.NewTextHandler(&logs, nil)), workDir: t.TempDir()}
	m.logCavemanRegistry(&AgentProcess{Name: "scanner"}, "before-install")
	out := logs.String()
	if !strings.Contains(out, "failed to inspect caveman plugin hooks") || !strings.Contains(out, "stage=before-install") {
		t.Fatalf("logCavemanRegistry did not warn about the failed probe: %q", out)
	}
}
