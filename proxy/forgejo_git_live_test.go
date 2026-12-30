//go:build forgejo_proxy_live

// Live check of git smart HTTP through a running GitHubProxy to a real
// Forgejo (hivecommons/crux#465): a real git client clones, pushes and fetches
// through the proxy, and refused pushes never reach the forge.
// forgejwt/testdata/forgejo-live.sh sets Forgejo up and runs this test. It
// needs:
//
//	FORGEJO_URL          instance root, plain HTTP
//	FORGEJO_REPO         "owner/name" the integration is restricted to
//	FORGEJO_JWT_ISSUER   the integration's --issuer
//	FORGEJO_JWT_KEY      signing key file whose key the issuer publishes
//	FORGEJO_JWT_SUBJECT  sub claim to mint with
//	FORGEJO_JWT_WRITE_AUDIENCE the audience of the integration with
//	                     write:repository and no claim rules
//
// The proxy dials upstream with TLS only, so the test puts a TLS front before
// Forgejo and seeds the proxy's per-host roots with its certificate. git is
// given only the proxy's CA, so a request that bypassed the proxy would fail
// verification against that front.
package proxy

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hivecommons/crux/agent"
	"github.com/hivecommons/crux/forgejwt"
)

type liveLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *liveLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(b)
}

func (l *liveLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// liveFront is the TLS front before Forgejo. It records what reached it.
type liveFront struct {
	mu   sync.Mutex
	seen []string
}

func (f *liveFront) record(r *http.Request) {
	line := r.Method + " " + r.URL.RequestURI()
	if slices.Contains(r.TransferEncoding, "chunked") {
		line += " chunked"
	}
	f.mu.Lock()
	f.seen = append(f.seen, line)
	f.mu.Unlock()
}

// take returns the requests seen since the last call.
func (f *liveFront) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.seen
	f.seen = nil
	return out
}

