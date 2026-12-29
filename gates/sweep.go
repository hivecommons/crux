package gates

import (
	"errors"
	"time"
)

// SweepStats is what one Sweep left waiting.
type SweepStats struct {
	// Waiting counts the pending records that are not resolved, including
	// any this pass could not read or expire.
	Waiting int
	// OldestWait is how long the oldest readable waiting gate has waited;
	// zero when none waits.
	OldestWait time.Duration
}

// Sweep expires every waiting gate whose timeout has passed and tells the
// observer about each, so a gate nobody Waits on, Gets or Lists still
// resolves. It reads only the pending gates, not the resolved ones kept
// forever. A record that cannot be read or expired is reported in the error
// and does not stop the others; the stats are zero when the pending
// directory cannot be listed.
func (s *Service) Sweep() (SweepStats, error) {
	s.mu.Lock()
	ids, err := s.st.pendingIDs()
	if err != nil {
		s.mu.Unlock()
		return SweepStats{}, err
	}
	var stats SweepStats
	var changes []change
	var errs []error
	now := s.now()
	for _, id := range ids {
		// loadLocked prefers a resolved copy, so a stale pending one left by
		// an interrupted resolution is never expired over a recorded answer.
		rec, c, err := s.loadLocked(id)
		changes = append(changes, c...)
		if err != nil {
			errs = append(errs, err)
			stats.Waiting++
			continue
		}
		if rec.Waiting() {
			stats.Waiting++
			stats.OldestWait = max(stats.OldestWait, now.Sub(rec.OpenedAt))
		}
	}
	s.mu.Unlock()
	s.emit(changes)
	return stats, errors.Join(errs...)
}
