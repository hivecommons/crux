package agent

import (
	"context"
	"fmt"
)

// fullLogCaptureDepth returns how many rows CaptureFullLog (and a user
// session's scrollback read) pulls back: the whole retained history when an
// operator raised HIVE_TMUX_HISTORY_LIMIT above the default, never less than
// fullLogCaptureLines. Without this, restoring the pre-#203 50000-row
// retention would still truncate full-log downloads and kick-log archives at
// the default depth.
func fullLogCaptureDepth() int {
	if limit := tmuxHistoryLimit(); limit > fullLogCaptureLines {
		return limit
	}
	return fullLogCaptureLines
}

// captureTmuxPaneForAgent captures pane content using the agent's tmux socket.
// Includes scrollback for diff-based output signal detection.
func (m *Manager) captureTmuxPaneForAgent(agent *AgentProcess) string {
	return m.terminalSession().CapturePane(agent)
}

// CaptureFullLog returns the agent's full retained tmux scrollback for its
// current (latest) session, as plain text. It backs the dashboard's
// "download / view full log" controls (issue #3693): the browser Terminal only
// shows the last screenful, so this pulls the whole retained buffer — from the
// tail up to fullLogCaptureDepth() rows — using the SAME per-agent socket + su-exec
// path as every other capture, so it works under per-UID isolation.
//
// The capture is bounded to the current tmux session, so it is scoped to the
// agent's latest run (a restart kills and recreates the session, dropping the
// prior run's scrollback). It is NOT delimited to a run boundary WITHIN a
// long-lived session; when an agent has been kicked repeatedly without a
// restart, the buffer holds multiple kicks' output back to the tmux
// history-limit. That is an accepted v1 limitation — the whole retained
// session is returned.
//
// With HIVE_KICK_LOG_SOURCE=transcript|auto the CLI's own transcript of the
// current kick is rendered instead when one is usable (kick_transcript.go).
func (m *Manager) CaptureFullLog(name string) (string, error) {
	m.mu.RLock()
	agent, ok := m.agents[name]
	var target kickTranscriptTarget
	var sandboxed bool
	var logDir string
	if ok {
		target = m.kickTranscriptTargetLocked(agent)
		sandboxed = m.agentSandboxEnabledLocked(agent)
		logDir = m.agentKickLogDir(name)
	}
	m.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("agent %s not found", name)
	}
	// A sandboxed agent carries a session NAME like every agent but never a
	// session: capturing it fails with "exit status 1", which the dashboard
	// turned into a 404 on "full log" for every runtime: job agent.
	if sandboxed {
		return m.sandboxFullLog(name, logDir)
	}
	if agent.tmuxSession == "" {
		return "", fmt.Errorf("agent %s has no active session", name)
	}
	content, _, err := m.kickLogContent(target, func() (string, error) {
		return m.captureScrollbackForAgent(agent)
	})
	return content, err
}

// sandboxFullLog is CaptureFullLog for a sandboxed agent: there is no pane,
// so the "full log" is the newest archived sandbox kick log — the container
// or Job output hive collected when the last run ended. A sandboxed agent
// with no run yet gets a message that says so rather than a pane error.
func (m *Manager) sandboxFullLog(name, logDir string) (string, error) {
	id, content, err := latestKickLog(logDir)
	if err != nil {
		return "", fmt.Errorf("agent %s: reading archived sandbox run log: %w", name, err)
	}
	if id == "" {
		return "", fmt.Errorf("agent %s runs sandboxed and has no archived run yet; the log appears here when its first kick ends", name)
	}
	return content, nil
}

// captureVisiblePaneForAgent captures only the visible pane (no scrollback).
func (m *Manager) captureVisiblePaneForAgent(agent *AgentProcess) string {
	return m.terminalSession().CaptureVisiblePane(agent)
}

// visiblePaneContextCapturer is implemented by terminals that can bound a
// visible-pane capture with a context. It is a separate, optional interface so
// the exported TerminalSession stays unchanged.
type visiblePaneContextCapturer interface {
	CaptureVisiblePaneContext(ctx context.Context, agent *AgentProcess) (string, error)
}

// captureVisiblePaneForAgentContext is captureVisiblePaneForAgent bounded by
// ctx where the terminal supports it. err is non-nil only when ctx ended the
// capture; other failures yield "" exactly like the unbounded capture.
func (m *Manager) captureVisiblePaneForAgentContext(ctx context.Context, agent *AgentProcess) (string, error) {
	term := m.terminalSession()
	if c, ok := term.(visiblePaneContextCapturer); ok {
		return c.CaptureVisiblePaneContext(ctx, agent)
	}
	return term.CaptureVisiblePane(agent), nil
}
