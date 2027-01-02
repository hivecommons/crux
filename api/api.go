// Package api is the wire contract of `crux serve` (Crux Stage 3,
// hivecommons/hive#13536; src/docs/design/crux.md "Stage 3"): the request
// and response types, the routes, the event vocabulary and the address forms
// a client and server agree on. It imports only the standard library, so a
// harness that drives the runtime over the API depends on this package and
// nothing of the runtime itself.
//
// The API is HTTP+JSON under /v1. The server listens on a unix socket by
// default and optionally on TCP; TCP always requires a bearer token
// (Authorization: Bearer <token>), the socket requires one only when the
// server was given one. Streams (log follow, runtime events) are
// text/event-stream, one JSON object per `data:` line, `event:` naming the
// type.
//
// The API is same-version only (#279): a client and a server must come from
// the same release or the same commit of this module. The v1 prefix is a
// path namespace, not a compatibility promise; routes may change during
// 0.x. The server states its build on /v1/health (Health.Build) and
// CheckVersion compares it with a client's build.
//
// The CLI-shaped endpoints mirror one `crux` CLI verb each and the
// crux.Runtime methods that verb maps onto:
//
//	GET  /v1/health                        server is up; agent count
//	GET  /v1/agents                        ps        Observer.AllStatuses
//	POST /v1/agents                        run       Definitions.AddAgent + Lifecycle.Start
//	GET  /v1/agents/{name}                 get       Observer.GetStatus
//	GET  /v1/agents/{name}/logs            logs      Observer.GetOutput / GetBufferOutput / CaptureFullLog
//	GET  /v1/agents/{name}/logs?follow=1   logs -f   Observer.GetBufferOutput, streamed as SSE
//	POST /v1/agents/{name}/kick            kick      Kicker.SendKick
//	POST /v1/agents/{name}/stop            stop      Lifecycle.Stop
//	GET  /v1/events                        —         runtime events as SSE
//
// {name} is a name or ID; the server resolves it with Observer.ResolveAgent.
//
// The events stream is bounded, not durable: a subscriber that falls more
// than 64 events behind is dropped and its stream ends like a clean end of
// stream, with no error record on the wire. A consumer whose stream ended
// and must not miss events re-derives state from GET /v1/agents.
//
// The rest of crux.Runtime (hivecommons/hive#14138, stage 3) is in
// runtime.go: one route per family or read, and RuntimeRoutes, the table that
// maps every Runtime method to its route.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Version is the API version every route is prefixed with.
const Version = "v1"

// UnknownBuild is the build version a binary reports when it was built
// without one: a plain `go build` of a checkout, or `go test`. The server
// may report it on Health.Build and a client may offer it as its own
// version; CheckVersion reads it as "names no version", never as a
// mismatch. cli.DefaultVersion matches it.
const UnknownBuild = "dev"

// Routes. Agent routes take the agent's name or ID in place of {name}; use
// AgentPath and friends to build them.
const (
	PathHealth = "/" + Version + "/health"
	PathAgents = "/" + Version + "/agents"
	PathEvents = "/" + Version + "/events"
)

// AgentPath is the route of one agent.
func AgentPath(name string) string { return PathAgents + "/" + name }

// LogsPath is the route of one agent's logs.
func LogsPath(name string) string { return AgentPath(name) + "/logs" }

// KickPath is the route that kicks one agent.
func KickPath(name string) string { return AgentPath(name) + "/kick" }

// StopPath is the route that stops one agent.
func StopPath(name string) string { return AgentPath(name) + "/stop" }

// Log sources, the `source` query parameter of the logs route. They are the
// three readers `crux logs` has: the live pane (default), the ring buffer
// (--buffer) and the whole scrollback (--full).
const (
	LogSourcePane   = "pane"
	LogSourceBuffer = "buffer"
	LogSourceFull   = "full"
)

// Query parameters of the logs route.
const (
	QuerySource = "source"
	QueryLines  = "n"
	QueryFollow = "follow"
)

// DefaultLogLines is how many lines the logs route returns when `n` is
// absent; it matches `crux logs`.
const DefaultLogLines = 100

// Media types.
const (
	ContentTypeJSON  = "application/json"
	ContentTypeEvent = "text/event-stream"
)

