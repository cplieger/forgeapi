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
// an envelope error's path names, and the path inside a row to the head
// commit its check fold reads (nil matches any row index).
var (
	githubPullsPath = []string{githubwire.RepositoryRoot, "pullRequests", "nodes"}
	githubPullPath  = []string{githubwire.RepositoryRoot, "pullRequest"}
	githubHeadPath  = []any{"commits", "nodes", nil, "commit"}
)

// githubPlacement is where a partial answer's envelope errors fell against
// the node at a path: for each row whose fold one can reach, the reason it
// stops that fold; every, the reason errors that can reach every row's fold
// stop them all; and whether one fell beside the folds.
type githubPlacement struct {
	checks map[int]PartialReason
	every  PartialReason
	other  bool
}

// stop is the reason row's fold stops at, PartialUnknown where none does.
func (p *githubPlacement) stop(row int) PartialReason {
	return githubStopOf(p.every, p.checks[row])
}

// beside reports an error no published row carries: one beside the folds,
// one that can reach every row's, or one under a row not published.
func (p *githubPlacement) beside(published func(row int) bool) bool {
	if p.other || p.every != PartialUnknown {
		return true
	}
	for row := range p.checks {
		if !published(row) {
			return true
		}
	}
	return false
}

// githubStopOf is the reason a fold stops at under both a and b, which are
// PartialUnknown where nothing stops it: forbidden only where each one that
// stops it is.
func githubStopOf(a, b PartialReason) PartialReason {
	switch {
	case a == PartialGraphQLPartial || b == PartialGraphQLPartial:
		return PartialGraphQLPartial
	case a == PartialForbidden || b == PartialForbidden:
		return PartialForbidden
	}
	return PartialUnknown
}

// githubPlace sorts errs against the node at prefix, a row index following
// it where rows is set, and fold, the path inside a row to the commit its
// check fold reads. An error stops a row's fold where its path inside the
// row runs along fold ([githubAlong]): on the way to the commit, at it or
// under it, which covers a non-null field whose failure nulled it. One
// naming no path, or the node, its rows' list or an ancestor, can reach
// every row's. A fold stops forbidden where each error that stops it is a
// FORBIDDEN that can reach every row's or runs along the commit's
// statusCheckRollup, which GitHub answers a fine-grained token without the
// Checks permission, else graphql partial.
func githubPlace(errs []githubwire.DocError, prefix []string, rows bool, fold []any) githubPlacement {
	rollup := append(slices.Clip(fold), "statusCheckRollup")
	var out githubPlacement
	for i := range errs {
		row, rest, reach := githubReach(errs[i].ErrorPath(), prefix, rows)
		reason := PartialGraphQLPartial
		if errs[i].Type == githubwire.ForbiddenType && (reach == githubReachesEvery || githubAlong(rest, rollup)) {
			reason = PartialForbidden
		}
		switch {
		case reach == githubReachesEvery:
			out.every = githubStopOf(out.every, reason)
		case reach == githubReachesRow && githubAlong(rest, fold):
			if out.checks == nil {
				out.checks = map[int]PartialReason{}
			}
			out.checks[row] = githubStopOf(out.checks[row], reason)
		default:
			out.other = true
		}
	}
	return out
}

// Where an envelope error's path lies against the node at a prefix, as
// [githubReach] answers it.
const (
	githubReachesNone = iota
	githubReachesRow
	githubReachesEvery
)

// githubReach is where path lies against the node at prefix: outside it,
// inside one row (the node itself where rows is not set), with the row and
// the steps inside it, or where it can reach every row.
func githubReach(path []any, prefix []string, rows bool) (row int, rest []any, reach int) {
	for i := range min(len(path), len(prefix)) {
		if got, isString := path[i].(string); !isString || got != prefix[i] {
			return 0, nil, githubReachesNone
		}
	}
	if len(path) <= len(prefix) {
		return 0, nil, githubReachesEvery
	}
	rest = path[len(prefix):]
	if rows {
		index, isNumber := rest[0].(float64)
		if !isNumber || index < 0 || index != float64(int(index)) {
			return 0, nil, githubReachesEvery
		}
		row, rest = int(index), rest[1:]
	}
	return row, rest, githubReachesRow
}

// githubAlong reports whether path and node agree on every step both have:
// path is on the way to node, at it or under it. A nil step of node matches
// any row index.
func githubAlong(path, node []any) bool {
	for i := range min(len(path), len(node)) {
		if node[i] == nil {
			if _, isNumber := path[i].(float64); !isNumber {
				return false
			}
		} else if path[i] != node[i] {
			return false
		}
	}
	return true
}

