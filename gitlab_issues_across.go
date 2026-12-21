package forgeapi

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// gitlabAcrossCursorPrefix opens a user namespace walk's continuation: the
// project page, the project on it the walk stands at, and that project's
// item page.
const gitlabAcrossCursorPrefix = "w"

// The user namespace walk's page sizes: one page of projects is a page of the
// list, and each project's open items are read at the route's most
// (doc/api/rest/index.md: per_page at most 100).
const (
	gitlabProjectsPerPage = 20
	gitlabItemsPerPage    = 100
)

// gitlabOpenItems is the state filter a cross-repository list sends.
const gitlabOpenItems = "opened"

func (c *gitlabClient) listMyIssues(ctx context.Context, opts ...ListOption) (Page[Issue], error) {
	const op = "ListMyIssues"
	set, err := gitlabListing(opts)
	if err == nil {
		err = acrossListing(&set, op)
	}
	if err != nil {
		return Page[Issue]{}, err
	}
	ctx = call(ctx, c.core, op, listVariantOf(op, &set))
	if set.OwnerSet {
		return c.ownerIssues(ctx, op, &set)
	}
	query, walk, err := c.restQuery(op, RepoRef{}, &set)
	if err != nil {
		return Page[Issue]{}, err
	}
	if bounded, ok := c.unpagedList[Issue](walk.here()); ok {
		return bounded, nil
	}
	query.Set("scope", "created_by_me")
	return acrossPage(ctx, c, op, gitlabIssuesAcross(c), "GET /issues", []transport.Part{transport.Literal("/issues")}, query, walk)
}

// gitlabAcross is one kind of open item a cross-repository list reads: its
// rows' wire type R, their normalizer at home, or at the project the row's
// own reference names where home is zero, its route segment under a project
// or group, and the list's name in a refusal.
type gitlabAcross[R, T any] struct {
	normalize func(r *R, home RepoRef) T
	segment   string
	list      string
}

// gitlabIssuesAcross is the issue kind.
func gitlabIssuesAcross(c *gitlabClient) gitlabAcross[gitlabwire.RestIssue, Issue] {
	return gitlabAcross[gitlabwire.RestIssue, Issue]{segment: "/issues", list: "the issue list", normalize: func(r *gitlabwire.RestIssue, home RepoRef) Issue {
		if home.Selector == "" {
			home = gitlabReferenced(r.References)
		}
		return c.normalizeIssue(r, home)
	}}
}

// readAcross is one page of kind's rows at route, normalized at home.
func readAcross[R, T any](ctx context.Context, c *gitlabClient, op string, kind gitlabAcross[R, T], row string, route []transport.Part, query url.Values, home RepoRef) ([]T, *transport.Response, error) {
	var rows []R
	resp, err := c.readListed(ctx, op, row, route, query, nil, &rows)
	if err != nil {
		return nil, nil, err
	}
	items := make([]T, 0, len(rows))
	for i := range rows {
		items = append(items, kind.normalize(&rows[i], home))
	}
	return items, resp, nil
}

// acrossPage reads one page of a route of kind whose rows name their own
// projects.
func acrossPage[R, T any](ctx context.Context, c *gitlabClient, op string, kind gitlabAcross[R, T], row string, route []transport.Part, query url.Values, walk gitlabRestWalk) (Page[T], error) {
	query.Set(keyState, gitlabOpenItems)
	query.Set("with_labels_details", "true")
	items, resp, err := readAcross(ctx, c, op, kind, row, route, query, RepoRef{})
	if err != nil {
		return Page[T]{}, err
	}
	total, ok := statedTotal(resp.Header, "X-Total")
	if !ok {
		return Page[T]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation,
			codes.KindUpstream, kind.list+" answered an X-Total that is not a count")
	}
	more, err := c.statesNext(ctx, op, resp, walk.page)
	if err != nil {
		return Page[T]{}, err
	}
	next := walk.next(more)
	return Page[T]{Items: items, Next: next, Partial: c.pagePartial(len(items), next, walk.page), Total: total}, nil
}

// gitlabReferenced is the project a row's references name in their full
// reference, "<path>#<iid>" for an issue and "<path>!<iid>" for a merge
// request (lib/api/entities/issuable_references.rb:14-16), a family-only
// reference where they name none.
func gitlabReferenced(r *gitlabwire.References) RepoRef {
	if r == nil {
		return RepoRef{Family: FamilyGitLab}
	}
	cut := strings.LastIndexAny(r.Full, "#!")
	if cut < 0 || ValidateSelector(FamilyGitLab, r.Full[:cut]) != nil {
		return RepoRef{Family: FamilyGitLab}
	}
	return gitlabRepoRef(r.Full[:cut])
}

// ownerIssues is the cross-repository issue list under an owner scope.
func (c *gitlabClient) ownerIssues(ctx context.Context, op string, set *transport.ListSettings) (Page[Issue], error) {
	return ownerItems(ctx, c, op, set, gitlabIssuesAcross(c), url.Values{})
}

