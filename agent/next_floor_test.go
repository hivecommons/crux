package agent

// Own-suite branch tests for the agent functions the per-function coverage
// gate's next-floor report lists below 80% at exactly 75.0% (crux#595, the
// floor-raise backlog): the settings-key separator drop, the deduplicating
// append, the negative restart-age clamp, the stale-name probe that cannot
// even be named, the first-run notice that survives its Enters, the revoked
// credential lookups that answer "no", the unreadable and unparseable remote
// control settings, and the shared settings lock's open-failure and
// non-regular-file refusals.

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// agyNormalizeSettingsKey drops every separator a settings key may carry, so
// "Model_Name-4.5 sonnet" and "modelname45sonnet" normalise alike.
func TestAgyNormalizeSettingsKeyDropsSeparators(t *testing.T) {
	if got := agyNormalizeSettingsKey("Model_Name-4.5 sonnet"); got != "modelname45sonnet" {
		t.Errorf("agyNormalizeSettingsKey = %q, want the lowercased key with every separator dropped", got)
	}
}

// appendUnique returns the list unchanged when the value is already in it,
// and appends only a genuinely new value.
func TestAppendUniqueKeepsExistingValue(t *testing.T) {
	list := []string{"bob", "mcp"}
	if got := appendUnique(list, "bob"); len(got) != len(list) {
		t.Errorf("appendUnique(duplicate) = %v, want the list unchanged", got)
	}
	if got := appendUnique(list, "deny"); !slices.Equal(got, []string{"bob", "mcp", "deny"}) {
		t.Errorf("appendUnique(new) = %v, want the value appended", got)
	}
}

// busyNoActivityRestartFailedMessage clamps a restart timestamp in the future
// (a clock skew between the poller and the recorder) to "0s ago" instead of
// printing a negative age.
func TestBusyNoActivityRestartFailedMessageClampsFutureRestart(t *testing.T) {
	now := time.Now()
	agent := &AgentProcess{
		KicksUndeliverable:      3,
		busyNoActivityRestartAt: now.Add(30 * time.Minute),
		busyNoActivityRestarts:  2,
	}
	msg := busyNoActivityRestartFailedMessage(agent, now, "tmux server gone")
	for _, want := range []string{
		"kick undeliverable 3 times in a row",
		"restarted 0s ago",
		"2 restart(s)",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message = %q, want it to contain %q", msg, want)
		}
	}
}

// moveAsideClaudeCredential surfaces the stale-name probe's own error when the
// candidate name cannot even be looked up: beside a source whose name leaves
// no room for the stale infix and timestamp, the first Lstat fails with
// ENAMETOOLONG and nothing is moved.
func TestMoveAsideClaudeCredentialStaleNameTooLong(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, strings.Repeat("x", 250))
	if err := os.WriteFile(src, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := moveAsideClaudeCredential(src, time.Now())
	if !errors.Is(err, syscall.ENAMETOOLONG) {
		t.Errorf("err = %v, want ENAMETOOLONG from the stale-name probe", err)
	}
	if info, lerr := os.Lstat(src); lerr != nil || info.Size() != 2 {
		t.Errorf("source moved or changed: %v %v", info, lerr)
	}
	if got := staleFilesBeside(t, src); len(got) != 0 {
		t.Errorf("stale files created: %v", got)
	}
}

// continueFirstRunNoticeForKick reports false once the notice has outlasted
// every Enter it is allowed to send, having sent exactly that many.
func TestContinueFirstRunNoticeForKickStuckNoticeReturnsFalse(t *testing.T) {
	m, agent, script := newFirstRunHarness(t, true, nil)
	if m.continueFirstRunNoticeForKick(agent) {
		t.Fatal("continueFirstRunNoticeForKick = true, want false when the notice survives its Enters")
	}
	if got := script.keySnapshot(); !slices.Equal(got, []string{"Enter", "Enter"}) {
		t.Errorf("keys = %v, want exactly %d Enters", got, claudeFirstRunNoticeEnterAttempts)
	}
}

// AgentCredentialRevoked answers "no" for a nil manager, an unknown agent and
// an agent whose backend auth is not revoked, without touching anything.
func TestAgentCredentialRevokedNegativeLookups(t *testing.T) {
	var nilManager *Manager
	if revoked, detail := nilManager.AgentCredentialRevoked("a"); revoked || detail != "" {
		t.Errorf("nil manager: AgentCredentialRevoked = %v, %q, want false, \"\"", revoked, detail)
	}
	m := &Manager{agents: map[string]*AgentProcess{}, logger: discardLogger()}
	if revoked, detail := m.AgentCredentialRevoked("ghost"); revoked || detail != "" {
		t.Errorf("unknown agent: AgentCredentialRevoked = %v, %q, want false, \"\"", revoked, detail)
	}
	m.agents["a"] = &AgentProcess{Name: "a"}
	if revoked, detail := m.AgentCredentialRevoked("a"); revoked || detail != "" {
		t.Errorf("not revoked: AgentCredentialRevoked = %v, %q, want false, \"\"", revoked, detail)
	}
}

// readRemoteControlSetting reports "not explicit" both when the settings file
// cannot be read and when it does not parse as JSON.
func TestReadRemoteControlSettingUnreadableAndUnparseable(t *testing.T) {
	dir := t.TempDir()
	if v, explicit := readRemoteControlSetting(filepath.Join(dir, "missing.json")); v || explicit {
		t.Errorf("missing file: readRemoteControlSetting = %v, %v, want false, false", v, explicit)
	}
	broken := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(broken, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if v, explicit := readRemoteControlSetting(broken); v || explicit {
		t.Errorf("unparseable file: readRemoteControlSetting = %v, %v, want false, false", v, explicit)
	}
}

// lockSharedClaudeSettings names the open failure for a path it cannot open
// and refuses a directory with the not-a-regular-file reason, the same
// untrusted verdict a planted FIFO or device node would get.
func TestLockSharedClaudeSettingsRefusesMissingAndDirectory(t *testing.T) {
	dir := t.TempDir()
	if got := lockSharedClaudeSettings(filepath.Join(dir, "settings.json")); got == "" || !strings.Contains(got, "open: ") {
		t.Errorf("missing file: lockSharedClaudeSettings = %q, want the open failure", got)
	}
	if got := lockSharedClaudeSettings(dir); got != "not a regular file" {
		t.Errorf("directory: lockSharedClaudeSettings = %q, want %q", got, "not a regular file")
	}
}