func TestGitThroughProxyAgainstForgejo(t *testing.T) {
	env := func(key string) string {
		t.Helper()
		v := strings.TrimSpace(os.Getenv(key))
		if v == "" {
			t.Fatalf("%s is required for the Forgejo proxy live test", key)
		}
		return v
	}
	base, err := url.Parse(strings.TrimRight(env("FORGEJO_URL"), "/"))
	if err != nil {
		t.Fatal(err)
	}
	repo := env("FORGEJO_REPO")
	owner, name, ok := strings.Cut(repo, "/")
	if !ok {
		t.Fatalf("FORGEJO_REPO = %q, want owner/name", repo)
	}
	iss, err := forgejwt.ParseIssuer(env("FORGEJO_JWT_ISSUER"))
	if err != nil {
		t.Fatal(err)
	}
	signer := forgejwt.Signer{Issuer: iss, KeyFile: env("FORGEJO_JWT_KEY")}
	token, err := signer.Mint(forgejwt.Audience(env("FORGEJO_JWT_WRITE_AUDIENCE")), env("FORGEJO_JWT_SUBJECT"))
	if err != nil {
		t.Fatal(err)
	}

	front := &liveFront{}
	forward := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(base) }}
	tlsFront := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		front.record(r)
		forward.ServeHTTP(w, r)
	}))
	t.Cleanup(tlsFront.Close)
	frontURL, err := url.Parse(tlsFront.URL)
	if err != nil {
		t.Fatal(err)
	}

	// No UID map here, so the proxy takes the agent name from
	// Proxy-Authorization; this must be set before the proxy is built.
	t.Setenv("HIVE_PROXY_ADVISORY_OK", "true")
	RegisterForgeHost(frontURL.Hostname())
	t.Cleanup(func() { SetForgeHosts(nil) })

	logs := &liveLog{}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("proxy log:\n%s", logs.String())
		}
	})
	p, err := NewGitHubProxyEphemeral(slog.New(slog.NewTextHandler(logs, nil)), owner, []string{name})
	if err != nil {
		t.Fatal(err)
	}
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p.listenAddr = free.Addr().String()
	_ = free.Close()

	// Unique per run: the mode files live in the shared /tmp.
	run := fmt.Sprintf("%d", time.Now().UnixNano())
	pusher, advisor, enforced := "live-push-"+run, "live-advisor-"+run, "live-enforced-"+run
	for who, mode := range map[string]agent.AgentMode{
		pusher:   agent.ModeIssuesAndPRs,
		advisor:  agent.ModeAdvisory,
		enforced: agent.ModeIssuesAndPRs,
	} {
		file := agent.ModeFilePath(who)
		if err := os.WriteFile(file, []byte(mode.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(file) })
	}

	type refusal struct{ agent, kind, method, repo string }
	var auditMu sync.Mutex
	var audit []refusal
	p.SetWriteSurfaceEnforceFunc(func(who string) bool { return who == enforced })
	p.SetWriteRefusedAuditFunc(func(who, kind, method, _, target string) {
		auditMu.Lock()
		defer auditMu.Unlock()
		audit = append(audit, refusal{who, kind, method, target})
	})

	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { stopped <- p.StartContext(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		conn, err := net.Dial("tcp", p.ListenAddr())
		if err == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("proxy did not start: %v", err)
		}
	}
	// After the listener is up: startup replaces the whole roots map.
	roots := x509.NewCertPool()
	roots.AddCert(tlsFront.Certificate())
	p.gheMu.Lock()
	p.gheRoots = map[string]*x509.CertPool{frontURL.Hostname(): roots}
	p.gheMu.Unlock()

	work := t.TempDir()
	caFile := filepath.Join(work, "proxy-ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: p.caX509.Raw}), 0o600); err != nil {
		t.Fatal(err)
	}

	// The caller's GIT_* and proxy variables could bypass the proxy or turn
	// verification off, so git starts without them.
	gitEnv := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		key, _, _ := strings.Cut(strings.ToUpper(kv), "=")
		return strings.HasPrefix(key, "GIT_") || strings.HasSuffix(key, "_PROXY")
	})
	gitEnv = append(gitEnv, "HOME="+work, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0")
	git := func(dir string, extraEnv []string, args ...string) (string, error) {
		runCtx, stop := context.WithTimeout(ctx, 2*time.Minute)
		defer stop()
		cmd := exec.CommandContext(runCtx, "git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
		cmd.Env = append(slices.Clone(gitEnv), extraEnv...)
		out, err := cmd.CombinedOutput()
		return strings.ReplaceAll(string(out), token, "<jwt>"), err
	}
	// via runs git through the proxy as the named agent.
	via := func(who, dir string, args ...string) (string, error) {
		return git(dir, []string{"GIT_SSL_CAINFO=" + caFile}, append([]string{
			"-c", "http.proxy=http://" + who + ":x@" + p.ListenAddr(),
			"-c", "http.proxyAuthMethod=basic",
		}, args...)...)
	}
	mustVia := func(t *testing.T, who, dir string, args ...string) string {
		t.Helper()
		out, err := via(who, dir, args...)
		if err != nil {
			t.Fatalf("git %q through the proxy as %s: %v: %s", args, who, err, out)
		}
		return out
	}
	local := func(t *testing.T, dir string, args ...string) string {
		t.Helper()
		out, err := git(dir, nil, args...)
		if err != nil {
			t.Fatalf("git %s: %v: %s", args[0], err, out)
		}
		return strings.TrimSpace(out)
	}
	withToken := func(u *url.URL) string {
		c := *u
		c.User = url.UserPassword("x-access-token", token)
		return c.String() + "/" + repo + ".git"
	}
	// forgeHead asks Forgejo itself, not through the proxy, what ref holds.
	forgeHead := func(t *testing.T, branch string) string {
		t.Helper()
		sha, _, _ := strings.Cut(local(t, work, "ls-remote", withToken(base), "refs/heads/"+branch), "\t")
		return sha
	}
	clone := func(t *testing.T, who string) string {
		t.Helper()
		dir := t.TempDir()
		mustVia(t, who, dir, "clone", "-q", withToken(frontURL), ".")
		return dir
	}
	commit := func(t *testing.T, dir, branch, file string, content []byte) string {
		t.Helper()
		local(t, dir, "checkout", "-q", "-b", branch)
		if err := os.WriteFile(filepath.Join(dir, file), content, 0o600); err != nil {
			t.Fatal(err)
		}
		local(t, dir, "add", file)
		local(t, dir, "commit", "-q", "-m", branch)
		return local(t, dir, "rev-parse", "HEAD")
	}
	posts := func(seen []string) []string {
		return slices.DeleteFunc(seen, func(line string) bool {
			return !strings.HasPrefix(line, "POST ") || !strings.Contains(line, "/git-receive-pack")
		})
	}

	// Random so the pack does not compress below git's post buffer.
	large := make([]byte, 2<<20)
	if _, err := io.ReadFull(rand.Reader, large); err != nil {
		t.Fatal(err)
	}

	t.Run("allowed push lands", func(t *testing.T) {
		dir := clone(t, pusher)
		for _, tc := range []struct {
			branch  string
			content []byte
			config  []string
			chunked bool
		}{
			{branch: "live-small-" + run, content: []byte("small\n")},
			// A pack over the post buffer is uploaded chunked, after a probe POST.
			{branch: "live-large-" + run, content: large, config: []string{"-c", "http.postBuffer=65536"}, chunked: true},
		} {
			want := commit(t, dir, tc.branch, tc.branch+".bin", tc.content)
			front.take()
			mustVia(t, pusher, dir, append(tc.config, "push", "-q", "origin", tc.branch)...)
			seen := posts(front.take())
			if len(seen) == 0 {
				t.Errorf("%s: no receive-pack POST reached the forge", tc.branch)
			}
			if got := slices.ContainsFunc(seen, func(l string) bool { return strings.HasSuffix(l, " chunked") }); got != tc.chunked {
				t.Errorf("%s: chunked upload = %v, want %v (%q)", tc.branch, got, tc.chunked, seen)
			}
			if got := forgeHead(t, tc.branch); got != want {
				t.Errorf("%s on the forge = %q, want %q", tc.branch, got, want)
			}
		}

		// Clone and fetch download what was just pushed.
		branch := "live-large-" + run
		again := clone(t, pusher)
		mustVia(t, pusher, again, "checkout", "-q", branch)
		got, err := os.ReadFile(filepath.Join(again, branch+".bin"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, large) {
			t.Errorf("cloned file differs from the pushed one (%d bytes, want %d)", len(got), len(large))
		}
		want := commit(t, dir, "live-fetch-"+run, "fetch.txt", []byte("fetch\n"))
		mustVia(t, pusher, dir, "push", "-q", "origin", "live-fetch-"+run)
		mustVia(t, pusher, again, "fetch", "-q", "origin", "live-fetch-"+run)
		if got := local(t, again, "rev-parse", "FETCH_HEAD"); got != want {
			t.Errorf("fetched %q, want %q", got, want)
		}
	})

	// refused pushes as who and checks that nothing was uploaded to the forge.
	refused := func(t *testing.T, who, branch string) {
		t.Helper()
		dir := clone(t, who)
		commit(t, dir, branch, "denied.txt", []byte("denied\n"))
		front.take()
		out, err := via(who, dir, "push", "origin", branch)
		if err == nil || !strings.Contains(out, "403") {
			t.Errorf("push as %s = %v, want a 403 refusal: %s", who, err, out)
		}
		if seen := posts(front.take()); len(seen) != 0 {
			t.Errorf("a refused push reached the forge: %q", seen)
		}
		if got := forgeHead(t, branch); got != "" {
			t.Errorf("refused branch %s exists on the forge at %s", branch, got)
		}
		if p.AgentViolations(who) == 0 {
			t.Errorf("no violation recorded for %s", who)
		}
	}

	t.Run("push below the agent's mode is refused", func(t *testing.T) {
		refused(t, advisor, "live-advisory-"+run)
		counts := p.WriteCounts()[agent.ModeAdvisory.String()]
		if counts.BlockedByReason[DenyReasonMode] == 0 {
			t.Errorf("write counts = %+v, want a %s refusal", counts, DenyReasonMode)
		}
	})

	t.Run("push under write_surface.enforce is refused and audited", func(t *testing.T) {
		refused(t, enforced, "live-enforced-"+run)
		auditMu.Lock()
		defer auditMu.Unlock()
		want := refusal{enforced, WriteSurfaceKindGitPush, http.MethodGet, repo}
		if !slices.Equal(audit, []refusal{want}) {
			t.Errorf("audit = %+v, want [%+v]", audit, want)
		}
	})
}
