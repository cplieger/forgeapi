package forgeapi

import (
	"context"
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
	return c.issuePage(ctx, op, "GET /issues", []transport.Part{transport.Literal("/issues")}, query, walk)
}

// issuePage reads one page of an issue route whose rows name their own
// projects.
func (c *gitlabClient) issuePage(ctx context.Context, op, row string, route []transport.Part, query url.Values, walk gitlabRestWalk) (Page[Issue], error) {
	query.Set(keyState, gitlabOpenItems)
	query.Set("with_labels_details", "true")
	var rows []gitlabwire.RestIssue
	resp, err := c.readListed(ctx, op, row, route, query, nil, &rows)
	if err != nil {
		return Page[Issue]{}, err
	}
	total, ok := statedTotal(resp.Header, "X-Total")
	if !ok {
		return Page[Issue]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation,
			codes.KindUpstream, "the issue list answered an X-Total that is not a count")
	}
	items := make([]Issue, 0, len(rows))
	for i := range rows {
		items = append(items, c.normalizeIssue(&rows[i], gitlabReferenced(&rows[i])))
	}
	next := walk.next(resp.Header)
	return Page[Issue]{Items: items, Next: next, Partial: c.pagePartial(len(items), next, walk.page), Total: total}, nil
}

// gitlabReferenced is the project an issue row names in its full reference,
// a family-only reference where it names none.
func gitlabReferenced(r *gitlabwire.RestIssue) RepoRef {
	if r.References == nil {
		return RepoRef{Family: FamilyGitLab}
	}
	path, _, found := strings.Cut(r.References.Full, "#")
	if !found || ValidateSelector(FamilyGitLab, path) != nil {
		return RepoRef{Family: FamilyGitLab}
	}
	return gitlabRepoRef(path)
}

// gitlabNamespace is an owner as the cross-repository walk addresses it: a
// group's route id, a user's, and the answer the kind was read on.
type gitlabNamespace struct {
	answer      *transport.Response
	group, user string
}

// namespaceOf reads owner's kind: a name with any letter in it from GET
// /namespaces/{owner}, whose kind is user or group and whose full path is
// a user's username; a name of digits alone, which that route reads as an
// id, by name through the OwnerLookup document, a group before a user.
func (c *gitlabClient) namespaceOf(ctx context.Context, op, owner string) (gitlabNamespace, error) {
	if strings.Trim(owner, "0123456789") == "" {
		routes, err := c.ownerRoutes(ctx, op, owner)
		if err != nil {
			return gitlabNamespace{}, err
		}
		if routes.group != "" {
			return gitlabNamespace{answer: routes.lookup, group: routes.group}, nil
		}
		return gitlabNamespace{answer: routes.lookup, user: routes.user}, nil
	}
	path, err := transport.BuildPath(transport.Literal("/namespaces/"), transport.ProjectPath(owner))
	if err != nil {
		return gitlabNamespace{}, err
	}
	var ns gitlabwire.RestNamespace
	resp, err := c.do(ctx, declare(c.core, "GET /namespaces/{owner}", &transport.Request{
		Op: op, Method: http.MethodGet, Built: path, Page: 1, OwnerStatus: http.StatusNotFound, Into: &ns,
	}))
	if err != nil {
		return gitlabNamespace{}, err
	}
	switch ns.Kind {
	case memberUser:
		return gitlabNamespace{answer: resp, user: ns.FullPath}, nil
	case "group":
		return gitlabNamespace{answer: resp, group: ns.FullPath}, nil
	}
	return gitlabNamespace{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream,
		"the namespace record is neither a user nor a group")
}

