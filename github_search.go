package forgeapi

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/relay"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubSearchPrefix opens the continuation the cross-repository searches
// mint. It carries a fact more than a position: the rows the walk has been
// served, which a page ending short of the search's stated total reports in
// [PartialResultWindow]'s count.
const githubSearchPrefix = "s"

// githubMaxSearchServed bounds the served count a search continuation is
// decoded with, so a forged count cannot overflow the walk's sum.
const githubMaxSearchServed = 1 << 30

// errGitHubSearchNull is a search document answering no search object.
var errGitHubSearchNull = errors.New("the search document answered no search object")

// githubSearchQuery is a cross-repository search's query: the item type; the
// owner's repositories under an owner scope; the pull requests asking for the
// account's own review, the items it is assigned to or, with no owner, the
// ones it opened; the state, where a closed pull request is one not merged; and
// the last update
// (https://docs.github.com/en/search-github/searching-on-github/searching-issues-and-pull-requests).
func githubSearchQuery(itemType string, set *transport.ListSettings) string {
	query := "type:" + itemType
	if set.OwnerSet {
		query += " user:" + set.Owner
	}
	switch {
	case set.ReviewRequested:
		query += " user-review-requested:@me"
	case set.Assigned:
		query += " assignee:@me"
	case !set.OwnerSet:
		query += " author:@me"
	}
	query += githubSearchStates[set.State]
	if set.State == transport.ListStateClosed && itemType != memberIssue {
		query += " is:unmerged"
	}
	if set.UpdatedSinceSet {
		query += " updated:>=" + set.UpdatedSince.Format(time.RFC3339)
	}
	return query
}

// githubSearchStates is the search's qualifier for each state filter, none for
// every state.
var githubSearchStates = map[transport.ListState]string{
	transport.ListStateOpen: " state:open", transport.ListStateClosed: " state:closed", transport.ListStateMerged: " is:merged",
}

func (c *githubClient) listMyIssues(ctx context.Context, opts ...ListOption) (Page[Issue], error) {
	const op = "ListMyIssues"
	set, err := githubListOptions(opts)
	if err == nil {
		err = acrossListing(&set, op)
	}
	if err != nil {
		return Page[Issue]{}, err
	}
	ctx = call(ctx, c.core, op, listVariantOf(op, &set))
	pc := c.core.PageCall(transport.CallName{Op: op, Scope: RepoRef{}.Encode()}, &set)
	after, served, err := githubDecodeSearchAfter(pc, Cursor(set.After))
	if err != nil {
		return Page[Issue]{}, err
	}
	if bounded, ok := c.unpagedList[Issue](Cursor(set.After)); ok {
		bounded.Indexed = true
		return bounded, nil
	}
	var payload githubwire.DocIssuePayload
	result, err := c.execute(ctx, op, githubwire.IssueMine, map[string]any{
		"q":            githubSearchQuery(memberIssue, &set),
		githubVarFirst: min(set.PageBound, githubwire.RepoOwnedPageCeiling),
		githubVarAfter: githubNullableString(after),
		varLastWords:   set.LastWords,
	}, &payload)
	if err != nil {
		return Page[Issue]{}, err
	}
	search := payload.Search
	ex := transport.Document(http.MethodPost)
	switch {
	case search == nil:
		return Page[Issue]{}, c.core.FailBody(ctx, op, ex, result.Answer, errGitHubSearchNull)
	case search.IssueCount < 0:
		return Page[Issue]{}, c.core.Fail(ctx, op, ex, result.Answer, CodeValidation, codes.KindUpstream,
			"the search answered an issueCount below zero, which counts nothing")
	}
	items, err := c.searchedIssues(ctx, op, &result, search.Nodes)
	if err != nil {
		return Page[Issue]{}, err
	}
	served += len(items)
	next, err := c.searchNext(ctx, op, pc, result.Answer, search.PageInfo, after, served)
	if err != nil {
		return Page[Issue]{}, err
	}
	page := Page[Issue]{Items: items, Next: next, Indexed: true}
	switch {
	case result.Partial:
		page.Partial = c.partial(PartialGraphQLPartial, len(items))
	case page.Next == "" && search.IssueCount > served:
		page.Partial = c.partial(PartialResultWindow, served)
		page.Partial.OmittedAtLeast = search.IssueCount - served
	}
	return page, nil
}

