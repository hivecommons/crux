package agent

import (
	"context"
	"time"
)

// The launch goroutines an agent's teardown must drain before it can be
// considered gone: pollTmuxOutputForAgent, watchForTrustPromptForAgent,
// deliverStartupKick and dismissInferencePrompts (see cleanupAgent in the
// test suite). Each reads process env (exec.Command / exec.LookPath) on its
// poll ticks, so one leaked past a test races that test's t.Setenv restore.
// They are registered with the agent's launch WaitGroup at every spawn site
// so teardown can WAIT for their return instead of sleeping past a poll
// interval and hoping (#557).

// trackLaunchGoroutine runs fn in a goroutine registered with the agent's
// launch WaitGroup, so waitLaunchDrain can observe its return. Every spawn of
// a launch goroutine goes through here; a bare `go m.…(agent, …)` that is
// not wrapped is invisible to the drain and will hang teardown on its
// timeout instead of its return.
func (a *AgentProcess) trackLaunchGoroutine(fn func()) {
	a.launchWG.Add(1)
	go func() {
		defer a.launchWG.Done()
		fn()
	}()
}

// waitLaunchDrain blocks until every launch goroutine registered with the
// agent has returned, or until timeout, whichever comes first. It reports
// whether the drain completed: false means a launch goroutine was still
// running at the deadline (a leak — the caller should say so rather than
// wait longer). Nothing in the manager calls this on the hot path; it exists
// for teardown, which is why Add can never race a Wait at zero.
func (a *AgentProcess) waitLaunchDrain(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		a.launchWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// launchAborted reports whether the launch context handed to a launch
// goroutine has been cancelled — the per-launch context Stop, relaunch and
// teardown cancel when they retire a launch generation. Polled as the abort
// predicate of the readiness waits so a cancelled goroutine unwinds at its
// next tick instead of running out its timeout.
func launchAborted(ctx context.Context) func() bool {
	return func() bool {
		select {
		case <-ctx.Done():
			return true
		default:
			return false
		}
	}
}
