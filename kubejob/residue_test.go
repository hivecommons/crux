package kubejob

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The tests in this file close the per-function coverage residue the gate
// recorded for this package (crux#587, crux#595): the error helpers only
// other packages' suites called, and the branches the package's existing
// tests did not reach — the copy transport's token and admission refusals,
// the quorum takeover's failure paths, and the start diagnostics' degraded
// reads.

func TestCopyTransportErrorHelpersUnwrap(t *testing.T) {
	inner := errors.New("the bridge went away")
	pull := &pullError{inner}
	if got := pull.Error(); got != inner.Error() {
		t.Errorf("pullError.Error() = %q, want %q", got, inner.Error())
	}
	if !errors.Is(pull, inner) {
		t.Error("errors.Is must see through a pullError to the pull failure")
	}
	transient := &transientError{inner}
	if got := transient.Error(); got != inner.Error() {
		t.Errorf("transientError.Error() = %q, want %q", got, inner.Error())
	}
	if !errors.Is(transient, inner) {
		t.Error("errors.Is must see through a transientError to the transport failure")
	}
}

func TestCopyTokenWithoutAPlan(t *testing.T) {
	l := &Launcher{}
	if got := l.copyToken(); got != "" {
		t.Errorf("copyToken with no plan = %q, want empty", got)
	}
	l.copyPlan = &copyPlan{token: "bridge-token"}
	if got := l.copyToken(); got != "bridge-token" {
		t.Errorf("copyToken = %q, want the plan's token", got)
	}
}

// TestVerifyCopyAdmissionNamesANamespaceItCannotRead: the admission check
// cannot even name the namespace to probe, so copy mode is refused before any
// probe is sent.
func TestVerifyCopyAdmissionNamesANamespaceItCannotRead(t *testing.T) {
	api := newFakeAPI()
	srv := httptest.NewServer(api.handler(t))
	defer srv.Close()
	l := newLauncher(srv, copyOptions())
	l.Namespace = ""
	l.NamespacePath = filepath.Join(t.TempDir(), "missing")
	err := l.VerifyCopyAdmission(context.Background())
	if err == nil || !strings.Contains(err.Error(), "the admission policy check cannot run") || !strings.Contains(err.Error(), "reading namespace") {
		t.Fatalf("err = %v, want the namespace failure naming the check", err)
	}
	if api.probes != 0 {
		t.Errorf("probes = %d, want none: the check never ran", api.probes)
	}
}