// ownerIssues is the cross-repository issue list under an owner scope: a
// group's open issues by the group route, or a user's by its projects, one
// page of projects a page. The owner's kind is read on every page, and a
// continuation of the other walk is refused.
func (c *gitlabClient) ownerIssues(ctx context.Context, op string, set *transport.ListSettings) (Page[Issue], error) {
	pc := c.core.PageCall(op, RepoRef{}.Encode(), set)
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
		return Page[Issue]{}, err
	}
	if bounded, ok := c.unpagedList[Issue](after); ok {
		return bounded, nil
	}
	ns, err := c.namespaceOf(ctx, op, set.Owner)
	switch {
	case err != nil:
		return Page[Issue]{}, err
	case ns.group != "" && !userWalk:
		query := url.Values{gitlabKeyPage: {strconv.Itoa(walk.page)}, gitlabKeyPerPage: {strconv.Itoa(set.PageBound)}}
		route := []transport.Part{transport.Literal("/groups/"), transport.ProjectPath(ns.group), transport.Literal("/issues")}
		return c.issuePage(ctx, op, "GET /groups/{id}/issues", route, query, walk)
	case ns.user != "" && (userWalk || after == ""):
		return c.userIssues(ctx, op, pc, ns.user, at)
	}
	return Page[Issue]{}, transport.Local(CodeCursorInvalid, "continuation was minted for another kind of owner than this one now is")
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

// userIssues reads one page of a user namespace walk at at, the project
// page, the project on it and its item page: the page's projects, each
// one's open items from the walk's item page, ending at a project whose
// items continue. An empty first page of projects is GitLab's answer for a
// private profile too ("List a user's projects", doc/api/projects.md), so it
// is marked [PartialProfileHidden].
func (c *gitlabClient) userIssues(ctx context.Context, op string, pc transport.PageCall, user string, at [3]int) (Page[Issue], error) {
	var projects []gitlabwire.RestProjectID
	resp, err := c.readListed(ctx, op, "GET /users/{owner}/projects",
		[]transport.Part{transport.Literal("/users/"), transport.Segment(user), transport.Literal("/projects")},
		url.Values{"simple": {memberTrue}, gitlabKeyPage: {strconv.Itoa(at[0])}, gitlabKeyPerPage: {strconv.Itoa(gitlabProjectsPerPage)}}, nil, &projects)
	if err != nil {
		return Page[Issue]{}, err
	}
	if at[0] == 1 && len(projects) == 0 {
		return Page[Issue]{Partial: c.profileHidden()}, nil
	}
	var items []Issue
	for j := at[1]; j < len(projects); j++ {
		page := 1
		if j == at[1] {
			page = at[2]
		}
		route := []transport.Part{transport.Literal("/projects/"), transport.Segment(strconv.FormatInt(projects[j].ID, 10)), transport.Literal("/issues")}
		query := url.Values{
			keyState: {gitlabOpenItems}, "with_labels_details": {"true"},
			gitlabKeyPage: {strconv.Itoa(page)}, gitlabKeyPerPage: {strconv.Itoa(gitlabItemsPerPage)},
		}
		var rows []gitlabwire.RestIssue
		answer, err := c.readListed(ctx, op, "GET /projects/{id}/issues", route, query, nil, &rows)
		if err != nil {
			return Page[Issue]{}, err
		}
		for i := range rows {
			items = append(items, c.normalizeIssue(&rows[i], gitlabRepoRef(projects[j].PathWithNamespace)))
		}
		if next, more := gitlabNextPage(answer.Header); more {
			return c.walkPage(items, Cursor(pc.Mint(gitlabAcrossCursorPrefix, at[0], j, next)), at[0]), nil
		}
	}
	var next Cursor
	if _, more := gitlabNextPage(resp.Header); more {
		next = Cursor(pc.Mint(gitlabAcrossCursorPrefix, at[0]+1, 0, 1))
	}
	return c.walkPage(items, next, at[0]), nil
}

// walkPage is one page of a user namespace walk at project page pages.
func (c *gitlabClient) walkPage(items []Issue, next Cursor, pages int) Page[Issue] {
	return Page[Issue]{Items: items, Next: next, Partial: c.pagePartial(len(items), next, pages)}
}

// profileHidden is the marker of an empty first page of a user's projects,
// which proves nothing omitted and nothing complete.
func (c *gitlabClient) profileHidden() *Partial {
	p := c.partial(PartialProfileHidden, 0)
	p.OmittedAtLeast = 0
	return p
}
