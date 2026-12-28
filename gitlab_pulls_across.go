package forgeapi

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// gitlabAcrossPull is one cross-repository merge request row: the row
// normalized, its source project's id where that is a fork, and its
// reviewers' ids.
type gitlabAcrossPull struct {
	item      PullRequest
	reviewers []int64
	fork      int64
}

// gitlabReadableMRs keeps the projects that have merge requests on and, where
// they are for members alone, a member asking
// (app/finders/projects_finder.rb, by_feature_availability).
const gitlabReadableMRs projectFilter = "with_merge_requests_enabled"

// gitlabPullsAcross is the merge request kind of the cross-repository walks.
// GitLab answers 403 for the merge requests of a project that has them
// switched off or for its members alone, where it answers an empty list for
// its issues (lib/api/merge_requests.rb, lib/api/issues.rb).
func gitlabPullsAcross(c *gitlabClient) gitlabAcross[gitlabwire.RestPullRow, gitlabAcrossPull] {
	return gitlabAcross[gitlabwire.RestPullRow, gitlabAcrossPull]{segment: "/merge_requests", list: "the merge request list", readable: gitlabReadableMRs, normalize: func(r *gitlabwire.RestPullRow, home RepoRef) gitlabAcrossPull {
		if home.Selector == "" {
			home = gitlabReferenced(r.References)
		}
		out := gitlabAcrossPull{item: c.normalizeRESTPull(r, home)}
		if r.SourceProjectID != nil && *r.SourceProjectID != r.TargetProjectID {
			out.fork = *r.SourceProjectID
		}
		for _, u := range r.Reviewers {
			out.reviewers = append(out.reviewers, u.ID)
		}
		return out
	}}
}

func (c *gitlabClient) listMyPRs(ctx context.Context, opts ...ListOption) (Page[PullRequest], error) {
	const op = "ListMyPRs"
	set, err := gitlabListing(opts)
	if err == nil {
		err = myPRsListing(&set, op)
	}
	if err != nil {
		return Page[PullRequest]{}, err
	}
	ctx = call(ctx, c.core, op, listVariantOf(op, &set))
	filter := gitlabItemFilter(&set)
	switch {
	case set.ReviewRequested:
		filter.Set("scope", "reviews_for_me")
	case set.Assigned:
		filter.Set("scope", gitlabAssignedToMe)
	}
	var page Page[gitlabAcrossPull]
	if set.OwnerSet {
		page, err = ownerItems(ctx, c, op, &set, gitlabPullsAcross(c), filter)
	} else {
		page, err = c.myPRsPage(ctx, op, &set, filter)
	}
	if err != nil {
		return Page[PullRequest]{}, err
	}
	return c.acrossPulls(ctx, op, &page, &set)
}

// myPRsPage is one page of the instance-wide merge request list: the
// token's own, or those filter asks for.
func (c *gitlabClient) myPRsPage(ctx context.Context, op string, set *transport.ListSettings, filter url.Values) (Page[gitlabAcrossPull], error) {
	query, walk, err := c.restQuery(op, RepoRef{}, set)
	if err != nil {
		return Page[gitlabAcrossPull]{}, err
	}
	if bounded, ok := c.unpagedList[gitlabAcrossPull](walk.here()); ok {
		return bounded, nil
	}
	query.Set("scope", "created_by_me")
	maps.Copy(query, filter)
	return acrossPage(ctx, c, op, gitlabPullsAcross(c), "GET /merge_requests", []transport.Part{transport.Literal("/merge_requests")}, query, walk)
}

// acrossPulls is page's merge requests with each fork row's source project
// named, one project read per distinct fork, whether each row asks for the
// token's own review, and what set asked not to read answered unknown.
func (c *gitlabClient) acrossPulls(ctx context.Context, op string, page *Page[gitlabAcrossPull], set *transport.ListSettings) (Page[PullRequest], error) {
	out := Page[PullRequest]{Next: page.Next, Partial: page.Partial, Total: page.Total, Items: make([]PullRequest, 0, len(page.Items))}
	forks := map[int64]RepoRef{}
	var account int64
	if slices.ContainsFunc(page.Items, func(r gitlabAcrossPull) bool { return len(r.reviewers) > 0 }) && !c.core.Anonymous() {
		var err error
		if account, err = c.accountID(ctx, op); err != nil {
			return Page[PullRequest]{}, err
		}
	}
	for i := range page.Items {
		row := &page.Items[i]
		if row.fork != 0 {
			ref, seen := forks[row.fork]
			if !seen {
				var err error
				if ref, err = c.forkPath(ctx, op, row.fork); err != nil {
					return Page[PullRequest]{}, err
				}
				forks[row.fork] = ref
			}
			row.item.SourceRepo = ref
		}
		row.item.ReviewRequested = account != 0 && slices.Contains(row.reviewers, account)
		unread(&row.item, set)
		out.Items = append(out.Items, row.item)
	}
	return worded(out, set.LastWords, c.pullWords(ctx, op))
}

