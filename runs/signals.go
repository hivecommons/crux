package runs

import (
	"encoding/json"
	"errors"
	"io/fs"
	"syscall"

	"github.com/hivecommons/crux/api"
	"github.com/hivecommons/crux/signals"
)

// signal appends a runner signal to run id. A failure never stops the run,
// because signals only report on it, but it is logged and counted: a
// follower reading the saved record would otherwise wait on a signal that
// was never written (hivecommons/crux#493).
func (s *Service) signal(id, kind, message string, data json.RawMessage) {
	if s.Signals == nil {
		return
	}
	_, err := s.Signals.Append(id, s.Store.Path(id), signals.Signal{Kind: kind, Source: api.SignalSourceRunner, Message: message, Data: data})
	// ErrClosed means the log already ends with done (a reconcile after a
	// run whose record was not written back), so no follower is left waiting.
	if err != nil && !errors.Is(err, signals.ErrClosed) {
		s.signalDropped(id, kind, err)
	}
}

// signalDone appends the run's done signal: its terminal status, the exit
// code when one was read and whether it timed out, with the reason as the
// message.
func (s *Service) signalDone(id string, d api.SignalDoneData, reason string) {
	raw, err := json.Marshal(d)
	if err != nil {
		s.signalDropped(id, api.SignalDone, err)
		return
	}
	s.signal(id, api.SignalDone, reason, raw)
}

// signalDropped reports a runner signal that was not written. Only the
// error's class is logged: a corrupt-line error can quote the log's content.
func (s *Service) signalDropped(id, kind string, err error) {
	globalRunMetrics().signalFailed(kind)
	s.logger().Warn("crux runs: turn signal not recorded", "run", id, "kind", kind, "error_class", signalErrorClass(err))
}

// signalErrorClass names why an append failed. "corrupt" is permanent: the
// log no longer parses, so a process that has to resume it from disk can
// append nothing more to that run.
func signalErrorClass(err error) string {
	switch {
	case errors.Is(err, signals.ErrCorrupt):
		return "corrupt"
	case errors.Is(err, fs.ErrPermission):
		return "permission"
	case errors.Is(err, syscall.ENOSPC):
		return "no_space"
	}
	return "other"
}

// stateWriteDropped reports a run record write that failed. Writes stay
// fail-open (a status write must not kill the step) but are no longer
// silent: a stale saved status makes Restart refuse with ErrLive
// (hivecommons/crux#522). status is a runstate status or "restarted_by".
func (s *Service) stateWriteDropped(id, status string, err error) {
	class := signalErrorClass(err)
	globalRunMetrics().stateWriteFailed(status, class)
	s.logger().Warn("crux runs: run state not saved", "run", id, "status", status, "error_class", class)
}