// failQuorumRequests wraps a quorum API handler so every request match
// reports true for answers 500, as an API server in trouble does.
func failQuorumRequests(match func(*http.Request) bool) func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if match(r) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"kind":"Status","message":"etcdserver: request timed out"}`))
				return
			}
			next(w, r)
		}
	}
}

var (
	failQuorumJobList = failQuorumRequests(func(r *http.Request) bool {
		return r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/jobs")
	})
	failQuorumJobGets = failQuorumRequests(func(r *http.Request) bool {
		return r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/jobs/")
	})
	failQuorumDeletes = failQuorumRequests(func(r *http.Request) bool {
		return r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/jobs/")
	})
	failQuorumPodsList = failQuorumRequests(func(r *http.Request) bool {
		return r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pods")
	})
)

// takeOverPlan is the plan the takeover tests run with: the claim this
// process would create, managed by this process.
func takeOverPlan(opts QuorumPodOptions) *quorumPodPlan {
	return &quorumPodPlan{name: quorumTestJob, manager: testSelfPod + "/self-uid-1", opts: opts}
}

// TestTakeOverQuorumFailurePaths: the takeover names what broke — a Job list
// it cannot read, a Job it cannot delete, a Job read that fails while a live
// manager is waited for, and pods it cannot confirm gone — and never leaves a
// half-taken claim behind.
func TestTakeOverQuorumFailurePaths(t *testing.T) {
	tests := []struct {
		name    string
		tweak   func(*quorumAPI)
		wrap    func(http.HandlerFunc) http.HandlerFunc
		wantErr string
	}{
		{"job list unreadable", nil, failQuorumJobList, "listing quorum jobs"},
		{"own earlier job undeletable", func(a *quorumAPI) {
			a.jobList = quorumForeignJobList(testSelfPod + "/self-uid-1")
			a.jobs[quorumTestJob] = quorumJobActive
		}, failQuorumDeletes, "deleting the stale quorum job"},
		{"stale job undeletable", func(a *quorumAPI) {
			a.jobList = quorumForeignJobList("hive-dead/dead-uid")
			a.jobs[quorumTestJob] = quorumJobActive
		}, failQuorumDeletes, "deleting the stale quorum job"},
		{"job read fails under a live manager", func(a *quorumAPI) {
			a.jobList = quorumForeignJobList("hive-old-pod/live-uid")
			a.jobs[quorumTestJob] = quorumJobActive
			a.managerPods["hive-old-pod"] = `{"metadata":{"uid":"live-uid"},"status":{"phase":"Running"}}`
		}, failQuorumJobGets, "HTTP 500"},
		{"pods of the removed job unreadable", func(a *quorumAPI) {
			a.jobList = quorumForeignJobList(testSelfPod + "/self-uid-1")
			a.jobs[quorumTestJob] = quorumJobActive
		}, failQuorumPodsList, "waiting for the pods"},
		{"plan job read fails", nil, failQuorumJobGets, "HTTP 500"},
		{"pods of the gone plan job unreadable", nil, failQuorumPodsList, "waiting for the pods"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api := newQuorumAPI()
			api.selfPod = quorumSelfPod
			if tc.tweak != nil {
				tc.tweak(api)
			}
			h := api.handler(t)
			if tc.wrap != nil {
				h = tc.wrap(h)
			}
			srv := httptest.NewServer(h)
			defer srv.Close()
			err := newLauncher(srv, Options{}).takeOverQuorum(context.Background(), "hive", takeOverPlan(quorumPodOptions()))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

// TestTakeOverQuorumTakesAJobWhoseManagerDiedWhileItWaited: the wait for a
// live manager can outlive the manager. When the deadline passes and the
// liveness recheck finds the pod gone, the Job nobody live owns is taken by
// force — or the failure to delete it is reported, not swallowed.
func TestTakeOverQuorumTakesAJobWhoseManagerDiedWhileItWaited(t *testing.T) {
	for _, tc := range []struct {
		name      string
		failDel   bool
		wantErr   string
		wantDel   bool
		wantNoDel bool
	}{
		{name: "and removes it", wantDel: true},
		{name: "or reports the failed delete", failDel: true, wantErr: "deleting the stale quorum job", wantNoDel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newQuorumAPI()
			api.selfPod = quorumSelfPod
			api.jobList = quorumForeignJobList("hive-old-pod/live-uid")
			api.jobs[quorumTestJob] = quorumJobActive
			api.managerPods["hive-old-pod"] = `{"metadata":{"uid":"live-uid"},"status":{"phase":"Running"}}`
			// The old process's pod goes a few polls into the wait, before
			// the takeover deadline passes.
			api.onJobGet = func(string) {
				if api.jobGets > 2 {
					delete(api.managerPods, "hive-old-pod")
				}
			}
			h := api.handler(t)
			if tc.failDel {
				h = failQuorumDeletes(h)
			}
			srv := httptest.NewServer(h)
			defer srv.Close()
			opts := quorumPodOptions()
			opts.TakeoverTimeout = 200 * time.Millisecond
			err := newLauncher(srv, Options{}).takeOverQuorum(context.Background(), "hive", takeOverPlan(opts))
			switch {
			case tc.wantErr != "":
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
				}
			case err != nil:
				t.Fatalf("takeOverQuorum: %v", err)
			}
			got := fmt.Sprint(api.deletes)
			if tc.wantDel && !strings.Contains(got, "/jobs/"+quorumTestJob) {
				t.Errorf("deletes = %s, want the dead manager's Job removed by force", got)
			}
			if tc.wantNoDel && strings.Contains(got, "/jobs/"+quorumTestJob) {
				// The wrapper answered the delete, so the fake never recorded
				// it; only that the attempt was made matters here.
				t.Errorf("deletes = %s, want none recorded through the failing wrapper", got)
			}
		})
	}
}

// TestTakeOverQuorumEndsWithTheCallerContext: the wait for a live manager
// runs on the caller's context, so a shutdown ends the takeover at once
// instead of at the takeover timeout.
func TestTakeOverQuorumEndsWithTheCallerContext(t *testing.T) {
	api := newQuorumAPI()
	api.selfPod = quorumSelfPod
	api.jobList = quorumForeignJobList("hive-old-pod/live-uid")
	api.jobs[quorumTestJob] = quorumJobActive
	api.managerPods["hive-old-pod"] = `{"metadata":{"uid":"live-uid"},"status":{"phase":"Running"}}`
	srv := httptest.NewServer(api.handler(t))
	defer srv.Close()
	opts := quorumPodOptions()
	opts.TakeoverTimeout = 10 * time.Second // the caller's context ends first
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	timer := time.AfterFunc(30*time.Millisecond, cancel)
	defer timer.Stop()
	err := newLauncher(srv, Options{}).takeOverQuorum(ctx, "hive", takeOverPlan(opts))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the ended caller context", err)
	}
}

// TestWaitQuorumPodsGoneNamesWhatBroke: a pods list that cannot be read or
// decoded fails the wait, so a replacement never starts beside a pod that may
// still hold the Discord bot token.
func TestWaitQuorumPodsGoneNamesWhatBroke(t *testing.T) {
	tests := []struct {
		name    string
		tweak   func(*fakeAPI)
		wantErr string
	}{
		{"pods list forbidden", func(a *fakeAPI) { a.failCode = http.StatusForbidden }, "HTTP 403"},
		{"pods list garbage", func(a *fakeAPI) { a.podLists = []string{"{not json"} }, "invalid character"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api := newFakeAPI()
			tc.tweak(api)
			srv := httptest.NewServer(api.handler(t))
			defer srv.Close()
			err := newLauncher(srv, Options{}).waitQuorumPodsGone(context.Background(), "hive", quorumTestJob, time.Millisecond)
			if err == nil || !strings.Contains(err.Error(), "waiting for the pods of the quorum job") || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want the wrapped %q failure", err, tc.wantErr)
			}
		})
	}
}

// TestResolveQuorumPodRefusals: the plan names why it cannot be built — an
// id with nothing left to name the Job with, a relay image that cannot supply
// the bundle, a hive pod that cannot be read (for the image, or for this
// process's identity), or one without labels to admit to the bridge port.
func TestResolveQuorumPodRefusals(t *testing.T) {
	tests := []struct {
		name    string
		tweak   func(*quorumAPI, *Options, *QuorumPodOptions)
		wantErr string
	}{
		{"id that sanitizes to nothing", func(_ *quorumAPI, _ *Options, o *QuorumPodOptions) {
			o.ID = "***"
		}, "needs an id"},
		{"relay_image none", func(_ *quorumAPI, opts *Options, _ *QuorumPodOptions) {
			opts.RelayImage = RelayImageNone
		}, `relay_image cannot be "none"`},
		{"hive pod unreadable for the image", func(a *quorumAPI, _ *Options, _ *QuorumPodOptions) {
			a.selfPod = ""
		}, "supply the sandbox relays"},
		{"hive pod without labels", func(a *quorumAPI, _ *Options, _ *QuorumPodOptions) {
			a.selfPod = strings.Replace(quorumSelfPod, `"labels":{"app":"hive"},`, "", 1)
		}, "carry labels"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api := newQuorumAPI()
			api.selfPod = quorumSelfPod
			opts, podOpts := Options{}, quorumPodOptions()
			tc.tweak(api, &opts, &podOpts)
			srv := httptest.NewServer(api.handler(t))
			defer srv.Close()
			_, err := newLauncher(srv, opts).resolveQuorumPod(context.Background(), podOpts)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

// TestResolveQuorumPodNamesTheIdentityReadFailure: the image plan reads
// hive's own pod once; the plan then reads it again for its labels and this
// process's identity, and that second read failing is named as such.
func TestResolveQuorumPodNamesTheIdentityReadFailure(t *testing.T) {
	api := newQuorumAPI()
	api.selfPod = quorumSelfPod
	inner := api.handler(t)
	var selfGets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pods/"+testSelfPod) && selfGets.Add(1) >= 2 {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"kind":"Status","message":"not found"}`))
			return
		}
		inner(w, r)
	}))
	defer srv.Close()
	_, err := newLauncher(srv, Options{}).resolveQuorumPod(context.Background(), quorumPodOptions())
	if err == nil || !strings.Contains(err.Error(), "reads hive's own pod") {
		t.Fatalf("err = %v, want the identity read failure", err)
	}
}

