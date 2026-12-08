package forgeapi

import (
	"slices"
	"strings"
)

// GrantOption configures one [Client.GrantCaps] call.
type GrantOption interface {
	applyGrantOption(*grantProbe)
}

type grantOptionFunc func(*grantProbe)

func (f grantOptionFunc) applyGrantOption(p *grantProbe) { f(p) }

// WithProbe asks [Client.GrantCaps] whether the credential reaches owner, a
// login, and holds each of needs, answered by [GrantCaps.Reaches] and
// [GrantCaps.Holds]. A need is GitHub's fine-grained permission and level,
// "contents:read", or a scope as the forge states it ("repo", "read_api"). An
// empty owner or need is refused with [CodeRequestInvalid], nothing sent.
func WithProbe(owner string, needs ...string) GrantOption {
	return grantOptionFunc(func(p *grantProbe) {
		p.set, p.owner, p.needs = true, owner, slices.Clone(needs)
	})
}

// grantProbe is one GrantCaps call's probe: set where WithProbe was given.
type grantProbe struct {
	owner string
	needs []string
	set   bool
}

// resolveGrant applies opts and refuses an empty owner or need. Needs are
// deduplicated in order, so each is read once.
func resolveGrant(opts []GrantOption) (grantProbe, error) {
	var p grantProbe
	for _, o := range opts {
		if o != nil {
			o.applyGrantOption(&p)
		}
	}
	if !p.set {
		return p, nil
	}
	if p.owner == "" {
		return grantProbe{}, localError(CodeRequestInvalid, "WithProbe names no owner")
	}
	var needs []string
	for _, n := range p.needs {
		if n == "" {
			return grantProbe{}, localError(CodeRequestInvalid, "WithProbe names an empty permission")
		}
		if !slices.Contains(needs, n) {
			needs = append(needs, n)
		}
	}
	p.needs = needs
	return p, nil
}

// probed is grant with the probe's answers: reach for the owner and holds for
// each need, a need holds has no verdict for answering unknown with unread.
func probed(grant GrantCaps, p *grantProbe, reach *verdict, holds map[string]verdict, unread Evidence) GrantCaps {
	out := GrantCaps{caps: grant.caps, reaches: reach, holds: make(map[string]verdict, len(p.needs))}
	for _, n := range p.needs {
		v, ok := holds[n]
		if !ok {
			v = verdict{s: SupportUnknown, ev: unread}
		}
		out.holds[n] = v
	}
	return out
}

// statedGrant answers the probe from the scopes a token states, with no
// request: a need the list names is held; any other is unknown and never no,
// since one scope can imply another (GitHub's repo holds public_repo, GitLab's
// api holds read_api) and a GitLab granular token can hold a write its scopes
// do not name. The list names no owner, so the reach is unknown.
func statedGrant(grant GrantCaps, p *grantProbe, scopes []string, ev Evidence) GrantCaps {
	holds := map[string]verdict{}
	for _, n := range p.needs {
		if slices.Contains(scopes, n) {
			holds[n] = verdict{s: SupportYes, ev: ev}
		}
	}
	unread := ev
	unread.Detail += "; this grant is not stated there, and a grant can be held unstated, so it is unknown"
	reach := ev
	reach.Detail += "; the stated scopes name no owner"
	return probed(grant, p, &verdict{s: SupportUnknown, ev: reach}, holds, unread)
}

// unprobedGrant answers the probe unknown on every need, with ev saying why.
func unprobedGrant(grant GrantCaps, p *grantProbe, ev Evidence) GrantCaps {
	return probed(grant, p, &verdict{s: SupportUnknown, ev: ev}, nil, ev)
}

// githubLevelRead is the one permission level the probe reads.
const githubLevelRead = "read"

// githubPermissionRoutes is the fine-grained probe's fixed table: for each
// GitHub permission key, one read route under a repository that its read
// level alone admits, from "Permissions required for fine-grained personal
// access tokens" (https://docs.github.com/en/rest/authentication/permissions-required-for-fine-grained-personal-access-tokens),
// every route listed under that one permission with no additional one.
var githubPermissionRoutes = map[string]string{ //nolint:gosec // G101: permission names and routes, no credential
	"actions":                "/actions/artifacts",
	"administration":         "/actions/permissions",
	"contents":               "/branches",
	"dependabot_secrets":     "/dependabot/secrets",
	"deployments":            "/deployments",
	"issues":                 "/issues",
	"metadata":               "",
	"pull_requests":          "/pulls",
	"repository_hooks":       "/hooks",
	"secret_scanning_alerts": "/secret-scanning/alerts",
	"secrets":                "/actions/secrets",
	"security_events":        "/code-scanning/alerts",
	"vulnerability_alerts":   "/dependabot/alerts",
}

// githubProbeRoute is need's read route under a repository, false for a need
// the probe cannot read: a level other than read, since no read proves a
// write and the probe never writes, or a permission outside the table.
func githubProbeRoute(need string) (string, bool) {
	name, level, ok := strings.Cut(need, ":")
	if !ok || level != githubLevelRead {
		return "", false
	}
	route, ok := githubPermissionRoutes[name]
	return route, ok
}
