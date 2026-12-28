package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// giteaIssueStates is the issue list's state parameter for each filter
// (routers/api/v1/repo/issue.go:271-275 on Gitea v1.27.3).
var giteaIssueStates = map[transport.ListState]string{
	transport.ListStateOpen: stateOpenName, transport.ListStateClosed: stateClosedName, transport.ListStateAll: memberAll,
}

// giteaIssueRecordStates maps an issue record's state, StateType's two
// members (modules/structs/issue.go:16-26 on Gitea v1.27.3).
var giteaIssueRecordStates = map[string]IssueState{stateOpenName: IssueStateOpen, stateClosedName: IssueStateClosed}

// giteaAccountKinds maps a user's type, UserTypeString's three members
// (modules/structs/user_type.go:13-17 on Gitea v28.4.0).
var giteaAccountKinds = map[string]AccountKind{"User": AccountKindUser, "Organization": AccountKindOrganization, "Bot": AccountKindBot}

func (c *giteaClient) listIssues(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Issue], error) {
	const op = "ListIssues"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Page[Issue]{}, err
	}
	set, err := giteaListOptions(opts)
	if err == nil {
		err = issueListing(&set, op)
	}
	if err != nil {
		return Page[Issue]{}, err
	}
	walk, err := giteaPageWalkAt(c.core.PageCall(transport.CallName{Op: op, Scope: repo.Encode()}, &set), Cursor(set.After))
	if err != nil {
		return Page[Issue]{}, err
	}
	query := url.Values{}
	if bounded, ok := c.unpagedList[Issue](walk.here()); ok {
		return bounded, nil
	}
	if refused := c.pageQuery(ctx, op, query, &walk, set.PageBound); refused != nil {
		return Page[Issue]{}, refused
	}
	query.Set(keyState, giteaIssueStates[set.State])
	query.Set(keyType, memberIssues)
	giteaUpdated(query, &set)
	if set.LabelsSet {
		query.Set("labels", strings.Join(set.Labels, ","))
	}
	var rows []giteawire.Issue
	addr := &giteaAddress{named: repo}
	if failed := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/issues", addr, "/issues", query, &rows); failed != nil {
		return Page[Issue]{}, failed
	}
	total, ok := statedTotal(addr.answer.Header, "X-Total-Count")
	if !ok {
		return Page[Issue]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeValidation,
			codes.KindUpstream, "the issue list answered an X-Total-Count that is not a count")
	}
	moved, err := c.listMoved(ctx, op, addr)
	if err != nil {
		return Page[Issue]{}, err
	}
	home := addr.current()
	if moved != nil {
		home = moved.To.Ref
	}
	items := make([]Issue, 0, len(rows))
	for i := range rows {
		if rows[i].PullRequest == nil {
			items = append(items, c.normalizeIssue(&rows[i], home))
		}
	}
	next := walk.next(len(rows))
	page := Page[Issue]{Items: items, Next: next, Partial: c.pagePartial(len(items), next, walk.page), Moved: moved, Total: total, Indexed: true}
	return worded(page, set.LastWords, c.issueWords(ctx, op))
}

func (c *giteaClient) readIssue(ctx context.Context, repo RepoRef, issue IssueRef, opts ...ReadOption) (Issue, error) {
	const op = "ReadIssue"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Issue{}, err
	}
	if err := checkIssueRef(issue); err != nil {
		return Issue{}, err
	}
	set, err := issueReadOptions(opts)
	if err != nil {
		return Issue{}, err
	}
	var record giteawire.Issue
	addr := &giteaAddress{named: repo}
	if err := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/issues/{index}", addr, "/issues/"+strconv.Itoa(issue.Number), nil, &record); err != nil {
		return Issue{}, err
	}
	if err := c.movedAt(ctx, op, addr); err != nil {
		return Issue{}, err
	}
	if record.PullRequest != nil {
		return Issue{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, "", codes.KindNotFound,
			"the number names a pull request, and this operation reads issues alone")
	}
	return wordedOne(c.normalizeIssue(&record, repo), set.lastWords, c.issueWords(ctx, op))
}

// normalizeIssue is the issue record normalizer.
func (c *giteaClient) normalizeIssue(r *giteawire.Issue, repo RepoRef) Issue {
	out := Issue{
		Ref:       IssueRef{Number: r.Number},
		Repo:      repo,
		ForgeID:   r.ID,
		Assignees: loginsOf(r.Assignees, giteaLogin),
		Title:     r.Title,
		Body:      r.Body,
		WebURL:    r.WebURL,
		Labels:    giteaLabels(r.Labels),
		Comments:  countOf(r.Comments),
		CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
		ClosedAt:  timeOf(r.ClosedAt),
		DueDate:   timeOf(r.DueDate),
		State:     memberOf(c.core, "issue state (rest)", r.State, giteaIssueRecordStates),
		Locked:    r.IsLocked,
	}
	if r.Repository != nil {
		out.RepoForgeID = r.Repository.ID
	}
	out.Author, out.AuthorKind = c.author(r.User)
	return out
}

