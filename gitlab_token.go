package forgeapi

import (
	"context"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// gitlabHeldToken is the token route's answer, held for the client's life
// since its token never changes.
type gitlabHeldToken struct {
	record gitlabwire.RestToken
	kind   TokenKind
	// stated is false where the route answered no record: the token is not a
	// personal one, or a granular one lacking the permission to read itself.
	stated bool
}

// readToken reads GET /personal_access_tokens/self once per client. The route
// serves a personal, group or project token whatever its scopes, answers 400
// to any other token type, and refuses a granular token that lacks its read
// permission (lib/api/personal_access_tokens/self_information.rb), so a 403 is
// a granular token; a 400 or 404 names no kind.
func (c *gitlabClient) readToken(ctx context.Context, op string) (gitlabHeldToken, error) {
	if held, ok := c.heldToken(); ok {
		return held, nil
	}
	path, err := transport.BuildPath(transport.Literal("/personal_access_tokens/self"))
	if err != nil {
		return gitlabHeldToken{}, err
	}
	var record gitlabwire.RestToken
	// Sent past [gitlabClient.do]: a granular token's 403 here is the answer,
	// not a refusal that leaves the merge-state grant unknown.
	_, err = c.core.Do(ctx, declare(c.core, "GET /personal_access_tokens/self", &transport.Request{
		Op: op, Method: http.MethodGet, Built: path, Page: 1, Into: &record,
	}))
	held := gitlabHeldToken{record: record, kind: TokenClassic, stated: true}
	if record.Granular {
		held.kind = TokenFineGrained
	}
	var fe *transport.Failure
	switch {
	case err == nil:
	case gitlabAsForgeError(err, &fe) && !fe.Source && fe.Status == http.StatusForbidden:
		held = gitlabHeldToken{kind: TokenFineGrained}
	case gitlabAsForgeError(err, &fe) && !fe.Source && (fe.Status == http.StatusBadRequest || fe.Status == http.StatusNotFound):
		held = gitlabHeldToken{kind: TokenUnknown}
	default:
		return gitlabHeldToken{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = &held
	return held, nil
}

// gitlabPATPrefix is the default prefix of a personal, group or project token
// ("Token prefixes", https://docs.gitlab.com/security/tokens/). An OAuth token
// carries none, and an instance may configure another.
const gitlabPATPrefix = "glpat-"

// tokenKind is the token's kind for Whoami: read from the token route for a
// token carrying the personal prefix, else what an earlier read held, else
// unknown, since an unprefixed token is OAuth's or a custom prefix's.
func (c *gitlabClient) tokenKind(ctx context.Context, op string) (TokenKind, error) {
	if held, ok := c.heldToken(); ok {
		return held.kind, nil
	}
	if tokenKindOf(c.credential, func(token string) TokenKind {
		if strings.HasPrefix(token, gitlabPATPrefix) {
			return TokenClassic
		}
		return TokenUnknown
	}) == TokenUnknown {
		return TokenUnknown, nil
	}
	held, err := c.readToken(ctx, op)
	return held.kind, err
}

func (c *gitlabClient) heldToken() (gitlabHeldToken, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == nil {
		return gitlabHeldToken{}, false
	}
	return *c.token, true
}

// probeGrant answers p from the token route with no probe: a legacy token's
// scopes, or a granular token's permissions where the route lists them.
func (c *gitlabClient) probeGrant(ctx context.Context, op string, grant GrantCaps, p *grantProbe) (GrantCaps, error) {
	held, err := c.readToken(ctx, op)
	if err != nil {
		return GrantCaps{}, err
	}
	ev := Evidence{Source: EvidenceMetadata, Detail: "GET /personal_access_tokens/self states the token's scopes"}
	switch {
	case !held.stated:
		return unprobedGrant(grant, p, Evidence{
			Source: EvidenceMetadata,
			Detail: "GET /personal_access_tokens/self answered no record for this " + held.kind.String() + " token",
		}), nil
	case held.kind == TokenFineGrained:
		return gitlabGranularGrant(grant, p, held.record.GranularScopes), nil
	}
	return statedGrant(grant, p, held.record.Scopes, ev), nil
}

// gitlabEveryMembership is the one granular access kind whose permissions
// reach every group and project the user is a member of: GitLab applies a user
// or instance entry only at its own standalone boundary (applicable_to_boundary?,
// https://gitlab.com/gitlab-org/gitlab/-/blob/v19.5.0-ee/app/models/authz/granular_scope.rb#L42-50).
const gitlabEveryMembership = "all_memberships"

// gitlabGranularGrant answers the probe from a granular token's entries. A
// permission an every-membership entry holds is held; one held at any other
// boundary, or at an access kind GitLab does not document, is unknown: an
// entry never states that a permission is missing.
func gitlabGranularGrant(grant GrantCaps, p *grantProbe, entries []gitlabwire.GranularScope) GrantCaps {
	stated := Evidence{Source: EvidenceMetadata, Detail: "GET /personal_access_tokens/self states the granular token's permissions"}
	holds := map[string]verdict{}
	for _, e := range entries {
		v := verdict{s: SupportYes, ev: stated}
		if e.Access != gitlabEveryMembership {
			v = verdict{s: SupportUnknown, ev: gitlabBounded(stated, e.Access)}
		}
		for _, n := range p.needs {
			if slices.Contains(e.Permissions, n) && holds[n].s != SupportYes {
				holds[n] = v
			}
		}
	}
	unread := stated
	unread.Detail += "; this permission is not stated there, and a grant can be held unstated, so it is unknown"
	reach := stated
	reach.Detail += "; the stated permissions name no owner"
	return probed(grant, p, &verdict{s: SupportUnknown, ev: reach}, holds, unread)
}

// gitlabBounded is the evidence for a permission held only at access's
// boundary, none of which a probe's owner login can be matched to. An
// undocumented kind is not named, since its text is the forge's.
func gitlabBounded(stated Evidence, access string) Evidence {
	const unmatched = ", which the probe's owner cannot be matched to, so it is unknown"
	switch access {
	case "selected_memberships":
		stated.Detail += "; this permission is granted only at selected projects or groups" + unmatched
	case "personal_projects":
		stated.Detail += "; this permission is granted only at the user's personal projects" + unmatched
	case "user":
		stated.Detail += "; this permission is granted only at the user's own account" + unmatched
	case "instance":
		stated.Detail += "; this permission is granted only at the instance itself" + unmatched
	default:
		stated.Detail += "; this permission is granted at an access kind this library does not know, so it is unknown"
	}
	return stated
}

// gitlabPushScopes are the legacy scopes that let a token push over Git or the
// API ("Use Git over HTTPS", https://docs.gitlab.com/user/profile/personal_access_tokens/).
var gitlabPushScopes = []string{"api", "write_repository"}

// narrowPush holds a push the project role allows to the token's own grant,
// read once per client from the token route: yes only where the token states a
// scope that pushes, else unknown, since the scope vocabulary grows and a
// granular token's permissions name no push this library knows. A failed read
// is the call's error.
func (c *gitlabClient) narrowPush(ctx context.Context, op string, a *RepoAffordances) error {
	if a.caps[CapCanPush].s != SupportYes {
		return nil
	}
	held, err := c.readToken(ctx, op)
	if err != nil {
		return err
	}
	a.caps[CapCanPush] = gitlabTokenPush(&held)
	return nil
}

// gitlabTokenPush is the push answer for a project whose role allows one.
func gitlabTokenPush(held *gitlabHeldToken) verdict {
	ev := Evidence{Source: EvidenceMetadata}
	switch {
	case !held.stated:
		ev.Detail = "the project role allows a push, and GET /personal_access_tokens/self answered no record for this " + held.kind.String() + " token"
	case held.kind == TokenFineGrained:
		ev.Detail = "the project role allows a push, and no permission GET /personal_access_tokens/self states for this granular token is known to push"
	case slices.ContainsFunc(held.record.Scopes, func(s string) bool { return slices.Contains(gitlabPushScopes, s) }):
		ev.Detail = "the project role allows a push, and GET /personal_access_tokens/self states a scope that pushes"
		return verdict{s: SupportYes, ev: ev}
	default:
		ev.Detail = "the project role allows a push, but GET /personal_access_tokens/self states neither api nor write_repository"
	}
	return verdict{s: SupportUnknown, ev: ev}
}

// gitlabMaxTokenIPs is how many addresses GitLab keeps for a token ("Personal
// access tokens API", https://docs.gitlab.com/api/personal_access_tokens/).
const gitlabMaxTokenIPs = 5

// gitlabTokenFacts answers the token route's dates and addresses, nil where
// the record states no creation instant. A value that does not parse is left
// out, so an answer never reads as another instant or address.
func gitlabTokenFacts(r *gitlabwire.RestToken) *TokenFacts {
	created, err := time.Parse(time.RFC3339, r.CreatedAt)
	if err != nil {
		return nil
	}
	facts := &TokenFacts{Created: created}
	if t, err := time.Parse(time.RFC3339, r.LastUsedAt); err == nil {
		facts.LastUsed = t
	}
	if t, err := time.Parse(time.DateOnly, r.ExpiresAt); err == nil {
		facts.Expires = t
	}
	var addrs []netip.Addr
	for _, text := range r.LastUsedIPs {
		if a, err := netip.ParseAddr(text); err == nil && a.Zone() == "" && len(addrs) < gitlabMaxTokenIPs {
			addrs = append(addrs, a)
		}
	}
	facts.LastUsedIPs = newTokenAddresses(addrs)
	return facts
}
