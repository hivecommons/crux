package kubejob

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The tests in this file close the branches the gate's 80% next-floor report
// listed for this package (crux#595): helpers whose degraded or optional arms
// the package's existing tests never took.

// TestRetryJobNameTruncatesALongFirstName: a first Job name with no room for
// the retry suffix is cut to fit the 63-character limit, without leaving a
// trailing dash before the suffix.
func TestRetryJobNameTruncatesALongFirstName(t *testing.T) {
	first := strings.Repeat("a", jobNameMax-4) + "-bbbb"
	got := retryJobName(first, 2)
	if len(got) > jobNameMax {
		t.Fatalf("retryJobName = %q (%d chars), want at most %d", got, len(got), jobNameMax)
	}
	if !strings.HasSuffix(got, retryJobSuffix+"2") || strings.Contains(got, "--") {
		t.Errorf("retryJobName = %q, want the truncated name ending in %s2 with no doubled dash", got, retryJobSuffix)
	}
	if got := retryJobName("kick", 3); got != "kick"+retryJobSuffix+"3" {
		t.Errorf("retryJobName(short) = %q, want it untouched", got)
	}
}

// TestPodLogTailWithoutAPod: a Job whose pod cannot be found has no log tail.
func TestPodLogTailWithoutAPod(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.RawQuery, "failing"):
			w.WriteHeader(http.StatusInternalServerError)
		default:
			_, _ = w.Write([]byte(`{"items":[]}`))
		}
	}))
	defer srv.Close()
	l := newLauncher(srv, Options{})
	for _, job := range []string{"no-pod", "failing"} {
		if got := l.podLogTail(context.Background(), "hive", job); got != "" {
			t.Errorf("podLogTail(%s) = %q, want empty", job, got)
		}
	}
}

// capturedLauncher is a launcher on srv whose log records land in the
// returned buffer.
func capturedLauncher(srv *httptest.Server) (*Launcher, *bytes.Buffer) {
	l := newLauncher(srv, Options{})
	var buf bytes.Buffer
	l.Options.Logger = slog.New(slog.NewTextHandler(&buf, nil))
	return l, &buf
}

// TestDeletePolicyOrWarn: a policy that is already gone (404) is quiet; any
// other delete failure is logged, naming the policy that stays behind.
func TestDeletePolicyOrWarn(t *testing.T) {
	for _, tc := range []struct {
		code int
		warn bool
	}{{http.StatusNotFound, false}, {http.StatusForbidden, true}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.code)
		}))
		l, buf := capturedLauncher(srv)
		l.deletePolicyOrWarn(context.Background(), "/apis/networking.k8s.io/v1/namespaces/hive/networkpolicies/kick-1")
		srv.Close()
		if got := strings.Contains(buf.String(), "could not delete the per-Job NetworkPolicy"); got != tc.warn {
			t.Errorf("HTTP %d: warned = %v, want %v (log %q)", tc.code, got, tc.warn, buf.String())
		}
	}
}

// TestMayPatchJobsRefusesAnUnreadableReview: a review that is not JSON, or
// carries no status, is an error rather than a silent "not allowed".
func TestMayPatchJobsRefusesAnUnreadableReview(t *testing.T) {
	for body, want := range map[string]string{
		"{not json":                          "reading the SelfSubjectAccessReview",
		`{"kind":"SelfSubjectAccessReview"}`: "carried no status",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		allowed, err := newLauncher(srv, Options{}).mayPatchJobs(context.Background(), "hive")
		srv.Close()
		if allowed || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("body %q: mayPatchJobs = (%v, %v), want (false, an error containing %q)", body, allowed, err, want)
		}
	}
}

// TestOwnedByAndJobUIDTolerateMalformedInput: an object without metadata is
// left alone, and a Job body that is not JSON has no uid.
func TestOwnedByAndJobUIDTolerateMalformedInput(t *testing.T) {
	obj := map[string]any{"kind": "Secret"}
	ownedBy(obj, "kick-1", "uid-1")
	if _, ok := obj["metadata"]; ok {
		t.Errorf("ownedBy added metadata to an object without any: %v", obj)
	}
	if got := jobUID([]byte("{not json")); got != "" {
		t.Errorf("jobUID(garbage) = %q, want empty", got)
	}
}

// TestPodVolumeStringBareName: a volume with neither a claim nor a source is
// named alone.
func TestPodVolumeStringBareName(t *testing.T) {
	if got := (podVolume{name: "scratch"}).String(); got != "scratch" {
		t.Errorf("String() = %q, want the bare name", got)
	}
}

