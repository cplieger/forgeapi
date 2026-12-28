package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// giteaPRListStates is the pull list's state parameter for each filter
// (routers/api/v1/repo/pull.go:71-75 on Gitea v1.27.3): merged has none, so
// it reads closed and keeps the merged rows.
var giteaPRListStates = map[transport.ListState]string{
	transport.ListStateOpen: stateOpenName, transport.ListStateClosed: stateClosedName,
	transport.ListStateMerged: stateClosedName, transport.ListStateAll: memberAll,
}

// The review states that carry an opinion
// (modules/structs/pull_review.go:17-25 on Gitea v1.27.3).
const (
	giteaReviewApproved = "APPROVED"
	giteaReviewChanges  = "REQUEST_CHANGES"
)

// giteaReviewsRow is the reviews route's row.
const giteaReviewsRow = "GET /repos/{owner}/{repo}/pulls/{index}/reviews"

// giteaPullsUpdated is a list page's rows at or after the last update set names,
// and next, empty past them: the route takes no time and answers the newest
// update first.
func giteaPullsUpdated(rows []giteawire.Pull, set *transport.ListSettings, next Cursor) ([]giteawire.Pull, Cursor) {
	rows, older := updatedSince(rows, set, func(p *giteawire.Pull) time.Time { return timeOf(p.UpdatedAt) })
	if older {
		next = ""
	}
	return rows, next
}

func (c *giteaClient) listPRs(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[PullRequest], error) {
	const op = "ListPRs"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Page[PullRequest]{}, err
	}
	set, err := giteaListOptions(opts)
	if err == nil {
		err = prListing(&set, op)
	}
	if err != nil {
		return Page[PullRequest]{}, err
	}
	walk, err := giteaPageWalkAt(c.core.PageCall(transport.CallName{Op: op, Scope: repo.Encode()}, &set), Cursor(set.After))
	if err != nil {
		return Page[PullRequest]{}, err
	}
	query := url.Values{}
	if bounded, ok := c.unpagedList[PullRequest](walk.here()); ok {
		return bounded, nil
	}
	if refused := c.pageQuery(ctx, op, query, &walk, set.PageBound); refused != nil {
		return Page[PullRequest]{}, refused
	}
	query.Set(keyState, giteaPRListStates[set.State])
	query.Set("sort", "recentupdate")
	var rows []giteawire.Pull
	addr := &giteaAddress{named: repo}
	if failed := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/pulls", addr, "/pulls", query, &rows); failed != nil {
		return Page[PullRequest]{}, failed
	}
	total, ok := statedTotal(addr.answer.Header, "X-Total-Count")
	if !ok {
		return Page[PullRequest]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeValidation,
			codes.KindUpstream, "the pull request list answered an X-Total-Count that is not a count")
	}
	moved, err := c.listMoved(ctx, op, addr)
	if err != nil {
		return Page[PullRequest]{}, err
	}
	forgeID, err := c.pageRepoID(ctx, op, addr, rows, moved)
	if err != nil {
		return Page[PullRequest]{}, err
	}
	home := addr.current()
	if moved != nil {
		home = moved.To.Ref
	}
	rows, next := giteaPullsUpdated(rows, &set, walk.next(len(rows)))
	items, err := c.readRows(ctx, op, addr, rows, home, &set)
	if err != nil {
		return Page[PullRequest]{}, err
	}
	if set.State == transport.ListStateMerged || set.UpdatedSinceSet {
		total = nil
	}
	page := Page[PullRequest]{
		Items: items, Next: next, Moved: moved, RepoForgeID: forgeID, Total: total, Partial: c.pagePartial(len(items), next, walk.page),
	}
	return worded(page, set.LastWords, c.pullWords(ctx, op))
}

// readRows is a list page's rows normalized at home, each folded, its
// merge block and review request read, and what set asked not to read
// answered unknown.
func (c *giteaClient) readRows(ctx context.Context, op string, addr *giteaAddress, rows []giteawire.Pull, home RepoRef, set *transport.ListSettings) ([]PullRequest, error) {
	items, kept := c.pullRows(rows, home, set.State == transport.ListStateMerged)
	reads := make([]giteaRowRead, len(items))
	if err := c.foldRows(ctx, op, addr, items, reads, !set.SkipReviews); err != nil {
		return nil, err
	}
	if err := c.rowStates(ctx, op, addr, items, kept, reads, set.SkipMergeState); err != nil {
		return nil, err
	}
	for i := range items {
		unread(&items[i], set)
	}
	return items, nil
}