// BackgroundLoop is one Background loop's liveness on Health: when it last
// recorded progress and whether that is stale, so a loop whose body has
// wedged stops reading as a running background service (#260); since #440
// a stale loop also turns the route's answer non-2xx (see Health below).
type BackgroundLoop struct {
	// Name is the loop's Background method name, as Background lists it, or
	// GateExpirySweep for the server's own gate expiry sweep, which
	// Background does not list.
	Name string `json:"name"`
	// LastTick is when the loop last recorded progress (its start, then each
	// completed tick); AgeSeconds is how long ago that was at answer time.
	LastTick   time.Time `json:"last_tick"`
	AgeSeconds float64   `json:"age_seconds"`
	// IntervalSeconds is the interval the loop is expected to tick at; zero
	// when the runtime does not know it, in which case Stale is always false.
	IntervalSeconds float64 `json:"interval_seconds"`
	// Stale reports that the loop's last recorded progress is more than a
	// small multiple of its interval old: the loop has wedged or died.
	Stale bool `json:"stale"`
}

// Health is the body of GET /v1/health.
type Health struct {
	// Version is the API version the server speaks.
	Version string `json:"version"`
	// Build is the server's build version, what `crux --version` prints
	// in the serving process (#279): a release tag, CI's ci-<commit>, or
	// UnknownBuild when it was built without one. The wire API is
	// same-version only; CheckVersion compares it with a client's build.
	Build string `json:"build,omitempty"`
	// Agents is how many definitions the runtime holds.
	Agents int `json:"agents"`
	// Background lists the crux.Background loops the server runs in-process
	// (the Background method names); empty when it runs none.
	Background []string `json:"background,omitempty"`
	// BackgroundLoops reports each Background loop's liveness — when it last
	// recorded progress and whether that is stale — when the runtime
	// implements crux.BackgroundLoopReporter, plus GateExpirySweep while a
	// server with a gate service is serving; absent with neither. Background
	// above remains the names of the crux.Background loops the server runs
	// in-process.
	// Like tmux and lanes, the route answers 503 (with this body) when any
	// loop with a known interval is stale (#440), so an HTTP prober that
	// reads only the status code sees the degradation.
	BackgroundLoops []BackgroundLoop `json:"background_loops,omitempty"`
	// HiveCallback is the hive callback endpoint's reachability when the
	// server was started with one (`crux serve --hive-callback`); absent
	// otherwise. The same state is the hive_callback_unavailable condition
	// on the event stream.
	HiveCallback *HiveCallback `json:"hive_callback,omitempty"`
	// StartedAt is when the server started and UptimeSeconds how long ago
	// that was at the time of the answer (#14138 stage 4): a supervisor
	// that restarted the server sees the uptime reset.
	StartedAt     time.Time `json:"started_at"`
	UptimeSeconds float64   `json:"uptime_seconds"`
	// Tmux is where the program that hosts agent sessions resolves on PATH,
	// "" when it does not: tmux, or crux-tmux when the server runs with
	// CRUX_SESSION_BACKEND=libghostty (the field name is fixed wire
	// compatibility). Every agent runs inside that program, so the route
	// answers 503 (with this body) when empty.
	Tmux string `json:"tmux"`
	// Lanes is the lane broker's connectivity when the server serves the
	// lane routes; absent when it does not. Like tmux, the route answers
	// 503 (with this body) when the broker is disconnected.
	Lanes *LaneHealth `json:"lanes,omitempty"`
	// Audit is the durable audit sink's write state when the server has one
	// that reports failures (crux.ErrorAuditSink); absent otherwise. Unlike
	// the fields above it never changes the status: audit recording never
	// fails an operation.
	Audit *AuditHealth `json:"audit,omitempty"`
	// Error and Code are set only on a non-2xx answer and share their wire
	// keys with api.Error, so the 503 body also decodes as the Error that
	// Client surfaces in a *StatusError: a caller polling health (the
	// supervisor's WaitReady) sees the cause ("tmux not found on PATH", the
	// crux-tmux equivalent, or an unknown CRUX_SESSION_BACKEND value), not a
	// bare 503: WaitReady returns that 503 at once instead of polling to its
	// deadline.
	Error string `json:"error,omitempty"`
	Code  string `json:"code,omitempty"`
}

