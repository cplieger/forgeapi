package githubwire

import (
	"net/http"
	"slices"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/limits"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// APIVersionHeader is the header that pins GitHub's REST API version.
const APIVersionHeader = "X-GitHub-Api-Version"

// APIVersion is the pinned REST API version: the current one, with no end of
// support scheduled. It supersedes 2022-11-28, which closes on 10 March 2028;
// this date's breaking changes were read against every response field. An
// instance that retires it answers [codes.APIVersionRetired], so move this
// constant before that date.
const APIVersion = "2026-03-10"

// HeaderVersionSelected names the REST API version an answer was served under.
const HeaderVersionSelected = "X-GitHub-Api-Version-Selected"

// The headers a refusal names what a credential holds and lacks with, in the
// canonical form [lacking] indexes the header map by.
const (
	headerAcceptedPermissions = "X-Accepted-Github-Permissions"
	headerAcceptedScopes      = "X-Accepted-Oauth-Scopes"
	headerScopes              = "X-Oauth-Scopes"
)

// classResourceRefused is the class of the message GitHub refuses a GitHub App
// or a fine-grained token a permission with
// (https://docs.github.com/en/rest/using-the-rest-api/troubleshooting-the-rest-api,
// "Resource not accessible").
const classResourceRefused = "resource_refused"

// classRepoArchived is the class of the message GitHub refuses a write to an
// archived repository with, which is read-only to every caller
// (https://github.com/orgs/community/discussions/24784).
const classRepoArchived = "repo_archived"

// classNoCommit is the class of the message GitHub refuses a ref naming no
// commit with, at 422, the ref following its colon
// (https://docs.github.com/en/rest/commits/commits#get-a-commit).
const classNoCommit = "no_commit"

// noCommitMessage is the text a [classNoCommit] message starts with.
const noCommitMessage = "No commit found for SHA:"

var messageClasses = map[string]string{
	"Resource not accessible by integration":           classResourceRefused,
	"Resource not accessible by personal access token": classResourceRefused,
	"Repository was archived so is read-only.":         classRepoArchived,
}

// MessageClass is the class of a refusal's message member the mapping reads,
// empty for any other message.
func MessageClass(message string) string {
	if strings.HasPrefix(message, noCommitMessage) {
		return classNoCommit
	}
	return messageClasses[message]
}

// Limit is GitHub's rate-limit reading of a refusal, [limits.Read]'s, which the
// transport takes before [Mapping] so nobody is told to fix a token while the
// quota refills.
func Limit(status int, header http.Header, body []byte) (limited, secondary bool) {
	r, _ := limits.Read(limits.ProductGitHub, status, header, body)
	return r.Limited, r.Secondary
}

// issueWrites are the issue writes whose 410 is the repository's issues
// turned off: "Create an issue" documents it, and the other writes list a 410
// among their answers. The issue reads answer 200 and 404 there instead.
var issueWrites = map[string]bool{
	"CreateIssue": true, "CloseIssue": true, "ReopenIssue": true, "EditIssue": true,
	"LockIssue": true, "AddComment": true, "AddLabels": true, "RemoveLabels": true,
}

// Mapping is GitHub's mapping of a refusal that is no rate limit ([Limit]) and
// no retired version pin, which the transport answers first. A 403 whose body the decode refused
// may carry the secondary limit's message ([limits.SecondaryMessage]) as easily
// as a permission refusal, so unless a header names what the credential lacks it
// is upstream's.
func Mapping(op string, status int, header http.Header, member transport.Member) transport.Verdict {
	if status == http.StatusForbidden && member.Class == classRepoArchived {
		return transport.Verdict{Kind: codes.KindForbidden, Code: codes.RepoArchived}
	}
	verdict, ok := scopeRefused(status, header, member.Class)
	if !ok {
		kind, code := statusMapped(op, status, member.Class)
		verdict = transport.Verdict{Kind: kind, Code: code}
	}
	if status == http.StatusForbidden && member.Unread && verdict.Code != codes.ScopeInsufficient && lacking(header, "") == "" {
		return transport.Verdict{Kind: codes.KindUpstream, Code: codes.Validation}
	}
	return verdict
}

// statusMapped is op's mapping by status and message class. An unmapped
// status stays upstream and is never guessed.
func statusMapped(op string, status int, class string) (kind codes.Kind, code string) {
	switch status {
	case http.StatusUnauthorized:
		return codes.KindUnauthorized, ""
	case http.StatusForbidden:
		return codes.KindForbidden, ""
	case http.StatusNotFound:
		return codes.KindNotFound, codes.RepoOrPRNotVisible
	case http.StatusMethodNotAllowed:
		return codes.KindNotMergeable, codes.NotMergeable
	case http.StatusConflict:
		return codes.KindConflict, ""
	case http.StatusGone:
		switch {
		case issueWrites[op]:
			return codes.KindUnsupported, codes.CapabilityUnsupported
		case op == "ReadIssue":
			// "Get an issue" documents its 410 as the issue deleted.
			return codes.KindNotFound, codes.Gone
		}
		return codes.KindNotFound, ""
	case http.StatusUnprocessableEntity:
		if class == classNoCommit {
			return codes.KindNotFound, codes.RefInvalid
		}
		return codes.KindUpstream, codes.Validation
	}
	return codes.KindUpstream, ""
}

// scopeRefused is the part of the mapping a header decides: a 403 naming what
// the credential lacks ([lacking]) is the scope refusal.
func scopeRefused(status int, header http.Header, class string) (transport.Verdict, bool) {
	if status == http.StatusForbidden {
		if needs := lacking(header, class); needs != "" {
			return transport.Verdict{Kind: codes.KindForbidden, Code: codes.ScopeInsufficient, Needs: listed(needs)}, true
		}
	}
	return transport.Verdict{}, false
}

// lacking is what a refusal says the credential lacks, as sent, empty where it
// names nothing: the permissions a fine-grained token or an app needs where the
// message is the permission refusal's, or the scopes a route accepts where a
// classic token holds none of them
// (https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/scopes-for-oauth-apps).
// The permissions header rides every answer to such an actor, 200s included, so
// it alone proves nothing lacking; the accepted list names each scope's parents,
// so one held scope satisfies it.
func lacking(header http.Header, class string) string {
	if permissions := strings.TrimSpace(header.Get(headerAcceptedPermissions)); permissions != "" && class == classResourceRefused {
		return permissions
	}
	accepted := strings.TrimSpace(header.Get(headerAcceptedScopes))
	held, classic := header[headerScopes]
	if accepted == "" || !classic {
		return ""
	}
	granted := strings.Split(strings.Join(held, ","), ",")
	for i := range granted {
		granted[i] = strings.TrimSpace(granted[i])
	}
	for scope := range strings.SplitSeq(accepted, ",") {
		if scope = strings.TrimSpace(scope); scope != "" && slices.Contains(granted, scope) {
			return ""
		}
	}
	return accepted
}

// listed is a comma-separated header value's entries, trimmed, empties dropped.
func listed(value string) []string {
	var out []string
	for entry := range strings.SplitSeq(value, ",") {
		if entry = strings.TrimSpace(entry); entry != "" {
			out = append(out, entry)
		}
	}
	return out
}
