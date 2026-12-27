package actions

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// QueuedRun is one run of a repository that has not finished.
type QueuedRun struct {
	// ReferencedOwners are the owners of the reusable workflows the run
	// calls, ASCII letters lowercased and every other byte kept, each once, in
	// the order GitHub lists them.
	ReferencedOwners []string
	// Run is the run as the base decodes it. Its State is [forgeapi.RunQueued],
	// [forgeapi.RunInProgress] or [forgeapi.RunWaiting], or
	// [forgeapi.RunUnknown] where GitHub sent a status this library does not
	// map.
	Run forgeapi.Run
	// RepoID is the repository's id, which a rename keeps.
	RepoID int64
}

// unfinished is each status a run that has not finished holds, as the runs
// route's status filter spells it, each in the run state its rows decode to
// (https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository):
// action_required is the conclusion of a run from a fork waiting for
// approval, which reads [forgeapi.RunWaiting]. They stand in the order a run
// goes through them, so the later walk meets one that moves on between two.
var unfinished = []string{requested, actionRequired, pending, queued, inProgress, waiting}

// runsPerPage is the page size every walk asks for, GitHub's largest.
const runsPerPage = 100

// ListQueuedRuns is every run of repo that has not finished, as one page with
// no continuation, which refuses a nonempty cursor: one walk of the runs route
// per status such a run holds, each to its end, a run two walks meet answered
// once as the later read it. [forgeapi.WithRunState] walks the statuses of its
// state alone and refuses [forgeapi.RunCompleted]; [forgeapi.WithSince] holds
// every walk to the runs created since.
//
// GitHub serves 1,000 runs of one filter, so a longer walk goes on over the
// runs created before the oldest it served. A walk still short of its stated
// count marks the page [forgeapi.PartialResultWindow], and one the client's
// page bound ([forgeapi.WithListPages]) cut marks it [forgeapi.PartialBudget];
// that bound counts the pages of each 1,000 runs anew.
//
// GitHub answers a status as it stands when asked. A run that finishes after
// its walk is answered as that walk read it, and one that goes back to an
// earlier status during the call, as to queued while its next job waits, can be
// missing without a mark: the next call answers it, so read a run by its id
// before treating it as gone.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/actions/runs, one walk of 100-row pages per status a run that has not finished holds (requested, action_required, pending, queued, in_progress, waiting), or under WithRunState per status of that state, each to its end, under WithSince with created>=<bound>, past the 1,000 runs a filter serves with created<=<the oldest second served>, or <bound>..<that second>, the union answered as one page; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 7 requests per page
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.ListQueuedRuns  GitHub core, estimate 1, 1 point
func ListQueuedRuns(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, opts ...forgeapi.ListOption) (_ forgeapi.Page[QueuedRun], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	segments, err := seam.RepoSegments(repo)
	if err != nil {
		return forgeapi.Page[QueuedRun]{}, err
	}
	listing, err := seam.ResolveSince(opts)
	if err != nil {
		return forgeapi.Page[QueuedRun]{}, err
	}
	statuses, keep := unfinished, func(s forgeapi.RunState) bool { return s != forgeapi.RunCompleted }
	switch {
	case listing.After != "":
		return forgeapi.Page[QueuedRun]{}, seam.Invalid(seam.Say("the runs that have not finished answer one page, which no continuation resumes"))
	case listing.StateSet && listing.State == forgeapi.RunCompleted:
		return forgeapi.Page[QueuedRun]{}, seam.Invalid(seam.Say("a completed run has finished"))
	case listing.StateSet:
		statuses, keep = runStatuses[listing.State], func(s forgeapi.RunState) bool { return s == listing.State }
	}
	u := union{keep: keep}
	src := runSource{segments: segments, bound: listing.PageBound, since: listing.Since}
	if err := u.walkEach(ctx, x, &src, statuses); err != nil {
		return forgeapi.Page[QueuedRun]{}, err
	}
	return forgeapi.Page[QueuedRun]{Items: u.rows, Partial: u.partial(x)}, nil
}

// runSource is the run list a staged union walks: a workflow's runs or a
// repository's, below segments, bound rows a page, created at or after since
// where that is set.
type runSource struct {
	since    time.Time
	segments []string
	bound    int
	workflow bool
}

// created is the created filter of src's runs up to until, "" for none. The
// zero until is no bound:
// https://docs.github.com/en/search-github/getting-started-with-searching-on-github/understanding-the-search-syntax#query-for-dates
func (src *runSource) created(until time.Time) string {
	from, to := src.since.UTC().Format(time.RFC3339), until.UTC().Format(time.RFC3339)
	switch {
	case src.since.IsZero() && until.IsZero():
		return ""
	case until.IsZero():
		return ">=" + from
	case src.since.IsZero():
		return "<=" + to
	}
	return from + ".." + to
}

// union is the runs the walks answered and how complete they were.
type union struct {
	// keep is whether a run in a state stays in the union.
	keep func(forgeapi.RunState) bool
	// held is a page's own marker other than its page cap, the first met.
	held *forgeapi.Partial
	rows []QueuedRun
	// served is the rows every walk was served, a run two walks met counted
	// twice.
	served int
	// omitted is the stated runs the walks that ended did not answer.
	omitted int
	cut     bool
}

