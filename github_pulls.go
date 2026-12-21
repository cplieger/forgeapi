package forgeapi

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubPRStates maps a pull request's state, totally over GitHub's
// PullRequestState (fpt schema: CLOSED, MERGED, OPEN).
var githubPRStates = map[string]PRState{stateOpenName: PRStateOpen, stateClosedName: PRStateClosed, memberMerged: PRStateMerged}

// githubPRListStates is the document's states argument for each filter, nil
// for every state.
var githubPRListStates = map[transport.ListState][]string{
	transport.ListStateOpen: {"OPEN"}, transport.ListStateClosed: {"CLOSED"}, transport.ListStateMerged: {"MERGED"},
}

// githubMergeStates maps a pull request's mergeStateStatus, totally over
// GitHub's MergeStateStatus (fpt schema), DRAFT included, which the schema
// marks deprecated. HAS_HOOKS is a clean merge on a branch with pre-receive
// hooks, so nothing blocks it.
var githubMergeStates = map[string]MergeBlockReason{
	"clean": MergeBlockNone, "has_hooks": MergeBlockNone, "dirty": MergeBlockConflicts, memberBehind: MergeBlockBehind,
	memberBlocked: MergeBlockBlocked, "unstable": MergeBlockChecksFailing, memberDraft: MergeBlockDraft, nameUnknown: MergeBlockUnknown,
}

// githubMergeable maps a pull request's mergeable, totally over GitHub's
// MergeableState (fpt schema: CONFLICTING, MERGEABLE, UNKNOWN).
var githubMergeable = map[string]Support{"mergeable": SupportYes, "conflicting": SupportNo, nameUnknown: SupportUnknown}

// The paths a pull request document answers its rows or its node at, which
// an envelope error's path names.
var (
	githubPullsPath = []string{githubwire.RepositoryRoot, "pullRequests", "nodes"}
	githubPullPath  = []string{githubwire.RepositoryRoot, "pullRequest"}
)

// githubPlacement is where a partial answer's envelope errors fell against
// the node at a path: the rows whose check rollup GitHub refused the
// credential, an error elsewhere under a rollup, and one anywhere else.
type githubPlacement struct {
	refused map[int]bool
	rollup  bool
	other   bool
}

// refusedPast reports a refused row at or past rows, which no answered row
// carries.
func (p *githubPlacement) refusedPast(rows int) bool {
	for i := range p.refused {
		if i >= rows {
			return true
		}
	}
	return false
}

// githubPlace sorts errs against the node at prefix, a row index following
// it where rows is set. GitHub answers a fine-grained token without the
// Checks permission a FORBIDDEN under each row's statusCheckRollup.
func githubPlace(errs []githubwire.DocError, prefix []string, rows bool) githubPlacement {
	var out githubPlacement
	for i := range errs {
		row, rollup, ok := githubUnder(&errs[i], prefix, rows)
		switch {
		case !ok:
			out.other = true
		case rollup && errs[i].Type == githubwire.ForbiddenType:
			if out.refused == nil {
				out.refused = map[int]bool{}
			}
			out.refused[row] = true
		case rollup:
			out.rollup = true
		default:
			out.other = true
		}
	}
	return out
}

// githubUnder reports whether e's path lies inside the node at prefix,
// which row where rows is set, and whether it reaches into the rollup.
func githubUnder(e *githubwire.DocError, prefix []string, rows bool) (row int, rollup, ok bool) {
	var path []any
	if json.Unmarshal(e.Path, &path) != nil || len(path) <= len(prefix) {
		return 0, false, false
	}
	for i, want := range prefix {
		if got, isString := path[i].(string); !isString || got != want {
			return 0, false, false
		}
	}
	rest := path[len(prefix):]
	if rows {
		index, isNumber := rest[0].(float64)
		if !isNumber || index < 0 || index != float64(int(index)) {
			return 0, false, false
		}
		row, rest = int(index), rest[1:]
	}
	return row, slices.Contains(rest, any("statusCheckRollup")), true
}

