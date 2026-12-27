package forgeapi

import (
	"context"
	"maps"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// gitlabAcrossCursorPrefix opens a user namespace walk's continuation: the
// walk's page of projects, the id of the project it stands at and that
// project's item page.
const gitlabAcrossCursorPrefix = "n"

// The user namespace walk's page sizes: one page of projects is a page of the
// list, and each project's open items are read at the route's most
// (doc/api/rest/index.md: per_page at most 100).
const (
	gitlabProjectsPerPage = 20
	gitlabItemsPerPage    = 100
)

// gitlabOpenItems is the state filter a cross-repository list sends.
const gitlabOpenItems = "opened"

// gitlabAssignedToMe is the scope of the items the token's user is assigned
// to (lib/api/issues.rb:94, lib/api/helpers/merge_requests_helpers.rb:90).
const gitlabAssignedToMe = "assigned_to_me"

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
	filter := url.Values{}
	if set.Assigned {
		filter.Set("scope", gitlabAssignedToMe)
	}
	if set.OwnerSet {
		page, failed := ownerItems(ctx, c, op, &set, gitlabIssuesAcross(c), filter)
		if failed != nil {
			return Page[Issue]{}, failed
		}
		return worded(page, set.LastWords, c.issueWords(ctx, op))
	}
	query, walk, err := c.restQuery(op, RepoRef{}, &set)
	if err != nil {
		return Page[Issue]{}, err
	}
	if bounded, ok := c.unpagedList[Issue](walk.here()); ok {
		return bounded, nil
	}
	query.Set("scope", "created_by_me")
	maps.Copy(query, filter)
	page, err := acrossPage(ctx, c, op, gitlabIssuesAcross(c), "GET /issues", []transport.Part{transport.Literal("/issues")}, query, walk)
	if err != nil {
		return Page[Issue]{}, err
	}
	return worded(page, set.LastWords, c.issueWords(ctx, op))
}

// gitlabAcross is one kind of open item a cross-repository list reads: its
// rows' wire type R, their normalizer at home, or at the project the row's
// own reference names where home is zero, its route segment under a project
// or group, and the list's name in a refusal. readable is the filter of a
// user's projects that leaves out those whose own setting makes GitLab refuse
// the list, empty where none does.
type gitlabAcross[R, T any] struct {
	normalize func(r *R, home RepoRef) T
	segment   string
	list      string
	readable  projectFilter
}

// projectFilter is a query key of a user's projects that leaves some out.
type projectFilter string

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

