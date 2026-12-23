package serve

import (
	"time"

	crux "github.com/hivecommons/crux"
	"github.com/hivecommons/crux/api"
)

// backgroundLoops reports loop liveness from the runtime when it reports
// heartbeats, so a loop wedged mid-tick reads as stale on /health rather
// than staying a name on the boot-time Background list (#260).
func (s *Server) backgroundLoops(now time.Time) []api.BackgroundLoop {
	rep, ok := s.Runtime.(crux.BackgroundLoopReporter)
	if !ok {
		return nil
	}
	return loopLiveness(rep.BackgroundLoopStatuses(), now)
}