func (c *giteaClient) issueWords(ctx context.Context, op string) func(*Issue) error {
	return func(item *Issue) error {
		words, err := c.lastComments(ctx, op, item.Repo, item.Ref.Number, item.Comments)
		if err == nil {
			item.LastWords = newest(words)
		}
		return err
	}
}

func (c *giteaClient) pullWords(ctx context.Context, op string) func(*PullRequest) error {
	return func(item *PullRequest) error {
		words, err := c.lastComments(ctx, op, item.Repo, item.Ref.Number, item.Comments)
		if err != nil {
			return err
		}
		reviews, cut, err := c.lastReviews(ctx, op, item.Repo, item.Ref.Number)
		if err != nil {
			return err
		}
		var threads []*giteawire.Review
		for i := range reviews {
			r := &reviews[i]
			words = append(words, c.word(r.User, submittedAt(r)))
			if r.Comments > 0 {
				threads = append(threads, r)
			}
		}
		older := max(0, len(threads)-lastWords)
		for _, r := range threads[older:] {
			replies, err := c.replies(ctx, op, item.Repo, item.Ref.Number, r)
			if err != nil {
				return err
			}
			words = append(words, replies...)
		}
		item.LastWords, item.LastWordsCut = newest(words), cut || older > 0
		return nil
	}
}

// replies reads who answered on the lines of code review r comments on: a
// reply joins the review it answers and makes none of its own
// (services/pull/review.go CreateCodeComment at v1.27.3), so neither the
// comments nor the reviews name it. What the reviewer wrote up to the
// submission is the review itself.
func (c *giteaClient) replies(ctx context.Context, op string, repo RepoRef, number int, r *giteawire.Review) ([]Word, error) {
	var rows []giteawire.Comment
	path := "/pulls/" + strconv.Itoa(number) + "/reviews/" + strconv.FormatInt(r.ID, 10) + "/comments"
	if err := c.readAt(ctx, op, giteaReviewsRow+"/{id}/comments", &giteaAddress{named: repo}, path, nil, &rows); err != nil {
		return nil, err
	}
	reviewer := c.word(r.User, submittedAt(r))
	var words []Word
	for i := range rows {
		if word := c.word(rows[i].User, rows[i].CreatedAt); word.Author != reviewer.Author || word.At.After(reviewer.At) {
			words = append(words, word)
		}
	}
	return words, nil
}

// lastComments reads an item's comments, all of which the route answers on one
// page, none where its count of them is zero
// (routers/api/v1/repo/issue_comment.go ListIssueComments at v1.27.3).
func (c *giteaClient) lastComments(ctx context.Context, op string, repo RepoRef, number, comments int) ([]Word, error) {
	if comments == 0 {
		return nil, nil
	}
	var rows []giteawire.Comment
	if err := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/issues/{index}/comments", &giteaAddress{named: repo}, "/issues/"+strconv.Itoa(number)+"/comments", nil, &rows); err != nil {
		return nil, err
	}
	words := make([]Word, 0, len(rows))
	for i := range rows {
		words = append(words, c.word(rows[i].User, rows[i].CreatedAt))
	}
	return words, nil
}

// submittedAt is when r was submitted: its last change, but where that was a
// dismissal or is not stated, when it was begun.
func submittedAt(r *giteawire.Review) time.Time {
	if r.UpdatedAt == nil || r.Dismissed {
		return timeOf(r.SubmittedAt)
	}
	return *r.UpdatedAt
}

// lastReviews reads the end of a pull request's reviews, which the route serves
// oldest first: the first page, which says how many there are, and past it the
// last two. cut reports a page left unread, a full first page that does not say
// how many there are, or one that is short although there are more.
func (c *giteaClient) lastReviews(ctx context.Context, op string, repo RepoRef, number int) (reviews []giteawire.Review, cut bool, err error) {
	limit, err := c.statedMaximum(ctx, op)
	if err != nil {
		return nil, false, err
	}
	reviews, total, cut, err := c.reviewsPage(ctx, op, repo, number, 1, limit)
	if err != nil || total <= limit {
		return reviews, cut, err
	}
	pages := (total-1)/limit + 1
	for _, page := range []int{pages - 1, pages} {
		if page == 1 {
			continue
		}
		more, _, _, err := c.reviewsPage(ctx, op, repo, number, page, limit)
		if err != nil {
			return nil, false, err
		}
		reviews = append(reviews, more...)
	}
	return reviews, cut || pages > 3, nil
}

