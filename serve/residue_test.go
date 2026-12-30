package serve

// Function-coverage residue tests (crux#595): the own-suite arms the
// function-coverage gate's first scored run left below the floor in this
// package — the stream-only condition reporter, the gate wait's service,
// visibility and caller-gone arms, the lane group inspect's refusal, the
// status recorder's Unwrap, the run cmdlog's unreadable log and Listen's
// bind failures.

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux/api"
	"github.com/hivecommons/crux/cmdlog"
	"github.com/hivecommons/crux/config"
	"github.com/hivecommons/crux/cruxtest"
	"github.com/hivecommons/crux/runs"
	"github.com/hivecommons/crux/runstate"
	"github.com/hivecommons/crux/sandbox"
)

// TestStreamConditionsReportOnlyToTheEventStream: StreamConditions is the
// reporter for a condition that must not travel the forwarding path — its
// reports reach the event stream but never ConditionReporter.
func TestStreamConditionsReportOnlyToTheEventStream(t *testing.T) {
	srv := New(cruxtest.NewRecorder())
	sink := &recSink{}
	srv.ConditionReporter = sink
	ch := srv.subscribe()
	srv.StreamConditions().Observe("hive_callback_unavailable", "endpoint", "down", "d")
	srv.StreamConditions().Clear("hive_callback_unavailable", "endpoint")
	for i, want := range []string{api.ConditionObserve, api.ConditionClear} {
		var ce api.ConditionEvent
		select {
		case ev := <-ch:
			if ev.Type != api.EventCondition || json.Unmarshal(ev.Data, &ce) != nil || ce.Action != want || ce.Class != "hive_callback_unavailable" || ce.Key != "endpoint" {
				t.Fatalf("event %d: %+v (%s)", i, ev, ev.Data)
			}
		case <-time.After(time.Second):
			t.Fatalf("event %d not published", i)
		}
	}
	if sink.observed != 0 || sink.cleared != 0 {
		t.Fatalf("the stream-only reporter reached the forwarding path: %+v", sink)
	}
}

// TestGateWaitWithoutAService: a server with no gate service answers the
// wait route with 501, like every other gate route.
func TestGateWaitWithoutAService(t *testing.T) {
	srv := New(newFakeRuntime())
	srv.Token = "t"
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	req, _ := http.NewRequest(http.MethodGet, ts.URL+api.GateWaitPath("gate_x"), nil)
	req.Header.Set("Authorization", "Bearer t")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("wait without a gate service = %d, want %d", resp.StatusCode, http.StatusNotImplemented)
	}
}

// TestGateWaitRefusesAnotherPrincipalsGate: the wait enforces the same
// visibility as the record itself — a foreign project's gate is a 403, not
// a block.
func TestGateWaitRefusesAnotherPrincipalsGate(t *testing.T) {
	f := newGateFixture(t)
	var g api.Gate
	if code, e := f.call("atlas", http.MethodPost, api.PathGates, api.GateRequest{Subject: "wait for me"}, &g); code != http.StatusCreated {
		t.Fatalf("open: %d %+v", code, e)
	}
	if code, e := f.call("beacon", http.MethodGet, api.GateWaitPath(g.ID)+"?timeout=1s", nil, nil); code != http.StatusForbidden || e.Code != api.CodeForbidden {
		t.Fatalf("beacon wait: %d %+v, want a 403", code, e)
	}
}

// TestGateWaitReturnsNothingWhenTheCallerGoesAway: a caller that gives up
// mid-wait gets no answer at all — there is nobody to write one to.
func TestGateWaitReturnsNothingWhenTheCallerGoesAway(t *testing.T) {
	f := newGateFixture(t)
	var g api.Gate
	if code, e := f.call("atlas", http.MethodPost, api.PathGates, api.GateRequest{Subject: "still waiting"}, &g); code != http.StatusCreated {
		t.Fatalf("open: %d %+v", code, e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, api.GateWaitPath(g.ID)+"?timeout=30s", nil)
	req = req.WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+f.tokens["atlas"])
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		f.h.ServeHTTP(rec, req)
		close(done)
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the wait did not return after the caller went away")
	}
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("answer = %d %q, want an empty 200 with no body written", rec.Code, rec.Body.String())
	}
}

