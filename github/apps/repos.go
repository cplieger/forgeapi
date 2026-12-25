package apps

import (
	"context"
	"net/http"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// wireRepos is one page of an installation's repositories.
type wireRepos struct {
	Repositories []seam.GitHubRepoRecord `json:"repositories"`
	TotalCount   int                     `json:"total_count"`
}

// repoRows decodes a repository page with the base repository decoder,
// stating GitHub's total so [forgeapi.ListAll] holds every page to it.
func repoRows(x *seam.Conn) func(seam.Answer, *wireRepos) (seam.Rows[forgeapi.Repository], error) {
	return func(_ seam.Answer, w *wireRepos) (seam.Rows[forgeapi.Repository], error) {
		rows := make([]forgeapi.Repository, 0, len(w.Repositories))
		for i := range w.Repositories {
			if repo, ok := x.DecodeGitHubRepo(&w.Repositories[i]); ok {
				rows = append(rows, repo)
			}
		}
		return seam.Rows[forgeapi.Repository]{Items: rows, Answered: len(w.Repositories), Total: &w.TotalCount}, nil
	}
}

// ListInstallationRepos is one page of the repositories the installation
// c's token belongs to reaches, paged as every list; [forgeapi.ListAll]
// keyed by [forgeapi.Repository.ForgeID] walks it whole. A token narrowed to
// named repositories lists only those, so c's source must report the
// installation's whole grant for its token (a creds App source whose grant
// names no repository does); on any other source each attempt is refused
// [forgeapi.CodeRequestInvalid] with nothing sent.
//
// Per forge:
//
//	GitHub   GET /installation/repositories, under an installation token whose source reports the installation's whole grant; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Attempt.Variant] names:
//
//	apps.ListInstallationRepos  GitHub core, estimate 1, 1 point
func ListInstallationRepos(ctx context.Context, c *forgeapi.Client, opts ...forgeapi.ListOption) (_ forgeapi.Page[forgeapi.Repository], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	return seam.List(ctx, x, opListInstallationRepos, &seam.Call{}, opts, repoRows(x))
}

// ReadInstallationRepo is repository id as the installation c's token
// belongs to reaches it, on the source rule [ListInstallationRepos] states.
// The repository is read under the installation token. GitHub serves a
// public repository to any token, so a public one is then asked of the App:
// its installation is read under the App's JWT, which c's source signs with
// its own App key. A repository GitHub answers 404 for, and a public one
// whose installation lookup answers 404 or names another installation, is
// outside the installation or deleted, [forgeapi.KindNotFound] with
// [forgeapi.CodeGone].
//
// Per forge:
//
//	GitHub   GET /repositories/{id}, under an installation token whose source reports the installation's whole grant, a 404 read as a repository gone; on a public repository, then GET /repos/{owner}/{repo}/installation, under the App's JWT the source signs with its App key, a 404 or another installation's id read as a repository gone; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 3 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Attempt.Variant] names:
//
//	apps.ReadInstallationRepo  GitHub core, estimate 1, 1 point
func ReadInstallationRepo(ctx context.Context, c *forgeapi.Client, id int64) (_ forgeapi.Repository, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := installationCall(id)
	if err != nil {
		return forgeapi.Repository{}, err
	}
	call.Answers = []int{http.StatusNotFound}
	var w seam.GitHubRepoRecord
	a, err := x.Read(ctx, opReadInstallationRepo, call, &w)
	if err != nil {
		return forgeapi.Repository{}, err
	}
	if a.Status == http.StatusNotFound {
		return forgeapi.Repository{}, a.Refuse(forgeapi.CodeGone, seam.Say("the installation reaches no repository by this id"))
	}
	repo, ok := x.DecodeGitHubRepo(&w)
	if !ok || repo.ForgeID != id {
		return forgeapi.Repository{}, a.Refuse(forgeapi.CodeAnswerMismatch, seam.Say("the answer names another repository than the id asked for"))
	}
	if repo.Visibility == forgeapi.VisibilityPrivate || repo.Visibility == forgeapi.VisibilityInternal {
		return repo, nil
	}
	if err := held(ctx, x, repo.Ref); err != nil {
		return forgeapi.Repository{}, err
	}
	return repo, nil
}

// held refuses a public repository the installation does not hold, nil for
// one it does: GitHub serves a public repository's record without the
// installation's permissions
// (https://docs.github.com/en/rest/authentication/permissions-required-for-github-apps),
// so only the App's installation lookup tells
// (https://docs.github.com/en/rest/apps/apps#get-a-repository-installation-for-the-authenticated-app).
func held(ctx context.Context, x *seam.Conn, ref forgeapi.RepoRef) error {
	segments, err := seam.RepoSegments(ref)
	if err != nil {
		return err
	}
	var w struct {
		ID int64 `json:"id"`
	}
	call := &seam.Call{Row: "GET /repos/{owner}/{repo}/installation", Segments: segments, Answers: []int{http.StatusNotFound}}
	a, own, err := x.ReadAsApp(ctx, opReadInstallationRepo, call, &w)
	switch {
	case err != nil:
		return err
	case a.Status == http.StatusNotFound || w.ID > 0 && w.ID != own:
		return a.Refuse(forgeapi.CodeGone, seam.Say("the installation does not hold this public repository"))
	case w.ID < 1:
		return a.Refuse(forgeapi.CodeAnswerMismatch, seam.Say("the installation lookup names no installation"))
	}
	return nil
}
