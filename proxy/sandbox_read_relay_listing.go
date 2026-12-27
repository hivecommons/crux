package proxy

import (
	"bytes"
	"io"
	"net/http"
)

// sandboxReadIssueListingReason is issueListingReason for a sandbox Job. It
// names REST reads only: the relay refuses a scoped Job GraphQL, which
// `gh issue view` uses, and search.
const sandboxReadIssueListingReason = "issue listing is refused for this lane (read_surface.block_issue_listing): the kick message is the work list. Do NOT retry through another client. Reads that still work: one issue with `gh api repos/OWNER/REPO/issues/NUMBER`, and closed issues with `gh api \"repos/OWNER/REPO/issues?state=closed\"`."

// sandboxReadPRListingReason is prListingReason for a sandbox Job. Like
// sandboxReadIssueListingReason it names REST reads only: `gh pr view` and
// `gh search prs` use GraphQL and search, which a scoped Job is refused.
const sandboxReadPRListingReason = "open pull request listing is refused for this lane (read_surface.block_pr_listing): the kick message is the work list. Do NOT retry through another client. Reads that still work: one pull request with `gh api repos/OWNER/REPO/pulls/NUMBER`, and closed pull requests with `gh api \"repos/OWNER/REPO/pulls?state=closed\"`."

// listingRefusal applies the per-lane issue- and pull-request-listing gates
// to a request the relay's read policy allowed, the way the agent proxy does
// (github_proxy_mitm.go): each gate is asked only about a request its own
// classifier matched, so a lane listed under one setting keeps the reads the
// other governs, and a request both classifiers match (a qualifier-only
// search, a GraphQL `search`, an open issue collection) is refused for a
// lane listed under either (#26696, #27104, crux#407). The PR classifier
// carries the same exemptions as on the MITM path, hive-baseline-check.sh's
// sibling-PR lookup included.
//
// A scoped kick's GraphQL is left to scopeDecision, which refuses all of it.
// A GraphQL body is restored for forwarding; sandboxReadGraphQLBody has
// already bounded it.
func (r *SandboxReadRelay) listingRefusal(kick *sandboxReadKick, host string, req *http.Request) (string, bool) {
	if host != sandboxReadAPIHost {
		return "", false
	}
	var listsIssues, listsPRs bool
	if sandboxReadIsGraphQL(host, req) {
		if kick.scoped {
			return "", false
		}
		body, err := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
		listsIssues = err != nil || graphQLListsIssues(body)
		listsPRs = err != nil || graphQLListsPRs(body)
	} else {
		path := repoScopePath(req)
		listsIssues = restListsOpenIssues(req.Method, path, req.URL.RawQuery)
		listsPRs = restListsOpenPRs(req.Method, path, req.URL.RawQuery)
	}
	if listsIssues {
		if reason, refused := r.p.issueListingRefusal(kick.agent); refused {
			if reason == issueListingReason {
				reason = sandboxReadIssueListingReason
			}
			return reason, true
		}
	}
	if listsPRs {
		if reason, refused := r.p.prListingRefusal(kick.agent); refused {
			if reason == prListingReason {
				reason = sandboxReadPRListingReason
			}
			return reason, true
		}
	}
	return "", false
}
