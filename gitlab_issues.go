package forgeapi

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// gitlabItemFilter is a REST item list's state and last update as set names them.
func gitlabItemFilter(set *transport.ListSettings) url.Values {
	state, ok := gitlabPRListStates[set.State]
	if !ok {
		state = memberAll
	}
	filter := url.Values{keyState: {state}}
	if set.UpdatedSinceSet {
		filter.Set("updated_after", set.UpdatedSince.Format(time.RFC3339))
	}
	return filter
}

// gitlabIssueRecordStates maps an issue record's state.
var gitlabIssueRecordStates = map[string]IssueState{"opened": IssueStateOpen, stateClosedName: IssueStateClosed}

// gitlabIssueTypes maps an issue's issue_type, totally over the base types
// an issue takes (app/models/work_items/types_framework/provider.rb:17-29).
var gitlabIssueTypes = map[string]IssueType{
	"issue": IssueTypeIssue, "incident": IssueTypeIncident, "test_case": IssueTypeTestCase,
	"requirement": IssueTypeRequirement, "task": IssueTypeTask, "ticket": IssueTypeTicket,
}

// gitlabDateLayout is the form GitLab sends a date in, "2022-11-20"
// (lib/api/entities/issue_basic.rb:45).
const gitlabDateLayout = time.DateOnly

func (c *gitlabClient) listIssues(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Issue], error) {
	const op = "ListIssues"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Page[Issue]{}, err
	}
	set, err := gitlabListing(opts)
	if err == nil {
		err = issueListing(&set, op)
	}
	if err != nil {
		return Page[Issue]{}, err
	}
	query, walk, err := c.restQuery(op, repo, &set)
	if err != nil {
		return Page[Issue]{}, err
	}
	if bounded, ok := c.unpagedList[Issue](walk.here()); ok {
		return bounded, nil
	}
	maps.Copy(query, gitlabItemFilter(&set))
	query.Set("with_labels_details", "true")
	if set.LabelsSet {
		query.Set("labels", strings.Join(set.Labels, ","))
	}
	var rows []gitlabwire.RestIssue
	resp, err := c.readListed(ctx, op, "GET /projects/{id}/issues", gitlabProjectRoute(repo, "/issues"), query, nil, &rows)
	if err != nil {
		return Page[Issue]{}, err
	}
	moved, err := c.listMoved(ctx, op, resp)
	if err != nil {
		return Page[Issue]{}, err
	}
	home := repo
	if moved != nil {
		home = moved.To.Ref
	}
	items := make([]Issue, 0, len(rows))
	for i := range rows {
		items = append(items, c.normalizeIssue(&rows[i], home))
	}
	total, ok := statedTotal(resp.Header, "X-Total")
	if !ok {
		return Page[Issue]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation,
			codes.KindUpstream, "the issue list answered an X-Total that is not a count")
	}
	more, err := c.statesNext(ctx, op, resp, walk.page)
	if err != nil {
		return Page[Issue]{}, err
	}
	next := walk.next(more)
	page := Page[Issue]{Items: items, Next: next, Partial: c.pagePartial(len(items), next, walk.page), Moved: moved, Total: total}
	return worded(page, set.LastWords, c.issueWords(ctx, op))
}

func (c *gitlabClient) readIssue(ctx context.Context, repo RepoRef, issue IssueRef, opts ...ReadOption) (Issue, error) {
	const op = "ReadIssue"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Issue{}, err
	}
	if err := checkIssueRef(issue); err != nil {
		return Issue{}, err
	}
	set, err := issueReadOptions(opts)
	if err != nil {
		return Issue{}, err
	}
	var record gitlabwire.RestIssue
	resp, err := c.readJSON(ctx, op, "GET /projects/{id}/issues/{iid}", gitlabProjectRoute(repo, "/issues/"+strconv.Itoa(issue.Number)), &record)
	if err != nil {
		return Issue{}, err
	}
	moved, err := c.listMoved(ctx, op, resp)
	if err != nil {
		return Issue{}, err
	}
	if moved != nil {
		fe := c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeRepoRefStale, codes.KindMoved,
			"this project answered from another address, which on this product is a rename or a transfer; its new home is named here, so re-point the reference that was stored")
		return Issue{}, movedError(fe, moved.ForgeID, moved.To)
	}
	return wordedOne(c.normalizeIssue(&record, repo), set.lastWords, c.issueWords(ctx, op))
}

// listMoved is the move a project-addressed read's answer shows, nil where
// it shows none. GitLab answers a GET of a moved project's path with a 301
// to the route by its id (lib/api/helpers.rb:200-204), whose project the one
// further read here names; a hop to no project route, or a new home that
// read cannot answer, is the moved refusal naming no home.
func (c *gitlabClient) listMoved(ctx context.Context, op string, resp *transport.Response) (*Move, error) {
	if resp == nil || !resp.Redirected {
		return nil, nil
	}
	id := c.core.ForgeIDIn(resp)
	stale := func() error {
		fe := c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeRepoRefStale, codes.KindMoved,
			"this project answered from another address, which on this product is a rename or a transfer, and no readable project answered there, so re-point by its forge id or by listing the repositories again")
		return movedError(fe, id, nil)
	}
	if id == 0 {
		return nil, stale()
	}
	var record gitlabwire.RestProject
	route := []transport.Part{transport.Literal("/projects/"), transport.Segment(strconv.FormatInt(id, 10))}
	if _, err := c.readJSON(ctx, op, "GET /projects/{id}", route, &record); err != nil || record.ID != id || record.PathWithNamespace == "" {
		return nil, stale()
	}
	home := gitlabNormalizeRepo(c.core, &record)
	return &Move{ForgeID: id, To: &home}, nil
}