// ownerItems is a cross-repository list of kind under an owner scope, each
// route sent filter: a group's open items by the group route, or a user's
// by its projects, one page of projects a page. The owner's kind is read on
// every page, and a continuation of the other walk is refused.
func ownerItems[R, T any](ctx context.Context, c *gitlabClient, op string, set *transport.ListSettings, kind gitlabAcross[R, T], filter url.Values) (Page[T], error) {
	pc := c.core.PageCall(transport.CallName{Op: op, Scope: RepoRef{}.Encode()}, set)
	after := Cursor(set.After)
	userWalk := strings.HasPrefix(string(after), gitlabAcrossCursorPrefix)
	var walk gitlabRestWalk
	at := gitlabUserAt{window: 1}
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

// gitlabUserAt is where a user namespace walk stands: its page of projects,
// counted for the page bound, and the projects of id project and below,
// newest id first, the first at item page where it is that project, which
// is zero at the walk's start. A project deleted or moved away before the
// walk resumes inside it is out of the walk's scope, so the walk goes on at
// the next project below it from item page 1, as the next walk would.
type gitlabUserAt struct {
	project int64
	window  int
	page    int
}

// gitlabUserWalkAt reads a user namespace walk's position from its
// continuation.
func gitlabUserWalkAt(pc transport.PageCall, c Cursor) (gitlabUserAt, error) {
	if err := ValidateCursor(c); err != nil {
		return gitlabUserAt{}, err
	}
	pos, err := pc.ResumeWide(transport.Cursor(c), gitlabAcrossCursorPrefix, 3)
	if err != nil {
		return gitlabUserAt{}, err
	}
	window, project, page := pos[0], pos[1], pos[2]
	if window < 1 || window > transport.MaxPosition || project < 1 || project == math.MaxInt64 || page < 1 || page > transport.MaxPosition {
		return gitlabUserAt{}, transport.Local(CodeCursorInvalid, "continuation names no page of projects, project and item page")
	}
	return gitlabUserAt{window: int(window), project: project, page: int(page)}, nil
}

// userItems reads one page of a user namespace walk of kind at at: the
// user's projects by id, newest first, from the project the walk stands at,
// so that a project created or removed between two pages moves no other,
// and each one's open items, ending at a project whose items continue. An
// empty first page of projects is GitLab's answer for a private profile too
// ("List a user's projects", doc/api/projects.md), so it is marked
// [PartialProfileHidden], unless the user has projects kind's filter left out.
func userItems[R, T any](ctx context.Context, c *gitlabClient, op string, pc transport.PageCall, user string, at gitlabUserAt, kind gitlabAcross[R, T], filter url.Values) (Page[T], error) {
	projects, morePages, err := c.userWalkProjects(ctx, op, at, user, kind.readable)
	if err != nil {
		return Page[T]{}, err
	}
	if at.project == 0 && len(projects) == 0 && !morePages {
		hidden, err := c.emptyUser(ctx, op, at, user, kind.readable)
		return Page[T]{Partial: hidden}, err
	}
	var items []T
	for j := range projects {
		page := 1
		if projects[j].ID == at.project {
			page = at.page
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
			return walkPage(c, items, Cursor(pc.MintWide(gitlabAcrossCursorPrefix, int64(at.window), projects[j].ID, int64(page+1))), at.window), nil
		}
	}
	var next Cursor
	if morePages {
		next = Cursor(pc.MintWide(gitlabAcrossCursorPrefix, int64(at.window+1), projects[len(projects)-1].ID-1, 1))
	}
	return walkPage(c, items, next, at.window), nil
}

// emptyUser is the marker of user's empty first page of projects under the
// readable filter, nil where the user has projects the filter left out.
func (c *gitlabClient) emptyUser(ctx context.Context, op string, at gitlabUserAt, user string, readable projectFilter) (*Partial, error) {
	if readable != "" {
		projects, _, err := c.userWalkProjects(ctx, op, at, user, "")
		if err != nil || len(projects) > 0 {
			return nil, err
		}
	}
	return c.profileHidden(), nil
}

// userWalkProjects is the page of user's projects a walk standing at at
// reads under the readable filter, newest id first, and whether more follow.
func (c *gitlabClient) userWalkProjects(ctx context.Context, op string, at gitlabUserAt, user string, readable projectFilter) ([]gitlabwire.RestProjectID, bool, error) {
	query := url.Values{
		"simple": {memberTrue}, gitlabKeyOrderBy: {"id"}, gitlabKeySort: {gitlabSortDesc},
		gitlabKeyPage: {"1"}, gitlabKeyPerPage: {strconv.Itoa(gitlabProjectsPerPage)},
	}
	if readable != "" {
		query.Set(string(readable), memberTrue)
	}
	if at.project != 0 {
		query.Set("id_before", strconv.FormatInt(at.project+1, 10))
	}
	var projects []gitlabwire.RestProjectID
	resp, err := c.readListed(ctx, op, "GET /users/{owner}/projects",
		[]transport.Part{transport.Literal("/users/"), transport.Segment(user), transport.Literal("/projects")}, query, nil, &projects)
	if err != nil {
		return nil, false, err
	}
	more, err := c.statesNext(ctx, op, resp, 1)
	if err != nil {
		return nil, false, err
	}
	if !gitlabNewestFirst(projects, at.project) || more && (len(projects) == 0 || projects[len(projects)-1].ID == 1) {
		return nil, false, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream,
			"the user's projects answered out of the order asked, past the project the walk stands at, or more after the last there can be")
	}
	return projects, more, nil
}

// gitlabNewestFirst reports whether projects answer ids that fall, each
// positive and below the one before, from at most from, or from any where
// from is zero.
func gitlabNewestFirst(projects []gitlabwire.RestProjectID, from int64) bool {
	ceiling := int64(math.MaxInt64)
	if from != 0 {
		ceiling = from + 1
	}
	for i := range projects {
		if projects[i].ID <= 0 || projects[i].ID >= ceiling {
			return false
		}
		ceiling = projects[i].ID
	}
	return true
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
