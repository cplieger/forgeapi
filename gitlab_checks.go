package forgeapi

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// gitlabStatusPageMax is the most statuses one page asks for, GitLab's
// per_page ceiling (doc/api/rest/_index.md, "Pagination").
const gitlabStatusPageMax = 100

// gitlabCheckStates maps a commit status's status, totally over GitLab's
// AVAILABLE_STATUSES (app/models/concerns/ci/has_status.rb:9-23 at
// v19.6.3-ee). A manual job not played, like a cancelled or a skipped one,
// neither passed nor failed.
var gitlabCheckStates = map[string]CheckState{
	memberSuccess:          CheckPassing,
	memberFailed:           CheckFailing,
	memberCreated:          CheckPending,
	"waiting_for_resource": CheckPending,
	memberPreparing:        CheckPending,
	"waiting_for_callback": CheckPending,
	memberPending:          CheckPending,
	memberRunning:          CheckPending,
	"canceling":            CheckPending,
	"scheduled":            CheckPending,
	memberCanceled:         CheckCancelled,
	memberSkipped:          CheckSkipped,
	memberManual:           CheckNeutral,
}

// gitlabStatusSent is each state GitLab's status create takes
// (lib/api/commit_statuses.rb:98-100 at v19.6.3-ee).
var gitlabStatusSent = statusSpelling{
	StatusPending: memberPending, StatusRunning: memberRunning, StatusSuccess: memberSuccess,
	StatusFailure: memberFailed, StatusCanceled: memberCanceled, StatusSkipped: memberSkipped,
}

func (c *gitlabClient) commitStatus(ctx context.Context, repo RepoRef, ref string) (CommitChecks, error) {
	const op = "CommitStatus"
	ctx = call(ctx, c.core, op, op)
	if err := checkStatusTarget(repo, ref, gitlabCheckRepo); err != nil {
		return CommitChecks{}, err
	}
	out := CommitChecks{Ref: ref}
	bound := c.core.Budget().StatusPages
	if bound <= 0 {
		out.Partial = c.partial(PartialPaginationCap, 0)
		return out, nil
	}
	sha, first, err := c.commitOf(ctx, op, repo, ref)
	if err != nil {
		return CommitChecks{}, err
	}
	out.Ref = sha
	rows, answer, capped, err := c.statusRows(ctx, op, repo, sha, bound)
	if err != nil {
		return CommitChecks{}, err
	}
	if first == nil {
		first = answer
	}
	if capped {
		out.Partial = c.partial(PartialPaginationCap, len(rows))
	}
	if out.Moved, err = c.listMoved(ctx, op, first); err != nil {
		return CommitChecks{}, err
	}
	for _, row := range gitlabLatestPerName(rows) {
		out.Contexts = append(out.Contexts, CheckContext{
			Name: row.Name, Description: row.Description, TargetURL: row.TargetURL,
			State:     stateOn(c.core, gitlabCheckStates, "commit status (rest)", row.Status),
			CreatedAt: row.CreatedAt, StartedAt: timeOf(row.StartedAt), FinishedAt: timeOf(row.FinishedAt),
		})
	}
	if out.Partial != nil {
		out.unfolded(out.Partial)
		return out, nil
	}
	out.countContexts()
	return out, nil
}

// statusRows reads sha's statuses up to bound pages, with the first page's
// answer, capped where a further page remained. It asks for the older attempts
// too, by all: the list goes up by id and leaves them out otherwise, so a job
// run again between two pages would move every later status up, one of them
// past the page read (lib/api/commit_statuses.rb at v19.6.3-ee).
func (c *gitlabClient) statusRows(ctx context.Context, op string, repo RepoRef, sha string, bound int) ([]gitlabwire.RestStatus, *transport.Response, bool, error) {
	path, err := transport.BuildPath(append(gitlabProjectRoute(repo, "/repository/commits/"), transport.Ref(sha), transport.Literal("/statuses"))...)
	if err != nil {
		return nil, nil, false, err
	}
	var rows []gitlabwire.RestStatus
	var first *transport.Response
	for page := 1; ; page++ {
		var answered []gitlabwire.RestStatus
		resp, err := c.do(ctx, declare(c.core, "GET /projects/{id}/repository/commits/{sha}/statuses", &transport.Request{
			Op: op, Method: http.MethodGet, Built: path, Page: page, Into: &answered,
			Query: url.Values{"all": {"true"}, gitlabKeyPage: {strconv.Itoa(page)}, gitlabKeyPerPage: {strconv.Itoa(gitlabStatusPageMax)}},
		}))
		if err != nil {
			return nil, nil, false, err
		}
		if first == nil {
			first = resp
		}
		rows = append(rows, answered...)
		more, err := c.statesNext(ctx, op, resp, page)
		if err != nil {
			return nil, nil, false, err
		}
		if !more {
			return rows, first, false, nil
		}
		if page >= bound {
			return rows, first, true, nil
		}
	}
}

