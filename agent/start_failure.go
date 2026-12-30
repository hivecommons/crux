package agent

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hivecommons/crux"

	"github.com/hivecommons/crux/claude"
	"github.com/hivecommons/crux/config"
)

// StartFailureClass and its values are defined in pkg/crux as part of
// the Crux runtime surface (hivecommons/hive#13536); aliased here.
type StartFailureClass = crux.StartFailureClass

const (
	StartFailureLoginRequired      = crux.StartFailureLoginRequired
	StartFailureCredentialRejected = crux.StartFailureCredentialRejected
	StartFailureCredentialMissing  = crux.StartFailureCredentialMissing
	StartFailureBackendMismatch    = crux.StartFailureBackendMismatch
	StartFailureBinaryMissing      = crux.StartFailureBinaryMissing
	StartFailureEndpointMissing    = crux.StartFailureEndpointMissing
	StartFailureNoOutput           = crux.StartFailureNoOutput
)

// startFailureBlockThresholdDefault is how many CONSECUTIVE failures of the
// same class mark an agent blocked, unless StartFailureBlockThresholdEnv
// overrides it.
//
// Three, not one: a single failed start is routinely transient — a cold pod
// whose CLI lost a race with its own config write, a token refreshed a second
// late — and blocking on the first would turn recoverable noise into an agent
// an operator has to un-wedge by hand. Three identical outcomes in a row is no
// longer bad luck. Backoff is applied from the FIRST failure regardless, so the
// two retries before the block are already paced, not a free burst.
const startFailureBlockThresholdDefault = 3

// StartFailureBlockThresholdEnv overrides startFailureBlockThresholdDefault.
const StartFailureBlockThresholdEnv = "HIVE_START_FAILURE_BLOCK_THRESHOLD"

// StartFailureBackoffLadderEnv overrides startFailureBackoffLadderDefault with
// a comma-separated list of positive Go durations, for example "30s,2m,10m".
const StartFailureBackoffLadderEnv = "HIVE_START_FAILURE_BACKOFF_LADDER"

// startFailureBackoffLadder is the delay before the next relaunch attempt,
// indexed by consecutive-failure count. It is capped rather than unbounded: a
// blocked agent must still re-probe occasionally, because the conditions here
// are exactly the ones a human fixes out of band (a login completed, a key
// pasted into Settings) with nothing to notify the hive that they did.
//
// The cap is 30 minutes for that reason and not longer. An operator who has
// just fixed a credential should not have to wait an hour to see it take, and
// the explicit relaunch paths (RelaunchBobAgentsAwaitingKey on a key save, the
// dashboard restart button) clear the backoff outright — the ladder governs the
// AUTOMATIC loop, never a human's deliberate retry.
var startFailureBackoffLadderDefault = []time.Duration{
	1 * time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	30 * time.Minute,
}

// parseStartFailureBlockThreshold resolves the block threshold from an
// explicit HIVE_START_FAILURE_BLOCK_THRESHOLD value. Empty keeps the default;
// anything else that is not a positive integer is an error naming the
// variable, the rejected value and the accepted shape (#555) — the contract
// CRUX_CHECKOUT_MAX_BYTES already holds, so a typo cannot silently arm the
// default while the operator believes the override took effect.
func parseStartFailureBlockThreshold(v string) (int, error) {
	if v = strings.TrimSpace(v); v == "" {
		return startFailureBlockThresholdDefault, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer, got %q", StartFailureBlockThresholdEnv, v)
	}
	return n, nil
}

// parseStartFailureBackoffLadder resolves the backoff ladder from an explicit
// HIVE_START_FAILURE_BACKOFF_LADDER value. Empty keeps the default ladder; a
// value in which any comma-separated entry is not a positive Go duration is
// an error naming the variable, the rejected value and the accepted shape
// (#555). The returned ladder is never empty: a non-empty value with at least
// one valid entry yields at least one rung.
func parseStartFailureBackoffLadder(v string) ([]time.Duration, error) {
	if v = strings.TrimSpace(v); v == "" {
		return startFailureBackoffLadderDefault, nil
	}
	parts := strings.Split(v, ",")
	ladder := make([]time.Duration, 0, len(parts))
	for _, part := range parts {
		d, err := time.ParseDuration(strings.TrimSpace(part))
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("%s must be comma-separated positive Go durations, for example %q, got %q",
				StartFailureBackoffLadderEnv, "30s,2m,10m", v)
		}
		ladder = append(ladder, d)
	}
	return ladder, nil
}

