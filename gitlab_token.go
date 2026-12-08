package forgeapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/cplieger/forgeapi/v4/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v4/internal/transport"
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
	case gitlabAsForgeError(err, &fe) && fe.Status == http.StatusForbidden:
		held = gitlabHeldToken{kind: TokenFineGrained}
	case gitlabAsForgeError(err, &fe) && (fe.Status == http.StatusBadRequest || fe.Status == http.StatusNotFound):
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