// githubLost reports whether an envelope error explains why the node at
// path came back null. GraphQL answers a failed non-null field by nulling
// its nearest nullable parent while the error names the field, so an error
// naming no path, or one along path ([githubAlong]), can be why. A
// NOT_FOUND reports the node's absence, not its loss.
func githubLost(errs []githubwire.DocError, path ...any) bool {
	return slices.ContainsFunc(errs, func(e githubwire.DocError) bool {
		at := e.ErrorPath()
		return e.Type != githubwire.NotFoundType && (len(at) == 0 || githubAlong(at, path))
	})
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
	at := githubPlace(result.Errors, githubPullsPath, true, githubHeadPath)
	page.Items = make([]PullRequest, 0, len(r.Pulls.Nodes))
	dropped := map[int]bool{}
	for i, n := range r.Pulls.Nodes {
		if n == nil {
			if !githubLost(result.Errors, githubwire.RepositoryRoot, "pullRequests", "nodes", float64(i)) {
				return Page[PullRequest]{}, c.core.Fail(ctx, op, transport.Document(http.MethodPost), result.Answer, CodeValidation, codes.KindUpstream,
					"the PRList document answered a null pull request with no error to say why")
			}
			dropped[i] = true
			continue
		}
		item := c.normalizePull(n, home, r.DatabaseID)
		var fold githubCheckFold
		if err = c.addHead(ctx, op, result.Answer, &fold, n, at.stop(i)); err != nil {
			return Page[PullRequest]{}, err
		}
		c.applyChecks(&item, settled(&fold, at.stop(i)), false)
		unread(&item, &set)
		page.Items = append(page.Items, item)
	}
	if len(dropped) > 0 || at.beside(func(row int) bool { return row < len(r.Pulls.Nodes) && !dropped[row] }) {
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
	at := githubPlace(result.Errors, githubPullPath, false, githubHeadPath)
	var fold githubCheckFold
	stop := at.stop(0)
	err = c.addHead(ctx, op, result.Answer, &fold, r.Pull, stop)
	if err == nil && stop == PartialUnknown {
		stop, err = c.rollupAfter(ctx, op, repo, r.Pull.Head(), result.Answer, &fold)
	}
	if err != nil {
		return PullRequest{}, err
	}
	c.applyChecks(&item, settled(&fold, stop), at.other)
	if set.skipReviews {
		item.Action.Approvals, item.Action.ChangesRequested = CountUnknown, CountUnknown
	}
	return item, nil
}

// pullPage is the single read's document answer: the repository with its
// pull request, or the refusal of a repository not resolved, a pull request
// an error left null ([githubLost]), or one holding no such number.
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
	case r.Pull == nil && githubLost(result.Errors, githubwire.RepositoryRoot, "pullRequest"):
		return nil, nil, c.core.Fail(ctx, op, ex, result.Answer, "", codes.KindUpstream, "the PRRead document could not resolve the pull request")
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

// settled is f's fold, on the terms of [CommitChecks.State], its marker not
// yet counted: where stop is not PartialUnknown, a page that carried errors
// its rollup could reach ended it, marked stop with no verdict and no count;
// where its contexts continue, marked [PartialPaginationCap], the verdict
// exact from the count arrays, else none.
func settled(f *githubCheckFold, stop PartialReason) CommitChecks {
	out := f.checks
	if stop != PartialUnknown {
		out.unfolded(githubMark(stop, len(out.Contexts)))
		return out
	}
	if f.next != "" {
		out.Partial = githubMark(PartialPaginationCap, len(out.Contexts))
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

// applyChecks puts the fold cc on item and publishes the row's one marker,
// counted once: graphql partial where other reports a document error beside
// the fold, which covers more than the checks; else the fold's; else the
// review requests' cap [reviewRequested] left.
func (c *githubClient) applyChecks(item *PullRequest, cc CommitChecks, other bool) {
	item.Action.setChecks(&cc)
	switch {
	case other:
		item.Partial = githubMark(PartialGraphQLPartial, 0)
	case cc.Partial != nil:
		item.Partial = cc.Partial
	}
	item.Partial = c.counted(item.Partial)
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
	reviewRequested(&out, n.ReviewRequests)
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
// marking out [PartialPaginationCap], not yet counted, where they continue
// past the page and none read names the credential's account.
func reviewRequested(out *PullRequest, r *githubwire.DocRequests) {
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
		out.Partial = githubMark(PartialPaginationCap, len(r.Nodes))
		out.Partial.OmittedAtLeast = r.TotalCount - len(r.Nodes)
	}
}

// githubReviewCounts is the approving and change-requesting reviewers among
// a pull request's latest opinionated reviews, both [CountUnknown] where
// the row carries none, fewer than its total, or a review an error nulled.
func githubReviewCounts(r *githubwire.DocReviews) (approvals, changes int) {
	if r == nil || r.TotalCount > len(r.Nodes) || slices.Contains(r.Nodes, nil) {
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