// resolveStartFailureBlockThreshold reads StartFailureBlockThresholdEnv. An
// invalid value falls back to the default — loudly: the first sight of a given
// bad value WARNs through the manager's logger, so the operator who mistyped
// it finds the rejection in the log instead of a silent default (#555).
func (m *Manager) resolveStartFailureBlockThreshold() int {
	n, err := parseStartFailureBlockThreshold(os.Getenv(StartFailureBlockThresholdEnv))
	if err != nil {
		m.warnInvalidStartFailureTuning(err)
		return startFailureBlockThresholdDefault
	}
	return n
}

// resolveStartFailureBackoffLadder reads StartFailureBackoffLadderEnv with the
// same contract as resolveStartFailureBlockThreshold.
func (m *Manager) resolveStartFailureBackoffLadder() []time.Duration {
	ladder, err := parseStartFailureBackoffLadder(os.Getenv(StartFailureBackoffLadderEnv))
	if err != nil {
		m.warnInvalidStartFailureTuning(err)
		return startFailureBackoffLadderDefault
	}
	return ladder
}

// warnInvalidStartFailureTuning emits the WARN for a rejected tuning value,
// once per distinct message: the resolve helpers run on every recorded
// failure, and an identical WARN repeating there is exactly what the
// repeated-error selfreport trips on (see git_identity_warn_dedupe.go for the
// same reasoning). A nil logger (tests, an embedder that passed none) stays
// silent rather than panic. Callers pass a non-nil err.
func (m *Manager) warnInvalidStartFailureTuning(err error) {
	if m.logger == nil {
		return
	}
	if !m.startFailureTuningWarned.shouldWarn(err.Error()) {
		return
	}
	m.logger.Warn("ignoring invalid start-failure tuning value; using the default", "error", err.Error())
}

// tuningValueWarned remembers which invalid tuning values have already WARNed,
// per resolver family (the start-failure pair here, the shared-Claude-refresh
// trio in claude_shared_refresh.go — each keeps its own instance). Own mutex,
// NEVER m.mu: the resolve helpers run with m.mu held inside
// markStartFailureLocked, and the state must stay reachable without taking
// it. Zero value ready.
type tuningValueWarned struct {
	mu   sync.Mutex
	seen map[string]bool
}

// shouldWarn reports whether msg is new: true on first sight, false after.
func (s *tuningValueWarned) shouldWarn(msg string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen[msg] {
		return false
	}
	if s.seen == nil {
		s.seen = make(map[string]bool)
	}
	s.seen[msg] = true
	return true
}

// startFailureBackoffDelay returns the ladder delay for the n-th consecutive
// failure (1-based), saturating at the last rung. ladder must be non-empty
// (parseStartFailureBackoffLadder and the default both guarantee that).
func startFailureBackoffDelay(ladder []time.Duration, attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > len(ladder) {
		attempt = len(ladder)
	}
	return ladder[attempt-1]
}

// startFailureReason renders the operator-facing sentence for a class, scoped
// to the backend it happened to, in the shape #5921 asked for:
// "copilot: not logged in", "bob: API key rejected (401)".
//
// detail carries the specific evidence when there is any (the rejected status,
// the missing binary's error). It is appended rather than substituted so the
// class wording stays stable and greppable across hives.
func startFailureReason(backend string, class StartFailureClass, detail string) string {
	backend = strings.TrimSpace(backend)
	if backend == "" {
		backend = "agent"
	}
	detail = strings.TrimSpace(detail)

	var base string
	switch class {
	case StartFailureLoginRequired:
		base = backend + ": not logged in"
	case StartFailureCredentialRejected:
		if backend == bobBackend {
			base = "bob API key invalid or expired — refresh " + config.DefaultBobAPIKeyEnv
		} else {
			base = backend + ": API key rejected"
		}
	case StartFailureCredentialMissing:
		base = backend + ": no API key configured"
	case StartFailureBackendMismatch:
		// Deliberately NOT backend-scoped: the whole point of this class is that
		// the configured backend is not the thing that launched, so naming one
		// of the two would assert the confusion the message exists to report.
		base = "backend/launch_cmd mismatch"
	case StartFailureBinaryMissing:
		base = backend + ": CLI binary not found"
	case StartFailureEndpointMissing:
		base = backend + ": no inference endpoint configured"
	case StartFailureNoOutput:
		base = backend + ": no CLI prompt after launch"
	default:
		base = backend + ": failed to start"
	}
	if detail == "" {
		return base
	}
	return base + " (" + detail + ")"
}