// TestPodEventMarkCountsTheSeries: a repeating event's series count and last
// observation move its mark, so a new occurrence is not taken for an old one.
func TestPodEventMarkCountsTheSeries(t *testing.T) {
	var e podEvent
	e.Metadata.UID = "ev-1"
	e.Reason = "BackOff"
	before := e.mark()
	e.Series = &struct {
		Count            int    `json:"count"`
		LastObservedTime string `json:"lastObservedTime"`
	}{Count: 4, LastObservedTime: "2027-01-02T00:00:00Z"}
	after := e.mark()
	if after == before || !strings.HasSuffix(after, "/4/2027-01-02T00:00:00Z") {
		t.Errorf("mark with a series = %q (without %q), want the series count and time appended", after, before)
	}
}

// TestPackRequestBodyReportsAMissingWorkspace: a workspace that cannot be
// packed fails the body's reader and is reported by packErr, so the caller
// does not take it for a transport failure.
func TestPackRequestBodyReportsAMissingWorkspace(t *testing.T) {
	body, packErr := packRequestBody(slog.New(slog.NewTextHandler(io.Discard, nil)), filepath.Join(t.TempDir(), "missing"))
	if _, err := io.ReadAll(body); err == nil {
		t.Error("reading the body of a missing workspace = nil error, want the pack failure")
	}
	if err := packErr(); err == nil {
		t.Error("packErr() = nil, want the pack failure")
	}
}

// TestRescueWorkspaceSkipsAndReportsAPullFailure: a copy that never pushed,
// or never learned its bridge, has nothing to rescue; a bridge that refuses
// the pull fails the rescue as a pullError, so the Job holding the agent's
// work is kept.
func TestRescueWorkspaceSkipsAndReportsAPullFailure(t *testing.T) {
	l := &Launcher{}
	if err := l.rescueWorkspace(nil, "kick-1", t.TempDir()); err != nil {
		t.Errorf("rescue with no copy = %v, want nil", err)
	}
	run := &copyRun{}
	if err := l.rescueWorkspace(run, "kick-1", t.TempDir()); err != nil {
		t.Errorf("rescue of a copy that never pushed = %v, want nil", err)
	}
	run.pushed.Store(true)
	if err := l.rescueWorkspace(run, "kick-1", t.TempDir()); err != nil {
		t.Errorf("rescue of a copy with no bridge URL = %v, want nil", err)
	}
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer bridge.Close()
	l = newLauncher(bridge, Options{})
	run.base.Store(bridge.URL)
	err := l.rescueWorkspace(run, "kick-1", t.TempDir())
	var pe *pullError
	if err == nil || !errors.As(err, &pe) || !strings.Contains(err.Error(), "HTTP 403") {
		t.Errorf("rescue against a refusing bridge = %v, want a pullError naming HTTP 403", err)
	}
}

// TestQuorumPodStopWarnsWhenTheAPIFails: a Job that cannot be deleted and
// pods that cannot be listed are both logged, and Stop still returns.
func TestQuorumPodStopWarnsWhenTheAPIFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	l, buf := capturedLauncher(srv)
	p := &QuorumPod{l: l, ns: "hive", job: quorumTestJob, interval: time.Millisecond, podGoneTimeout: time.Second}
	p.Stop()
	p.Stop() // safe to call twice
	for _, want := range []string{"could not delete the quorum job", "may still be running"} {
		if strings.Count(buf.String(), want) != 1 {
			t.Errorf("log %q, want %q exactly once", buf.String(), want)
		}
	}
}

// TestQuorumManifestCarriesTheSchedulingOptions: pull secrets, a node
// selector and tolerations reach the Quorum pod spec when they are set.
func TestQuorumManifestCarriesTheSchedulingOptions(t *testing.T) {
	opts := quorumPodOptions()
	opts.NodeSelector = map[string]string{"pool": "quorum"}
	opts.Tolerations = []Toleration{{Key: "dedicated", Operator: "Equal", Value: "quorum", Effect: "NoSchedule"}}
	plan := &quorumPodPlan{image: &relayPlan{image: testHiveDigest, pullSecrets: []map[string]string{{"name": "regcred"}}}, opts: opts}
	got := asJSON(plan.manifest("hive"))
	for _, want := range []string{
		`"imagePullSecrets":[{"name":"regcred"}]`,
		`"nodeSelector":{"pool":"quorum"}`,
		`"tolerations":[{"key":"dedicated","operator":"Equal","value":"quorum","effect":"NoSchedule"}]`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("manifest = %s, want it to carry %s", got, want)
		}
	}
}