// pullRows is rows normalized at home, the unmerged ones dropped where
// merged is set, beside the records it kept.
func (c *giteaClient) pullRows(rows []giteawire.Pull, home RepoRef, merged bool) ([]PullRequest, []*giteawire.Pull) {
	items, kept := make([]PullRequest, 0, len(rows)), make([]*giteawire.Pull, 0, len(rows))
	for i := range rows {
		if !merged || rows[i].Merged {
			items, kept = append(items, c.normalizePull(&rows[i], home)), append(kept, &rows[i])
		}
	}
	return items, kept
}

// pageRepoID is the forge id of the repository that answered a pull list's
// page: the one its rows' base names, or with no row the repository read at
// the path the list was answered from, the new home's read where it moved.
func (c *giteaClient) pageRepoID(ctx context.Context, op string, addr *giteaAddress, rows []giteawire.Pull, moved *Move) (int64, error) {
	var id int64
	for i := range rows {
		b := rows[i].Base
		switch {
		case b == nil || b.RepoID <= 0:
			return 0, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeAnswerMismatch, codes.KindUpstream,
				"the pull request list answered a row naming no base repository")
		case id != 0 && b.RepoID != id:
			return 0, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeAnswerMismatch, codes.KindUpstream,
				"the pull request list answered rows of two repositories")
		}
		id = b.RepoID
	}
	switch {
	case id != 0:
		return id, nil
	case moved != nil:
		return moved.ForgeID, nil
	}
	var record giteawire.Repo
	if err := c.readAt(ctx, op, "GET /repos/{owner}/{repo}", addr, "", nil, &record); err != nil {
		return 0, err
	}
	if record.ID <= 0 {
		return 0, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeAnswerMismatch, codes.KindUpstream,
			"the repository read answered no id")
	}
	return record.ID, nil
}

// foldRows reads each row's admitted fold in rotation order, starting after
// the row the rotation cursor names, so the rows one interval could not reach
// are the next one's first; the items keep the forge's order. A read the
// interval does not admit, the governor defers, a throttle answers or the
// operation's deadline cuts marks its row and every unreached one with that
// reason and sends no further read; any other failure fails the call.
func (c *giteaClient) foldRows(ctx context.Context, op string, addr *giteaAddress, items []PullRequest, reads []giteaRowRead, reviews bool) error {
	if len(items) == 0 {
		return nil
	}
	list := op + " " + addr.named.Selector
	start := c.rotationStart(list, items, c.core.BudgetState().RotationCursor)
	for n := range items {
		at := (start + n) % len(items)
		if !c.core.AdmitFold() {
			c.markUnread(items, start, n, PartialBudget)
			return nil
		}
		began := time.Now()
		err := c.readRow(ctx, op, addr, &items[at], &reads[at], reviews)
		c.core.SpendFold(time.Since(began))
		c.core.Rotate(giteaFoldKey(&items[at]))
		c.rememberFold(list, at)
		var fe *transport.Failure
		switch {
		case err == nil:
		case transport.IsThrottled(err):
			c.markUnread(items, start, n, PartialRateLimited)
			return nil
		case giteaAsFailure(err, &fe) && fe.Kind == codes.KindDeferred:
			c.markUnread(items, start, n, PartialReserveHeld)
			return nil
		case transport.OperationExpired(ctx, err):
			c.markUnread(items, start, n, PartialBudget)
			return nil
		default:
			return err
		}
	}
	return nil
}

// markUnread marks the row a fold stopped at and every row after it in the
// rotation with reason: no verdict, no review counts.
func (c *giteaClient) markUnread(items []PullRequest, start, from int, reason PartialReason) {
	for n := from; n < len(items); n++ {
		at := (start + n) % len(items)
		items[at].Action.setChecks(&CommitChecks{})
		items[at].Action.noReviews()
		items[at].Partial = c.partial(reason, 0)
	}
}

// rotationStart is the index this interval resumes at: the row after the one
// cursor names, else the row after the one this client last folded in list,
// since the named row leaving the list (merged, closed, paged out) is the
// ordinary case and restarting at the head would starve every row past the
// cap, else the first.
func (c *giteaClient) rotationStart(list string, items []PullRequest, cursor string) int {
	if cursor == "" {
		return 0
	}
	for i := range items {
		if giteaFoldKey(&items[i]) == cursor {
			return (i + 1) % len(items)
		}
	}
	c.mu.Lock()
	at, ok := c.folded[list]
	c.mu.Unlock()
	if ok {
		return (at + 1) % len(items)
	}
	return 0
}

