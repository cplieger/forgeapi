package forgeapi

import (
	"context"
	"net/http"
	"net/url"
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
		comments, err := c.lastComments(ctx, op, item.Repo, item.Ref.Number, item.Comments)
		if err != nil {
			return err
		}
		reviews, err := c.lastReviews(ctx, op, item.Repo, item.Ref.Number)
		if err != nil {
			return err
		}
		item.LastWords = newest(append(comments, reviews...))
		return nil
	}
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

// lastReviews reads the end of a pull request's reviews, which the route serves
// oldest first, and answers those somebody submitted: a request for a review
// and a pending one are nobody's word yet. The first page says how many there
// are; past it the last page is read, and the one before where the last names
// fewer than ten words.
func (c *giteaClient) lastReviews(ctx context.Context, op string, repo RepoRef, number int) ([]Word, error) {
	limit, err := c.statedMaximum(ctx, op)
	if err != nil {
		return nil, err
	}
	read := func(page int) (words []Word, pages int, err error) {
		var rows []giteawire.Review
		addr := &giteaAddress{named: repo}
		query := url.Values{giteaKeyPage: {strconv.Itoa(page)}, giteaKeyLimit: {strconv.Itoa(limit)}}
		if err := c.readAt(ctx, op, giteaReviewsRow, addr, "/pulls/"+strconv.Itoa(number)+"/reviews", query, &rows); err != nil {
			return nil, 0, err
		}
		if total, ok := statedTotal(addr.answer.Header, "X-Total-Count"); ok && total != nil {
			pages = (*total + limit - 1) / limit
		}
		for i := range rows {
			if r := &rows[i]; r.State != giteaReviewRequest && r.State != "PENDING" {
				words = append(words, c.word(r.User, timeOf(r.SubmittedAt)))
			}
		}
		return words, pages, nil
	}
	first, pages, err := read(1)
	if err != nil || pages <= 1 {
		return first, err
	}
	last, _, err := read(pages)
	switch {
	case err != nil:
		return nil, err
	case len(last) >= lastWords:
		return last, nil
	case pages == 2:
		return append(first, last...), nil
	}
	before, _, err := read(pages - 1)
	return append(before, last...), err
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
	query := url.Values{keyType: {memberIssues}, keyState: {stateOpenName}}
	giteaScope(query, &set)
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