// forkPath is the project of id id, the zero reference where the token
// cannot read it, as for a deleted or private fork.
func (c *gitlabClient) forkPath(ctx context.Context, op string, id int64) (RepoRef, error) {
	var record gitlabwire.RestProject
	_, err := c.readJSON(transport.Asking(ctx, gitlabUnreadable), op, "GET /projects/{id}", []transport.Part{transport.Literal("/projects/"), transport.Segment(strconv.FormatInt(id, 10))}, &record)
	var fe *transport.Failure
	switch {
	case err == nil && ValidateSelector(FamilyGitLab, record.PathWithNamespace) == nil:
		return gitlabRepoRef(record.PathWithNamespace), nil
	case err == nil, errors.As(err, &fe) && (fe.Kind == codes.KindNotFound || fe.Kind == codes.KindForbidden):
		return RepoRef{}, nil
	}
	return RepoRef{}, err
}

// gitlabUnreadable is the refusals GitLab answers for a project the token's
// user cannot see. A scope the token lacks is its owner's to mend.
func gitlabUnreadable(kind codes.Kind, code string, at *transport.Response) bool {
	return at != nil && (kind == codes.KindNotFound || kind == codes.KindForbidden && code != CodeScopeInsufficient)
}

// accountID is the token's own user id, read with GET /user once per
// connection.
func (c *gitlabClient) accountID(ctx context.Context, op string) (int64, error) {
	c.mu.Lock()
	held := c.account
	c.mu.Unlock()
	if held > 0 {
		return held, nil
	}
	var user gitlabwire.RestUser
	resp, err := c.readJSON(ctx, op, "GET /user", []transport.Part{transport.Literal("/user")}, &user)
	if err != nil {
		return 0, err
	}
	if user.ID <= 0 {
		return 0, c.core.FailBody(ctx, op, transport.REST(http.MethodGet), resp, errNoAccountID)
	}
	c.holdAccount(user.ID)
	return user.ID, nil
}

// holdAccount records id as the token's own user id.
func (c *gitlabClient) holdAccount(id int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.account = id
}

// normalizeRESTPull is the merge request list row normalizer at repo. A
// list row carries no head pipeline and no approvals, and GitLab rechecks
// mergeability only on a single read, so its merge block is the status it
// last stored.
func (c *gitlabClient) normalizeRESTPull(r *gitlabwire.RestPullRow, repo RepoRef) PullRequest {
	out := PullRequest{
		Ref: PRRef{Number: r.IID}, Repo: repo, RepoForgeID: r.ProjectID, Title: r.Title, Body: r.Description,
		SourceBranch: r.SourceBranch, TargetBranch: r.TargetBranch, WebURL: r.WebURL, HeadSHA: r.SHA,
		Labels: gitlabLabels(r.Labels), Assignees: loginsOf(r.Assignees, gitlabLogin), Comments: countOf(r.UserNotesCount), CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		MergedAt: timeOf(r.MergedAt), ClosedAt: timeOf(r.ClosedAt), PreparedAt: timeOf(r.PreparedAt), MergeAfter: timeOf(r.MergeAfter),
		Draft: r.Draft, State: memberOf(c.core, "merge request state (rest)", transport.FoldASCII(r.State), gitlabPRStates),
		Action: ActionState{
			Mergeable: SupportUnknown, Checks: CheckUnknown, AutoMergeArmed: gitlabSupport(r.AutoMerge),
			MergeBlocked: memberOf(c.core, "detailed merge status (rest)", r.DetailedMergeStatus, gitlabMergeStatuses),
			Approvals:    CountUnknown, ChangesRequested: CountUnknown,
		},
	}
	if r.Author != nil {
		out.Author, out.AuthorKind = r.Author.Username, gitlabAccountKind(r.Author.Bot)
	}
	if r.SourceProjectID != nil && *r.SourceProjectID == r.TargetProjectID {
		out.SourceRepo = repo
	}
	return out
}
