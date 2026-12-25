package apps

import (
	"context"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// wireUserInstallations is one page of an App user token's installations.
type wireUserInstallations struct {
	Installations []wireInstallation `json:"installations"`
	TotalCount    int                `json:"total_count"`
}

// ListUserInstallations is one page of the installations of the App whose
// user token c's credential is, on the accounts that user can reach.
// [forgeapi.WithPageBound] and [forgeapi.WithAfter] page it, and
// [forgeapi.ListAll] walks it.
//
// Per forge:
//
//	GitHub   GET /user/installations, under an App user token; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	apps.ListUserInstallations  GitHub core, estimate 1, 1 point
func ListUserInstallations(ctx context.Context, c *forgeapi.Client, opts ...forgeapi.ListOption) (_ forgeapi.Page[Installation], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	return seam.List(ctx, x, opListUserInstallations, &seam.Call{}, opts,
		func(_ seam.Answer, w *wireUserInstallations) (seam.Rows[Installation], error) {
			return seam.Rows[Installation]{Items: installations(x, w.Installations), Answered: len(w.Installations), Total: &w.TotalCount}, nil
		})
}

// ListUserInstallationRepos is one page of the repositories installation id
// reaches that the App user token c's credential is can reach.
// [forgeapi.WithPageBound] and [forgeapi.WithAfter] page it, and
// [forgeapi.ListAll] walks it.
//
// Per forge:
//
//	GitHub   GET /user/installations/{installation_id}/repositories, under an App user token; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	apps.ListUserInstallationRepos  GitHub core, estimate 1, 1 point
func ListUserInstallationRepos(ctx context.Context, c *forgeapi.Client, id int64, opts ...forgeapi.ListOption) (_ forgeapi.Page[forgeapi.Repository], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := installationCall(id)
	if err != nil {
		return forgeapi.Page[forgeapi.Repository]{}, err
	}
	return seam.List(ctx, x, opListUserInstallationRepos, call, opts, repoRows(x))
}

// InstallationRepo names one repository of one installation.
type InstallationRepo struct {
	// Installation is the installation's id.
	Installation int64
	// Repo is the repository's id.
	Repo int64
}

// segments is r as its two route segments, or the refusal of an id that is
// not positive.
func (r InstallationRepo) segments() ([]string, error) {
	installation, err := seam.ID(r.Installation)
	if err != nil {
		return nil, err
	}
	repo, err := seam.ID(r.Repo)
	if err != nil {
		return nil, err
	}
	return []string{installation, repo}, nil
}

// AddUserInstallationRepo adds repository r.Repo to installation
// r.Installation, an installation on selected repositories, under the App
// user token c's credential is, which needs admin access to the
// repository.
//
// Per forge:
//
//	GitHub   PUT /user/installations/{installation_id}/repositories/{repository_id}, under an App user token; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	apps.AddUserInstallationRepo  GitHub core, estimate 1, 5 points
func AddUserInstallationRepo(ctx context.Context, c *forgeapi.Client, r InstallationRepo) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	segments, err := r.segments()
	if err != nil {
		return err
	}
	_, err = x.Write(ctx, opAddUserInstallationRepo, &seam.Call{Segments: segments}, nil)
	return err
}

// RemoveUserInstallationRepo removes repository r.Repo from installation
// r.Installation under the App user token c's credential is. GitHub
// refuses, [forgeapi.CodeValidation], an installation on every repository
// and the removal of its last one.
//
// Per forge:
//
//	GitHub   DELETE /user/installations/{installation_id}/repositories/{repository_id}, under an App user token; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	apps.RemoveUserInstallationRepo  GitHub core, estimate 1, 5 points
func RemoveUserInstallationRepo(ctx context.Context, c *forgeapi.Client, r InstallationRepo) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	segments, err := r.segments()
	if err != nil {
		return err
	}
	_, err = x.Write(ctx, opRemoveUserInstallationRepo, &seam.Call{Segments: segments}, nil)
	return err
}
