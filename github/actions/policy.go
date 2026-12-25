package actions

import (
	"context"
	"fmt"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Enabled is which repositories of an organization may use
// repository-level self-hosted runners.
type Enabled int

// The Enabled members, the enabled_repositories enumeration of GitHub's
// self-hosted runner policy
// (https://docs.github.com/en/rest/actions/permissions#get-self-hosted-runners-settings-for-an-organization).
const (
	// EnabledUnknown is the zero value: GitHub sent no policy, or one outside
	// this table, which is counted and logged. [SetSelfHostedPolicy] refuses
	// it [forgeapi.CodeRequestInvalid] before any request.
	EnabledUnknown Enabled = iota
	// EnabledAll is every repository.
	EnabledAll
	// EnabledSelected is the repositories [SetSelfHostedRepos] names.
	EnabledSelected
	// EnabledNone is no repository.
	EnabledNone
)

// String returns the member's spelling: "unknown", or GitHub's "all",
// "selected" or "none".
func (e Enabled) String() string {
	switch e {
	case EnabledAll:
		return spellAll
	case EnabledSelected:
		return spellSelected
	case EnabledNone:
		return "none"
	case EnabledUnknown:
	}
	return nameUnknown
}

var _ fmt.Stringer = Enabled(0)

// SelfHostedPolicy is which repositories of organization org may use
// repository-level self-hosted runners. Where it answers
// [EnabledSelected], [ListSelfHostedRepos] lists them.
//
// Per forge:
//
//	GitHub   GET /orgs/{org}/actions/permissions/self-hosted-runners; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.SelfHostedPolicy  GitHub core, estimate 1, 1 point
func SelfHostedPolicy(ctx context.Context, c *forgeapi.Client, org string) (_ Enabled, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := orgCall(org)
	if err != nil {
		return EnabledUnknown, err
	}
	var w struct {
		Enabled string `json:"enabled_repositories"`
	}
	if _, err := x.Read(ctx, opSelfHostedPolicy, call, &w); err != nil {
		return EnabledUnknown, err
	}
	switch member(w.Enabled) {
	case spellAll:
		return EnabledAll, nil
	case spellSelected:
		return EnabledSelected, nil
	case EnabledNone.String():
		return EnabledNone, nil
	case "":
	default:
		x.Unmapped(seam.Say("self-hosted runner policy (rest)"), w.Enabled)
	}
	return EnabledUnknown, nil
}

// SetSelfHostedPolicy sets which repositories of organization org may use
// repository-level self-hosted runners. [EnabledUnknown] and a value no
// member holds are refused [forgeapi.CodeRequestInvalid] before any
// request.
//
// Per forge:
//
//	GitHub   PUT /orgs/{org}/actions/permissions/self-hosted-runners; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.SetSelfHostedPolicy  GitHub core, estimate 1, 5 points
func SetSelfHostedPolicy(ctx context.Context, c *forgeapi.Client, org string, e Enabled) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	if e.String() == nameUnknown {
		return seam.Invalid(seam.Say("the policy names no setting GitHub takes"))
	}
	call, err := orgCall(org)
	if err != nil {
		return err
	}
	call.Body = map[string]string{"enabled_repositories": e.String()}
	_, err = x.Write(ctx, opSetSelfHostedPolicy, call, nil)
	return err
}

// ListSelfHostedRepos is one page of the repositories of organization org
// an [EnabledSelected] policy lets use repository-level self-hosted runners.
// [forgeapi.WithPageBound] and [forgeapi.WithAfter] page it, and
// [forgeapi.ListAll] walks it.
//
// Per forge:
//
//	GitHub   GET /orgs/{org}/actions/permissions/self-hosted-runners/repositories; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.ListSelfHostedRepos  GitHub core, estimate 1, 1 point
func ListSelfHostedRepos(ctx context.Context, c *forgeapi.Client, org string, opts ...forgeapi.ListOption) (_ forgeapi.Page[forgeapi.Repository], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := orgCall(org)
	if err != nil {
		return forgeapi.Page[forgeapi.Repository]{}, err
	}
	return seam.List(ctx, x, opListSelfHostedRepos, call, opts, repoRows(x))
}

// SetSelfHostedRepos makes repoIDs the whole set of repositories of
// organization org an [EnabledSelected] policy lets use repository-level
// self-hosted runners, an empty repoIDs none.
//
// Per forge:
//
//	GitHub   PUT /orgs/{org}/actions/permissions/self-hosted-runners/repositories, the whole set of repository ids; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.SetSelfHostedRepos  GitHub core, estimate 1, 5 points
func SetSelfHostedRepos(ctx context.Context, c *forgeapi.Client, org string, repoIDs []int64) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := orgCall(org)
	if err != nil {
		return err
	}
	held, err := ids(repoIDs)
	if err != nil {
		return err
	}
	call.Body = map[string][]int64{"selected_repository_ids": held}
	_, err = x.Write(ctx, opSetSelfHostedRepos, call, nil)
	return err
}

// AddSelfHostedRepo adds repository repoID to the repositories of
// organization org an [EnabledSelected] policy lets use repository-level
// self-hosted runners.
//
// Per forge:
//
//	GitHub   PUT /orgs/{org}/actions/permissions/self-hosted-runners/repositories/{repository_id}; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.AddSelfHostedRepo  GitHub core, estimate 1, 5 points
func AddSelfHostedRepo(ctx context.Context, c *forgeapi.Client, org string, repoID int64) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := selfHostedRepoCall(org, repoID)
	if err != nil {
		return err
	}
	_, err = x.Write(ctx, opAddSelfHostedRepo, call, nil)
	return err
}

// RemoveSelfHostedRepo removes repository repoID from the repositories of
// organization org an [EnabledSelected] policy lets use repository-level
// self-hosted runners.
//
// Per forge:
//
//	GitHub   DELETE /orgs/{org}/actions/permissions/self-hosted-runners/repositories/{repository_id}; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.RemoveSelfHostedRepo  GitHub core, estimate 1, 5 points
func RemoveSelfHostedRepo(ctx context.Context, c *forgeapi.Client, org string, repoID int64) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := selfHostedRepoCall(org, repoID)
	if err != nil {
		return err
	}
	_, err = x.Write(ctx, opRemoveSelfHostedRepo, call, nil)
	return err
}

// selfHostedRepoCall is the call naming repository repoID in org's
// self-hosted runner policy.
func selfHostedRepoCall(org string, repoID int64) (*seam.Call, error) {
	repo, err := seam.ID(repoID)
	if err != nil {
		return nil, err
	}
	return orgCall(org, repo)
}
