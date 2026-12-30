package kubejob

// Function-coverage residue tests (crux#595): the error-path and own-suite
// arms the function-coverage gate's first scored run left below the floor in
// this package — the copy transport's error types and token reader, the copy
// admission check's namespace failure, the quorum takeover's failure arms,
// the pod start diagnostics' unreadable answers and the pull-event image
// reader's degenerate messages.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestCopyTransportErrorTypesWrapTheirCause: pullError and transientError
// must surface the error they carry through Error and Unwrap, so a caller
// can tell a kept Job (pullError) from a retried step (transientError) and
// still match on the cause.
func TestCopyTransportErrorTypesWrapTheirCause(t *testing.T) {
	cause := errors.New("bridge refused")
	pull := &pullError{cause}
	if pull.Error() != "bridge refused" || !errors.Is(pull, cause) {
		t.Errorf("pullError = %q, errors.Is(cause) = %v", pull.Error(), errors.Is(pull, cause))
	}
	transient := &transientError{cause}
	if transient.Error() != "bridge refused" || !errors.Is(transient, cause) {
		t.Errorf("transientError = %q, errors.Is(cause) = %v", transient.Error(), errors.Is(transient, cause))
	}
}

// TestCopyTokenWithoutAPlan: a launcher that never resolved a copy plan (no
// copy-transport run, or one that has not started) reports no token, not a
// panic or a stale one.
func TestCopyTokenWithoutAPlan(t *testing.T) {
	l := &Launcher{}
	if got := l.copyToken(); got != "" {
		t.Errorf("copyToken without a plan = %q, want empty", got)
	}
	l.copyPlan = &copyPlan{token: "tok"}
	if got := l.copyToken(); got != "tok" {
		t.Errorf("copyToken with a plan = %q, want the plan's token", got)
	}
}

// TestVerifyCopyAdmissionRefusedWhenTheNamespaceCannotBeRead: the admission
// check runs before anything is created, and a launcher that cannot even
// name its namespace refuses the copy transport rather than probing one.
func TestVerifyCopyAdmissionRefusedWhenTheNamespaceCannotBeRead(t *testing.T) {
	api := newFakeAPI()
	srv := httptest.NewServer(api.handler(t))
	defer srv.Close()
	l := newLauncher(srv, copyOptions())
	l.Namespace = ""
	l.NamespacePath = filepath.Join(t.TempDir(), "absent")
	err := l.VerifyCopyAdmission(context.Background())
	if err == nil || !strings.Contains(err.Error(), "the admission policy check cannot run") || !strings.Contains(err.Error(), "reading namespace") {
		t.Fatalf("VerifyCopyAdmission = %v, want a refusal naming the unreadable namespace", err)
	}
	if api.probes != 0 {
		t.Errorf("probes = %d, want none: the check must fail before probing", api.probes)
	}
}

// TestResolveQuorumPodRefusals: the arms the start's own refusals leave
// untaken — no id, an id longer than the Job name limit, relay_image: none,
// hive's own pod unreadable, and a pod with no labels to admit.
func TestResolveQuorumPodRefusals(t *testing.T) {
	api := newQuorumAPI()
	api.selfPod = quorumSelfPod
	srv := httptest.NewServer(api.handler(t))
	defer srv.Close()
	l := newLauncher(srv, Options{})

	// No id: the claim that names the Job is missing.
	if _, err := l.resolveQuorumPod(context.Background(), QuorumPodOptions{}); err == nil || !strings.Contains(err.Error(), "needs an id") {
		t.Fatalf("resolveQuorumPod without an id = %v, want a refusal naming the id", err)
	}

	// An id longer than the room under the 63-character Job name limit is
	// truncated, not refused.
	opts := quorumPodOptions()
	opts.ID = strings.Repeat("x", 100)
	plan, err := l.resolveQuorumPod(context.Background(), opts)
	if err != nil {
		t.Fatalf("resolveQuorumPod with a long id: %v", err)
	}
	if len(plan.name) > jobNameMax || !strings.HasPrefix(plan.name, quorumJobPrefix) {
		t.Errorf("job name %q exceeds the %d-character limit or lost its prefix", plan.name, jobNameMax)
	}

	// relay_image: none leaves nothing to run Quorum from.
	if _, err := newLauncher(srv, Options{RelayImage: RelayImageNone}).resolveQuorumPod(context.Background(), quorumPodOptions()); err == nil || !strings.Contains(err.Error(), "relay_image") {
		t.Fatalf("resolveQuorumPod with relay_image none = %v, want a refusal naming relay_image", err)
	}

	// A pod with no labels cannot be admitted to the bridge port.
	noLabels := `{"metadata":{"labels":{},"annotations":{},"uid":"self-uid-1"},"spec":{"containers":[{"name":"hive","image":"ghcr.io/hivecommons/hive:stable"}]},"status":{"containerStatuses":[{"name":"hive","imageID":"docker-pullable://` + testHiveDigest + `"}]}}`
	api.selfPod = noLabels
	if _, err := l.resolveQuorumPod(context.Background(), quorumPodOptions()); err == nil || !strings.Contains(err.Error(), "carry labels") {
		t.Fatalf("resolveQuorumPod without labels = %v, want a refusal naming the labels", err)
	}
}