// rememberFold records at as the last row folded in list.
func (c *giteaClient) rememberFold(list string, at int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.folded == nil {
		c.folded = map[string]int{}
	}
	c.folded[list] = at
}

// giteaFoldKey names a row for the rotation cursor: its repository's derived
// id and its number, in the cursor encoding's byte class.
func giteaFoldKey(item *PullRequest) string {
	return item.Repo.ID + ":" + strconv.Itoa(item.Ref.Number)
}

// readRow is one admitted row's reads: one page of its head's statuses, then
// one page of its reviews where asked, kept in read for the branch
// protection.
func (c *giteaClient) readRow(ctx context.Context, op string, addr *giteaAddress, item *PullRequest, read *giteaRowRead, reviews bool) error {
	if item.HeadSHA != "" {
		checks, err := c.foldAt(ctx, op, addr, item.HeadSHA, 1)
		if err != nil {
			return err
		}
		item.Action.setChecks(&checks)
		if checks.Partial != nil {
			item.Partial = checks.Partial
		}
		read.checks = &checks
	}
	if !reviews {
		return nil
	}
	var err error
	read.official, err = c.applyReviews(ctx, op, addr, item)
	return err
}

// applyReviews reads one page of item's reviews at the instance's stated
// maximum and counts them; a full page may continue, so both counts stay
// unknown, the row is marked [PartialPaginationCap] and no official tally
// is answered.
func (c *giteaClient) applyReviews(ctx context.Context, op string, addr *giteaAddress, item *PullRequest) (*giteaOfficial, error) {
	limit, err := c.statedMaximum(ctx, op)
	if err != nil {
		return nil, err
	}
	query := url.Values{giteaKeyPage: {"1"}, giteaKeyLimit: {strconv.Itoa(limit)}}
	var rows []giteawire.Review
	if err := c.readAt(ctx, op, giteaReviewsRow, addr, "/pulls/"+strconv.Itoa(item.Ref.Number)+"/reviews", query, &rows); err != nil {
		return nil, err
	}
	if len(rows) >= wholeAt(addr.answer, len(rows), limit) {
		if item.Partial == nil {
			item.Partial = c.partial(PartialPaginationCap, len(rows))
		}
		return nil, nil
	}
	giteaReviews(&item.Action, rows, item.HeadSHA)
	return giteaOfficialOf(rows), nil
}

// giteaReviews puts on a the reviewers whose latest opinionated review, one
// neither dismissed nor stale, approves and those whose latest requests
// changes, at head or before; the latest is the highest id.
func giteaReviews(a *ActionState, reviews []giteawire.Review, head string) {
	latest := map[int64]*giteawire.Review{}
	for i := range reviews {
		r := &reviews[i]
		if r.User == nil || r.Dismissed || r.Stale || (r.State != giteaReviewApproved && r.State != giteaReviewChanges) {
			continue
		}
		if held, ok := latest[r.User.ID]; !ok || r.ID > held.ID {
			latest[r.User.ID] = r
		}
	}
	var commits []string
	a.Approvals, a.ChangesRequested = 0, 0
	for _, r := range latest {
		if r.State == giteaReviewApproved {
			a.Approvals++
			continue
		}
		a.ChangesRequested++
		commits = append(commits, r.CommitID)
	}
	a.ChangesAtHead = changesAtHead(commits, head)
}

