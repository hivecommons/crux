package proxy

import "strings"

// GitHub Enterprise path normalisation (#413).
//
// GitHub Enterprise Server serves its REST API under /api/v3/... and GraphQL
// at /api/graphql, while the proxy's gates are written against the github.com
// spelling (/repos/..., /graphql): the mode table in rules.go, IsGraphQLPath,
// repoPathPrefix behind ExtractRepo, and the write-surface, lane and shape
// guards. A few classifiers grew their own optional /api/v3 prefix, so the
// gates disagreed with each other on an intercepted GHE host — and the ones
// that did not understand the prefix denied outright, whatever the agent's
// mode, with a denial that pointed at the mode rather than the spelling.
//
// gatePathForHost is the ONE place a request path becomes the path the gates
// read. proxyHTTPHostFor applies it to req.URL.Path before any gate runs and
// restores the client's original spelling before the request is forwarded, so
// upstream receives exactly what the agent sent. The rewrite is scoped to
// REGISTERED GHE hosts: github.com and api.github.com never carry these
// prefixes, and other forge spellings (GitLab /api/v4, Gitea /api/v1, Linear)
// pass through untouched.

// gheGraphQLAPIPath is the GraphQL endpoint on a GitHub Enterprise host; the
// github.com spelling the gates read is /graphql.
const gheGraphQLAPIPath = "/api/graphql"

// gatePathForHost returns the path the gates read for a request relayed to
// host: the client's own path, unless host is a registered GitHub Enterprise
// server, whose /api/v3 REST prefix is stripped and whose /api/graphql maps
// to /graphql. Registered means IsGitHubHost (the operator-listed GHE hosts
// checkGHEHosts registers) minus the two public GitHub hosts validGHEHost
// excludes, so no other forge's or completion host's spelling is rewritten.
func gatePathForHost(host, path string) string {
	if !IsGitHubHost(host) || !validGHEHost(canonicalHost(host)) {
		return path
	}
	if path == gheGraphQLAPIPath {
		return "/graphql"
	}
	if path == gheAPIPathPrefix || path == gheAPIPathPrefix+"/" {
		return "/"
	}
	if rest, ok := strings.CutPrefix(path, gheAPIPathPrefix+"/"); ok {
		return "/" + rest
	}
	return path
}
