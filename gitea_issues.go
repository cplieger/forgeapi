package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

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
	walk, err := giteaPageWalkAt(c.core.PageCall(op, repo.Encode(), &set), Cursor(set.After))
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
	return Page[Issue]{Items: items, Next: next, Partial: c.pagePartial(len(items), next, walk.page), Moved: moved, Total: total, Indexed: true}, nil
}

func (c *giteaClient) readIssue(ctx context.Context, repo RepoRef, issue IssueRef) (Issue, error) {
	const op = "ReadIssue"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Issue{}, err
	}
	if err := checkIssueRef(issue); err != nil {
		return Issue{}, err
	}
	var record giteawire.Issue
	addr := &giteaAddress{named: repo}
	if err := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/issues/{index}", addr, "/issues/"+strconv.Itoa(issue.Number), nil, &record); err != nil {
		return Issue{}, err
	}
	moved, err := c.listMoved(ctx, op, addr)
	if err != nil {
		return Issue{}, err
	}
	if moved != nil {
		return Issue{}, c.stale(ctx, op, addr.answer, moved.To, moved.ForgeID)
	}
	if record.PullRequest != nil {
		return Issue{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, "", codes.KindNotFound,
			"the number names a pull request, and this operation reads issues alone")
	}
	return c.normalizeIssue(&record, repo), nil
}

// listMoved is the move one call's address followed, nil where it followed
// none: the hop names the new home's path, which one read there turns into
// the repository; a home that read cannot answer is the moved refusal.
func (c *giteaClient) listMoved(ctx context.Context, op string, a *giteaAddress) (*Move, error) {
	if a.successor == nil {
		return nil, nil
	}
	var record giteawire.Repo
	if _, err := c.get(ctx, op, "GET /repos/{owner}/{repo}", "/repos/"+a.successor.Selector, nil, 0, &record); err != nil || record.FullName == "" {
		return nil, c.stale(ctx, op, a.answer, nil, 0)
	}
	home := c.normalizeRepo(&record)
	return &Move{ForgeID: record.ID, To: &home}, nil
}

// normalizeIssue is the issue record normalizer.
func (c *giteaClient) normalizeIssue(r *giteawire.Issue, repo RepoRef) Issue {
	out := Issue{
		Ref:       IssueRef{Number: r.Number},
		Repo:      repo,
		ForgeID:   r.ID,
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
	out.Author, out.AuthorKind = c.author(r.User)
	return out
}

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
	walk, err := giteaPageWalkAt(c.core.PageCall(op, RepoRef{}.Encode(), &set), Cursor(set.After))
	if err != nil {
		return Page[Issue]{}, err
	}
	if bounded, ok := c.unpagedList[Issue](walk.here()); ok {
		bounded.Indexed = true
		return bounded, nil
	}
	query := url.Values{keyType: {memberIssues}, keyState: {stateOpenName}}
	if set.OwnerSet {
		query.Set("owner", set.Owner)
	} else {
		query.Set("created", "true")
	}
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
	return Page[Issue]{Items: items, Next: next, Partial: c.pagePartial(len(items), next, walk.page), Total: total, Indexed: true}, nil
}