// LaneHealth is the wire form of the lane broker's connectivity.
type LaneHealth struct {
	// Connected is whether the broker's NATS connection is currently live.
	// Every lane route answers 503 "lane broker unavailable" while it is
	// not, so a health poller can see the lane surface failing.
	Connected bool `json:"connected"`
	// State is the broker's NATS connection state, lowercase: connected,
	// reconnecting, disconnected, connecting, draining_subs, draining_pubs
	// or closed. It says more than Connected when the broker is mid-retry.
	State string `json:"state,omitempty"`
}

// AuditHealth is the wire form of the durable audit sink's write state.
type AuditHealth struct {
	// Failing is whether the most recent write the sink reported on failed.
	Failing bool `json:"failing"`
	// ConsecutiveFailures is how many writes in a row have failed; absent
	// when not failing.
	ConsecutiveFailures int64 `json:"consecutive_failures,omitempty"`
}

// HiveCallback is the wire form of the callback client's status.
type HiveCallback struct {
	Address   string `json:"address"`
	Reachable bool   `json:"reachable"`
	// LastError is the most recent failure, "" when reachable.
	LastError string `json:"last_error,omitempty"`
	// Since is when the current outage began; absent when reachable.
	Since *time.Time `json:"since,omitempty"`
	// FailedCalls counts calls that failed closed during the current outage.
	FailedCalls int `json:"failed_calls,omitempty"`
	// LastSuccess is when a call last reached hive; absent if never.
	LastSuccess *time.Time `json:"last_success,omitempty"`
	// FailingRoutes counts agents whose inference route the last push could
	// not deliver to hive, and RouteError is the oldest such failure's latest
	// error; both absent when none. It can be set while Reachable is true: a
	// refusal is hive answering.
	FailingRoutes int    `json:"failing_routes,omitempty"`
	RouteError    string `json:"route_error,omitempty"`
}

// ErrVersionMismatch is what CheckVersion returns when a client build and
// a server build are both known and are neither the same release nor the
// same commit.
var ErrVersionMismatch = errors.New("crux client and server builds differ")

// CheckVersion applies the wire API's same-version policy (#279): a client
// and a server must come from the same release or the same commit.
// clientVersion is the caller's build — what its `crux --version` would
// print, or the module version it linked — and serverBuild is Health.Build.
// Both known and equal passes, ignoring one leading "v": a release binary
// reports 0.7.1 (.goreleaser.yaml injects {{.Version}}) and a host that
// links the same tag reports v0.7.1. Both known and ending in the same
// abbreviated commit id passes (a ci-<sha> server against a pseudo-version
// pin of the same commit); anything else with both known is a mismatch. A
// version that is empty, UnknownBuild or "(devel)" (build info's marker
// for a plain build) names no release and no commit: the answer is
// "unknown", not a mismatch, and the check passes.
func CheckVersion(clientVersion, serverBuild string) error {
	if unknownBuild(clientVersion) || unknownBuild(serverBuild) {
		return nil
	}
	if strings.TrimPrefix(clientVersion, "v") == strings.TrimPrefix(serverBuild, "v") {
		return nil
	}
	if c, ok := commitID(clientVersion); ok {
		if s, ok := commitID(serverBuild); ok && c == s {
			return nil
		}
	}
	return fmt.Errorf("%w (client %s, server %s)", ErrVersionMismatch, clientVersion, serverBuild)
}

// unknownBuild reports whether v names no version a policy check can use.
func unknownBuild(v string) bool {
	return v == "" || v == UnknownBuild || v == "(devel)"
}

// commitID returns the abbreviated commit id a build version ends with:
// "ci-<sha>" is what CI builds report (main.version set from GITHUB_SHA)
// and "v0.0.0-<timestamp>-<sha>" is a pseudo-version pin of a branch. ok is
// false when the version names no commit (a release tag like v0.7.1) or
// the trailing segment is not a hex commit id.
func commitID(v string) (string, bool) {
	dash := strings.LastIndexByte(v, '-')
	if dash < 0 {
		return "", false
	}
	id := v[dash+1:]
	if len(id) < 7 || len(id) > 14 {
		return "", false
	}
	for _, c := range id {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return "", false
		}
	}
	return id, true
}

