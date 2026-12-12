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
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	apps.ListInstallationRepos  GitHub core, estimate 1, 1 point
func ListInstallationRepos(ctx context.Context, c *forgeapi.Client, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Repository], error) {
	x := seam.Of(c)
	return seam.List(ctx, x, opListInstallationRepos, &seam.Call{}, opts, repoRows(x))
}

// ReadInstallationRepo is repository id as the installation c's token
// belongs to reaches it, on the source rule [ListInstallationRepos] states.
// A repository GitHub answers 404 for is outside the installation or
// deleted, [forgeapi.KindNotFound] with [forgeapi.CodeGone]. GitHub serves
// a public repository to any token, so a public one answers whether or not
// the installation holds it: only a private repository a whole walk lacks
// is proved gone by this read.
//
// Per forge:
//
//	GitHub   GET /repositories/{id}, under an installation token whose source reports the installation's whole grant, a 404 read as a repository gone; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	apps.ReadInstallationRepo  GitHub core, estimate 1, 1 point
func ReadInstallationRepo(ctx context.Context, c *forgeapi.Client, id int64) (forgeapi.Repository, error) {
	call, err := installationCall(id)
	if err != nil {
		return forgeapi.Repository{}, err
	}
	call.Answers = []int{http.StatusNotFound}
	x := seam.Of(c)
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
	return repo, nil
}