func (c *giteaClient) readPR(ctx context.Context, repo RepoRef, pr PRRef, opts ...ReadOption) (PullRequest, error) {
	const op = "ReadPR"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return PullRequest{}, err
	}
	if err := checkPRRef(pr); err != nil {
		return PullRequest{}, err
	}
	set, err := prReadOptions(opts)
	if err != nil {
		return PullRequest{}, err
	}
	var record giteawire.Pull
	addr := &giteaAddress{named: repo}
	err = c.readAt(ctx, op, "GET /repos/{owner}/{repo}/pulls/{index}", addr, "/pulls/"+strconv.Itoa(pr.Number), nil, &record)
	if err != nil {
		return PullRequest{}, err
	}
	if refused := c.movedAt(ctx, op, addr); refused != nil {
		return PullRequest{}, refused
	}
	if record.Base == nil || record.Base.RepoID <= 0 {
		return PullRequest{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeAnswerMismatch, codes.KindUpstream,
			"the pull request read answered no base repository")
	}
	items := []PullRequest{c.normalizePull(&record, repo)}
	read, err := c.readOne(ctx, op, addr, &items[0], set.skipReviews)
	if err != nil {
		return PullRequest{}, err
	}
	if err := c.rowStates(ctx, op, addr, items, []*giteawire.Pull{&record}, []giteaRowRead{read}, false); err != nil {
		return PullRequest{}, err
	}
	item := items[0]
	if addr.successor != nil {
		return PullRequest{}, c.stale(ctx, op, addr.hop, nil, 0)
	}
	return wordedOne(item, set.lastWords, c.pullWords(ctx, op))
}

// readOne is a single read's checks, up to [Budget.StatusPages] pages, and
// its reviews unless skipReviews, put on item and kept for its branch
// protection.
func (c *giteaClient) readOne(ctx context.Context, op string, addr *giteaAddress, item *PullRequest, skipReviews bool) (giteaRowRead, error) {
	var read giteaRowRead
	if item.HeadSHA != "" {
		checks, err := c.foldAt(ctx, op, addr, item.HeadSHA, c.core.Budget().StatusPages)
		if err != nil {
			return read, err
		}
		item.Action.setChecks(&checks)
		item.Partial = checks.Partial
		read.checks = &checks
	}
	if skipReviews {
		return read, nil
	}
	var err error
	read.official, err = c.applyReviews(ctx, op, addr, item)
	return read, err
}

// rowStates sets each row's merge block, unless skipBlocks, and whether it
// asks the credential's account for a review.
func (c *giteaClient) rowStates(ctx context.Context, op string, addr *giteaAddress, items []PullRequest, rows []*giteawire.Pull, reads []giteaRowRead, skipBlocks bool) error {
	if !skipBlocks {
		if err := c.mergeBlocks(ctx, op, addr, items, rows, reads); err != nil {
			return err
		}
	}
	return c.reviewRequested(ctx, op, items, rows)
}

// normalizePull is the pull record normalizer, its checks and reviews unread.
func (c *giteaClient) normalizePull(r *giteawire.Pull, repo RepoRef) PullRequest {
	author, kind := c.author(r.User)
	out := PullRequest{
		Ref: PRRef{Number: r.Number}, Repo: repo, Title: r.Title, Body: r.Body, Author: author, AuthorKind: kind,
		WebURL: r.WebURL, Labels: giteaLabels(r.Labels), Assignees: loginsOf(r.Assignees, giteaLogin), Comments: giteaComments(r), Draft: r.Draft,
		MergedAt: timeOf(r.MergedAt), ClosedAt: timeOf(r.ClosedAt), DueDate: timeOf(r.DueDate),
		State: memberOf(c.core, "pull request state (rest)", r.State, giteaPRRecordStates),
		Action: ActionState{
			Mergeable: giteaSupport(r.Mergeable), AutoMergeArmed: SupportUnknown, MergeBlocked: MergeBlockUnknown, DirectMerge: SupportYes, DirectCancel: SupportYes,
			Approvals: CountUnknown, ChangesRequested: CountUnknown,
		},
	}
	if r.Merged {
		out.State = PRStateMerged
	}
	if r.CreatedAt != nil {
		out.CreatedAt = *r.CreatedAt
	}
	if r.UpdatedAt != nil {
		out.UpdatedAt = *r.UpdatedAt
	}
	if b := r.Base; b != nil {
		out.TargetBranch, out.RepoForgeID = b.Ref, b.RepoID
	}
	if h := r.Head; h != nil {
		out.SourceBranch, out.HeadSHA = h.Ref, h.SHA
		switch {
		case h.Repo != nil && h.Repo.FullName != "" && h.RepoID == out.RepoForgeID:
			out.SourceRepo = repo
		case h.Repo != nil && h.Repo.FullName != "":
			out.SourceRepo = giteaRepoRef(h.Repo.FullName)
		}
	}
	return out
}

// giteaPRRecordStates maps a pull record's state, StateType's two members
// (modules/structs/issue.go:23-25 on Gitea v1.27.3); merged rides its own
// flag.
var giteaPRRecordStates = map[string]PRState{stateOpenName: PRStateOpen, stateClosedName: PRStateClosed}