// ownerItems is a cross-repository list of kind under an owner scope, each
// route sent filter: a group's open items by the group route, or a user's
// by its projects, one page of projects a page. The owner's kind is read on
// every page, and a continuation of the other walk is refused.
func ownerItems[R, T any](ctx context.Context, c *gitlabClient, op string, set *transport.ListSettings, kind gitlabAcross[R, T], filter url.Values) (Page[T], error) {
	pc := c.core.PageCall(transport.CallName{Op: op, Scope: RepoRef{}.Encode()}, set)
	after := Cursor(set.After)
	userWalk := strings.HasPrefix(string(after), gitlabAcrossCursorPrefix)
	var walk gitlabRestWalk
	at := [3]int{1, 0, 1}
	var err error
	if userWalk {
		at, err = gitlabUserWalkAt(pc, after)
	} else {
		walk, err = gitlabRestWalkAt(pc, after)
	}
	if err != nil {
		return Page[T]{}, err
	}
	if bounded, ok := c.unpagedList[T](after); ok {
		return bounded, nil
	}
	ns, err := c.ownerLookup(ctx, op, set.Owner)
	switch {
	case err != nil:
		return Page[T]{}, err
	case ns.group != "" && !userWalk:
		query := url.Values{gitlabKeyPage: {strconv.Itoa(walk.page)}, gitlabKeyPerPage: {strconv.Itoa(set.PageBound)}}
		maps.Copy(query, filter)
		route := []transport.Part{transport.Literal("/groups/"), transport.ProjectPath(ns.group), transport.Literal(kind.segment)}
		return acrossPage(ctx, c, op, kind, "GET /groups/{id}"+kind.segment, route, query, walk)
	case ns.user != "" && (userWalk || after == ""):
		return userItems(ctx, c, op, pc, ns.user, at, kind, filter)
	}
	return Page[T]{}, transport.Local(CodeCursorInvalid, "continuation records another kind of owner than this one now is")
}

// gitlabUserWalkAt reads a user namespace walk's position from its
// continuation.
func gitlabUserWalkAt(pc transport.PageCall, c Cursor) ([3]int, error) {
	if err := ValidateCursor(c); err != nil {
		return [3]int{}, err
	}
	pos, err := pc.Resume(transport.Cursor(c), gitlabAcrossCursorPrefix, 3)
	if err != nil {
		return [3]int{}, err
	}
	if pos[0] < 1 || pos[1] < 0 || pos[2] < 1 {
		return [3]int{}, transport.Local(CodeCursorInvalid, "continuation names no project page, project and item page")
	}
	return [3]int{pos[0], pos[1], pos[2]}, nil
}

// userItems reads one page of a user namespace walk of kind at at, the
// project page, the project on it and its item page: the page's projects,
// each one's open items from the walk's item page, ending at a project whose
// items continue. An empty first page of projects is GitLab's answer for a
// private profile too ("List a user's projects", doc/api/projects.md), so it
// is marked [PartialProfileHidden].
func userItems[R, T any](ctx context.Context, c *gitlabClient, op string, pc transport.PageCall, user string, at [3]int, kind gitlabAcross[R, T], filter url.Values) (Page[T], error) {
	var projects []gitlabwire.RestProjectID
	resp, err := c.readListed(ctx, op, "GET /users/{owner}/projects",
		[]transport.Part{transport.Literal("/users/"), transport.Segment(user), transport.Literal("/projects")},
		url.Values{"simple": {memberTrue}, gitlabKeyPage: {strconv.Itoa(at[0])}, gitlabKeyPerPage: {strconv.Itoa(gitlabProjectsPerPage)}}, nil, &projects)
	if err != nil {
		return Page[T]{}, err
	}
	morePages, err := c.statesNext(ctx, op, resp, at[0])
	if err != nil {
		return Page[T]{}, err
	}
	if at[0] == 1 && len(projects) == 0 && !morePages {
		return Page[T]{Partial: c.profileHidden()}, nil
	}
	var items []T
	for j := at[1]; j < len(projects); j++ {
		page := 1
		if j == at[1] {
			page = at[2]
		}
		route := []transport.Part{transport.Literal("/projects/"), transport.Segment(strconv.FormatInt(projects[j].ID, 10)), transport.Literal(kind.segment)}
		query := url.Values{
			keyState: {gitlabOpenItems}, "with_labels_details": {"true"},
			gitlabKeyPage: {strconv.Itoa(page)}, gitlabKeyPerPage: {strconv.Itoa(gitlabItemsPerPage)},
		}
		maps.Copy(query, filter)
		rows, answer, err := readAcross(ctx, c, op, kind, "GET /projects/{id}"+kind.segment, route, query, gitlabRepoRef(projects[j].PathWithNamespace))
		if err != nil {
			return Page[T]{}, err
		}
		items = append(items, rows...)
		more, err := c.statesNext(ctx, op, answer, page)
		if err != nil {
			return Page[T]{}, err
		}
		if more {
			return walkPage(c, items, Cursor(pc.Mint(gitlabAcrossCursorPrefix, at[0], j, page+1)), at[0]), nil
		}
	}
	var next Cursor
	if morePages {
		next = Cursor(pc.Mint(gitlabAcrossCursorPrefix, at[0]+1, 0, 1))
	}
	return walkPage(c, items, next, at[0]), nil
}

// walkPage is one page of a user namespace walk at project page pages.
func walkPage[T any](c *gitlabClient, items []T, next Cursor, pages int) Page[T] {
	return Page[T]{Items: items, Next: next, Partial: c.pagePartial(len(items), next, pages)}
}

// profileHidden is the marker of an empty first page of a user's projects,
// which proves nothing omitted and nothing complete.
func (c *gitlabClient) profileHidden() *Partial {
	p := c.partial(PartialProfileHidden, 0)
	p.OmittedAtLeast = 0
	return p
}
