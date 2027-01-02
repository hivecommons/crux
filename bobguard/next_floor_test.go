package bobguard

import (
	"strings"
	"testing"
)

// Next-floor residue for the bobguard package (crux#595): EnvHookCommand's
// protected-marker loop. The caller can name settings files the hook must
// protect; each one rides the command as a quoted --protect argument.

func TestEnvHookCommandProtectsTheNamedSettingsFiles(t *testing.T) {
	cmd := EnvHookCommand("/bin/"+GuardBinaryName, "X", "claude settings.json", "/root/.claude.json")
	want := `'/bin/` + GuardBinaryName + `' check --deny-env X --protect 'claude settings.json' --protect '/root/.claude.json' || exit 2`
	if cmd != want {
		t.Fatalf("EnvHookCommand = %q, want %q", cmd, want)
	}
	if got := strings.Count(cmd, "--protect"); got != 2 {
		t.Fatalf("EnvHookCommand carries %d --protect markers, want 2", got)
	}
}
