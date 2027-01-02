package proxy

import (
	"io"
	"regexp"
	"strings"
	"sync"
)

// Response-body taint observation (GHSA-p6f6-3vf2-p93w follow-up, #24004).
//
// Issue, pull-request and comment bodies fetched through the proxy reached
// agents unscanned: only a sandbox reviewer's .hive/pr/N.json went through
// ioscan. Scanning every REST response inline and blocking on a finding would
// add latency to every GitHub call and would refuse legitimate code-heavy
// content, so the proxy instead hands the body of a narrow class of
// read responses to a host-supplied observer once the body has been relayed.
// The observer records a taint label on the consuming session; the existing
// observe-only taint policy then decides what the agent may do later
// (crux/sessiontaint). Nothing here can change, delay or block a response.
//
// The class is the GET routes whose JSON body carries third-party authored
// text: issue, pull and comment reads (#24004), plus pull-request file (patch
// text), pull-request commit, commit list and single-commit, and check-run and
// check-run annotation reads (#28973), single-review reads (#29307),
// combined-status and commit-status reads (#29482), and collection, search and
// release reads (#29347): issue, pull, release and repo-wide issue/pull/commit
// comment collections, commit comments (/commits/<sha>/comments), discussions
// and their comments, and issue, commit, code, repository and user search
// results (repository descriptions and user bios are third-party text too).
// Sub-routes that carry no body text (for example labels, reactions or release
// assets) stay out of the class.
//
// The same text also reaches agents over GraphQL: gh reads `issue view` and
// `pr view` through POST /graphql. A successful GraphQL query (not a mutation)
// is therefore in the class too (#29307); see isUntrustedBodyGraphQLRead.

// responseBodyTaintLimit bounds how much of a read body the observer is handed.
// It comfortably exceeds GitHub's 65536-character issue/comment maximum plus
// JSON overhead. A longer body is observed on its prefix only; the response
// itself is never truncated.
const responseBodyTaintLimit = 256 * 1024

// ResponseBodyTaint receives the relayed body of an untrusted read. agent is
// the identified caller, path the gate spelling of the request path (the
// github.com spelling: a registered GHE host's /api/v3 prefix is stripped,
// #413), contentEncoding the response's
// Content-Encoding header (the body bytes are relayed verbatim, so a compressed
// body must be decoded by the observer before scanning; an empty or "identity"
// value means plain text). It must not block and must not panic; a panic is
// absorbed by the wrapping body, counted and logged once per agent per window
// (#580), so the relay is safe either way.
type ResponseBodyTaint func(agent, path, contentEncoding string, body []byte)

// SetResponseBodyTaint installs the host's response-body observer. Until it is
// called the proxy observes nothing and relays every body byte-for-byte as
// before. Wired once at boot, before Start(), so no lock is needed on the read
// path.
func (p *GitHubProxy) SetResponseBodyTaint(fn ResponseBodyTaint) {
	p.responseBodyTaint = fn
}

var (
	// Resource-family patterns for REST reads whose JSON body carries
	// third-party authored text. Writes are gated separately
	// (enforceIssueShapeFor); this class is the read side.
	repoPrefixRESTPathRE  = regexp.MustCompile(`^/(?:repos/[^/]+/[^/]+|repositories/\d+)/(.+)$`)
	crossRepoIssuesPathRE = regexp.MustCompile(`^/(?:issues|user/issues|orgs/[^/]+/issues)$`)
	searchUntrustedPathRE = regexp.MustCompile(`^/search/(?:issues|commits|code|repositories|users)$`)
)

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isPathRef(parts []string) bool {
	if len(parts) == 0 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
	}
	return true
}

// isUntrustedBodyRESTRead reports whether a (method, path) is a GET of a
// route whose JSON body carries third-party authored text an agent will
// read: issue, pull, comment, review, PR-file, commit, commit-comment,
// check-run, commit-status, release, discussion, collection or search (issues,
// commits, code, repositories, users) text. It classifies by resource shape
// rather than enumerating individual endpoints, while keeping sub-routes that
// carry no body text (for example labels, reactions or release assets)
// unobserved.
func isUntrustedBodyRESTRead(method, path string) bool {
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path = path[:i]
	}
	if method != "GET" {
		return false
	}
	path = strings.TrimPrefix(path, "/api/v3")
	if len(path) > 1 {
		path = strings.TrimRight(path, "/")
	}
	if crossRepoIssuesPathRE.MatchString(path) || searchUntrustedPathRE.MatchString(path) {
		return true
	}
	m := repoPrefixRESTPathRE.FindStringSubmatch(path)
	if m == nil {
		return false
	}
	parts := strings.Split(m[1], "/")
	switch parts[0] {
	case "issues":
		switch len(parts) {
		case 1:
			return true
		case 2:
			return isDigits(parts[1]) || parts[1] == "comments"
		case 3:
			return (isDigits(parts[1]) && parts[2] == "comments") ||
				(parts[1] == "comments" && isDigits(parts[2]))
		}
	case "pulls":
		switch len(parts) {
		case 1:
			return true
		case 2:
			return isDigits(parts[1]) || parts[1] == "comments"
		case 3:
			if parts[1] == "comments" && isDigits(parts[2]) {
				return true
			}
			if isDigits(parts[1]) {
				switch parts[2] {
				case "comments", "reviews", "files", "commits":
					return true
				}
			}
		case 4:
			return isDigits(parts[1]) && parts[2] == "reviews" && isDigits(parts[3])
		case 5:
			return isDigits(parts[1]) && parts[2] == "reviews" && isDigits(parts[3]) && parts[4] == "comments"
		}
	case "commits":
		if len(parts) == 1 {
			return true
		}
		return isPathRef(parts[1:])
	case "statuses":
		return isPathRef(parts[1:])
	case "comments":
		switch len(parts) {
		case 1:
			return true
		case 2:
			return isDigits(parts[1])
		}
	case "check-runs":
		switch len(parts) {
		case 2:
			return isDigits(parts[1])
		case 3:
			return isDigits(parts[1]) && parts[2] == "annotations"
		}
	case "releases":
		switch len(parts) {
		case 1:
			return true
		case 2:
			return isDigits(parts[1]) || parts[1] == "latest"
		case 3:
			return parts[1] == "tags" && parts[2] != ""
		}
	case "discussions":
		switch len(parts) {
		case 1:
			return true
		case 2:
			return isDigits(parts[1])
		case 3:
			return isDigits(parts[1]) && parts[2] == "comments"
		}
	}
	return false
}

