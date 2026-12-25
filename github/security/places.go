package security

import (
	"context"
	"net/url"
	"strconv"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// InstanceFilter narrows [ListInstances] to one analysis: a Git reference's,
// the default branch's where empty, or a pull request's, none where 0.
type InstanceFilter struct {
	Ref string
	PR  int
}

// locationKinds is secret scanning's location type spellings
// (https://docs.github.com/en/rest/secret-scanning/secret-scanning#list-locations-for-a-secret-scanning-alert).
var locationKinds = map[string]LocationKind{
	"commit": LocationCommit, "wiki_commit": LocationWikiCommit,
	"issue_title": LocationIssueTitle, "issue_body": LocationIssueBody, "issue_comment": LocationIssueComment,
	"discussion_title": LocationDiscussionTitle, "discussion_body": LocationDiscussionBody, "discussion_comment": LocationDiscussionComment,
	"pull_request_title": LocationPullRequestTitle, "pull_request_body": LocationPullRequestBody,
	"pull_request_comment": LocationPullRequestComment, "pull_request_review": LocationPullRequestReview,
	"pull_request_review_comment": LocationPullRequestReviewComment, "actions_log": LocationActionsLog,
}

// ListInstances is one page of every place code-scanning alert id in repo
// stands under filter, paged as every list, where [Finding.Instance] holds
// only the most recent.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/code-scanning/alerts/{alert_number}/instances; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	security.ListInstances  GitHub core, estimate 1, 1 point
func ListInstances(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, id string, filter InstanceFilter, opts ...forgeapi.ListOption) (_ forgeapi.Page[Instance], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	segments, err := target(repo, ClassCode, id)
	if err != nil {
		return forgeapi.Page[Instance]{}, err
	}
	query := url.Values{}
	if filter.Ref != "" {
		query.Set("ref", filter.Ref)
	}
	if filter.PR > 0 {
		query.Set("pr", strconv.Itoa(filter.PR))
	}
	return seam.List(ctx, x, opListInstances, &seam.Call{Segments: segments, Query: query}, opts,
		func(_ seam.Answer, w *[]wireInstance) (seam.Rows[Instance], error) {
			rows := make([]Instance, 0, len(*w))
			for i := range *w {
				rows = append(rows, instance(x, &(*w)[i]))
			}
			return seam.Rows[Instance]{Items: rows, Answered: len(*w)}, nil
		})
}

// ListLocations is one page of every place secret alert id in repo was
// found, paged as every list, where [Finding.Location] holds only the first
// and [Secret.MoreLocations] says whether there are others.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/secret-scanning/alerts/{alert_number}/locations; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	security.ListLocations  GitHub core, estimate 1, 1 point
func ListLocations(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, id string, opts ...forgeapi.ListOption) (_ forgeapi.Page[Location], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	segments, err := target(repo, ClassSecret, id)
	if err != nil {
		return forgeapi.Page[Location]{}, err
	}
	return seam.List(ctx, x, opListLocations, &seam.Call{Segments: segments}, opts,
		func(_ seam.Answer, w *[]wireLocation) (seam.Rows[Location], error) {
			rows := make([]Location, 0, len(*w))
			for i := range *w {
				l := secretLocation(x, &(*w)[i].Details)
				l.Kind = mapped(x, seam.Say("secret scanning location type"), locationKinds, (*w)[i].Type)
				rows = append(rows, l)
			}
			return seam.Rows[Location]{Items: rows, Answered: len(*w)}, nil
		})
}