// walkEach walks src once per status, each to its end.
func (u *union) walkEach(ctx context.Context, x *seam.Conn, src *runSource, statuses []string) error {
	for _, status := range statuses {
		if err := u.walk(ctx, x, src, status); err != nil {
			return err
		}
	}
	return nil
}

// walk adds every run of one status to the union, window by window: GitHub
// lists the newest first and stops a filter at its result window, so the next
// one ends at the oldest second served. It stops at a second that fills a
// window of its own, the runs not served omitted.
func (u *union) walk(ctx context.Context, x *seam.Conn, src *runSource, status string) error {
	var until time.Time
	for {
		oldest, left, err := u.window(ctx, x, src, status, src.created(until))
		switch {
		case err != nil || u.cut || left == 0:
			return err
		case src.workflow || oldest.IsZero() || oldest.Equal(until):
			u.omitted += left
			return nil
		}
		until = oldest
	}
}

// window adds the runs of one status and created filter to the union, page by
// page, and answers the second of the oldest it served, the zero time where
// none, and how many of the stated runs it did not serve.
func (u *union) window(ctx context.Context, x *seam.Conn, src *runSource, status, created string) (oldest time.Time, left int, err error) {
	var after forgeapi.Cursor
	read, total := 0, 0
	for {
		page, stated, err := runsPage(ctx, x, src, status, created, after)
		if err != nil {
			return oldest, 0, err
		}
		// The page past GitHub's result window states a count of 0.
		total = max(total, stated)
		read += len(page.Items)
		u.served += len(page.Items)
		u.add(page.Items)
		for i := range page.Items {
			if at := page.Items[i].Run.CreatedAt.UTC().Truncate(time.Second); oldest.IsZero() || at.Before(oldest) {
				oldest = at
			}
		}
		switch {
		case page.Partial != nil && page.Partial.Reason == forgeapi.PartialPaginationCap:
			u.cut = true
			return oldest, 0, nil
		case page.Partial != nil && u.held == nil:
			u.held = page.Partial
		}
		if page.Next == "" {
			return oldest, max(total-read, 0), nil
		}
		after = page.Next
	}
}

// runsPage is one page of status's walk of src under a created filter, resumed
// at after, and the count GitHub states for the whole filter.
func runsPage(ctx context.Context, x *seam.Conn, src *runSource, status, created string, after forgeapi.Cursor) (forgeapi.Page[QueuedRun], int, error) {
	opts := []forgeapi.ListOption{forgeapi.WithPageBound(src.bound)}
	if after != "" {
		opts = append(opts, forgeapi.WithAfter(after))
	}
	total := 0
	call := &seam.Call{Segments: src.segments, Query: url.Values{"status": {status}}}
	if created != "" {
		call.Query.Set("created", created)
	}
	decode := func(_ seam.Answer, w *seam.GitHubRuns) (seam.Rows[QueuedRun], error) {
		rows := make([]QueuedRun, 0, len(w.WorkflowRuns))
		for i := range w.WorkflowRuns {
			rows = append(rows, queuedRun(x, &w.WorkflowRuns[i]))
		}
		total = w.TotalCount
		return seam.Rows[QueuedRun]{Items: rows, Answered: len(w.WorkflowRuns), Total: &w.TotalCount}, nil
	}
	if src.workflow {
		page, err := seam.List(ctx, x, opListWorkflowRuns, call, opts, decode)
		return page, total, err
	}
	page, err := seam.List(ctx, x, opListQueuedRuns, call, opts, decode)
	return page, total, err
}

// add keeps each run once, a run already held replaced by its later answer,
// and drops one in a state the union does not keep.
func (u *union) add(rows []QueuedRun) {
	for i := range rows {
		at := slices.IndexFunc(u.rows, func(r QueuedRun) bool { return r.Run.Ref.ID == rows[i].Run.Ref.ID })
		kept := u.keep(rows[i].Run.State)
		switch {
		case at >= 0 && !kept:
			u.rows = slices.Delete(u.rows, at, at+1)
		case at >= 0:
			u.rows[at] = rows[i]
		case kept:
			u.rows = append(u.rows, rows[i])
		}
	}
}

// partial is the union's marker: a page's own first, then a walk the page
// bound cut, then a walk GitHub's result window stopped.
func (u *union) partial(x *seam.Conn) *forgeapi.Partial {
	switch {
	case u.held != nil:
		return u.held
	case u.cut:
		return x.Partial(forgeapi.PartialBudget, len(u.rows), 1)
	case u.omitted > 0:
		return x.Partial(forgeapi.PartialResultWindow, u.served, u.omitted)
	}
	return nil
}

// queuedRun is w as a queued run.
func queuedRun(x *seam.Conn, w *seam.GitHubRun) QueuedRun {
	var owners []string
	for _, ref := range w.ReferencedWorkflows {
		owner, _, found := strings.Cut(ref.Path, "/")
		if owner = seam.FoldASCII(owner); found && owner != "" && !slices.Contains(owners, owner) {
			owners = append(owners, owner)
		}
	}
	return QueuedRun{Run: x.DecodeGitHubRun(w), RepoID: w.Repository.ID, ReferencedOwners: owners}
}
