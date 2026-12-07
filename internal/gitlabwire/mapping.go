package gitlabwire

import (
	"net/http"
	"strings"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/transport"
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
// members ([forbidden]), every other cell is [statusMapped]'s.
func Mapper(_ string, status int, _ http.Header, member transport.Member) transport.Verdict {
	if status == http.StatusForbidden {
		return forbidden(member)
	}
	kind, code := statusMapped(status)
	return transport.Verdict{Kind: kind, Code: code}
}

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

// forbidden is the 403 cell. A refusal naming a scope the credential lacks is
// the scope refusal, whose remedy is the credential's permission set and never a
// project role. What it needs is the body's scope member, which RFC 6750's
// refusal names and the granular one leaves out (lib/api/api_guard.rb,
// InsufficientScopeForbidden), split on spaces per RFC 6750 §3.
func forbidden(member transport.Member) transport.Verdict {
	switch member.Error {
	case errorGranularScope:
		return transport.Verdict{Kind: codes.KindForbidden, Code: codes.ScopeInsufficient, Needs: strings.Fields(member.Scope), Form: transport.FormGranular}
	case errorScope:
		return transport.Verdict{Kind: codes.KindForbidden, Code: codes.ScopeInsufficient, Needs: strings.Fields(member.Scope), Form: transport.FormLegacy}
	}
	return transport.Verdict{Kind: codes.KindForbidden}
}
