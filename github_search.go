package forgeapi

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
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

// githubSearchQuery is a cross-repository search's query: the item type, the
// account's own items or, under an owner scope, every item in the owner's
// repositories, and the open state
// (https://docs.github.com/en/search-github/searching-on-github/searching-issues-and-pull-requests).
func githubSearchQuery(itemType string, set *transport.ListSettings) string {
	scope := "author:@me"
	if set.OwnerSet {
		scope = "user:" + set.Owner
	}
	return "type:" + itemType + " " + scope + " state:open"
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
	pc := c.core.PageCall(op, RepoRef{}.Encode(), &set)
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
	items := make([]Issue, 0, len(search.Nodes))
	for _, node := range search.Nodes {
		if node == nil || node.Typename != "Issue" {
			if !result.Partial {
				return Page[Issue]{}, c.core.Fail(ctx, op, ex, result.Answer, CodeValidation, codes.KindUpstream,
					"the search answered a row that is no Issue with no error beside it to say why")
			}
			continue
		}
		items = append(items, c.normalizeDocIssue(node))
	}
	served += len(items)
	page := Page[Issue]{Items: items, Next: githubSearchNext(pc, search.PageInfo, served), Indexed: true}
	switch {
	case result.Partial:
		page.Partial = c.partial(PartialGraphQLPartial, len(items))
	case page.Next == "" && search.IssueCount > served:
		page.Partial = c.partial(PartialResultWindow, served)
		page.Partial.OmittedAtLeast = search.IssueCount - served
	}
	return page, nil
}

// normalizeDocIssue is the search row normalizer; the row carries its own
// repository, a family-only reference where it named none.
func (c *githubClient) normalizeDocIssue(n *githubwire.DocSearchIssue) Issue {
	repo := RepoRef{Family: FamilyGitHub}
	if n.Repository != nil && n.Repository.NameWithOwner != "" {
		repo = githubRepoRef(n.Repository.NameWithOwner)
	}
	out := Issue{
		Ref: IssueRef{Number: n.Number}, Repo: repo, ForgeID: n.DatabaseID, Title: n.Title, Body: n.Body, WebURL: n.URL,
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
	if n.Comments != nil {
		out.Comments = n.Comments.TotalCount
	}
	if n.IssueType != nil {
		out.TypeName = n.IssueType.Name
	}
	if d := n.DuplicateOf; d != nil && d.Repository != nil && d.Repository.DatabaseID > 0 && d.Number > 0 {
		out.DuplicateOf = IssueLink{RepoForgeID: d.Repository.DatabaseID, Ref: IssueRef{Number: d.Number}}
	}
	return out
}

// githubSearchNext is the continuation one search page mints, empty where no
// further page is reached: the rows the walk has been served, this page's
// included, beside the connection's own position.
func githubSearchNext(call transport.PageCall, info githubwire.DocPageInfo, served int) Cursor {
	if !info.HasNextPage || info.EndCursor == "" {
		return ""
	}
	return Cursor(call.MintPosition(githubSearchPrefix, strconv.Itoa(served), base64.RawURLEncoding.EncodeToString([]byte(info.EndCursor))))
}

// githubDecodeSearchAfter recovers the upstream position and the rows served
// from a search continuation call minted, the empty one being the first page.
func githubDecodeSearchAfter(call transport.PageCall, c Cursor) (position string, served int, err error) {
	if c == "" {
		return "", 0, nil
	}
	if invalid := ValidateCursor(c); invalid != nil {
		return "", 0, invalid
	}
	if !strings.HasPrefix(string(c), githubSearchPrefix) {
		return "", 0, transport.Local(CodeCursorInvalid,
			"continuation was minted by another of this family's lists and this call reads a cross-repository search, so it names no position here")
	}
	fields, err := call.ResumePosition(transport.Cursor(c), githubSearchPrefix, 2)
	if err != nil {
		return "", 0, err
	}
	served, notCount := strconv.Atoi(fields[0])
	if notCount != nil || served < 0 || served > githubMaxSearchServed {
		return "", 0, transport.Local(CodeCursorInvalid, "continuation names no count of the rows its walk was served")
	}
	raw, notPosition := base64.RawURLEncoding.DecodeString(fields[1])
	if notPosition != nil || len(raw) == 0 {
		return "", 0, transport.Local(CodeCursorInvalid, "continuation is not one of this library's own")
	}
	return string(raw), served, nil
}