func (c *githubClient) searchedIssues(ctx context.Context, op string, result *githubDocResult, nodes []*githubwire.DocSearchIssue) ([]Issue, error) {
	items := make([]Issue, 0, len(nodes))
	for _, node := range nodes {
		if node == nil || node.Typename != "Issue" {
			if !result.Partial {
				return nil, c.core.Fail(ctx, op, transport.Document(http.MethodPost), result.Answer, CodeValidation, codes.KindUpstream,
					"the search answered a row that is no Issue with no error beside it to say why")
			}
			continue
		}
		items = append(items, c.normalizeDocIssue(node))
	}
	return items, nil
}

// normalizeDocIssue is the search row normalizer; the row carries its own
// repository, a family-only reference where it named none.
func (c *githubClient) normalizeDocIssue(n *githubwire.DocSearchIssue) Issue {
	repo := RepoRef{Family: FamilyGitHub}
	var repoID int64
	if n.Repository != nil && n.Repository.NameWithOwner != "" {
		repo, repoID = githubRepoRef(n.Repository.NameWithOwner), n.Repository.DatabaseID
	}
	out := Issue{
		Ref: IssueRef{Number: n.Number}, Repo: repo, RepoForgeID: repoID, ForgeID: n.DatabaseID, Title: n.Title, Body: n.Body, WebURL: n.URL,
		CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt, ClosedAt: timeOf(n.ClosedAt),
		BodyEditedAt: timeOf(n.LastEditedAt), PublishedAt: timeOf(n.PublishedAt), Comments: CountUnknown,
		State:       githubMapped(c, "issue state (document)", n.State, githubIssueRecordStates),
		CloseReason: githubMapped(c, "issue state reason (document)", n.StateReason, githubCloseReasons),
		Locked:      n.Locked,
		LockReason:  githubMapped(c, "issue lock reason (document)", n.ActiveLockReason, githubLockReasons),
	}
	if n.Author != nil {
		out.Author = n.Author.Login
		out.AuthorKind = githubMapped(c, "author type (document)", n.Author.Typename, githubAccountKinds)
	}
	if n.Labels != nil {
		out.Labels = githubLabels(n.Labels.Nodes)
	}
	out.Assignees, out.AssigneesCut = githubAssignees(n.Assignees)
	if n.Comments != nil {
		out.Comments = n.Comments.TotalCount
	}
	out.LastWords = c.lastWords(n.LastComments)
	if n.IssueType != nil {
		out.TypeName = n.IssueType.Name
	}
	if d := n.DuplicateOf; d != nil && d.Repository != nil && d.Repository.DatabaseID > 0 && d.Number > 0 {
		out.DuplicateOf = IssueLink{RepoForgeID: d.Repository.DatabaseID, Ref: IssueRef{Number: d.Number}}
	}
	return out
}

// searchNext is the continuation one search page mints, empty where the
// connection ends there ([readPageInfo], after the cursor after): the rows
// the walk has been served, this page's included, beside the connection's
// own position.
func (c *githubClient) searchNext(ctx context.Context, op string, call transport.PageCall, answer *transport.Response, info relay.PageInfo, after string, served int) (Cursor, error) {
	position, err := readPageInfo(ctx, c.core, op, answer, info, after)
	if err != nil || position == "" {
		return "", err
	}
	next, err := call.MintUpstream(ctx, transport.Document(http.MethodPost), answer, transport.UpstreamPosition{Prefix: githubSearchPrefix, Fields: []string{strconv.Itoa(served)}, Token: position})
	return Cursor(next), err
}

func githubDecodeSearchAfter(call transport.PageCall, c Cursor) (position string, served int, err error) {
	if c == "" {
		return "", 0, nil
	}
	if invalid := ValidateCursor(c); invalid != nil {
		return "", 0, invalid
	}
	if !strings.HasPrefix(string(c), githubSearchPrefix) {
		return "", 0, transport.Local(CodeCursorInvalid,
			"continuation is not in the encoding of this family's cross-repository searches")
	}
	fields, err := call.ResumePosition(transport.Cursor(c), githubSearchPrefix, 2)
	if err != nil {
		return "", 0, err
	}
	served, notCount := strconv.Atoi(fields[0])
	if notCount != nil || served < 0 || served > githubMaxSearchServed {
		return "", 0, transport.Local(CodeCursorInvalid, "continuation's served count is not a number in range")
	}
	raw, notPosition := base64.RawURLEncoding.DecodeString(fields[1])
	if notPosition != nil || len(raw) == 0 {
		return "", 0, transport.Local(CodeCursorInvalid, "continuation's forge cursor field is empty or not base64url")
	}
	return string(raw), served, nil
}

