package agent

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Run-time report for hosts whose route shell cannot record (crux#501). The
// BASH_ENV script arms its trap only on bash repeatFailureMinBashMajor or
// later (crux#349), so under an older repeatFailureShell (macOS /bin/bash
// 3.2) the rows that depend on it say the check is not available instead of
// on.

// repeatFailureShellProbeTimeout bounds the version probe.
const repeatFailureShellProbeTimeout = 5 * time.Second

// repeatFailureShellCheck is what the monitor knows about repeatFailureShell.
// Guarded by repeatFailureMonitor.mu.
type repeatFailureShellCheck struct {
	// probe reads the shell's major version; nil means
	// repeatFailureShellMajor. Tests set it.
	probe func() (int, error)
	// major stays 0 until a probe succeeds, so a failed one is retried.
	major  int
	warned bool
}

// repeatFailureShellMajor returns BASH_VERSINFO[0] of repeatFailureShell. The
// empty environment keeps the probe from reading a BASH_ENV file.
func repeatFailureShellMajor() (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), repeatFailureShellProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, repeatFailureShell, "-c", `echo "${BASH_VERSINFO[0]}"`)
	cmd.Env = []string{}
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("running %s: %w", repeatFailureShell, err)
	}
	major, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0, fmt.Errorf("bash major version of %s: %w", repeatFailureShell, err)
	}
	return major, nil
}

// repeatFailureShellVersion returns the route shell's major version and
// whether it is too old to record. A version that cannot be read is not
// reported as too old.
func (m *Manager) repeatFailureShellVersion() (major int, tooOld bool) {
	mon := &m.repeatFailure
	mon.mu.Lock()
	major, probe := mon.shell.major, mon.shell.probe
	mon.mu.Unlock()
	if major == 0 {
		if probe == nil {
			probe = repeatFailureShellMajor
		}
		v, err := probe()
		if err != nil {
			m.logger.Debug("repeat-failure: reading the shell version failed", "shell", repeatFailureShell, "error", err)
			return 0, false
		}
		major = v
		mon.mu.Lock()
		mon.shell.major = v
		mon.mu.Unlock()
	}
	return major, major < repeatFailureMinBashMajor
}

// repeatFailureRecordsViaShell reports whether backend's commands are recorded
// by the BASH_ENV script, run by repeatFailureShell. The other covered
// backends are read from their own logs or extension.
func (m *Manager) repeatFailureRecordsViaShell(backend string) bool {
	return m.repeatFailureBashEnvActive(backend) ||
		strings.ToLower(strings.TrimSpace(backend)) == repeatFailureAiderBackend
}

// warnRepeatFailureShellOnce logs, once per Manager, that agentName's check
// cannot record under the route shell.
func (m *Manager) warnRepeatFailureShellOnce(agentName string, major int) {
	mon := &m.repeatFailure
	mon.mu.Lock()
	warned := mon.shell.warned
	mon.shell.warned = true
	mon.mu.Unlock()
	if warned {
		return
	}
	m.logger.Warn("repeat-failure: check not available on this shell; bash older than the required major version records no commands",
		"agent", agentName, "shell", repeatFailureShell, "bash_major", major, "required_major", repeatFailureMinBashMajor)
}
