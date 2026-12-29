package serve

import (
	"time"

	crux "github.com/hivecommons/crux"
	"github.com/hivecommons/crux/api"
)

// backgroundLoops reports loop liveness from the runtime when it reports
// heartbeats, so a loop wedged mid-tick reads as stale on /health rather
// than staying a name on the boot-time Background list (#260), and from the
// server's own gate expiry sweep while it runs (#473).
func (s *Server) backgroundLoops(now time.Time) []api.BackgroundLoop {
	var statuses []crux.BackgroundLoopStatus
	if rep, ok := s.Runtime.(crux.BackgroundLoopReporter); ok {
		statuses = rep.BackgroundLoopStatuses()
	}
	if sweep, ok := s.gateSweepStatus(); ok {
		statuses = append(statuses, sweep)
	}
	return loopLiveness(statuses, now)
}
