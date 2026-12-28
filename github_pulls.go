package forgeapi

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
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

const githubNodes = "nodes"

// The paths a pull request document answers its rows or its node at, which
// an envelope error's path names.
var (
	githubPullsPath = []string{githubwire.RepositoryRoot, "pullRequests", githubNodes}
	githubPullPath  = []string{githubwire.RepositoryRoot, "pullRequest"}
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
// it where rows is set: an error at the node, at its id or anywhere under what
// leads to its checks stops that row's fold, since a field that fails nulls
// what holds it; one naming no path, the node, its rows' list or an ancestor
// stops every fold. A fold stops forbidden where each such error is a
// FORBIDDEN, else graphql partial.
func githubPlace(errs []githubwire.DocError, prefix []string, rows bool) githubPlacement {
	var out githubPlacement
	for i := range errs {
		reason := PartialGraphQLPartial
		if errs[i].Type == githubwire.ForbiddenType {
			reason = PartialForbidden
		}
		switch row, reach := githubReach(errs[i].ErrorPath(), prefix, rows); reach {
		case githubReachesEvery:
			out.every = githubStopOf(out.every, reason)
		case githubReachesRow:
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

// The folds an envelope error can reach, as [githubReach] answers them.
const (
	githubReachesNone = iota
	githubReachesRow
	githubReachesEvery
)

// githubReach is which folds of the node at prefix path can reach, and the
// row where rows is set and it reaches one row's.
func githubReach(path []any, prefix []string, rows bool) (row, reach int) {
	for i := range min(len(path), len(prefix)) {
		if got, isString := path[i].(string); !isString || got != prefix[i] {
			return 0, githubReachesNone
		}
	}
	if len(path) <= len(prefix) {
		return 0, githubReachesEvery
	}
	rest := path[len(prefix):]
	if rows {
		index, isNumber := rest[0].(float64)
		if !isNumber || index < 0 || index != float64(int(index)) {
			return 0, githubReachesEvery
		}
		row, rest = int(index), rest[1:]
	}
	if len(rest) == 0 || slices.Contains([]any{"id", "oid", "commits", "statusCheckRollup"}, rest[0]) {
		return row, githubReachesRow
	}
	return 0, githubReachesNone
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
		githubVarFirst: githubPullsPage(&set, githubwire.PRListPageCeiling),
		githubVarAfter: githubNullableString(after),
		"states":       states, varMergeState: !set.SkipMergeState, varReviews: !set.SkipReviews, varLastWords: set.LastWords,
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
	items, beside, err := c.listedPulls(ctx, op, &result, r, home, &set)
	if err != nil {
		return Page[PullRequest]{}, err
	}
	if set.UpdatedSinceSet {
		page.Total = nil
	}
	var older bool
	if page.Items, older = updatedSince(items, &set, pullUpdated); older {
		page.Next = ""
	}
	if beside {
		page.Partial = c.partial(PartialGraphQLPartial, len(page.Items))
	}
	return page, nil
}

// githubPullsPage is the rows a pull request document asks for on one page: at
// most full, or [githubwire.PullsLeanCeiling] with neither merge state, reviews
// nor last words.
func githubPullsPage(set *transport.ListSettings, full int) int {
	if set.SkipMergeState && set.SkipReviews && !set.LastWords {
		full = githubwire.PullsLeanCeiling
	}
	return min(set.PageBound, full)
}

// listedPulls is r's rows as pull requests of home, and whether an error
// fell beside the rows it answers. A row GitHub could not read is left out.
func (c *githubClient) listedPulls(ctx context.Context, op string, result *githubDocResult, r *githubwire.DocPullsRepo, home RepoRef, set *transport.ListSettings) ([]PullRequest, bool, error) {
	at := githubPlace(result.Errors, githubPullsPath, true)
	items := make([]PullRequest, 0, len(r.Pulls.Nodes))
	for i := range r.Pulls.Nodes {
		n := &r.Pulls.Nodes[i]
		if n.Number <= 0 {
			if !result.Partial {
				return nil, false, c.core.Fail(ctx, op, transport.Document(http.MethodPost), result.Answer, CodeValidation, codes.KindUpstream,
					"the PRList document answered a row that is no pull request with no error beside it to say why")
			}
			continue
		}
		item := c.normalizePull(n, home, r.DatabaseID)
		var fold githubCheckFold
		if err := c.addHead(ctx, op, result.Answer, &fold, n, at.stop(i)); err != nil {
			return nil, false, err
		}
		c.applyChecks(&item, &fold, at.stop(i), false)
		unread(&item, set)
		items = append(items, item)
	}
	return items, len(items) < len(r.Pulls.Nodes) || at.beside(func(row int) bool { return row < len(r.Pulls.Nodes) }), nil
}

// pullsRepo is the repository the list document answered, or the refusal
// of an answer naming none, or one without its name, id or rows.
func (c *githubClient) pullsRepo(ctx context.Context, op string, result *githubDocResult, r *githubwire.DocPullsRepo) (*githubwire.DocPullsRepo, error) {
	ex := transport.Document(http.MethodPost)
	switch {
	case r == nil && result.failedAt(githubwire.RepositoryRoot):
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
	vars := map[string]any{githubVarOwner: owner, paramName: name, githubVarNumber: pr.Number, varMergeState: true, varReviews: !set.skipReviews, varLastWords: set.lastWords}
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
	stop := at.stop(0)
	err = c.addHead(ctx, op, result.Answer, &fold, r.Pull, stop)
	if err == nil && stop == PartialUnknown {
		stop, err = c.rollupAfter(ctx, op, repo, r.Pull.Head(), r.DatabaseID, result.Answer, &fold)
	}
	if err != nil {
		return PullRequest{}, err
	}
	c.applyChecks(&item, &fold, stop, at.other)
	if set.skipReviews {
		item.Action.noReviews()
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
	case r == nil && result.failedAt(githubwire.RepositoryRoot):
		return nil, nil, c.core.Fail(ctx, op, ex, result.Answer, "", codes.KindUpstream, "the PRRead document could not resolve the repository")
	case r == nil:
		return nil, nil, c.core.Fail(ctx, op, ex, result.Answer, CodeRepoOrPRNotVisible, codes.KindNotFound,
			"the instance resolves no repository of this name the credential can read")
	case r.NameWithOwner == "" || r.DatabaseID <= 0:
		return nil, nil, c.core.Fail(ctx, op, ex, result.Answer, CodeValidation, codes.KindUpstream,
			"the PRRead document answered a repository without its name or its id")
	case r.Pull == nil && result.failedAt(githubPullPath...):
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

// applyChecks puts fold, settled at stop, on item with the row's one marker,
// counted once: other, a document error beside the fold, marks graphql
// partial over the fold's marker since it reaches more than the checks, and
// either replaces the review requests' cap item carries.
func (c *githubClient) applyChecks(item *PullRequest, fold *githubCheckFold, stop PartialReason, other bool) {
	cc := settled(fold, stop)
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
	out.Assignees, out.AssigneesCut = githubAssignees(n.Assignees)
	githubReviews(&out.Action, n.Reviews, n.HeadRefOID)
	reviewRequested(&out, n.ReviewRequests)
	out.LastWords = c.lastWords(n.LastComments, n.LastReviews)
	return out
}

// lastWords is the newest words of connections, nil where the document left
// them out.
func (c *githubClient) lastWords(connections ...*githubwire.DocWords) []Word {
	var words []Word
	for _, in := range connections {
		if in == nil {
			return nil
		}
		for i := range in.Nodes {
			n := &in.Nodes[i]
			word := Word{At: timeOf(cmp.Or(n.SubmittedAt, n.CreatedAt))}
			if n.Author != nil {
				word.Author = n.Author.Login
				word.AuthorKind = githubMapped(c, "author type (document)", n.Author.Typename, githubAccountKinds)
			}
			words = append(words, word)
		}
	}
	return newest(words)
}

// issueWords reads an issue's last comments off the page its count of
// comments names, since the route serves the oldest first
// (https://docs.github.com/en/rest/issues/comments#list-issue-comments).
func (c *githubClient) issueWords(ctx context.Context, op string) func(*Issue) error {
	return func(item *Issue) error {
		if item.Comments <= 0 {
			if item.Comments == 0 {
				item.LastWords = []Word{}
			}
			return nil
		}
		page, size := lastPage(item.Comments, githubRestPerPageMax)
		var rows []githubwire.RestComment
		_, err := c.readJSON(ctx, op, "GET /repos/{owner}/{repo}/issues/{number}/comments",
			githubRepoRoute(item.Repo, "/issues/"+strconv.Itoa(item.Ref.Number)+"/comments"),
			url.Values{githubKeyPerPage: {strconv.Itoa(size)}, githubKeyPage: {strconv.Itoa(page)}}, &rows)
		if err != nil {
			return err
		}
		words := make([]Word, 0, len(rows))
		for i := range rows {
			word := Word{At: rows[i].CreatedAt}
			word.Author, word.AuthorKind = c.restAuthor(rows[i].User)
			words = append(words, word)
		}
		item.LastWords = newest(words)
		return nil
	}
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

// githubReviews puts on a the approving and change-requesting reviewers among
// a pull request's latest opinionated reviews at head, all unknown where the
// row carries none, fewer than its total or one GitHub could not read.
func githubReviews(a *ActionState, r *githubwire.DocReviews, head string) {
	if r == nil || r.TotalCount > len(r.Nodes) {
		a.noReviews()
		return
	}
	var commits []string
	for _, n := range r.Nodes {
		switch n.State {
		case "APPROVED":
			a.Approvals++
		case "CHANGES_REQUESTED":
			a.ChangesRequested++
			commit := ""
			if n.Commit != nil {
				commit = n.Commit.OID
			}
			commits = append(commits, commit)
		case "":
			a.noReviews()
			return
		}
	}
	a.ChangesAtHead = changesAtHead(commits, head)
}

// githubAssignees is an item's assignees and whether they were cut, nil where
// the document left them out.
func githubAssignees(in *githubwire.DocAssignees) (logins []string, cut bool) {
	if in == nil {
		return nil, false
	}
	return loginsOf(in.Nodes, func(a *githubwire.DocActor) string { return a.Login }), in.TotalCount > len(in.Nodes)
}