// Process is the wire projection of one agent: what `crux ps --json` prints,
// plus the fields a harness needs to decide what to do next (kick refusals,
// pause provenance, the busy condition). It is a subset of crux.Process by
// design: the full snapshot carries engine-internal state that is neither
// stable nor meaningful off-process.
type Process struct {
	Name    string `json:"name"`
	ID      string `json:"id"`
	State   string `json:"state"`
	Backend string `json:"backend"`
	Model   string `json:"model,omitempty"`
	PID     int    `json:"pid,omitempty"`

	Paused        bool   `json:"paused"`
	PausedReason  string `json:"paused_reason,omitempty"`
	PausedTrigger string `json:"paused_trigger,omitempty"`
	PausedBy      string `json:"paused_by,omitempty"`

	StartedAt    *time.Time `json:"started_at,omitempty"`
	LastKick     *time.Time `json:"last_kick,omitempty"`
	RestartCount int        `json:"restart_count"`

	LastRestartReason  string `json:"last_restart_reason,omitempty"`
	KickRefused        bool   `json:"kick_refused,omitempty"`
	KickRefusalReason  string `json:"kick_refusal_reason,omitempty"`
	KicksUndeliverable int    `json:"kicks_undeliverable,omitempty"`
	BusyCondition      string `json:"busy_condition,omitempty"`
	StartFailureClass  string `json:"start_failure_class,omitempty"`
	// KickOutcome is the kind of the agent's most recent kicked turn, as
	// reported by the kick-outcome classifier. It is empty when no kick has
	// been delivered, or when the recorded outcome belongs to an earlier
	// kick. Used by the dashboard agent card to show what the agent last did.
	KickOutcome string `json:"kickOutcome,omitempty"`
}

// ProcessList is the body of GET /v1/agents, sorted by name.
type ProcessList struct {
	Processes []Process `json:"processes"`
}

// RunRequest is the body of POST /v1/agents. Name is required. Definition,
// when present, is an agent definition document in the runtime's own
// configuration shape (the JSON form of crux/config.AgentConfig, which is
// the per-agent overlay hive reads from agents_dir) and is registered with
// Definitions.AddAgent before Lifecycle.Start; Name must then match
// ^[a-z0-9][a-z0-9_-]*$ (at most 64 characters) and not already be defined
// on the server (409 CodeConflict otherwise: the runtime does not replace a
// definition). The server fills the defaults a start depends on (id and
// role from Name, replicas 1, enabled unless the document says otherwise);
// everything else is the caller's. Without a definition, Name (or an agent
// ID) must already be defined on the server. Parsing the portable
// AgentDefinition format is the caller's job, as it is the host's job for
// the CLI.
type RunRequest struct {
	Name       string          `json:"name"`
	Definition json.RawMessage `json:"definition,omitempty"`
}

// KickRequest is the body of POST /v1/agents/{name}/kick. Async selects
// Kicker.SendKickAsync; the response's Started then says whether delivery
// began, and GET /v1/agents/{name}/kick reports the dispatch.
type KickRequest struct {
	Message string `json:"message"`
	Async   bool   `json:"async,omitempty"`
	// Source records the kick's origin on its kick record
	// (Kicker.SendKickWithSource); empty means unattributed.
	Source string `json:"source,omitempty"`
	// KickID optionally carries the caller's kick id
	// (hivecommons/hive#28931) so a remote runtime stamps the same id on
	// its agent.send_kick span — and on the queued record, when the kick
	// lands in the sandbox queue — as the caller stamped on its agent.kick
	// span and audit records. Empty means the runtime mints its own. Read
	// only by runtimes implementing crux.ContextKicker, and never on the
	// async path.
	KickID string `json:"kick_id,omitempty"`
}

// AgentResponse is the body of a successful run, kick, stop or other
// per-agent action: the resolved agent name and its snapshot after the
// action. Started is set only for an async kick.
type AgentResponse struct {
	Agent   string   `json:"agent"`
	Process *Process `json:"process,omitempty"`
	Started *bool    `json:"started,omitempty"`
}

