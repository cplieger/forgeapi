package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubPrivate is the private-repository filter's value on both list routes.
const githubPrivate = "private"

// probeGrant answers p for held. A classic or OAuth token states its scopes in
// the identity read's header, so it is answered from them with no request, as
// is a token of no known prefix whose header stated some (an older classic
// token). A fine-grained token states nothing, so its reach and permissions
// are read; any other kind states nothing the probe can read.
func (c *githubClient) probeGrant(ctx context.Context, op string, held *githubHeldGrant, p *grantProbe) (GrantCaps, error) {
	if err := ValidateOwner(FamilyGitHub, p.owner); err != nil {
		return GrantCaps{}, err
	}
	switch kind := tokenKindOf(c.credential, githubTokenKind); {
	case kind == TokenClassic, kind == TokenOAuth, kind == TokenUnknown && len(held.scopes) > 0:
		return statedGrant(held.grant, p, held.scopes, held.ev), nil
	case kind == TokenFineGrained:
	default:
		return unprobedGrant(held.grant, p, Evidence{
			Source: EvidenceDefault,
			Detail: "a " + kind.String() + " token states no scopes and the probe reads a fine-grained token only",
		}), nil
	}
	repo, reach, err := c.probeReach(ctx, op, held.login, p.owner)
	if err != nil {
		return GrantCaps{}, err
	}
	if reach.s != SupportYes {
		return probed(held.grant, p, &reach, nil, Evidence{
			Source: EvidenceProbe,
			Detail: "no private repository of the owner was named to read a permission against",
		}), nil
	}
	holds := map[string]verdict{}
	for _, need := range p.needs {
		v, err := c.probeNeed(ctx, op, repo, need)
		if err != nil {
			return GrantCaps{}, err
		}
		holds[need] = v
	}
	return probed(held.grant, p, &reach, holds, Evidence{}), nil
}

// probeReach reads owner's kind, then one page of its private repositories:
// one named is reach, none named unknown, an owner that does not resolve no.
// account is the token's own login, whose private repositories another route
// lists. A fine-grained token's resource owner is its own account or an
// organization, so another user's private repositories are never listed.
func (c *githubClient) probeReach(ctx context.Context, op, account, owner string) (RepoRef, verdict, error) {
	if err := c.ensurePin(ctx, op); err != nil {
		return RepoRef{}, verdict{}, err
	}
	var user githubwire.RestUser
	resp, err := c.core.Do(ctx, declare(c.core, "GET /users/{owner}", &transport.Request{
		Op: op, Method: http.MethodGet, Path: "/users/" + owner, Page: 1, OwnerStatus: http.StatusNotFound, Into: &user,
	}))
	c.noteResponse(resp)
	var fe *transport.Failure
	if githubAsForgeError(err, &fe) && !fe.Source && fe.Code == CodeOwnerUnresolved {
		return RepoRef{}, verdict{s: SupportNo, ev: Evidence{Source: EvidenceProbe, Detail: "GET /users/{owner} answered 404: the owner does not resolve"}}, nil
	}
	if err != nil {
		return RepoRef{}, verdict{}, err
	}
	o, err := checkedOwner(ctx, c.core, op, transport.REST(http.MethodGet), resp, owner,
		Owner{ForgeID: user.ID, Login: user.Login, Kind: ownerKindOf(user.Type)})
	if err != nil {
		return RepoRef{}, verdict{}, err
	}
	row, path, query := "GET /orgs/{owner}/repos", "/orgs/"+owner+"/repos", url.Values{"type": {githubPrivate}, githubKeyPerPage: {"1"}}
	switch {
	case o.Kind == OwnerOrg:
	case o.Kind == OwnerUser && strings.EqualFold(o.Login, account):
		row, path, query = "GET /user/repos", githubPathUserRepos, url.Values{"visibility": {githubPrivate}, "affiliation": {"owner"}, githubKeyPerPage: {"1"}}
	default:
		return RepoRef{}, verdict{s: SupportUnknown, ev: Evidence{
			Source: EvidenceProbe,
			Detail: "the owner is another user, and a fine-grained token's resource owner is its own account or an organization",
		}}, nil
	}
	var rows []githubwire.RestRepo
	resp, err = c.core.Do(ctx, declare(c.core, row, &transport.Request{
		Op: op, Method: http.MethodGet, Path: path, Query: query, Page: 1, Into: &rows,
	}))
	c.noteResponse(resp)
	if err != nil {
		return RepoRef{}, verdict{}, err
	}
	if len(rows) == 0 {
		return RepoRef{}, verdict{s: SupportUnknown, ev: Evidence{Source: EvidenceProbe, Detail: row + " named no private repository"}}, nil
	}
	repo := githubRepoRef(rows[0].FullName)
	if err := githubCheckRepo(repo); err != nil {
		return RepoRef{}, verdict{}, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, err)
	}
	return repo, verdict{s: SupportYes, ev: Evidence{
		Source: EvidenceProbe,
		Detail: row + " named the private repository " + resp.Quote(rows[0].FullName).String(),
	}}, nil
}

// probeNeed reads need against repo: a 2xx holds it, and only a refusal
// naming the permission the token lacks ([CodeScopeInsufficient]) does not.
// Any other 403, a 404 or a 410 is unknown, since a feature switched off on
// the repository or an organization policy answers them too; a source failure
// or any other failure ends the probe.
func (c *githubClient) probeNeed(ctx context.Context, op string, repo RepoRef, need string) (verdict, error) {
	rest, ok := githubProbeRoute(need)
	if !ok {
		return verdict{s: SupportUnknown, ev: Evidence{
			Source: EvidenceDefault,
			Detail: "the probe reads a permission in its table at read level only: no read proves a write",
		}}, nil
	}
	var query url.Values
	if rest != "" {
		query = url.Values{githubKeyPerPage: {"1"}}
	}
	resp, err := c.core.Do(ctx, declare(c.core, "GET /repos/{owner}/{repo}"+rest, &transport.Request{
		Op: op, Method: http.MethodGet, Path: githubRepoRoute(repo, rest), Query: query, Page: 1,
	}))
	c.noteResponse(resp)
	var fe *transport.Failure
	switch {
	case err == nil:
		return verdict{s: SupportYes, ev: Evidence{Source: EvidenceProbe, Detail: "the permission's read route answered"}}, nil
	case !githubAsForgeError(err, &fe) || fe.Source:
	case fe.Code == codes.ScopeInsufficient:
		return verdict{s: SupportNo, ev: Evidence{Source: EvidenceProbe, Detail: "the permission's read route was refused for a permission the token lacks"}}, nil
	case fe.Kind == codes.KindForbidden:
		return verdict{s: SupportUnknown, ev: Evidence{Source: EvidenceProbe, Detail: "the permission's read route was refused without naming a permission the token lacks, which a repository feature or an organization policy answers too"}}, nil
	case fe.Kind == codes.KindNotFound:
		return verdict{s: SupportUnknown, ev: Evidence{Source: EvidenceProbe, Detail: "the permission's read route answered not found, which a feature switched off answers too"}}, nil
	}
	return verdict{}, err
}
