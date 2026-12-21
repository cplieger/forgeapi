package forgeapi

import (
	"context"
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
// the node at a path: for each row whose check rollup carried one, the
// reason it stops that row's fold, and whether one fell anywhere else.
type githubPlacement struct {
	checks map[int]PartialReason
	other  bool
}

// checksPast reports a row at or past rows, which no answered row carries.
func (p *githubPlacement) checksPast(rows int) bool {
	for i := range p.checks {
		if i >= rows {
			return true
		}
	}
	return false
}

// githubPlace sorts errs against the node at prefix, a row index following
// it where rows is set. An error at or under a row's statusCheckRollup
// stops that row's fold: forbidden where each such error is a FORBIDDEN,
// which GitHub answers a fine-grained token without the Checks permission,
// else graphql partial.
func githubPlace(errs []githubwire.DocError, prefix []string, rows bool) githubPlacement {
	var out githubPlacement
	for i := range errs {
		row, rollup, ok := githubUnder(&errs[i], prefix, rows)
		if !ok || !rollup {
			out.other = true
			continue
		}
		if out.checks == nil {
			out.checks = map[int]PartialReason{}
		}
		if errs[i].Type != githubwire.ForbiddenType {
			out.checks[row] = PartialGraphQLPartial
		} else if out.checks[row] == PartialUnknown {
			out.checks[row] = PartialForbidden
		}
	}
	return out
}

// githubUnder reports whether e's path lies inside the node at prefix,
// which row where rows is set, and whether it reaches the rollup.
func githubUnder(e *githubwire.DocError, prefix []string, rows bool) (row int, rollup, ok bool) {
	path := e.ErrorPath()
	if len(path) <= len(prefix) {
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
		var fold githubCheckFold
		if err = c.addHead(ctx, op, result.Answer, &fold, &r.Pulls.Nodes[i], at.checks[i]); err != nil {
			return Page[PullRequest]{}, err
		}
		applyChecks(&item, c.settled(&fold, at.checks[i]))
		unread(&item, &set)
		page.Items = append(page.Items, item)
	}
	if at.other || at.checksPast(len(page.Items)) {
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
	vars := map[string]any{githubVarOwner: owner, paramName: name, githubVarNumber: pr.Number, varMergeState: true, varReviews: !set.skipReviews}
	r, result, err := c.pullPage(ctx, op, vars)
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
	var fold githubCheckFold
	stop := at.checks[0]
	err = c.addHead(ctx, op, result.Answer, &fold, r.Pull, stop)
	if err == nil && stop == PartialUnknown {
		stop, err = c.rollupAfter(ctx, op, repo, r.Pull.Head(), result.Answer, &fold)
	}
	if err != nil {
		return PullRequest{}, err
	}
	applyChecks(&item, c.settled(&fold, stop))
	if at.other {
		item.Partial = c.partial(PartialGraphQLPartial, 0)
	}
	if set.skipReviews {
		item.Action.Approvals, item.Action.ChangesRequested = CountUnknown, CountUnknown
	}
	return item, nil
}

// pullPage is the single read's document answer: the repository with its
// pull request, or the refusal of a repository not resolved or one holding
// no such number.
func (c *githubClient) pullPage(ctx context.Context, op string, vars map[string]any) (*githubwire.DocPullRepo, *githubDocResult, error) {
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
	case r.Pull == nil:
		return nil, nil, c.core.Fail(ctx, op, ex, result.Answer, CodePRNotFound, codes.KindNotFound,
			"the repository resolved and holds no pull request of that number")
	}
	return r, &result, nil
}

// githubCheckFold is one commit's check fold as its pages arrive. exact
// reports count arrays read off the first page, which describe the whole
// collection, so later pages add names and never counts. next is the cursor
// the contexts go on after, empty where they end; sent the cursors the read
// has asked after.
type githubCheckFold struct {
	next   string
	sent   []string
	checks CommitChecks
	exact  bool
}

// addHead joins the first page of n's head commit's rollup onto f where
// stop is PartialUnknown, or refuses a last commit other than the head n
// names.
func (c *githubClient) addHead(ctx context.Context, op string, answer *transport.Response, f *githubCheckFold, n *githubwire.DocPull, stop PartialReason) error {
	if head := n.Head(); head != nil && head.OID != n.HeadRefOID {
		return c.core.Fail(ctx, op, transport.Document(http.MethodPost), answer, CodeAnswerMismatch, codes.KindUpstream,
			"the pull request answered a last commit other than its head")
	}
	if stop != PartialUnknown {
		return nil
	}
	return c.add(ctx, op, answer, f, n.Rollup())
}

// add joins one page of the rollup r, from op's answer, onto f: a page
// whose position states no verdict ([readPageInfo]) is refused before any
// of its contexts joins, and so is a later page with no contexts, where
// the page before said more follow.
func (c *githubClient) add(ctx context.Context, op string, answer *transport.Response, f *githubCheckFold, r *githubwire.DocRollup) error {
	f.next = ""
	ctxs := githubRollupContexts(r)
	switch {
	case ctxs == nil && len(f.sent) > 0:
		return c.core.Fail(ctx, op, transport.Document(http.MethodPost), answer, CodeAnswerMismatch, codes.KindUpstream,
			"a later page of the checks answered no contexts, where the page before said more follow")
	case ctxs == nil:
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

// settled is f's fold, on the terms of [CommitChecks.State]: where stop is
// not PartialUnknown, a page that carried errors under its rollup ended it,
// marked stop with no verdict and no count; where its contexts continue,
// marked [PartialPaginationCap], the verdict exact from the count arrays,
// else none.
func (c *githubClient) settled(f *githubCheckFold, stop PartialReason) CommitChecks {
	out := f.checks
	if stop != PartialUnknown {
		out.unfolded(c.partial(stop, len(out.Contexts)))
		return out
	}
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

// applyChecks puts the fold cc on item, and its marker beside it.
func applyChecks(item *PullRequest, cc CommitChecks) {
	item.Action.setChecks(&cc)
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