// Logs is the body of GET /v1/agents/{name}/logs without follow. Lines is
// set for the pane and buffer sources; Header and Content for full.
type Logs struct {
	Agent   string   `json:"agent"`
	Source  string   `json:"source"`
	Header  string   `json:"header,omitempty"`
	Lines   []string `json:"lines,omitempty"`
	Content string   `json:"content,omitempty"`
}

// LogChunk is one `data:` record of a followed log stream: the lines
// appended to the ring buffer since the previous chunk.
//
// Gap is set when Lines may not continue the previous chunk: lines between
// them were lost (the follower fell behind the server's buffer), or, for
// LogGapWindowOverlapLost, the server could not prove they were not. It is
// absent on a contiguous stream.
type LogChunk struct {
	Agent string   `json:"agent"`
	Lines []string `json:"lines"`
	Gap   *LogGap  `json:"gap,omitempty"`
}

// LogGap describes lines a followed log stream lost before a chunk. It
// carries a count and a cause, never line content.
type LogGap struct {
	// Cause is one of the LogGap* constants.
	Cause string `json:"cause"`
	// Lines is how many lines were skipped; 0 when the server cannot tell.
	Lines uint64 `json:"lines,omitempty"`
}

// LogGap causes.
const (
	// LogGapRingWrapped: the follower fell more than the ring buffer's
	// capacity behind, so the lines in between were overwritten. Lines is
	// exact.
	LogGapRingWrapped = "ring_wrapped"
	// LogGapWindowOverlapLost: the runtime cannot read by position and more
	// output arrived between polls than one polled window holds, so the new
	// window shares no line with the last. Lines is unknown. It also fires,
	// with nothing lost, when the buffer was replaced (an agent restart, or a
	// pane-to-buffer source switch) or when exactly one window's worth of new
	// lines arrived, since the windows then share no line either.
	LogGapWindowOverlapLost = "window_overlap_lost"
)

// String is a one-line note for an operator reading the stream.
func (g *LogGap) String() string {
	if g.Lines > 0 {
		return fmt.Sprintf("log stream skipped %d lines (%s)", g.Lines, g.Cause)
	}
	return fmt.Sprintf("log stream skipped an unknown number of lines (%s)", g.Cause)
}

// Event is one `data:` record of GET /v1/events. Type is one of the Event*
// constants; Agent is empty for runtime-wide events. State carries the new
// state for EventState; Detail is free text for the kick relay. Data is the
// typed payload of the observer events in runtime.go (KickOutcome,
// PauseTransition, ...), absent for the lifecycle events.
type Event struct {
	Time   time.Time       `json:"time"`
	Type   string          `json:"type"`
	Agent  string          `json:"agent,omitempty"`
	State  string          `json:"state,omitempty"`
	Detail string          `json:"detail,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

// Event types. The lifecycle ones are emitted by the server for actions it
// performed; EventState is emitted when the server observes an agent's state
// change for any reason (crash, restart, pause); EventKick relays the
// runtime's kick observer (Kicker.SetKickObserver) with the observer's event
// name in Detail.
const (
	EventStarted = "agent.started"
	EventStopped = "agent.stopped"
	EventKicked  = "agent.kicked"
	EventState   = "agent.state"
	EventKick    = "agent.kick"
	// EventLog is the type of every record on a followed log stream.
	EventLog = "agent.log"
)

// Error is the body of every non-2xx response.
type Error struct {
	// Error is the message.
	Error string `json:"error"`
	// Code is a stable machine-readable kind; see the Code* constants.
	Code string `json:"code,omitempty"`
}

// Error codes.
const (
	CodeUnauthorized = "unauthorized"
	CodeBadRequest   = "bad_request"
	CodeNotFound     = "not_found"
	// CodeConflict is a run with a definition for a name the server already
	// holds; the runtime does not replace definitions.
	CodeConflict = "conflict"
	CodeRuntime  = "runtime_error"
	// CodeUnavailable is a server that is up but cannot serve: GET /v1/health
	// answers 503 with it when tmux is missing from PATH.
	CodeUnavailable = "unavailable"
)