func (c *githubClient) listPRs(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[PullRequest], error) {
	const op = "ListPRs"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Page[PullRequest]{}, err
	}
	set, err := githubListOptions(opts)
	if err == nil {
		err = prListing(&set, op)
	}
	if err != nil {
		return Page[PullRequest]{}, err
	}
	pc := c.core.PageCall(transport.CallName{Op: op, Scope: repo.Encode()}, &set)
	after, err := githubDecodeAfter(pc, Cursor(set.After))
	if err != nil {
		return Page[PullRequest]{}, err
	}
	if bounded, ok := c.unpagedList[PullRequest](Cursor(set.After)); ok {
		return bounded, nil
	}
	owner, name, _ := strings.Cut(repo.Selector, "/")
	var states any
	if s, ok := githubPRListStates[set.State]; ok {
		states = s
	}
	var payload githubwire.DocPullsPayload
	result, err := c.execute(ctx, op, c.edition(githubwire.PRList, githubwire.PRListEnterprise), map[string]any{
		githubVarOwner: owner, paramName: name,
		githubVarFirst: min(set.PageBound, githubwire.PRListPageCeiling),
		githubVarAfter: githubNullableString(after),
		"states":       states, varMergeState: !set.SkipMergeState, varReviews: !set.SkipReviews,
	}, &payload)
	if err != nil {
		return Page[PullRequest]{}, err
	}
	r, err := c.pullsRepo(ctx, op, &result, payload.Repository)
	if err != nil {
		return Page[PullRequest]{}, err
	}
	home := repo
	next, err := c.documentNext(ctx, op, pc, result.Answer, r.Pulls.PageInfo, after)
	if err != nil {
		return Page[PullRequest]{}, err
	}
	page := Page[PullRequest]{RepoForgeID: r.DatabaseID, Next: next, Total: new(r.Pulls.TotalCount)}
	if !transport.EqualASCIIFold(r.NameWithOwner, repo.Selector) {
		page.Moved = &Move{ForgeID: r.DatabaseID, To: c.newHomeOf(ctx, op, r.DatabaseID)}
		home = githubRepoRef(r.NameWithOwner)
	}
	at := githubPlace(result.Errors, githubPullsPath, true)
	page.Items = make([]PullRequest, 0, len(r.Pulls.Nodes))
	for i := range r.Pulls.Nodes {
		item := c.normalizePull(&r.Pulls.Nodes[i], home, r.DatabaseID)
		var fold githubPullFold
		if err = c.add(ctx, op, result.Answer, &fold, r.Pulls.Nodes[i].Rollup()); err != nil {
			return Page[PullRequest]{}, err
		}
		checks := c.settled(&fold)
		c.applyChecks(&item, &checks, at.refused[i])
		unread(&item, &set)
		page.Items = append(page.Items, item)
	}
	if at.rollup || at.other || at.refusedPast(len(page.Items)) {
		page.Partial = c.partial(PartialGraphQLPartial, len(page.Items))
	}
	return page, nil
}

// pullsRepo is the repository the list document answered, or the refusal
// of an answer naming none, or one without its name, id or rows.
func (c *githubClient) pullsRepo(ctx context.Context, op string, result *githubDocResult, r *githubwire.DocPullsRepo) (*githubwire.DocPullsRepo, error) {
	ex := transport.Document(http.MethodPost)
	switch {
	case r == nil && result.RootFailed:
		return nil, c.core.Fail(ctx, op, ex, result.Answer, "", codes.KindUpstream, "the PRList document could not resolve the repository")
	case r == nil:
		return nil, c.core.Fail(ctx, op, ex, result.Answer, CodeRepoOrPRNotVisible, codes.KindNotFound,
			"the instance resolves no repository of this name the credential can read")
	case r.Pulls == nil || r.NameWithOwner == "" || r.DatabaseID <= 0 || r.Pulls.TotalCount < 0:
		return nil, c.core.Fail(ctx, op, ex, result.Answer, CodeValidation, codes.KindUpstream,
			"the PRList document answered a repository without its name, its id or its pull requests")
	}
	return r, nil
}

func (c *githubClient) readPR(ctx context.Context, repo RepoRef, pr PRRef, opts ...ReadOption) (PullRequest, error) {
	const op = "ReadPR"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return PullRequest{}, err
	}
	if err := checkPRRef(pr); err != nil {
		return PullRequest{}, err
	}
	set, err := prReadOptions(opts)
	if err != nil {
		return PullRequest{}, err
	}
	owner, name, _ := strings.Cut(repo.Selector, "/")
	vars := map[string]any{githubVarOwner: owner, paramName: name, githubVarNumber: pr.Number, "checksAfter": nil, varMergeState: true, varReviews: !set.skipReviews}
	r, result, err := c.pullPage(ctx, op, vars, 0)
	if err != nil {
		return PullRequest{}, err
	}
	if !transport.EqualASCIIFold(r.NameWithOwner, repo.Selector) {
		fe := c.core.Fail(ctx, op, transport.Document(http.MethodPost), result.Answer, CodeRepoRefStale, codes.KindMoved,
			"the repository answered under another name, which on this product is a rename or a transfer; re-point the reference that was stored")
		return PullRequest{}, movedError(fe, r.DatabaseID, c.newHomeOf(ctx, op, r.DatabaseID))
	}
	item := c.normalizePull(r.Pull, repo, r.DatabaseID)
	at := githubPlace(result.Errors, githubPullPath, false)
	var fold githubPullFold
	if err = c.add(ctx, op, result.Answer, &fold, r.Pull.Rollup()); err != nil {
		return PullRequest{}, err
	}
	for pages := 1; fold.next != "" && at.whole() && pages < c.core.Budget().StatusPages; pages++ {
		next := maps.Clone(vars)
		next["checksAfter"] = fold.next
		fold.sent = append(fold.sent, fold.next)
		var more *githubDocResult
		if r, more, err = c.pullPage(ctx, op, next, item.RepoForgeID); err != nil {
			return PullRequest{}, err
		}
		at.add(githubPlace(more.Errors, githubPullPath, false))
		if err = c.add(ctx, op, more.Answer, &fold, r.Pull.Rollup()); err != nil {
			return PullRequest{}, err
		}
	}
	checks := c.settled(&fold)
	c.applyChecks(&item, &checks, at.refused[0])
	if at.rollup || at.other {
		item.Partial = c.partial(PartialGraphQLPartial, 0)
	}
	if set.skipReviews {
		item.Action.Approvals, item.Action.ChangesRequested = CountUnknown, CountUnknown
	}
	return item, nil
}