// launchCmdBackend reports which known CLI a launch_cmd actually runs, or ""
// when the command names none we recognise.
//
// Only a POSITIVE identification counts. An unrecognised wrapper, an empty
// command, or a script we cannot see through all return "" — read by callers as
// "no opinion", never as a mismatch. Guessing wrong here would manufacture a
// backend-mismatch block on a working agent, which is strictly worse than the
// missing diagnosis this exists to provide.
//
// Two forms are understood, matching how launch_cmd is written in practice
// (src/deploy/*.yaml, src/docs/agent-configuration.md):
//
//	"/usr/bin/copilot --allow-all --model ..."      → the binary itself
//	"agent-launch.sh --backend copilot --model ..." → the wrapper's flag
//
// NOTE: PR #5944 adds config.LaunchCmdDeclaredBackend for the load/save-time
// half of this same question. When that lands, this should delegate to it
// rather than keep a second table — the runtime and the validator disagreeing
// about what a launch_cmd launches is the #5921 bug in a new place.
func launchCmdBackend(launchCmd string) string {
	fields := strings.Fields(launchCmd)
	if len(fields) == 0 {
		return ""
	}

	// Wrapper form: read the --backend flag it was given.
	for i, f := range fields {
		if f == "--backend" && i+1 < len(fields) {
			if known := knownCLIBackend(fields[i+1]); known != "" {
				return known
			}
			return ""
		}
		if rest, ok := strings.CutPrefix(f, "--backend="); ok {
			return knownCLIBackend(rest)
		}
	}

	// Direct form: the leading token is the binary. Take its base name so an
	// absolute path ("/usr/bin/copilot") reads the same as a bare one.
	binary := fields[0]
	if i := strings.LastIndex(binary, "/"); i >= 0 {
		binary = binary[i+1:]
	}
	return knownCLIBackend(binary)
}

// knownCLIBackend canonicalises a token to a CLI backend name, or "" when it
// names none. Inference backends are excluded on purpose: they all exec the
// claude binary, so a claude command line proves nothing about which of them is
// configured and could never establish a mismatch.
func knownCLIBackend(token string) string {
	token = strings.ToLower(strings.TrimSpace(token))
	if token == "" {
		return ""
	}
	for _, b := range config.CLIBackends {
		if token == b {
			return b
		}
	}
	return ""
}

// backendMismatch reports the launch_cmd-declared backend when it CONTRADICTS
// the agent's configured backend, or "" when the two agree or the launch_cmd
// says nothing recognisable.
//
// Inference backends are exempt: they legitimately launch the claude binary, so
// "backend: vllm, launch_cmd: claude ..." is correct configuration rather than
// a contradiction — the same carve-out #5944 makes at validation time.
func backendMismatch(configured, launchCmd string) string {
	declared := launchCmdBackend(launchCmd)
	if declared == "" {
		return ""
	}
	configured = strings.ToLower(strings.TrimSpace(configured))
	if configured == "" || declared == configured {
		return ""
	}
	if IsInferenceBackend(configured) && declared == "claude" {
		return ""
	}
	return declared
}

// markStartFailureLocked records one failed start and returns the delay before
// the next automatic relaunch attempt, plus whether the agent is now blocked.
//
// A repeat of the SAME class while a backoff is already running does not re-arm
// it: the poller and the crash loop both observe the same condition on their
// own cadences, and letting each observation push the deadline out would make
// the ladder a function of tick rate rather than of failures. A DIFFERENT class
// is a different fault and starts its own ladder from the first rung.
//
// Caller holds m.mu.
func (m *Manager) markStartFailureLocked(agent *AgentProcess, class StartFailureClass, reason string, now time.Time) (time.Duration, bool) {
	if agent == nil {
		return 0, false
	}
	if agent.StartFailureClass == string(class) && !agent.StartBackoffUntil.IsZero() && now.Before(agent.StartBackoffUntil) {
		return agent.StartBackoffUntil.Sub(now), agent.StartBlocked
	}
	if agent.StartFailureClass != string(class) {
		agent.StartFailureCount = 0
	}
	agent.StartFailureClass = string(class)
	agent.StartFailureReason = reason
	agent.StartFailureCount++
	agent.StartFailureLastAt = now
	agent.LastError = reason
	agent.StartBlocked = agent.StartFailureCount >= m.resolveStartFailureBlockThreshold()
	delay := startFailureBackoffDelay(m.resolveStartFailureBackoffLadder(), agent.StartFailureCount)
	agent.StartBackoffUntil = now.Add(delay)
	return delay, agent.StartBlocked
}