// reviewsPage is one page of a pull request's reviews without a request for one
// and a pending one, nobody's word yet, the count the forge states of all, zero
// for none, and whether the page may have left some out unsaid.
func (c *giteaClient) reviewsPage(ctx context.Context, op string, repo RepoRef, number, page, limit int) (reviews []giteawire.Review, total int, cut bool, err error) {
	addr := &giteaAddress{named: repo}
	query := url.Values{giteaKeyPage: {strconv.Itoa(page)}, giteaKeyLimit: {strconv.Itoa(limit)}}
	if err := c.readAt(ctx, op, giteaReviewsRow, addr, "/pulls/"+strconv.Itoa(number)+"/reviews", query, &reviews); err != nil {
		return nil, 0, false, err
	}
	if stated, ok := statedTotal(addr.answer.Header, "X-Total-Count"); ok && stated != nil {
		total = *stated
	}
	cut = total == 0 && len(reviews) >= limit || page == 1 && len(reviews) < min(total, limit)
	return slices.DeleteFunc(reviews, func(r giteawire.Review) bool { return r.State == giteaReviewRequest || r.State == "PENDING" }), total, cut, nil
}

func (c *giteaClient) word(u *giteawire.User, at time.Time) Word {
	w := Word{At: at}
	w.Author, w.AuthorKind = c.author(u)
	return w
}

func giteaLogin(u *giteawire.User) string { return u.Login }

// author is a record's author login and kind: Gitea's type from 28, or
// where a record sends no type, Forgejo's bot mark, which reads a person
// where it is false.
func (c *giteaClient) author(u *giteawire.User) (string, AccountKind) {
	switch {
	case u == nil:
		return "", AccountKindUnknown
	case u.Type != "":
		return u.Login, memberOf(c.core, "author type (rest)", u.Type, giteaAccountKinds)
	case u.IsBot != nil && *u.IsBot:
		return u.Login, AccountKindBot
	case u.IsBot != nil:
		return u.Login, AccountKindUser
	}
	return u.Login, AccountKindUnknown
}

// giteaLabels is the label normalizer.
func giteaLabels(in []giteawire.Label) []Label {
	if len(in) == 0 {
		return nil
	}
	out := make([]Label, 0, len(in))
	for i := range in {
		out = append(out, uncounted(&Label{
			Name: in[i].Name, Color: labelColor(in[i].Color), Description: in[i].Description,
			Exclusive: in[i].Exclusive, Archived: in[i].IsArchived,
		}))
	}
	return out
}

// giteaScope puts on query whose open items a cross-repository list asks for:
// an owner's, and of those or of all the ones asking for the account's review,
// assigned to it or, with no owner, opened by it.
func giteaScope(query url.Values, set *transport.ListSettings) {
	if set.OwnerSet {
		query.Set("owner", set.Owner)
	}
	switch {
	case set.ReviewRequested:
		query.Set("review_requested", memberTrue)
	case set.Assigned:
		query.Set("assigned", memberTrue)
	case !set.OwnerSet:
		query.Set("created", memberTrue)
	}
}

// giteaUpdated puts set's last update on query, at or after it
// (routers/api/v1/repo/issue.go on Gitea v28.4.0, UpdatedAfterUnix).
func giteaUpdated(query url.Values, set *transport.ListSettings) {
	if set.UpdatedSinceSet {
		query.Set("since", set.UpdatedSince.Format(time.RFC3339))
	}
}

func (c *giteaClient) listMyIssues(ctx context.Context, opts ...ListOption) (Page[Issue], error) {
	const op = "ListMyIssues"
	set, err := giteaListOptions(opts)
	if err == nil {
		err = acrossListing(&set, op)
	}
	if err != nil {
		return Page[Issue]{}, err
	}
	ctx = call(ctx, c.core, op, listVariantOf(op, &set))
	walk, err := giteaPageWalkAt(c.core.PageCall(transport.CallName{Op: op, Scope: RepoRef{}.Encode()}, &set), Cursor(set.After))
	if err != nil {
		return Page[Issue]{}, err
	}
	if bounded, ok := c.unpagedList[Issue](walk.here()); ok {
		bounded.Indexed = true
		return bounded, nil
	}
	query := url.Values{keyType: {memberIssues}, keyState: {giteaIssueStates[set.State]}}
	giteaScope(query, &set)
	giteaUpdated(query, &set)
	var rows []giteawire.Issue
	resp, err := c.readPageResponse(ctx, op, "GET /repos/issues/search", "/repos/issues/search", query, 0, &walk, set.PageBound, &rows)
	if err != nil {
		return Page[Issue]{}, err
	}
	total, ok := statedTotal(resp.Header, "X-Total-Count")
	if !ok {
		return Page[Issue]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation,
			codes.KindUpstream, "the issue search answered an X-Total-Count that is not a count")
	}
	items := make([]Issue, 0, len(rows))
	for i := range rows {
		repo := RepoRef{Family: FamilyGitea}
		if r := rows[i].Repository; r != nil && ValidateSelector(FamilyGitea, r.FullName) == nil {
			repo = giteaRepoRef(r.FullName)
		}
		items = append(items, c.normalizeIssue(&rows[i], repo))
	}
	next := walk.next(len(rows))
	page := Page[Issue]{Items: items, Next: next, Partial: c.pagePartial(len(items), next, walk.page), Total: total, Indexed: true}
	return worded(page, set.LastWords, c.issueWords(ctx, op))
}
