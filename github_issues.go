package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubIssueStates is the issue routes' state parameter for each filter
// (https://docs.github.com/en/rest/issues/issues?apiVersion=2026-03-10#list-repository-issues).
var githubIssueStates = map[transport.ListState]string{
	transport.ListStateOpen: stateOpenName, transport.ListStateClosed: stateClosedName, transport.ListStateAll: memberAll,
}

// githubIssueRecordStates maps an issue record's state, the two the issue
// schema's state takes.
var githubIssueRecordStates = map[string]IssueState{stateOpenName: IssueStateOpen, stateClosedName: IssueStateClosed}

// githubCloseReasons maps an issue's state_reason, totally over the issue
// schema's enum in the 2026-03-10 description and the GraphQL
// IssueStateReason.
var githubCloseReasons = map[string]CloseReason{
	memberCompleted: CloseCompleted, memberNotPlan: CloseNotPlanned, memberDuplicate: CloseDuplicate, "reopened": CloseReopened,
}

// githubLockReasons maps an issue's lock reason, totally over the lock
// route's lock_reason enum in the 2026-03-10 description, which REST answers
// ("too heated"), and the GraphQL LockReason a document answers.
var githubLockReasons = map[string]LockReason{
	"off-topic": LockOffTopic, "too heated": LockTooHeated, memberResolved: LockResolved, memberSpam: LockSpam,
	"off_topic": LockOffTopic, "too_heated": LockTooHeated,
}

// githubAccountKinds maps an author's type, totally over the types
// implementing GraphQL's Actor interface, which REST spells the same.
var githubAccountKinds = map[string]AccountKind{
	memberUser: AccountKindUser, "bot": AccountKindBot, "organization": AccountKindOrganization,
	"mannequin": AccountKindMannequin, "enterpriseuseraccount": AccountKindEnterpriseUser,
}

// githubIssueQuery is a repository's issue list as set filters it.
func githubIssueQuery(set *transport.ListSettings) url.Values {
	query := url.Values{keyState: {githubIssueStates[set.State]}}
	if set.LabelsSet {
		query.Set("labels", strings.Join(set.Labels, ","))
	}
	if set.UpdatedSinceSet {
		// The route's own words are "updated after", so a second earlier.
		query.Set("since", set.UpdatedSince.Add(-time.Second).Format(time.RFC3339))
	}
	return query
}

func (c *githubClient) listIssues(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Issue], error) {
	const op = "ListIssues"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Page[Issue]{}, err
	}
	set, err := githubListOptions(opts)
	if err == nil {
		err = issueListing(&set, op)
	}
	if err != nil {
		return Page[Issue]{}, err
	}
	query := githubIssueQuery(&set)
	var rows []githubwire.RestIssue
	var items []Issue
	var moved githubRename
	req := &transport.Request{Op: op, Method: http.MethodGet, Path: githubRepoRoute(repo, "/issues"), Query: query, Into: &rows}
	next, partial, err := c.restList(ctx, "GET /repos/{owner}/{repo}/issues", repo.Encode(), &set, req, func(resp *transport.Response) (link.PageRows, error) {
		if stale := c.followMove(ctx, op, resp, nil, &moved); stale != nil {
			return link.PageRows{}, stale
		}
		home := repo
		if moved.to != nil {
			home = moved.to.Ref
		}
		items = make([]Issue, 0, len(rows))
		for i := range rows {
			if rows[i].PullRequest == nil {
				items = append(items, c.normalizeIssue(&rows[i], home))
			}
		}
		items, _ = updatedSince(items, &set, issueUpdated)
		return link.PageRows{Answered: len(rows)}, nil
	})
	if err != nil {
		return Page[Issue]{}, err
	}
	page := Page[Issue]{Items: items, Next: next, Partial: partial}
	if moved.read {
		page.Moved = &Move{ForgeID: moved.forgeID, To: moved.to}
	}
	return worded(page, set.LastWords, c.issueWords(ctx, op))
}

func (c *githubClient) readIssue(ctx context.Context, repo RepoRef, issue IssueRef, opts ...ReadOption) (Issue, error) {
	const op = "ReadIssue"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Issue{}, err
	}
	if err := checkIssueRef(issue); err != nil {
		return Issue{}, err
	}
	set, err := issueReadOptions(opts)
	if err != nil {
		return Issue{}, err
	}
	var record githubwire.RestIssue
	resp, err := c.readJSON(ctx, op, "GET /repos/{owner}/{repo}/issues/{number}", githubRepoRoute(repo, "/issues/"+strconv.Itoa(issue.Number)), nil, &record)
	home, err := c.issueHome(ctx, op, repo, resp, err)
	if err != nil {
		return Issue{}, err
	}
	if record.PullRequest != nil {
		return Issue{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, "", codes.KindNotFound,
			"the number names a pull request, and this operation reads issues alone")
	}
	return wordedOne(c.normalizeIssue(&record, home), set.lastWords, c.issueWords(ctx, op))
}