// recordStartFailureLocked is the call site helper: it renders the reason for
// (backend, class, detail) and records the failure. Every production hook goes
// through here so the wording of a class is decided in exactly one place and a
// hive cannot report the same fault two different ways.
//
// Caller holds m.mu.
func (m *Manager) recordStartFailureLocked(agent *AgentProcess, backend string, class StartFailureClass, detail string) (time.Duration, bool) {
	reason := startFailureReason(backend, class, detail)
	if class == StartFailureLoginRequired && backend == "claude" && m.claudeOperatorTokenMode() {
		// On the long-lived token a login prompt is Claude answering 401 to
		// that token; "not logged in" would send the operator to /login.
		reason = claude.TokenRejectedMessage
		if d := strings.TrimSpace(detail); d != "" {
			reason += " (" + d + ")"
		}
	}
	return m.markStartFailureLocked(agent, class, reason, time.Now())
}

// clearStartFailureLocked retires the whole start-failure record. Called when a
// launch demonstrably succeeds, and by the explicit operator paths (restart
// button, key-save relaunch) whose whole purpose is to retry now.
//
// Caller holds m.mu.
func (m *Manager) clearStartFailureLocked(agent *AgentProcess) {
	if agent == nil {
		return
	}
	if agent.StartFailureClass == "" && agent.StartFailureCount == 0 && agent.StartBackoffUntil.IsZero() {
		return
	}
	if agent.LastError == agent.StartFailureReason {
		agent.LastError = ""
	}
	agent.StartFailureClass = ""
	agent.StartFailureReason = ""
	agent.StartFailureCount = 0
	agent.StartFailureLastAt = time.Time{}
	agent.StartFailureExitCode = nil
	agent.StartFailureSignal = ""
	agent.StartBlocked = false
	agent.StartBackoffUntil = time.Time{}
}

// startFailureBackoffRemainingLocked reports how long the automatic relaunch
// loop must still hold off. Zero means "attempt allowed".
//
// Caller holds m.mu (read side is enough).
func (m *Manager) startFailureBackoffRemainingLocked(agent *AgentProcess, now time.Time) time.Duration {
	if agent == nil || agent.StartBackoffUntil.IsZero() || !now.Before(agent.StartBackoffUntil) {
		return 0
	}
	return agent.StartBackoffUntil.Sub(now)
}

// StartFailureSnapshot is crux.StartFailureSnapshot; StartFailureState
// reports it for callers outside the package (the dashboard status builder,
// the heartbeat). Blocked means the agent has failed the same way
// startFailureBlockThreshold times and is no longer being relaunched on the
// tick.
type StartFailureSnapshot = crux.StartFailureSnapshot

func (m *Manager) StartFailureState(name string) (StartFailureSnapshot, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	agent, found := m.agents[name]
	if !found || agent == nil {
		return StartFailureSnapshot{}, false
	}
	return StartFailureSnapshot{
		Reason:       agent.StartFailureReason,
		Count:        agent.StartFailureCount,
		LastAt:       agent.StartFailureLastAt,
		LastExitCode: agent.StartFailureExitCode,
		LastSignal:   agent.StartFailureSignal,
		Blocked:      agent.StartBlocked,
	}, true
}

// startBlockedDescription renders the blocked state for an operator-facing
// message: the reason plus how many identical failures produced it, so the
// sentence carries its own justification instead of asking the reader to trust
// a bare verdict.
func startBlockedDescription(agent *AgentProcess) string {
	if agent == nil || !agent.StartBlocked {
		return ""
	}
	reason := strings.TrimSpace(agent.StartFailureReason)
	if reason == "" {
		reason = "start failed repeatedly"
	}
	return fmt.Sprintf("%s (%d consecutive failed starts)", reason, agent.StartFailureCount)
}
