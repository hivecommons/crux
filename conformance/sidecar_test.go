package conformance_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hivecommons/crux/api/client"
	"github.com/hivecommons/crux/conformance"
	"github.com/hivecommons/crux/serve"
)

const sidecarToken = "conformance-sidecar-token"

// sidecarTarget is the sidecar arm of the baseline (G3 in
// docs/sidecar-graduation.md): the same runtime, fixtures and declarations
// as cruxTarget, but served by a real serve.Server over HTTP and probed
// through client.Runtime, which is what runtime.New returns under
// CRUX_MODE=sidecar.
func sidecarTarget(t *testing.T) conformance.Target {
	t.Helper()
	target := cruxTarget(t)
	srv := serve.New(target.Runtime)
	srv.Token = sidecarToken
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	rt, err := client.New(ts.URL, sidecarToken)
	if err != nil {
		t.Fatal(err)
	}
	target.Backend = "crux-api"
	target.Runtime = rt
	return target
}

// TestCruxSidecarParity runs the suite on both arms and requires the sidecar
// to match the in-process baseline row for row: the same verdict for every
// requirement, every priority requirement passing, and every probe the
// baseline passes on probe evidence passing on probe evidence over the wire
// too (a probe that silently skipped would fall back to the declaration and
// hide a wire gap).
func TestCruxSidecarParity(t *testing.T) {
	ctx := context.Background()
	base := conformance.Run(ctx, cruxTarget(t))
	side := conformance.Run(ctx, sidecarTarget(t))

	var table strings.Builder
	if err := side.WriteMarkdown(&table); err != nil {
		t.Fatal(err)
	}
	t.Log("\n" + table.String())

	if len(side.Results) != len(base.Results) {
		t.Fatalf("sidecar report has %d rows, baseline %d", len(side.Results), len(base.Results))
	}
	for i, b := range base.Results {
		s := side.Results[i]
		id := b.Requirement.ID
		if s.Requirement.ID != id {
			t.Fatalf("row %d: sidecar %s, baseline %s", i, s.Requirement.ID, id)
		}
		if s.Status != b.Status {
			t.Errorf("%s: sidecar %s (%s), in-process %s (%s)", id, s.Status, s.Evidence, b.Status, b.Evidence)
		}
		if strings.HasPrefix(b.Evidence, "probe: ") && !strings.HasPrefix(s.Evidence, "probe: ") {
			t.Errorf("%s: probed in-process but not over the API: %q", id, s.Evidence)
		}
		if b.Requirement.Priority && s.Status != conformance.StatusPass {
			t.Errorf("%s: priority requirement %s on the sidecar: %s", id, s.Status, s.Evidence)
		}
	}
}