// TestResolveQuorumPodTruncatesALongID: a hive id longer than the Job name
// allows is cut to fit, without a trailing dash the API server would refuse.
func TestResolveQuorumPodTruncatesALongID(t *testing.T) {
	api := newQuorumAPI()
	api.selfPod = quorumSelfPod
	srv := httptest.NewServer(api.handler(t))
	defer srv.Close()
	opts := quorumPodOptions()
	opts.ID = strings.Repeat("a", 200)
	plan, err := newLauncher(srv, Options{}).resolveQuorumPod(context.Background(), opts)
	if err != nil {
		t.Fatalf("resolveQuorumPod: %v", err)
	}
	if got := len(plan.name); got != jobNameMax || !strings.HasPrefix(plan.name, quorumJobPrefix) || strings.HasSuffix(plan.name, "-") {
		t.Errorf("name = %q (%d chars), want the %s prefix, at most %d chars and no trailing dash", plan.name, got, quorumJobPrefix, jobNameMax)
	}
}

// TestStartDiagnosticsDegradesWhenThePodCannotBeRead: whatever kept the pod
// from being read — a refused list, a body that will not decode, no pod at
// all — is said so in the diagnostics instead of passing silently.
func TestStartDiagnosticsDegradesWhenThePodCannotBeRead(t *testing.T) {
	tests := []struct {
		name  string
		tweak func(*fakeAPI)
		want  string
	}{
		{"pods list forbidden", func(a *fakeAPI) { a.failCode = http.StatusForbidden }, "HTTP 403"},
		{"pods list garbage", func(a *fakeAPI) { a.podLists = []string{"{not json"} }, "invalid character"},
		{"no pod", func(a *fakeAPI) { a.noPod = true }, "no pod found for the job"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api := newFakeAPI()
			tc.tweak(api)
			srv := httptest.NewServer(api.handler(t))
			defer srv.Close()
			d := newLauncher(srv, Options{}).startDiagnostics(context.Background(), "hive", "hive-kick-deps-1")
			if d.readErr == "" || !strings.Contains(d.readErr, tc.want) {
				t.Fatalf("readErr = %q, want it to contain %q", d.readErr, tc.want)
			}
			if s := d.Summary(); !strings.Contains(s, "pod unreadable") {
				t.Errorf("Summary = %q, want the pod said unreadable", s)
			}
			if out := d.Render(); !strings.Contains(out, "pod: unreadable") {
				t.Errorf("Render = %q, want the pod said unreadable", out)
			}
		})
	}
}