// commitOf is the full commit id ref names, and the answer that read came
// on, nil where ref is one in either case: the statuses route matches
// pipelines on their sha as recorded (lib/api/commit_statuses.rb:64), so a
// branch, a short id or an id in upper case answers no row there.
func (c *gitlabClient) commitOf(ctx context.Context, op string, repo RepoRef, ref string) (string, *transport.Response, error) {
	if id := transport.FoldASCII(ref); fullCommitID(id) {
		return id, nil, nil
	}
	var commit gitlabwire.RestCommitID
	resp, err := c.readCommit(ctx, op, repo, ref, &commit)
	if err != nil {
		return "", nil, err
	}
	if !fullCommitID(commit.ID) {
		return "", nil, commitMismatch(ctx, c.core, op, transport.REST(http.MethodGet), resp)
	}
	return commit.ID, resp, nil
}

// gitlabLatestPerName keeps one status per name, the last attempt in the
// newest pipeline, so that a job run again in an older one decides nothing, in
// the order the names first appear: the route answers every attempt of each
// pipeline's jobs for the sha, so a name can appear several times.
func gitlabLatestPerName(rows []gitlabwire.RestStatus) []gitlabwire.RestStatus {
	order := make([]string, 0, len(rows))
	latest := make(map[string]gitlabwire.RestStatus, len(rows))
	for _, row := range rows {
		held, seen := latest[row.Name]
		if !seen {
			order = append(order, row.Name)
		}
		if !seen || cmp.Or(cmp.Compare(row.PipelineID, held.PipelineID), cmp.Compare(row.ID, held.ID)) >= 0 {
			latest[row.Name] = row
		}
	}
	out := make([]gitlabwire.RestStatus, 0, len(order))
	for _, name := range order {
		out = append(out, latest[name])
	}
	return out
}

func (c *gitlabClient) setCommitStatus(ctx context.Context, repo RepoRef, sha string, req *NewCommitStatus) (CheckContext, error) {
	const op = "SetCommitStatus"
	ctx = call(ctx, c.core, op, op)
	if err := checkStatusTarget(repo, sha, gitlabCheckRepo); err != nil {
		return CheckContext{}, err
	}
	state, err := gitlabStatusSent.spell(req.State)
	if err != nil {
		return CheckContext{}, err
	}
	path, err := transport.BuildPath(append(gitlabProjectRoute(repo, "/statuses/"), transport.Ref(sha))...)
	if err != nil {
		return CheckContext{}, err
	}
	body := struct {
		State       string `json:"state"`
		Name        string `json:"name,omitempty"`
		TargetURL   string `json:"target_url,omitempty"`
		Description string `json:"description,omitempty"`
	}{state, req.Context, req.TargetURL, req.Description}
	var record gitlabwire.RestStatus
	if _, err := c.send(ctx, "POST /projects/{id}/statuses/{sha}", &transport.Request{Op: op, Method: http.MethodPost, Built: path, Body: body, Into: &record}); err != nil {
		return CheckContext{}, err
	}
	return CheckContext{
		Name: record.Name, Description: record.Description, TargetURL: record.TargetURL,
		State:     stateOn(c.core, gitlabCheckStates, "commit status (rest)", record.Status),
		CreatedAt: record.CreatedAt, StartedAt: timeOf(record.StartedAt), FinishedAt: timeOf(record.FinishedAt),
	}, nil
}
