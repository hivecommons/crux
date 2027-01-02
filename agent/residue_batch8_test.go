package agent

// Own-suite branch tests for the agent functions whose entries
// .github/function-coverage-baseline.txt still carried verbatim from the
// gate's first scored run (crux#595, batch 8): the sandbox read relay CA
// writer's five os.Root error arms, the agent state and inference config
// writers' write-failure arms (/dev/full, the same stand-in the token cache
// writer's test uses), the inference config writer's symlink refusal, the
// sandbox Job command's Cline refusal, the user session Kill's invalid-id
// and missing-sandbox arms, the gave-up chown set's ownership-change arm,
// the pluk log opener's other-open-error and FIFO-with-reader arms, and the
// scrollback window option pass's sessionless-agent arm.

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/hivecommons/crux/sharedfile"
)

// --- sandbox_github_read_relay.go ---------------------------------------------

func TestWriteSandboxReadCARequiresAnExistingWorkspace(t *testing.T) {
	if err := writeSandboxReadCA(filepath.Join(t.TempDir(), "absent"), []byte("RELAY-CA\n")); err == nil {
		t.Fatal("accepted a workspace that does not exist")
	}
}

func TestWriteSandboxReadCAFailsWhenBundleDirIsAFile(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, ".hive"), []byte("blocked"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeSandboxReadCA(ws, []byte("RELAY-CA\n")); err == nil {
		t.Fatal("accepted a bundle directory path occupied by a regular file")
	}
}

func TestWriteSandboxReadCAFailsWhenBundlePathIsADirectory(t *testing.T) {
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, ".hive", "github-read-ca.pem"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeSandboxReadCA(ws, []byte("RELAY-CA\n")); err == nil {
		t.Fatal("accepted a bundle path occupied by a directory")
	}
}

func TestWriteSandboxReadCAFailsWhenCurlHomeIsAFile(t *testing.T) {
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, ".hive"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, ".hive", "curl"), []byte("blocked"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeSandboxReadCA(ws, []byte("RELAY-CA\n")); err == nil {
		t.Fatal("accepted a curl home occupied by a regular file")
	}
}

func TestWriteSandboxReadCAFailsWhenCurlrcPathIsADirectory(t *testing.T) {
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, ".hive", "curl", ".curlrc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeSandboxReadCA(ws, []byte("RELAY-CA\n")); err == nil {
		t.Fatal("accepted a .curlrc path occupied by a directory")
	}
}

// --- manager_homes.go ----------------------------------------------------------

// TestWriteInferenceConfigFileRefusesSymlink pins the F12 write half for the
// inference config directly: the O_NOFOLLOW open must refuse a planted link
// and leave the link's target untouched.
func TestWriteInferenceConfigFileRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim.json")
	if err := os.WriteFile(victim, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, ".claude.json")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}
	if err := writeInferenceConfigFile(link, []byte("{}")); err == nil {
		t.Fatal("accepted a symlinked inference config path")
	}
	if data, err := os.ReadFile(victim); err != nil || string(data) != "private" {
		t.Fatalf("symlink target changed: %q, %v", data, err)
	}
}

// TestWriteInferenceConfigFileWriteError: a full volume must surface as an
// error out of the writer, not as a half-written config the next reader
// mistakes for a seeded one. /dev/full is the hermetic stand-in (open(2)
// succeeds, the first write(2) fails with ENOSPC), the same pattern as
// TestWriteAgentTokenCacheWriteError. macOS does not ship /dev/full, so the
// darwin lanes skip this one (test-skip-baseline-darwin.txt).
func TestWriteInferenceConfigFileWriteError(t *testing.T) {
	const devFull = "/dev/full"
	probe, probeErr := os.OpenFile(devFull, os.O_WRONLY, 0)
	if probeErr != nil {
		t.Skipf("%s is not writable here, and the write-error arm needs it: %v", devFull, probeErr)
	}
	probe.Close()
	if err := writeInferenceConfigFile(devFull, []byte("{}")); err == nil {
		t.Fatalf("writeInferenceConfigFile over %s succeeded, want the write error", devFull)
	}
}

