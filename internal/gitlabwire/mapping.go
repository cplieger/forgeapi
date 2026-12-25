package gitlabwire

import (
	"net/http"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// apiThrottleApart is the authenticated API throttle and the throttles
// throttle_authenticated_api? excludes from it
// (https://gitlab.com/gitlab-org/gitlab/-/blob/master/lib/gitlab/rack_attack/request.rb).
// Every other limit an API request answers under, a protected-path throttle,
// a gitlab.com burst limit or a name added later, also counted against it.
var apiThrottleApart = map[string]bool{
	"throttle_authenticated_api":            true,
	"throttle_authenticated_packages_api":   true,
	"throttle_authenticated_files_api":      true,
	"throttle_authenticated_deprecated_api": true,
}

// ParentPool is the throttle a request answered under name also counted
// against, empty for none.
func ParentPool(name string) string {
	if apiThrottleApart[name] {
		return ""
	}
	return "throttle_authenticated_api"
}

// Mapper is GitLab's error mapping: the 403 reads the body's machine-readable
// members ([forbidden]), a write to a moved project is the move, every other
// cell is [statusMapped]'s.
func Mapper(_ string, status int, _ http.Header, member transport.Member) transport.Verdict {
	switch {
	case status == http.StatusForbidden:
		return forbidden(member)
	case status == http.StatusMethodNotAllowed && member.Says == movedProjectWrite:
		return transport.Verdict{Kind: codes.KindMoved, Code: codes.RepoRefStale}
	}
	kind, code := statusMapped(status)
	return transport.Verdict{Kind: kind, Code: code}
}

// movedProjectWrite is GitLab's refusal of every request but a GET to a
// moved project's old path (lib/api/helpers.rb:200-201), which names no new
// home.
const movedProjectWrite = "Non GET methods are not allowed for moved projects"

// statusMapped is the mapping by status. An unmapped status stays upstream and
// is never guessed.
func statusMapped(status int) (kind codes.Kind, code string) {
	switch status {
	case http.StatusBadRequest:
		return codes.KindUpstream, ""
	case http.StatusUnauthorized:
		return codes.KindUnauthorized, ""
	case http.StatusNotFound:
		return codes.KindNotFound, codes.RepoOrPRNotVisible
	case http.StatusMethodNotAllowed:
		return codes.KindNotMergeable, codes.NotMergeable
	case http.StatusConflict:
		return codes.KindConflict, ""
	case http.StatusUnprocessableEntity:
		return codes.KindNotMergeable, codes.BranchCannotMerge
	case http.StatusTooManyRequests:
		return codes.KindRateLimited, ""
	}
	return codes.KindUpstream, ""
}

// The two error members a GitLab 403 names a missing scope with: its own, for a
// fine-grained token without the resource permission and for a legacy token on a
// group that requires fine-grained ones, and RFC 6750's, for a legacy token
// without the scope.
const (
	errorGranularScope = "insufficient_granular_scope"
	errorScope         = "insufficient_scope"
)

// deniedPrefix opens every fine-grained denial GitLab writes, the REST body's
// description and a GraphQL error entry's message alike
// (app/services/authz/tokens/authorize_granular_scopes_service.rb).
const deniedPrefix = "Access denied: "

// Unacted is each message GitLab's GraphQL raises at a mutation's field
// before its resolver changes anything: a resource the credential may not
// reach or act on, or a token without the mutation's scopes
// (lib/gitlab/graphql/authorize/authorize_resource.rb:10-11,35-41,
// app/graphql/mutations/base_mutation.rb:24-31), and a read-only instance
// (base_mutation.rb:10,55-57), both at v19.6.3-ee.
var Unacted = []string{
	"The resource that you are attempting to access does not exist or you don't have permission to perform this action",
	"You cannot perform write operations on a read-only instance",
}

// Denied reports whether a GraphQL error entry's message is GitLab's
// fine-grained denial, and the permissions it names.
func Denied(message string) (needs []string, ok bool) {
	if !strings.HasPrefix(message, deniedPrefix) {
		return nil, false
	}
	return Bracketed(message), true
}

// Bracketed is the permission labels a denial names in its closing brackets,
// "[Merge Request: Read, Project: Read].", and nil where they do not parse:
// the two denials of a route no fine-grained token reaches yet name none.
func Bracketed(text string) []string {
	text = strings.TrimSuffix(strings.TrimSpace(text), ".")
	inner, ok := strings.CutSuffix(text, "]")
	open := strings.LastIndexByte(inner, '[')
	if !ok || open < 0 || strings.ContainsAny(inner[open+1:], "[]") {
		return nil
	}
	var labels []string
	for label := range strings.SplitSeq(inner[open+1:], ",") {
		label = strings.TrimSpace(label)
		if label == "" {
			return nil
		}
		labels = append(labels, label)
	}
	return labels
}

// Refused reports an answer that is GitLab's fine-grained denial, which is a
// refusal on every request whatever statuses its row reads as answers.
func Refused(status int, member transport.Member) bool {
	return status == http.StatusForbidden && member.Error == errorGranularScope
}

// forbidden is the 403 cell. A refusal naming a scope the credential lacks is
// the scope refusal, whose remedy is the credential's permission set and never a
// project role. What it needs is RFC 6750's scope member split on spaces (§3),
// and on the granular refusal, which has none, the permissions its text
// brackets (lib/api/api_guard.rb).
func forbidden(member transport.Member) transport.Verdict {
	switch member.Error {
	case errorGranularScope:
		return transport.Verdict{Kind: codes.KindForbidden, Code: codes.ScopeInsufficient, Needs: Bracketed(member.Says), Form: transport.FormGranular}
	case errorScope:
		return transport.Verdict{Kind: codes.KindForbidden, Code: codes.ScopeInsufficient, Needs: strings.Fields(member.Scope), Form: transport.FormLegacy}
	}
	return transport.Verdict{Kind: codes.KindForbidden}
}