// normalizeIssue is the issue record normalizer.
func (c *gitlabClient) normalizeIssue(r *gitlabwire.RestIssue, repo RepoRef) Issue {
	out := Issue{
		Ref:         IssueRef{Number: r.IID},
		Repo:        repo,
		ForgeID:     r.ID,
		RepoForgeID: r.ProjectID,
		Assignees:   loginsOf(r.Assignees, gitlabLogin),
		Title:       r.Title,
		Body:        r.Description,
		AuthorKind:  AccountKindUnknown,
		WebURL:      r.WebURL,
		Labels:      gitlabLabels(r.Labels),
		Comments:    countOf(r.UserNotesCount),
		CreatedAt:   r.CreatedAt,
		UpdatedAt:   r.UpdatedAt,
		ClosedAt:    timeOf(r.ClosedAt),
		DueDate:     c.date("issue due date (rest)", r.DueDate),
		State:       memberOf(c.core, "issue state (rest)", r.State, gitlabIssueRecordStates),
		Type:        memberOf(c.core, "issue type (rest)", r.IssueType, gitlabIssueTypes),
		Locked:      r.DiscussionLocked != nil && *r.DiscussionLocked,
	}
	if r.Author != nil {
		out.Author = r.Author.Username
	}
	if r.MovedToID != nil {
		out.MovedTo = *r.MovedToID
	}
	if r.Links != nil {
		out.DuplicateOf = c.issueLink(r.Links.ClosedAsDuplicateOf)
	}
	return out
}

func (c *gitlabClient) issueWords(ctx context.Context, op string) func(*Issue) error {
	return func(item *Issue) (err error) {
		item.LastWords, err = c.lastNotes(ctx, op, "GET /projects/{id}/issues/{iid}/notes", item.RepoForgeID, "/issues/", item.Ref.Number, item.Comments)
		return err
	}
}

func (c *gitlabClient) pullWords(ctx context.Context, op string) func(*PullRequest) error {
	return func(item *PullRequest) (err error) {
		item.LastWords, err = c.lastNotes(ctx, op, "GET /projects/{id}/merge_requests/{iid}/notes", item.RepoForgeID, "/merge_requests/", item.Ref.Number, item.Comments)
		return err
	}
}

// lastNotes reads the newest notes people wrote on an item of project, none
// where its count of them is zero: only_comments leaves out what GitLab notes
// itself, such as a push or an approval (lib/api/notes.rb,
// app/models/user_preference.rb NOTES_FILTERS).
func (c *gitlabClient) lastNotes(ctx context.Context, op, row string, project int64, segment string, iid, comments int) ([]Word, error) {
	if comments == 0 {
		return []Word{}, nil
	}
	var notes []gitlabwire.RestNote
	route := []transport.Part{
		transport.Literal("/projects/"), transport.Segment(strconv.FormatInt(project, 10)),
		transport.Literal(segment), transport.Segment(strconv.Itoa(iid)), transport.Literal("/notes"),
	}
	query := url.Values{
		"activity_filter": {"only_comments"}, gitlabKeyOrderBy: {"created_at"}, gitlabKeySort: {gitlabSortDesc},
		gitlabKeyPage: {"1"}, gitlabKeyPerPage: {strconv.Itoa(lastWords)},
	}
	if _, err := c.readListed(ctx, op, row, route, query, nil, &notes); err != nil {
		return nil, err
	}
	words := make([]Word, 0, len(notes))
	for i := range notes {
		word := Word{At: notes[i].CreatedAt}
		if a := notes[i].Author; a != nil {
			word.Author, word.AuthorKind = a.Username, gitlabAccountKind(a.Bot)
		}
		words = append(words, word)
	}
	slices.Reverse(words)
	return newest(words), nil
}

func gitlabLogin(u *gitlabwire.RestUser) string { return u.Username }

// issueLink reads an issue's API address, /projects/{id}/issues/{iid}
// (lib/api/entities/issue.rb:43-45), zero for any other.
func (c *gitlabClient) issueLink(address string) IssueLink {
	if address == "" {
		return IssueLink{}
	}
	rest, ok := c.core.UnderAPI(address)
	parts := strings.Split(strings.TrimPrefix(rest, "/"), "/")
	if !ok || len(parts) != 4 || parts[0] != "projects" || parts[2] != memberIssues {
		return IssueLink{}
	}
	project, projectErr := strconv.ParseInt(parts[1], 10, 64)
	iid, iidErr := strconv.Atoi(parts[3])
	if projectErr != nil || iidErr != nil || project <= 0 || iid <= 0 {
		return IssueLink{}
	}
	return IssueLink{RepoForgeID: project, Ref: IssueRef{Number: iid}}
}

// date reads a GitLab date as midnight UTC, zero where it is absent or
// unreadable, which is counted as an unmapped value.
func (c *gitlabClient) date(field, raw string) time.Time {
	if raw == "" {
		return time.Time{}
	}
	t, err := time.Parse(gitlabDateLayout, raw)
	if err != nil {
		unmappedOn(c.core, field, raw)
		return time.Time{}
	}
	return t
}

// gitlabLabels is the label normalizer.
func gitlabLabels(in []gitlabwire.RestLabel) []Label {
	if len(in) == 0 {
		return nil
	}
	out := make([]Label, 0, len(in))
	for i := range in {
		l := &in[i]
		out = append(out, Label{
			Name: l.Name, Color: labelColor(l.Color), Description: l.Description, TextColor: labelColor(l.TextColor),
			Archived: l.Archived != nil && *l.Archived, OpenIssues: countOf(l.OpenIssuesCount),
			ClosedIssues: countOf(l.ClosedIssuesCount), OpenPullRequests: countOf(l.OpenMergeRequestsCount),
		})
	}
	return out
}