// whole reports a placement of no error at all.
func (p *githubPlacement) whole() bool { return len(p.refused) == 0 && !p.rollup && !p.other }

// add folds a further page's placement into p.
func (p *githubPlacement) add(q githubPlacement) {
	for i := range q.refused {
		if p.refused == nil {
			p.refused = map[int]bool{}
		}
		p.refused[i] = true
	}
	p.rollup, p.other = p.rollup || q.rollup, p.other || q.other
}

// pullPage is one answer of the single read's document: the repository
// with its pull request, or the refusal of a repository not resolved, one
// holding no such number, or on a later page another repository than the
// first page's forgeID.
func (c *githubClient) pullPage(ctx context.Context, op string, vars map[string]any, forgeID int64) (*githubwire.DocPullRepo, *githubDocResult, error) {
	var payload githubwire.DocPullPayload
	result, err := c.execute(ctx, op, c.edition(githubwire.PRRead, githubwire.PRReadEnterprise), vars, &payload)
	if err != nil {
		return nil, nil, err
	}
	r, ex := payload.Repository, transport.Document(http.MethodPost)
	switch {
	case r == nil && result.RootFailed:
		return nil, nil, c.core.Fail(ctx, op, ex, result.Answer, "", codes.KindUpstream, "the PRRead document could not resolve the repository")
	case r == nil:
		return nil, nil, c.core.Fail(ctx, op, ex, result.Answer, CodeRepoOrPRNotVisible, codes.KindNotFound,
			"the instance resolves no repository of this name the credential can read")
	case r.NameWithOwner == "" || r.DatabaseID <= 0:
		return nil, nil, c.core.Fail(ctx, op, ex, result.Answer, CodeValidation, codes.KindUpstream,
			"the PRRead document answered a repository without its name or its id")
	case forgeID != 0 && r.DatabaseID != forgeID:
		return nil, nil, c.core.Fail(ctx, op, ex, result.Answer, CodeAnswerMismatch, codes.KindUpstream,
			"a later page of the checks answered another repository than the first")
	case r.Pull == nil:
		return nil, nil, c.core.Fail(ctx, op, ex, result.Answer, CodePRNotFound, codes.KindNotFound,
			"the repository resolved and holds no pull request of that number")
	}
	return r, &result, nil
}

// githubPullFold is one pull request's check fold as its pages arrive.
// exact reports count arrays read off the first page, which describe the
// whole collection, so later pages add names and never counts. next is the
// cursor the contexts go on after, empty where they end; sent the cursors
// the read has asked after.
type githubPullFold struct {
	next   string
	sent   []string
	checks CommitChecks
	exact  bool
}

// add joins one page of the rollup r, from op's answer, onto f: a page
// whose position states no verdict ([readPageInfo]) is refused before any
// of its contexts joins.
func (c *githubClient) add(ctx context.Context, op string, answer *transport.Response, f *githubPullFold, r *githubwire.DocRollup) error {
	f.next = ""
	ctxs := githubRollupContexts(r)
	if ctxs == nil {
		return nil
	}
	next, err := readPageInfo(ctx, c.core, op, answer, ctxs.PageInfo, f.sent...)
	if err != nil {
		return err
	}
	c.addContexts(&f.checks, ctxs.Nodes)
	if len(f.sent) == 0 {
		f.exact = c.countArrays(&f.checks, ctxs)
	}
	f.next = next
	return nil
}