// githubSearchPullsPath is where the search document answers its rows.
var githubSearchPullsPath = []string{"search", githubNodes}

func (c *githubClient) listMyPRs(ctx context.Context, opts ...ListOption) (Page[PullRequest], error) {
	const op = "ListMyPRs"
	set, err := githubListOptions(opts)
	if err == nil {
		err = myPRsListing(&set, op)
	}
	if err != nil {
		return Page[PullRequest]{}, err
	}
	ctx = call(ctx, c.core, op, listVariantOf(op, &set))
	pc := c.core.PageCall(transport.CallName{Op: op, Scope: RepoRef{}.Encode()}, &set)
	after, served, err := githubDecodeSearchAfter(pc, Cursor(set.After))
	if err != nil {
		return Page[PullRequest]{}, err
	}
	if bounded, ok := c.unpagedList[PullRequest](Cursor(set.After)); ok {
		bounded.Indexed = true
		return bounded, nil
	}
	var payload githubwire.DocPullSearchPayload
	result, err := c.execute(ctx, op, c.edition(githubwire.PRMine, githubwire.PRMineEnterprise), map[string]any{
		"q":            githubSearchQuery("pr", &set),
		githubVarFirst: githubPullsPage(&set, githubwire.PRMinePageCeiling),
		githubVarAfter: githubNullableString(after),
		varMergeState:  !set.SkipMergeState, varReviews: !set.SkipReviews, varLastWords: set.LastWords,
	}, &payload)
	if err != nil {
		return Page[PullRequest]{}, err
	}
	search, ex := payload.Search, transport.Document(http.MethodPost)
	switch {
	case search == nil:
		return Page[PullRequest]{}, c.core.FailBody(ctx, op, ex, result.Answer, errGitHubSearchNull)
	case search.IssueCount < 0:
		return Page[PullRequest]{}, c.core.Fail(ctx, op, ex, result.Answer, CodeValidation, codes.KindUpstream,
			"the search answered an issueCount below zero, which counts nothing")
	}
	items, beside, err := c.searchedPulls(ctx, op, &result, search.Nodes, &set)
	if err != nil {
		return Page[PullRequest]{}, err
	}
	served += len(items)
	next, err := c.searchNext(ctx, op, pc, result.Answer, search.PageInfo, after, served)
	if err != nil {
		return Page[PullRequest]{}, err
	}
	page := Page[PullRequest]{Items: items, Next: next, Indexed: true}
	switch {
	case beside:
		page.Partial = c.partial(PartialGraphQLPartial, len(items))
	case page.Next == "" && search.IssueCount > served:
		page.Partial = c.partial(PartialResultWindow, served)
		page.Partial.OmittedAtLeast = search.IssueCount - served
	}
	return page, nil
}

// searchedPulls is a search page's pull request rows, each at the
// repository it names and folded as [githubClient.listPRs] folds its own,
// and whether the page lost a row or carries an error no published row
// does ([githubPlacement.beside]); or the refusal of a row naming no
// repository with no error to say why.
func (c *githubClient) searchedPulls(ctx context.Context, op string, result *githubDocResult, nodes []*githubwire.DocSearchPull, set *transport.ListSettings) ([]PullRequest, bool, error) {
	at := githubPlace(result.Errors, githubSearchPullsPath, true)
	items := make([]PullRequest, 0, len(nodes))
	dropped := map[int]bool{}
	for i, node := range nodes {
		if node == nil || node.Typename != "PullRequest" || node.Repository == nil || node.Repository.DatabaseID <= 0 {
			if !result.Partial {
				return nil, false, c.core.Fail(ctx, op, transport.Document(http.MethodPost), result.Answer, CodeValidation, codes.KindUpstream,
					"the search answered a row that is no pull request of a named repository with no error beside it to say why")
			}
			dropped[i] = true
			continue
		}
		item := c.normalizePull(&node.DocPull, githubRepoRef(node.Repository.NameWithOwner), node.Repository.DatabaseID)
		var fold githubCheckFold
		if err := c.addHead(ctx, op, result.Answer, &fold, &node.DocPull, at.stop(i)); err != nil {
			return nil, false, err
		}
		c.applyChecks(&item, &fold, at.stop(i), false)
		unread(&item, set)
		items = append(items, item)
	}
	return items, len(dropped) > 0 || at.beside(func(row int) bool { return row < len(nodes) && !dropped[row] }), nil
}
