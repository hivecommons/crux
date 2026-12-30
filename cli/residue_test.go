package cli

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hivecommons/crux/config"
)

// failWriter fails every write, so an encoder writing to it reports the
// failure instead of losing the record silently.
type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

// printJSON reports an encode failure on stderr and exits error rather
// than printing a half-written record (crux#595).
func TestPrintJSONReportsEncodeFailure(t *testing.T) {
	var stderr bytes.Buffer
	e := &Env{Stdout: failWriter{}, Stderr: &stderr}
	if code := e.printJSON(map[string]string{"k": "v"}); code != ExitError || !strings.Contains(stderr.String(), "crux:") {
		t.Fatalf("printJSON on a failing writer: exit %d, stderr %q", code, stderr.String())
	}
}

// cmdServe refuses to start, with the family named on stderr, when a
// capability endpoint cannot be parsed, a lane configuration cannot be
// loaded or bound or names a broker credential binding that is unset, or
// a contained-run configuration cannot be loaded (crux#595). Every arm
// returns before any listener is opened.
func TestServeRefusesBadCallbackLanesAndRunsConfigs(t *testing.T) {
	t.Setenv(config.ServeTokenEnvVar, "")
	h := newHarness(t)
	socket := filepath.Join(shortSocketDir(t), "api.sock")

	if code := h.run("serve", "--socket", socket, "--hive-callback", "bogus://nowhere"); code != ExitUsage || !strings.Contains(h.stderr.String(), "crux: hive callback") {
		t.Fatalf("unparseable callback endpoint: exit %d, stderr %q", code, h.stderr)
	}
	h.stderr.Reset()
	if code := h.run("serve", "--socket", socket, "--lanes-config", filepath.Join(t.TempDir(), "missing-lanes.json")); code != ExitUsage || !strings.Contains(h.stderr.String(), "crux: lanes:") {
		t.Fatalf("missing lanes configuration: exit %d, stderr %q", code, h.stderr)
	}
	h.stderr.Reset()
	// A lane configuration whose principal's credential environment
	// variable is unset cannot bind an authenticator.
	lanesPath := writeFile(t, filepath.Join(t.TempDir(), "lanes.json"), `{"url":"nats://127.0.0.1:4222","principals":[{"project":"p","token_env":"CRUX_UNSET_LANE_TOKEN"}]}`)
	if code := h.run("serve", "--socket", socket, "--lanes-config", lanesPath); code != ExitUsage || !strings.Contains(h.stderr.String(), "credential") {
		t.Fatalf("unbindable lanes configuration: exit %d, stderr %q", code, h.stderr)
	}
	h.stderr.Reset()
	// A lane configuration that names a broker credential file binding
	// the environment does not carry is refused before the broker is
	// dialed; its principal credential does bind, so the refusal is the
	// credential file binding's alone.
	t.Setenv("CRUX_TEST_LANE_TOKEN", strings.Repeat("t", 32))
	credsPath := writeFile(t, filepath.Join(t.TempDir(), "lanes-creds.json"), `{"url":"nats://127.0.0.1:4222","credentials_env":"CRUX_UNSET_CREDS_FILE","principals":[{"project":"p","token_env":"CRUX_TEST_LANE_TOKEN"}]}`)
	if code := h.run("serve", "--socket", socket, "--lanes-config", credsPath); code != ExitUsage || !strings.Contains(h.stderr.String(), "missing broker credential file binding") {
		t.Fatalf("unbound broker credential binding: exit %d, stderr %q", code, h.stderr)
	}
	h.stderr.Reset()
	if code := h.run("serve", "--socket", socket, "--runs-config", filepath.Join(t.TempDir(), "missing-runs.json")); code != ExitUsage || !strings.Contains(h.stderr.String(), "crux: runs:") {
		t.Fatalf("missing runs configuration: exit %d, stderr %q", code, h.stderr)
	}
	if h.stdout.Len() != 0 {
		t.Fatalf("a refused serve printed to stdout: %q", h.stdout)
	}
}

// cmdServe exits error when the gates directory cannot be created, so a
// work dir whose gates entry is a regular file refuses to serve rather
// than silently running without gate records (crux#595).
func TestServeRefusesUnusableGatesDir(t *testing.T) {
	t.Setenv(config.ServeTokenEnvVar, "")
	h := newHarness(t)
	workDir := t.TempDir()
	writeFile(t, filepath.Join(workDir, "gates"), "")
	socket := filepath.Join(shortSocketDir(t), "api.sock")

	if code := h.env.Run(context.Background(), []string{"--workdir", workDir, "serve", "--socket", socket}); code != ExitError || !strings.Contains(h.stderr.String(), "crux: gates:") {
		t.Fatalf("unusable gates dir: exit %d, stderr %q", code, h.stderr)
	}
	if h.stdout.Len() != 0 {
		t.Fatalf("a refused serve printed to stdout: %q", h.stdout)
	}
}