// settled is f's fold, on the terms of [CommitChecks.State]: marked
// [PartialPaginationCap] where its contexts continue, the verdict exact
// from the count arrays, else none where contexts were left unread.
func (c *githubClient) settled(f *githubPullFold) CommitChecks {
	out := f.checks
	if f.next != "" {
		out.Partial = c.partial(PartialPaginationCap, len(out.Contexts))
	}
	switch {
	case f.exact:
		out.fold()
	case f.next != "":
		out.unfolded(out.Partial)
	default:
		out.countContexts()
	}
	return out
}

// applyChecks puts the fold cc on item, or where refused the forbidden
// marker with no verdict, and the fold's own marker beside it.
func (c *githubClient) applyChecks(item *PullRequest, cc *CommitChecks, refused bool) {
	if refused {
		item.Action.setChecks(&CommitChecks{})
		item.Partial = c.partial(PartialForbidden, 0)
		return
	}
	item.Action.setChecks(cc)
	if cc.Partial != nil {
		item.Partial = cc.Partial
	}
}

// normalizePull is the document pull request normalizer, repo and forgeID
// the repository the answer named.
func (c *githubClient) normalizePull(n *githubwire.DocPull, repo RepoRef, forgeID int64) PullRequest {
	out := PullRequest{
		Ref: PRRef{Number: n.Number}, Repo: repo, RepoForgeID: forgeID, Title: n.Title, Body: n.Body,
		SourceBranch: n.HeadRefName, TargetBranch: n.BaseRefName, WebURL: n.URL, HeadSHA: n.HeadRefOID,
		Comments: countOf(n.Comments), CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt, Draft: n.IsDraft,
		MergedAt: timeOf(n.MergedAt), ClosedAt: timeOf(n.ClosedAt), BodyEditedAt: timeOf(n.LastEditedAt), PublishedAt: timeOf(n.PublishedAt),
		State: githubMapped(c, "pull request state (document)", n.State, githubPRStates),
		Action: ActionState{
			Mergeable:      githubMapped(c, "mergeable (document)", n.Mergeable, githubMergeable),
			AutoMergeArmed: githubSupportOf(n.AutoMergeRequest != nil),
			MergeBlocked:   githubMapped(c, "merge state status (document)", n.MergeStateStatus, githubMergeStates),
		},
	}
	out.Action.DirectMerge, out.Action.DirectMergeRefusal = githubDirect(n.MergeQueue, n.StackEntry != nil)
	out.Action.DirectCancel, out.Action.DirectCancelRefusal = out.Action.DirectMerge, out.Action.DirectMergeRefusal
	if n.Author != nil {
		out.Author = n.Author.Login
		out.AuthorKind = githubMapped(c, "author type (document)", n.Author.Typename, githubAccountKinds)
	}
	if n.HeadRepository != nil && n.HeadRepository.NameWithOwner != "" {
		out.SourceRepo = githubRepoRef(n.HeadRepository.NameWithOwner)
	}
	if n.Labels != nil {
		out.Labels = githubLabels(n.Labels.Nodes)
	}
	out.Action.Approvals, out.Action.ChangesRequested = githubReviewCounts(n.Reviews)
	c.reviewRequested(&out, n.ReviewRequests)
	return out
}

// githubDirect is whether the base merges or cancels on a pull request
// directly, and the code it answers where a stack or a merge queue decides.
// The stack is checked first, as a stack's queue form comes from its trunk.
func githubDirect(queue, stacked bool) (direct Support, refusal string) {
	switch {
	case stacked:
		return SupportNo, CodeStackRequired
	case queue:
		return SupportNo, CodeQueueRequired
	}
	return SupportYes, ""
}

// reviewRequested sets out.ReviewRequested from the review requests read,
// marking out [PartialPaginationCap] where they continue past the page and
// none read names the credential's account.
func (c *githubClient) reviewRequested(out *PullRequest, r *githubwire.DocRequests) {
	if r == nil {
		return
	}
	for _, n := range r.Nodes {
		if n.Reviewer != nil && n.Reviewer.IsViewer {
			out.ReviewRequested = true
			return
		}
	}
	if r.TotalCount > len(r.Nodes) {
		out.Partial = c.partial(PartialPaginationCap, len(r.Nodes))
		out.Partial.OmittedAtLeast = r.TotalCount - len(r.Nodes)
	}
}

// githubReviewCounts is the approving and change-requesting reviewers among
// a pull request's latest opinionated reviews, both [CountUnknown] where
// the row carries none or fewer than its total.
func githubReviewCounts(r *githubwire.DocReviews) (approvals, changes int) {
	if r == nil || r.TotalCount > len(r.Nodes) {
		return CountUnknown, CountUnknown
	}
	for _, n := range r.Nodes {
		switch n.State {
		case "APPROVED":
			approvals++
		case "CHANGES_REQUESTED":
			changes++
		}
	}
	return approvals, changes
}