// issueHome is the repository one issue read's answer lives in: the one named,
// or the repository a transferred issue's hop names, which GitHub addresses
// by name where a renamed repository's hop is addressed by its id.
func (c *githubClient) issueHome(ctx context.Context, op string, repo RepoRef, resp *transport.Response, err error) (RepoRef, error) {
	if resp != nil && resp.Redirected && transport.ContextSentinel(err) == nil {
		if to := c.issueTransferredTo(resp); to != nil {
			return *to, err
		}
	}
	var moved githubRename
	if refused := c.repoAnswer(ctx, op, resp, err, &moved); refused != nil {
		return RepoRef{}, refused
	}
	return repo, nil
}

// issueTransferredTo is the repository of the issue route resp's last request
// went to, /repos/{owner}/{repo}/issues/{number}, nil for any other address.
func (c *githubClient) issueTransferredTo(resp *transport.Response) *RepoRef {
	rest, ok := c.core.EndedUnderAPI(resp)
	if !ok {
		return nil
	}
	parts := strings.Split(strings.TrimPrefix(rest, "/"), "/")
	if len(parts) != 5 || parts[0] != "repos" || parts[3] != memberIssues {
		return nil
	}
	owner, ownerErr := url.PathUnescape(parts[1])
	name, nameErr := url.PathUnescape(parts[2])
	selector := owner + "/" + name
	if ownerErr != nil || nameErr != nil || ValidateSelector(FamilyGitHub, selector) != nil {
		return nil
	}
	ref := githubRepoRef(selector)
	return &ref
}

// normalizeIssue is the issue record normalizer.
func (c *githubClient) normalizeIssue(r *githubwire.RestIssue, repo RepoRef) Issue {
	author, kind := c.restAuthor(r.User)
	out := Issue{
		Ref:         IssueRef{Number: r.Number},
		Repo:        repo,
		ForgeID:     r.ID,
		Title:       r.Title,
		Body:        r.Body,
		Author:      author,
		AuthorKind:  kind,
		WebURL:      r.WebURL,
		Labels:      githubLabels(r.Labels),
		Assignees:   loginsOf(r.Assignees, githubLogin),
		Comments:    countOf(r.Comments),
		CreatedAt:   r.CreatedAt,
		UpdatedAt:   r.UpdatedAt,
		ClosedAt:    timeOf(r.ClosedAt),
		State:       githubMapped(c, "issue state (rest)", r.State, githubIssueRecordStates),
		CloseReason: githubMapped(c, "issue state reason (rest)", r.StateReason, githubCloseReasons),
		Locked:      r.Locked,
		LockReason:  githubMapped(c, "issue lock reason (rest)", r.ActiveLockReason, githubLockReasons),
	}
	if r.Type != nil {
		out.TypeName = r.Type.Name
	}
	return out
}

// restAuthor is a REST record's author login and kind.
func (c *githubClient) restAuthor(u *githubwire.RestUser) (string, AccountKind) {
	if u == nil {
		return "", AccountKindUnknown
	}
	return u.Login, githubMapped(c, "author type (rest)", u.Type, githubAccountKinds)
}

func githubLogin(u *githubwire.RestUser) string { return u.Login }

// githubMapped is [memberOf] over GitHub's folded spelling.
func githubMapped[T ~int](c *githubClient, field, raw string, table map[string]T) T {
	return memberOf(c.core, field, githubMember(raw), table)
}

// githubLabels is the REST label normalizer.
func githubLabels(in []githubwire.RestLabel) []Label {
	if len(in) == 0 {
		return nil
	}
	out := make([]Label, 0, len(in))
	for i := range in {
		out = append(out, uncounted(&Label{Name: in[i].Name, Color: labelColor(in[i].Color), Description: in[i].Description, IsDefault: in[i].Default}))
	}
	return out
}

// countOf is a count a record may leave out, [CountUnknown] where it does.
func countOf(n *int) int {
	if n == nil {
		return CountUnknown
	}
	return *n
}

// timeOf is a time a record may send as null, zero where it does.
func timeOf(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}
