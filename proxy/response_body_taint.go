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
// The class is deliberately small (issue, pull and comment reads); the
// follow-up classes are listed in the design doc and the changelog fragment.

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
// value means plain text). It must not block and must not panic; panics are
// absorbed by the wrapping body, counted and reported (#580).
type ResponseBodyTaint func(agent, path, contentEncoding string, body []byte)

// SetResponseBodyTaint installs the host's response-body observer. Until it is
// called the proxy observes nothing and relays every body byte-for-byte as
// before. Wired once at boot, before Start(), so no lock is needed on the read
// path.
func (p *GitHubProxy) SetResponseBodyTaint(fn ResponseBodyTaint) {
	p.responseBodyTaint = fn
}

var (
	// The issue/pull/comment read routes whose bodies carry attacker-authored
	// text. Writes are gated separately (enforceIssueShapeFor); this class is
	// the read side.
	issueReadRESTPathRE       = regexp.MustCompile(`^/repos/[^/]+/[^/]+/issues/\d+$`)
	issueCommentsReadRESTPath = regexp.MustCompile(`^/repos/[^/]+/[^/]+/issues/\d+/comments$`)
	issueCommentReadRESTPath  = regexp.MustCompile(`^/repos/[^/]+/[^/]+/issues/comments/\d+$`)
	pullReadRESTPathRE        = regexp.MustCompile(`^/repos/[^/]+/[^/]+/pulls/\d+$`)
	pullCommentsReadRESTPath  = regexp.MustCompile(`^/repos/[^/]+/[^/]+/pulls/\d+/comments$`)
	pullReviewsReadRESTPath   = regexp.MustCompile(`^/repos/[^/]+/[^/]+/pulls/\d+/reviews$`)
	pullReviewCommentPathRE   = regexp.MustCompile(`^/repos/[^/]+/[^/]+/pulls/\d+/reviews/\d+/comments$`)
)

// isUntrustedBodyRESTRead reports whether a (method, path) is a GET of a
// route whose JSON body carries issue, pull or comment text an agent will
// read. It is deliberately precise: sub-routes that carry no body text (for
// example labels or reactions) are not observed.
func isUntrustedBodyRESTRead(method, path string) bool {
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path = path[:i]
	}
	if method != "GET" {
		return false
	}
	return issueReadRESTPathRE.MatchString(path) ||
		issueCommentsReadRESTPath.MatchString(path) ||
		issueCommentReadRESTPath.MatchString(path) ||
		pullReadRESTPathRE.MatchString(path) ||
		pullCommentsReadRESTPath.MatchString(path) ||
		pullReviewsReadRESTPath.MatchString(path) ||
		pullReviewCommentPathRE.MatchString(path)
}

// responseBodyTaintRead wraps rc so the first responseBodyTaintLimit bytes the
// relay reads are handed to observe exactly once, at EOF or Close, whichever
// comes first. Reads and errors pass through unchanged, so an unflagged
// response is byte-identical to an unwrapped one. onPanic, when non-nil, is
// called with the agent and path when observe panics, so the absorbed failure
// stays observable (#580); a nil onPanic leaves the panic silently absorbed.
func responseBodyTaintRead(rc io.ReadCloser, agent, path, contentEncoding string, observe ResponseBodyTaint, onPanic func(agent, path string)) io.ReadCloser {
	if rc == nil || observe == nil || agent == "" {
		return rc
	}
	return &taintTeeBody{
		ReadCloser:      rc,
		agent:           agent,
		path:            path,
		contentEncoding: contentEncoding,
		observe:         observe,
		onPanic:         onPanic,
	}
}

// taintTeeBody is the observe-only ReadCloser above.
type taintTeeBody struct {
	io.ReadCloser
	agent           string
	path            string
	contentEncoding string
	observe         ResponseBodyTaint
	onPanic         func(agent, path string)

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
// onPanic so the failure class stays observable (#580).
func (t *taintTeeBody) flush() {
	t.once.Do(func() {
		if len(t.buf) == 0 {
			return
		}
		defer func() {
			if recover() != nil && t.onPanic != nil {
				t.onPanic(t.agent, t.path)
			}
		}()
		t.observe(t.agent, t.path, t.contentEncoding, t.buf)
	})
}

// responseBodyTaintPanicMsg is the one stable WARN the proxy logs for an
// absorbed response-body taint observer panic. It must not carry the agent,
// path or panic value: those go in attributes, and the panic value may embed
// attacker-authored body text (#580).
const responseBodyTaintPanicMsg = "response-body taint observer panicked; taint observation stopped for this body"

// noteResponseBodyTaintPanic records one observer panic absorbed by the taint
// tee: the running counter keeps the failure class observable the way
// sessiontaint's Observer keeps Stats.Panics (crux/sessiontaint), and a WARN
// throttled to one line per timeoutWarnWindow carries the agent and path —
// never body content, which is attacker-authored. Without it, a host observer
// that panics on every body would stop taint observation for every session
// with no counter, log or metric anywhere (#580).
func (p *GitHubProxy) noteResponseBodyTaintPanic(agent, path string) {
	n := p.responseBodyTaintPanics.Add(1)
	if p.allowTimeoutWarn(responseBodyTaintPanicMsg) {
		p.logger.Warn(responseBodyTaintPanicMsg, "agent", agent, "path", path, "total_panics", n)
	}
}

// ResponseBodyTaintPanics reports how many response-body taint observer
// panics the proxy has absorbed, so a host, dashboard or test can tell that
// taint observation has stopped working (#580).
func (p *GitHubProxy) ResponseBodyTaintPanics() uint64 {
	return p.responseBodyTaintPanics.Load()
}