// TestStatusRecorderUnwrapsToTheWriterItWraps: middleware that needs the
// wrapped writer (http.ResponseController, for example) must reach it
// through Unwrap.
func TestStatusRecorderUnwrapsToTheWriterItWraps(t *testing.T) {
	inner := httptest.NewRecorder()
	rec := &statusRecorder{ResponseWriter: inner}
	var want http.ResponseWriter = inner
	if got := rec.Unwrap(); got != want {
		t.Fatalf("Unwrap = %v, want the wrapped writer", got)
	}
}

// TestListenRefusesAStalePathAndABusyPort: the unix bind fails when the
// advertised path cannot be renamed onto (a directory stands there), and
// the TCP bind fails when its port is already taken; both report the
// listener they could not make.
func TestListenRefusesAStalePathAndABusyPort(t *testing.T) {
	dir, err := os.MkdirTemp("", "listen-residue-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// The advertised path is an existing directory, so the rename into
	// place cannot land.
	cfg := config.ServeConfig{Socket: filepath.Join(dir, "crux.sock")}
	if err := os.Mkdir(cfg.Socket, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(cfg); err == nil || !strings.Contains(err.Error(), "socket") {
		t.Fatalf("Listen onto a directory = %v, want a rename failure naming the socket", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	cfg = config.ServeConfig{Socket: filepath.Join(dir, "s.sock"), Listen: ln.Addr().String(), Token: "t"}
	if _, err := Listen(cfg); err == nil || !strings.Contains(err.Error(), "listen ") {
		t.Fatalf("Listen onto a busy port = %v, want a listen failure naming it", err)
	}
}

// TestLaneGroupInspectRefusesAForeignGroup: the group inspect enforces the
// group's own work list — a project the group does not name is a 403.
func TestLaneGroupInspectRefusesAForeignGroup(t *testing.T) {
	_, clients, _ := laneAPIFixture(t)
	_, err := clients["atlas"].InspectLaneGroup(context.Background(), "exchange", "beacon-only")
	requireLaneStatus(t, err, http.StatusForbidden)
}

// newCmdlogRunsServer is newRunsServer with the store directory kept, so a
// test can reach the run's command log on disk.
func newCmdlogRunsServer(t *testing.T) (*famServer, string, string) {
	t.Helper()
	f := newFamServer(t)
	storeDir := t.TempDir()
	store, err := runstate.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	ws := filepath.Join(root, "proj")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	backend := &runs.Backend{Name: "fake", Launcher: runsLauncher(func(_ context.Context, _ sandbox.LaunchSpec) (sandbox.Result, error) {
		return sandbox.Result{Stdout: "ran", ExitCode: 0}, nil
	}), Capabilities: runs.Capabilities{NetworkNone: true}}
	f.srv.Runs = runs.New(store, backend, runs.Config{Image: "img", WorkspaceRoots: []string{root}})
	f.srv.Runs.CmdLog = cmdlog.FileOpener(cmdlog.Policy{})
	return f, ws, storeDir
}

// TestRunsCmdlogReportsAnUnreadableLog: a command log that cannot be read
// is the server's own failure — a corrupt line answers 500 with the
// runtime code, and so does a log the file system refuses.
func TestRunsCmdlogReportsAnUnreadableLog(t *testing.T) {
	f, ws, storeDir := newCmdlogRunsServer(t)
	var run api.ContainedRun
	f.expect(http.MethodPost, api.PathRuns, api.ContainedRunRequest{WorkspacePath: ws, Command: []string{"x"}}, http.StatusOK, &run)
	logPath := filepath.Join(runstate.Dir(storeDir), run.ID, cmdlog.FileName)

	t.Run("corrupt line", func(t *testing.T) {
		if err := os.WriteFile(logPath, []byte("not json\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var e api.Error
		f.expect(http.MethodGet, api.RunCmdlogPath(run.ID), nil, http.StatusInternalServerError, &e)
		if e.Code != api.CodeRuntime || !strings.Contains(e.Error, "corrupt") {
			t.Fatalf("error = %+v, want the runtime code naming the corrupt line", e)
		}
	})
	t.Run("unreadable file", func(t *testing.T) {
		if err := os.Remove(logPath); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(logPath, 0o755); err != nil {
			t.Fatal(err)
		}
		var e api.Error
		f.expect(http.MethodGet, api.RunCmdlogPath(run.ID), nil, http.StatusInternalServerError, &e)
		if e.Code != api.CodeRuntime || strings.Contains(e.Error, "corrupt") {
			t.Fatalf("error = %+v, want the runtime code without a corrupt claim", e)
		}
	})
}