// TestResolveQuorumPodRefusedWhenSelfPodBecomesUnreadable: the image plan
// reads hive's own pod once and the plan reads it again; the second read
// failing is its own refusal, not the image plan's.
func TestResolveQuorumPodRefusedWhenSelfPodBecomesUnreadable(t *testing.T) {
	var mu sync.Mutex
	gets := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pods/"+testSelfPod) {
			mu.Lock()
			n := gets
			gets++
			mu.Unlock()
			if n == 0 {
				_, _ = w.Write([]byte(quorumSelfPod))
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	_, err := newLauncher(srv, Options{}).resolveQuorumPod(context.Background(), quorumPodOptions())
	if err == nil || !strings.Contains(err.Error(), "reads hive's own pod for its image") {
		t.Fatalf("resolveQuorumPod = %v, want a refusal naming the second pod read", err)
	}
}

// takeoverHandler routes the API slice takeOverQuorum speaks to, one
// function per endpoint, so each failure arm below scripts only the
// endpoint it breaks.
func takeoverHandler(list, jobGet, del, managerPod, podsList func(w http.ResponseWriter)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/jobs"):
			list(w)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/jobs/"):
			jobGet(w)
		case r.Method == http.MethodDelete:
			del(w)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/pods/"):
			managerPod(w)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pods"):
			podsList(w)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

// takeoverLauncher serves h and returns a launcher plus the plan its
// takeover would run for.
func takeoverLauncher(t *testing.T, h http.HandlerFunc, takeover time.Duration) (*Launcher, *quorumPodPlan) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	opts := quorumPodOptions()
	opts.TakeoverTimeout = takeover
	return newLauncher(srv, Options{}), &quorumPodPlan{name: "hive-quorum-residue", manager: testSelfPod + "/self-uid-1", opts: opts}
}

func writeJSONBody(w http.ResponseWriter, body string) {
	_, _ = w.Write([]byte(body))
}

// TestTakeOverQuorumFailureArms: the takeover's error returns — a list that
// cannot be read, a delete that fails, a Job read that fails under a live
// manager, a caller that goes away, and the waits after the takeover.
func TestTakeOverQuorumFailureArms(t *testing.T) {
	ok := func(w http.ResponseWriter) { writeJSONBody(w, `{"status":{"active":1}}`) }
	notFound := func(w http.ResponseWriter) { w.WriteHeader(http.StatusNotFound) }
	internal := func(w http.ResponseWriter) { w.WriteHeader(http.StatusInternalServerError) }
	emptyPods := func(w http.ResponseWriter) { writeJSONBody(w, `{"items":[]}`) }
	t.Run("list fails", func(t *testing.T) {
		l, plan := takeoverLauncher(t, takeoverHandler(internal, ok, ok, ok, emptyPods), time.Second)
		if err := l.takeOverQuorum(context.Background(), "hive", plan); err == nil || !strings.Contains(err.Error(), "listing quorum jobs") {
			t.Fatalf("takeOverQuorum = %v, want a listing failure", err)
		}
	})
	t.Run("deleting our own stale job fails", func(t *testing.T) {
		l, plan := takeoverLauncher(t, takeoverHandler(
			func(w http.ResponseWriter) { writeJSONBody(w, quorumForeignJobList(testSelfPod+"/self-uid-1")) },
			ok, internal, ok, emptyPods), time.Second)
		if err := l.takeOverQuorum(context.Background(), "hive", plan); err == nil || !strings.Contains(err.Error(), "deleting the stale quorum job") {
			t.Fatalf("takeOverQuorum = %v, want a delete failure naming the stale job", err)
		}
	})
	t.Run("job read fails under a live manager", func(t *testing.T) {
		live := func(w http.ResponseWriter) {
			writeJSONBody(w, `{"metadata":{"uid":"live-uid"},"status":{"phase":"Running"}}`)
		}
		l, plan := takeoverLauncher(t, takeoverHandler(
			func(w http.ResponseWriter) { writeJSONBody(w, quorumForeignJobList("hive-live/live-uid")) },
			internal, ok, live, emptyPods), time.Second)
		err := l.takeOverQuorum(context.Background(), "hive", plan)
		if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
			t.Fatalf("takeOverQuorum = %v, want the job read's own failure", err)
		}
	})
	t.Run("caller goes away while waiting", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		live := func(w http.ResponseWriter) {
			writeJSONBody(w, `{"metadata":{"uid":"live-uid"},"status":{"phase":"Running"}}`)
		}
		l, plan := takeoverLauncher(t, takeoverHandler(
			func(w http.ResponseWriter) { writeJSONBody(w, quorumForeignJobList("hive-live/live-uid")) },
			func(w http.ResponseWriter) { cancel(); ok(w) }, ok, live, emptyPods), time.Second)
		if err := l.takeOverQuorum(ctx, "hive", plan); !errors.Is(err, context.Canceled) {
			t.Fatalf("takeOverQuorum = %v, want the caller's own cancellation", err)
		}
	})
	t.Run("the plan's own job cannot be read", func(t *testing.T) {
		l, plan := takeoverLauncher(t, takeoverHandler(
			func(w http.ResponseWriter) { writeJSONBody(w, `{"items":[]}`) },
			internal, ok, ok, emptyPods), time.Second)
		if err := l.takeOverQuorum(context.Background(), "hive", plan); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
			t.Fatalf("takeOverQuorum = %v, want the plan job read's failure", err)
		}
	})
	t.Run("the pods of a removed job cannot be waited out", func(t *testing.T) {
		l, plan := takeoverLauncher(t, takeoverHandler(
			func(w http.ResponseWriter) { writeJSONBody(w, quorumForeignJobList(testSelfPod+"/self-uid-1")) },
			ok, ok, ok, internal), time.Second)
		err := l.takeOverQuorum(context.Background(), "hive", plan)
		if err == nil || !strings.Contains(err.Error(), "waiting for the pods of the quorum job") {
			t.Fatalf("takeOverQuorum = %v, want the pod wait's failure", err)
		}
	})
	t.Run("the pods of a just-deleted plan job cannot be waited out", func(t *testing.T) {
		l, plan := takeoverLauncher(t, takeoverHandler(
			func(w http.ResponseWriter) { writeJSONBody(w, `{"items":[]}`) },
			notFound, ok, ok, internal), time.Second)
		err := l.takeOverQuorum(context.Background(), "hive", plan)
		if err == nil || !strings.Contains(err.Error(), "waiting for the pods of the quorum job") {
			t.Fatalf("takeOverQuorum = %v, want the orphaned pod wait's failure", err)
		}
	})
}

