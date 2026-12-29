package serve

import (
	"errors"
	"net/http"
	"testing"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/api"
)

type errSink struct {
	recSink
	err error
}

func (e *errSink) RecordErr(string, string, string, map[string]any) error { return e.err }

// A failing durable sink reaches the emitter and Health, without failing the
// endpoint (crux#481).
func TestAuditSinkFailureReachesEmitterAndHealth(t *testing.T) {
	t.Setenv("PATH", fakeTmuxDir(t))
	fs := newFamServer(t)
	health := func() api.Health {
		var h api.Health
		fs.expect(http.MethodGet, api.PathHealth, nil, http.StatusOK, &h)
		return h
	}
	tee := auditTee{fs.srv}

	if err := tee.RecordErr("system", "a", "x", nil); !errors.Is(err, crux.ErrNoAuditSink) {
		t.Fatalf("no sink: err = %v", err)
	}
	fs.srv.AuditSink = &recSink{}
	if h := health(); h.Audit != nil {
		t.Fatalf("a sink that cannot report failures is on health: %+v", h.Audit)
	}

	sink := &errSink{err: errors.New("disk full")}
	fs.srv.AuditSink = sink
	if err := tee.RecordErr("system", "a", "x", nil); !errors.Is(err, sink.err) {
		t.Fatalf("err = %v, want the sink's", err)
	}
	tee.Record("system", "a", "x", nil)
	if h := health(); h.Audit == nil || !h.Audit.Failing || h.Audit.ConsecutiveFailures != 2 {
		t.Fatalf("failing sink: audit = %+v", h.Audit)
	}

	sink.err = nil
	tee.Record("system", "a", "x", nil)
	if h := health(); h.Audit == nil || h.Audit.Failing || h.Audit.ConsecutiveFailures != 0 {
		t.Fatalf("recovered sink: audit = %+v", h.Audit)
	}
	if sink.records != 0 {
		t.Fatalf("Record called %d times on a sink that implements RecordErr", sink.records)
	}
}
