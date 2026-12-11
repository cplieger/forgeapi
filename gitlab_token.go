package forgeapi

import (
	"context"
	"net/http"
	"slices"
	"strings"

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
		var permissions []string
		for _, s := range held.record.GranularScopes {
			permissions = append(permissions, s.Permissions...)
		}
		ev.Detail = "GET /personal_access_tokens/self states the granular token's permissions"
		return statedGrant(grant, p, permissions, ev), nil
	}
	return statedGrant(grant, p, held.record.Scopes, ev), nil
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