// TestStartDiagnosticsDegradesWhenEventsWillNotDecode: an event list that
// will not decode is unreadable, not "none" — the two mean opposite things.
func TestStartDiagnosticsDegradesWhenEventsWillNotDecode(t *testing.T) {
	api := newFakeAPI()
	api.podLists = []string{sickPodTwoVolumesOneClaim}
	api.eventLists = []string{"{not events"}
	srv := httptest.NewServer(api.handler(t))
	defer srv.Close()
	d := newLauncher(srv, Options{}).startDiagnostics(context.Background(), "hive", "hive-kick-deps-1")
	if d.pod != "hive-kick-deps-1-abcde" {
		t.Fatalf("pod = %q, want the pod read off the list", d.pod)
	}
	if d.eventsErr == "" {
		t.Fatal("eventsErr is empty, want the decode failure")
	}
	if s := d.Summary(); !strings.Contains(s, "events=unreadable") {
		t.Errorf("Summary = %q, want events unreadable", s)
	}
	if out := d.Render(); !strings.Contains(out, "events: unreadable") {
		t.Errorf("Render = %q, want events unreadable", out)
	}
}

// TestPodEventImage: the image a Pulling or Pulled event is about is the
// first double-quoted name in its message; a message without a quoted name,
// or with an unclosed one, names no image.
func TestPodEventImage(t *testing.T) {
	for _, tc := range []struct {
		msg  string
		want string
	}{
		{`Pulling image "reg.example/big:1"`, "reg.example/big:1"},
		{"Pulling image reg.example/big:1", ""},
		{`Pulling image "reg.example/big:1`, ""},
		{"", ""},
	} {
		e := podEvent{Reason: eventReasonPulling, Message: tc.msg}
		if got := e.image(); got != tc.want {
			t.Errorf("image(%q) = %q, want %q", tc.msg, got, tc.want)
		}
	}
}