// TestWriteAgentStateFileWriteError: same stand-in for the agent state
// writer — a full volume surfaces as an error, never as a state file whose
// chmod half never ran. macOS does not ship /dev/full, so the darwin lanes
// skip this one (test-skip-baseline-darwin.txt).
func TestWriteAgentStateFileWriteError(t *testing.T) {
	const devFull = "/dev/full"
	probe, probeErr := os.OpenFile(devFull, os.O_WRONLY, 0)
	if probeErr != nil {
		t.Skipf("%s is not writable here, and the write-error arm needs it: %v", devFull, probeErr)
	}
	probe.Close()
	if err := writeAgentStateFile(devFull, []byte("{}")); err == nil {
		t.Fatalf("writeAgentStateFile over %s succeeded, want the write error", devFull)
	}
}

// --- sandbox_agent_log.go ------------------------------------------------------

// TestSandboxJobCommandRefusesCline pins the Job launch path's refusal: a
// Cline backend has no direct command override, so the Job command must
// refuse to build rather than launch something unreviewed.
func TestSandboxJobCommandRefusesCline(t *testing.T) {
	cmd, err := sandboxJobCommand(configSnapshot{Backend: "cline"}, sandboxPromptRelPath, "k-1", false)
	if err == nil || cmd != nil {
		t.Fatalf("sandboxJobCommand for cline = (%v, %v), want a refusal", cmd, err)
	}
	if !strings.Contains(err.Error(), "Cline") {
		t.Errorf("refusal = %q, want it to name Cline", err)
	}
}

// --- usersession.go ------------------------------------------------------------

func TestUserSessionKillRefusesInvalidID(t *testing.T) {
	f := &fakeTmux{handler: func(args []string) ([]byte, error) {
		t.Errorf("tmux called for an invalid session id: %v", args)
		return nil, nil
	}}
	r := newTestSessionRuntime(t, f, nil)
	if err := r.Kill("not-a-session-id!"); err == nil || !strings.Contains(err.Error(), "invalid session id") {
		t.Fatalf("Kill(invalid) = %v, want the invalid-session-id refusal", err)
	}
}

// TestUserSessionKillWithoutSandboxIsNoServerToKill pins the fail-quiet arm:
// a session whose sandbox home cannot be stat-ed has no server to kill, so
// Kill reports success without issuing a kill-session.
func TestUserSessionKillWithoutSandboxIsNoServerToKill(t *testing.T) {
	f := &fakeTmux{handler: func(args []string) ([]byte, error) {
		t.Errorf("tmux called for a session without a sandbox: %v", args)
		return nil, nil
	}}
	r := newTestSessionRuntime(t, f, nil)
	r.statUID = func(string) (int, error) { return 0, errors.New("session sandbox unavailable") }
	if err := r.Kill(testSessionID); err != nil {
		t.Fatalf("Kill without a sandbox = %v, want nil (no server to kill)", err)
	}
}

// --- permissions_unownable.go --------------------------------------------------

// TestChownGaveUpSkipRetriesOnOwnershipChange pins the contract of the
// gave-up set's keying: an entry is skipped only while its ownership stands
// still, so a tree whose owner changed is retried rather than skipped
// forever.
func TestChownGaveUpSkipRetriesOnOwnershipChange(t *testing.T) {
	g := &chownGaveUp{paths: map[string][2]uint32{
		"/data/agents/quality": {1001, 2001},
	}}
	if !g.skip("/data/agents/quality", 1001, 2001) {
		t.Fatal("a recorded path with unchanged ownership must stay skipped")
	}
	if g.skip("/data/agents/quality", 1002, 2001) {
		t.Fatal("a recorded path whose ownership changed must be retried")
	}
	// The changed entry is dropped, not rekeyed: the same ownership that
	// once gave up is no longer recorded.
	if g.skip("/data/agents/quality", 1001, 2001) {
		t.Fatal("the ownership-changed entry must have been dropped, not rekeyed")
	}
	if g.skip("/data/agents/scanner", 1001, 2001) {
		t.Fatal("an unrecorded path must not be reported as skipped")
	}
}