// giteaComments is a pull record's comments and review comments together,
// [CountUnknown] where it sent neither key.
func giteaComments(r *giteawire.Pull) int {
	if r.Comments == nil {
		return CountUnknown
	}
	n := *r.Comments
	if r.ReviewComments != nil {
		n += *r.ReviewComments
	}
	return n
}

// giteaAsFailure reports whether err is this library's own error type.
func giteaAsFailure(err error, out **transport.Failure) bool {
	fe, ok := err.(*transport.Failure)
	if ok {
		*out = fe
	}
	return ok
}

func (c *giteaClient) listMyPRs(ctx context.Context, opts ...ListOption) (Page[PullRequest], error) {
	const op = "ListMyPRs"
	set, err := giteaListOptions(opts)
	if err == nil {
		err = myPRsListing(&set, op)
	}
	if err != nil {
		return Page[PullRequest]{}, err
	}
	ctx = call(ctx, c.core, op, listVariantOf(op, &set))
	walk, err := giteaPageWalkAt(c.core.PageCall(transport.CallName{Op: op, Scope: RepoRef{}.Encode()}, &set), Cursor(set.After))
	if err != nil {
		return Page[PullRequest]{}, err
	}
	if bounded, ok := c.unpagedList[PullRequest](walk.here()); ok {
		bounded.Indexed = true
		return bounded, nil
	}
	query := url.Values{keyType: {"pulls"}, keyState: {giteaPRListStates[set.State]}}
	giteaScope(query, &set)
	giteaUpdated(query, &set)
	var rows []giteawire.Issue
	resp, err := c.readPageResponse(ctx, op, "GET /repos/issues/search", "/repos/issues/search", query, 0, &walk, set.PageBound, &rows)
	if err != nil {
		return Page[PullRequest]{}, err
	}
	total, ok := statedTotal(resp.Header, "X-Total-Count")
	if !ok {
		return Page[PullRequest]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation,
			codes.KindUpstream, "the issue search answered an X-Total-Count that is not a count")
	}
	items := make([]PullRequest, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		if r.PullRequest == nil || r.Repository == nil || r.Repository.ID <= 0 || ValidateSelector(FamilyGitea, r.Repository.FullName) != nil {
			return Page[PullRequest]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation, codes.KindUpstream,
				"the pull request search answered a row that is no pull request of a named repository")
		}
		item := c.normalizeSearchedPull(r)
		if set.State == transport.ListStateMerged && item.State != PRStateMerged {
			continue
		}
		item.ReviewRequested = set.ReviewRequested
		unread(&item, &set)
		items = append(items, item)
	}
	if set.State == transport.ListStateMerged {
		total = nil
	}
	next := walk.next(len(rows))
	page := Page[PullRequest]{Items: items, Next: next, Partial: c.pagePartial(len(items), next, walk.page), Total: total, Indexed: true}
	return worded(page, set.LastWords, c.pullWords(ctx, op))
}

// normalizeSearchedPull is the issue search's pull request row normalizer:
// the row names its repository and states no head, no merge state and no
// review.
func (c *giteaClient) normalizeSearchedPull(r *giteawire.Issue) PullRequest {
	out := PullRequest{
		Ref: PRRef{Number: r.Number}, Repo: giteaRepoRef(r.Repository.FullName), RepoForgeID: r.Repository.ID,
		Title: r.Title, Body: r.Body, WebURL: r.WebURL, Labels: giteaLabels(r.Labels), Assignees: loginsOf(r.Assignees, giteaLogin), Comments: countOf(r.Comments),
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, ClosedAt: timeOf(r.ClosedAt), DueDate: timeOf(r.DueDate),
		MergedAt: timeOf(r.PullRequest.MergedAt), Draft: r.PullRequest.Draft,
		State: memberOf(c.core, "pull request state (rest)", r.State, giteaPRRecordStates),
		Action: ActionState{
			Mergeable: SupportUnknown, AutoMergeArmed: SupportUnknown, MergeBlocked: MergeBlockUnknown, DirectMerge: SupportYes, DirectCancel: SupportYes,
			Approvals: CountUnknown, ChangesRequested: CountUnknown,
		},
	}
	if r.PullRequest.Merged {
		out.State = PRStateMerged
	}
	out.Author, out.AuthorKind = c.author(r.User)
	return out
}
