package serve

import (
	"errors"

	"github.com/hivecommons/crux"
	"github.com/hivecommons/crux/api"
)

// auditTee publishes each audit record on the event stream and forwards it to
// Server.AuditSink.
type auditTee struct{ s *Server }

var _ crux.ErrorAuditSink = auditTee{}

// Record is for emitters that call the sink directly (the server's own
// routes, a Host that predates crux.EmitAudit).
func (t auditTee) Record(actor, action, agentName string, fields map[string]any) {
	crux.EmitAudit(t.s.Logger, t, actor, action, agentName, fields)
}

// RecordErr passes the durable sink's failure back to the emitter, which
// counts and logs it; doing either here would count a record twice.
func (t auditTee) RecordErr(actor, action, agentName string, fields map[string]any) error {
	t.s.publishData(api.EventAudit, agentName, api.Audit{Actor: actor, Action: action, Fields: fields})
	switch sink := t.s.AuditSink.(type) {
	case nil:
		return crux.ErrNoAuditSink
	case crux.ErrorAuditSink:
		err := sink.RecordErr(actor, action, agentName, fields)
		switch {
		case err == nil:
			t.s.auditFailures.Store(0)
		case !errors.Is(err, crux.ErrNoAuditSink):
			t.s.auditFailures.Add(1)
		}
		return err
	default:
		sink.Record(actor, action, agentName, fields)
		return nil
	}
}

// auditHealth is Health's view of the durable sink: nil unless the sink can
// report failures, since silence from any other sink says nothing about it.
func (s *Server) auditHealth() *api.AuditHealth {
	if _, ok := s.AuditSink.(crux.ErrorAuditSink); !ok {
		return nil
	}
	n := s.auditFailures.Load()
	return &api.AuditHealth{Failing: n > 0, ConsecutiveFailures: n}
}
