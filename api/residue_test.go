package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The command-log and steps families (crux#114 S4/S6) are wired like the
// runs family: the path builders shape the route and its paging query, the
// client sends the method the route names and decodes the record, and a
// non-2xx answer is a *StatusError carrying the server's code. The client
// methods and builders are used by the crux CLI and hosts, so their own
// package's suite exercises them directly (crux#595).

func TestCmdlogPathsAndQuery(t *testing.T) {
	if RunCmdlogPath("run_a") != "/v1/runs/run_a/cmdlog" {
		t.Fatalf("RunCmdlogPath = %s", RunCmdlogPath("run_a"))
	}
	for _, tc := range []struct {
		since int64
		limit int
		want  string
	}{
		{0, 0, "/v1/runs/run_a/cmdlog"},
		{-1, -3, "/v1/runs/run_a/cmdlog"},
		{5, 0, "/v1/runs/run_a/cmdlog?since_seq=5"},
		{0, 9, "/v1/runs/run_a/cmdlog?limit=9"},
		{5, 9, "/v1/runs/run_a/cmdlog?limit=9&since_seq=5"},
	} {
		if got := RunCmdlogQuery("run_a", tc.since, tc.limit); got != tc.want {
			t.Fatalf("RunCmdlogQuery(%d, %d) = %q want %q", tc.since, tc.limit, got, tc.want)
		}
	}
}

func TestStepPaths(t *testing.T) {
	if RunStepsPath("run_a") != "/v1/runs/run_a/steps" {
		t.Fatalf("RunStepsPath = %s", RunStepsPath("run_a"))
	}
	if RunStepPath("run_a", 3) != "/v1/runs/run_a/steps/3" {
		t.Fatalf("RunStepPath = %s", RunStepPath("run_a", 3))
	}
}

func TestCmdlogAndStepsClientRoutesAndDecodes(t *testing.T) {
	var seen []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+PathRuns+"/{id}/cmdlog", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		_ = json.NewEncoder(w).Encode(CommandPage{
			Run:      r.PathValue("id"),
			Commands: []CommandRecord{{Seq: 4, Command: []string{"make", "test"}, Status: CommandCompleted}, {Seq: 5, Command: []string{"true"}, Status: CommandUnfinished}},
			NextSeq:  5,
			More:     true,
		})
	})
	mux.HandleFunc("POST "+PathRuns+"/{id}/steps", func(w http.ResponseWriter, r *http.Request) {
		var req StepRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		seen = append(seen, r.Method+" "+r.URL.RequestURI()+" "+req.Backend)
		if r.PathValue("id") == "run_busy" {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(Error{Error: "run run_busy already runs a step", Code: CodeStepBusy})
			return
		}
		_ = json.NewEncoder(w).Encode(Step{Run: r.PathValue("id"), N: 1, Status: StepSucceeded, Backend: req.Backend, Attempts: 1})
	})
	mux.HandleFunc("GET "+PathRuns+"/{id}/steps", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		_ = json.NewEncoder(w).Encode(StepList{Run: r.PathValue("id"), Steps: []Step{{N: 1, Status: StepSucceeded}, {N: 2, Status: StepSchemaMismatch, Violations: []SchemaViolation{{Path: "$", Message: "missing answer"}}}}})
	})
	mux.HandleFunc("GET "+PathRuns+"/{id}/steps/{n}", func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		_ = json.NewEncoder(w).Encode(Step{Run: r.PathValue("id"), N: 2, Status: StepSchemaMismatch})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := NewClient(srv.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	page, err := c.RunCmdlog(ctx, "run_1", 3, 2)
	if err != nil || page.Run != "run_1" || page.NextSeq != 5 || !page.More || len(page.Commands) != 2 || page.Commands[0].Seq != 4 || page.Commands[1].Status != CommandUnfinished {
		t.Fatalf("RunCmdlog = %+v, %v", page, err)
	}
	step, err := c.RunStep(ctx, "run_1", StepRequest{Backend: StepBackendProcess, OutputSchema: json.RawMessage(`{}`)})
	if err != nil || step.Run != "run_1" || step.N != 1 || step.Status != StepSucceeded || step.Backend != StepBackendProcess || step.Attempts != 1 {
		t.Fatalf("RunStep = %+v, %v", step, err)
	}
	var se *StatusError
	if _, err := c.RunStep(ctx, "run_busy", StepRequest{}); !errors.As(err, &se) || se.Status != http.StatusConflict || se.Body.Code != CodeStepBusy {
		t.Fatalf("busy step error = %v", err)
	}
	list, err := c.ListSteps(ctx, "run_1")
	if err != nil || len(list.Steps) != 2 || list.Steps[1].Status != StepSchemaMismatch || len(list.Steps[1].Violations) != 1 {
		t.Fatalf("ListSteps = %+v, %v", list, err)
	}
	one, err := c.GetStep(ctx, "run_1", 2)
	if err != nil || one.N != 2 || one.Status != StepSchemaMismatch {
		t.Fatalf("GetStep = %+v, %v", one, err)
	}
	want := []string{
		"GET /v1/runs/run_1/cmdlog?limit=2&since_seq=3",
		"POST /v1/runs/run_1/steps process",
		"POST /v1/runs/run_busy/steps ",
		"GET /v1/runs/run_1/steps",
		"GET /v1/runs/run_1/steps/2",
	}
	if strings.Join(seen, "|") != strings.Join(want, "|") {
		t.Fatalf("requests = %q", seen)
	}
}