// responseBodyTaintPanicFunc reports a panic the wrapping body absorbed while
// running the host observer (#580). agent and path only: the panic value is
// dropped at this seam so nothing derived from an attacker-authored body can
// reach a log line through it.
type responseBodyTaintPanicFunc func(agent, path string)

// isUntrustedBodyGraphQLRead reports whether a (method, path) is a GraphQL
// read whose response may carry third-party authored text: a POST to /graphql
// whose parsed document is not a mutation (#29307). The class is the transport,
// not a list of queries: any issue, pull, comment, review or commit text an
// agent reads over GraphQL arrives through this route. Mutation responses stay
// out of the class, as REST writes do; the write side is gated separately.
func isUntrustedBodyGraphQLRead(method, path string, mutation bool) bool {
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path = path[:i]
	}
	return method == "POST" && IsGraphQLPath(path) && !mutation
}

// responseBodyTaintRead wraps rc so the first responseBodyTaintLimit bytes the
// relay reads are handed to observe exactly once, at EOF or Close, whichever
// comes first. Reads and errors pass through unchanged, so an unflagged
// response is byte-identical to an unwrapped one. notePanic, when non-nil,
// reports a panic absorbed in observe; a nil notePanic leaves the panic
// absorbed and unreported, which tests use.
func responseBodyTaintRead(rc io.ReadCloser, agent, path, contentEncoding string, observe ResponseBodyTaint, notePanic responseBodyTaintPanicFunc) io.ReadCloser {
	if rc == nil || observe == nil || agent == "" {
		return rc
	}
	return &taintTeeBody{
		ReadCloser:      rc,
		agent:           agent,
		path:            path,
		contentEncoding: contentEncoding,
		observe:         observe,
		notePanic:       notePanic,
	}
}

// taintTeeBody is the observe-only ReadCloser above.
type taintTeeBody struct {
	io.ReadCloser
	agent           string
	path            string
	contentEncoding string
	observe         ResponseBodyTaint
	notePanic       responseBodyTaintPanicFunc

	buf  []byte
	once sync.Once
}

func (t *taintTeeBody) Read(p []byte) (int, error) {
	n, err := t.ReadCloser.Read(p)
	if n > 0 && len(t.buf) < responseBodyTaintLimit {
		room := responseBodyTaintLimit - len(t.buf)
		if n < room {
			room = n
		}
		t.buf = append(t.buf, p[:room]...)
	}
	if err != nil {
		// io.EOF or a relay error: the consumer has seen everything it will
		// see, so the observation can run now.
		t.flush()
	}
	return n, err
}

func (t *taintTeeBody) Close() error {
	t.flush()
	return t.ReadCloser.Close()
}

// flush delivers the buffered prefix once. A panic in the host observer is
// absorbed so an observation can never break the relay, and reported through
// notePanic so it cannot pass silently either: an observer that panics on
// every body stops taint observation for every session at once, and without
// the report that failure class is invisible (#580).
func (t *taintTeeBody) flush() {
	t.once.Do(func() {
		if len(t.buf) == 0 {
			return
		}
		defer func() {
			if recover() != nil && t.notePanic != nil {
				t.notePanic(t.agent, t.path)
			}
		}()
		t.observe(t.agent, t.path, t.contentEncoding, t.buf)
	})
}

// taintPanicWarnKey prefixes the per-agent throttle key of the observer-panic
// WARN below, keyed in the shared timeoutWarnAt map like the auth-injection
// WARNs (#553). Agent names are bounded to the configured fleet and the map's
// cap backstops them.
const taintPanicWarnKey = "response-body taint observer panicked; agent="

// noteResponseBodyTaintPanic reports a panic absorbed while running the host's
// response-body taint observer (#580). It counts every occurrence — mirroring
// sessiontaint's Stats.Panics, which keeps the same failure class observable
// on the observer's own recover path — and logs one WARN per agent per
// timeoutWarnWindow carrying agent and path, never body content, which is
// attacker-authored. A repeated panic is expected to persist (a host-side
// refactor, a nil map), so the window is also the re-log floor. It runs inside
// the wrapper's recover arm, so it must not panic itself: a nil logger (a
// host-constructed literal) skips the line and still counts.
func (p *GitHubProxy) noteResponseBodyTaintPanic(agent, path string) {
	p.responseBodyTaintPanics.Add(1)
	if p.logger != nil && p.allowTimeoutWarn(taintPanicWarnKey+agent) {
		p.logger.Warn("response-body taint observer panicked; the body's taint labels were not recorded",
			"agent", agent, "path", path)
	}
}

// ResponseBodyTaintPanics returns how many host response-body taint observer
// panics the proxy has absorbed since it started (#580). Zero while
// observation is healthy; a climbing count means taint labels are being lost.
func (p *GitHubProxy) ResponseBodyTaintPanics() uint64 {
	return p.responseBodyTaintPanics.Load()
}