// TestTakeOverQuorumRemovesAJobWhoseManagerDiedWhileWaiting: a live manager
// at listing whose pod is gone by the time the takeover deadline expires
// loses its Job to force, and the replacement start goes ahead.
func TestTakeOverQuorumRemovesAJobWhoseManagerDiedWhileWaiting(t *testing.T) {
	var mu sync.Mutex
	managerGets := 0
	live := func(w http.ResponseWriter) {
		mu.Lock()
		n := managerGets
		managerGets++
		mu.Unlock()
		if n == 0 {
			writeJSONBody(w, `{"metadata":{"uid":"live-uid"},"status":{"phase":"Running"}}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}
	deleted := false
	l, plan := takeoverLauncher(t, takeoverHandler(
		func(w http.ResponseWriter) { writeJSONBody(w, quorumForeignJobList("hive-live/live-uid")) },
		func(w http.ResponseWriter) { writeJSONBody(w, `{"status":{"active":1}}`) },
		func(w http.ResponseWriter) { deleted = true; writeJSONBody(w, `{"kind":"Status","status":"Success"}`) },
		live, func(w http.ResponseWriter) { writeJSONBody(w, `{"items":[]}`) }), 30*time.Millisecond)
	if err := l.takeOverQuorum(context.Background(), "hive", plan); err != nil {
		t.Fatalf("takeOverQuorum after the manager died: %v", err)
	}
	if !deleted {
		t.Error("the dead manager's job was not deleted after the takeover deadline")
	}
}

// TestWaitQuorumPodsGoneFailureArms: a pods list that cannot be read and
// one that cannot be decoded both fail the wait with the job named.
func TestWaitQuorumPodsGoneFailureArms(t *testing.T) {
	for name, podsList := range map[string]func(w http.ResponseWriter){
		"unreadable": func(w http.ResponseWriter) { w.WriteHeader(http.StatusInternalServerError) },
		"undecodable": func(w http.ResponseWriter) {
			writeJSONBody(w, `{"items":[`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(takeoverHandler(nil, nil, nil, nil, podsList))
			defer srv.Close()
			l := newLauncher(srv, Options{})
			err := l.waitQuorumPodsGone(context.Background(), "hive", "hive-quorum-x", 5*time.Millisecond)
			if err == nil || !strings.Contains(err.Error(), "waiting for the pods of the quorum job hive-quorum-x") {
				t.Fatalf("waitQuorumPodsGone = %v, want the wrapped failure naming the job", err)
			}
		})
	}
}

// TestStartDiagnosticsUnreadableAnswers: the diagnostics never fail — a pod
// list that cannot be read, one that cannot be decoded, no pod at all and
// events that cannot be decoded are all reported as such.
func TestStartDiagnosticsUnreadableAnswers(t *testing.T) {
	t.Run("pod list unreadable", func(t *testing.T) {
		api := newFakeAPI()
		api.failCode = http.StatusInternalServerError
		srv := httptest.NewServer(api.handler(t))
		defer srv.Close()
		d := newLauncher(srv, Options{}).startDiagnostics(context.Background(), "hive", "job")
		if d.readErr == "" || !strings.Contains(d.Summary(), "pod unreadable") {
			t.Fatalf("diagnostics = %+v, want the read failure reported", d)
		}
	})
	t.Run("pod list undecodable", func(t *testing.T) {
		api := newFakeAPI()
		api.podLists = []string{`{"items":[`}
		srv := httptest.NewServer(api.handler(t))
		defer srv.Close()
		d := newLauncher(srv, Options{}).startDiagnostics(context.Background(), "hive", "job")
		if d.readErr == "" || !strings.Contains(d.Summary(), "pod unreadable") {
			t.Fatalf("diagnostics = %+v, want the decode failure reported", d)
		}
	})
	t.Run("no pod found", func(t *testing.T) {
		api := newFakeAPI()
		api.noPod = true
		srv := httptest.NewServer(api.handler(t))
		defer srv.Close()
		d := newLauncher(srv, Options{}).startDiagnostics(context.Background(), "hive", "job")
		if d.readErr != "no pod found for the job" {
			t.Fatalf("readErr = %q, want the no-pod report", d.readErr)
		}
	})
	t.Run("events undecodable", func(t *testing.T) {
		api := newFakeAPI()
		api.eventLists = []string{`{"items":[`}
		srv := httptest.NewServer(api.handler(t))
		defer srv.Close()
		d := newLauncher(srv, Options{}).startDiagnostics(context.Background(), "hive", "job")
		if d.readErr != "" || d.eventsErr == "" || !strings.Contains(d.Summary(), "events=unreadable") {
			t.Fatalf("diagnostics = %+v, want the events decode failure reported", d)
		}
	})
}

// TestPodEventImageDegenerateMessages: an event message with no quoted
// image, or one quote only, names no image rather than a fragment of the
// message.
func TestPodEventImageDegenerateMessages(t *testing.T) {
	for _, tc := range []struct {
		msg  string
		want string
	}{
		{`Pulling image "ghcr.io/hivecommons/hive:stable"`, "ghcr.io/hivecommons/hive:stable"},
		{"no quoted image at all", ""},
		{`only one " quote`, ""},
	} {
		if got := (podEvent{Message: tc.msg}).image(); got != tc.want {
			t.Errorf("image(%q) = %q, want %q", tc.msg, got, tc.want)
		}
	}
}