// --- pluk_dirs.go ---------------------------------------------------------------

// TestOpenPlukLogNoFollowSurfacesOtherOpenErrors pins the error-shape split:
// an open failure that is neither ELOOP nor ENXIO (a missing logs directory,
// say) is returned as-is, not folded into ErrNotRegular, so the caller's
// replace-on-not-regular recovery never fires for a plain I/O error.
func TestOpenPlukLogNoFollowSurfacesOtherOpenErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing-dir", "session.jsonl")
	f, err := openPlukLogNoFollow(path)
	if err == nil || f != nil {
		t.Fatalf("openPlukLogNoFollow over a missing directory = (%v, %v), want the raw error", f, err)
	}
	if errors.Is(err, sharedfile.ErrNotRegular) {
		t.Fatalf("a missing directory folded into %v; only symlinks and reader-less FIFOs are not-regular", sharedfile.ErrNotRegular)
	}
}

// TestOpenPlukLogNoFollowRejectsFIFOWithReader covers the descriptor-side
// regular-file check: a FIFO that HAS a reader passes the open (O_NONBLOCK
// succeeds where the reader-less one answers ENXIO), so only the f.Stat
// check reports it as not-regular — the shape a pane shell's writer leaves
// behind while it is still running.
func TestOpenPlukLogNoFollowRejectsFIFOWithReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := syscall.Mkfifo(path, 0o660); err != nil {
		t.Fatal(err)
	}
	// A reader end held open lets the O_WRONLY open succeed; opened O_RDWR so
	// this one descriptor is both ends and no race is possible.
	reader, err := os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	f, err := openPlukLogNoFollow(path)
	if f != nil {
		f.Close()
	}
	if err == nil || !errors.Is(err, sharedfile.ErrNotRegular) {
		t.Fatalf("openPlukLogNoFollow over a FIFO with a reader = (%v, %v), want %v", f, err, sharedfile.ErrNotRegular)
	}
}

// --- kick_logs.go ---------------------------------------------------------------

// residueTmuxRecorder writes every invocation's arguments to the MARKER path,
// one per line, so a test can assert both that tmux ran and what it was asked
// to do. MARKER is replaced with a quoted absolute path per test. The -V arm
// keeps the recorder side-effect free for writeFakeTmux's ETXTBSY probe
// (waitExecutable runs the script once with -V before handing it to the test),
// so a sessionless agent's "tmux never ran" assertion sees only real calls.
const residueTmuxRecorder = `#!/bin/sh
case "$1" in -V) exit 0 ;; esac
printf '%s\n' "$*" >> MARKER
`

func TestEnsureScrollbackWindowOptionsAppliesToLiveSession(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "tmux-calls")
	writeFakeTmux(t, strings.Replace(residueTmuxRecorder, "MARKER", strconv.Quote(marker), 1))
	m := NewManager(nil, discardLogger(), ProjectContext{})
	m.ensureScrollbackWindowOptions(&AgentProcess{Name: "quality", tmuxSession: "hive-residue-scrollback"})
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("the scrollback pass never ran tmux: %v", err)
	}
	want := "set-window-option -t hive-residue-scrollback alternate-screen off"
	if !strings.Contains(string(data), want) {
		t.Fatalf("tmux was asked %q, want the alternate-screen-off window option", data)
	}
}

func TestEnsureScrollbackWindowOptionsSkipsSessionlessAgent(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "tmux-calls")
	writeFakeTmux(t, strings.Replace(residueTmuxRecorder, "MARKER", strconv.Quote(marker), 1))
	m := NewManager(nil, discardLogger(), ProjectContext{})
	m.ensureScrollbackWindowOptions(&AgentProcess{Name: "quality"})
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("tmux ran for an agent with no session: %v", err)
	}
}
