package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// giteaCheckStates maps a commit status's state, totally over Gitea's and
// Forgejo's CommitStatusState (modules/commitstatus/commit_status.go:10-23
// at Gitea v1.27.3, modules/structs/commit_status.go:10-23 at Forgejo
// v17.0.3) and running, which Gitea's main branch adds.
var giteaCheckStates = map[string]CheckState{
	memberSuccess: CheckPassing,
	memberFailure: CheckFailing,
	memberError:   CheckFailing,
	memberPending: CheckPending,
	memberRunning: CheckPending,
	memberWarning: CheckNeutral,
	memberSkipped: CheckSkipped,
}

// giteaStatusSent is each state the status create takes at both pins.
var giteaStatusSent = statusSpelling{
	StatusPending: memberPending, StatusSuccess: memberSuccess, StatusError: memberError,
	StatusFailure: memberFailure, StatusWarning: memberWarning, StatusSkipped: memberSkipped,
}

// giteaCheck is one commit status as a check.
func (c *giteaClient) giteaCheck(row *giteawire.Status) CheckContext {
	return CheckContext{
		Name: row.Context, Description: row.Description, TargetURL: row.TargetURL,
		State:     stateOn(c.core, giteaCheckStates, "commit status (rest)", row.Status),
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func (c *giteaClient) commitStatus(ctx context.Context, repo RepoRef, ref string) (CommitChecks, error) {
	const op = "CommitStatus"
	ctx = call(ctx, c.core, op, op)
	if err := checkStatusTarget(repo, ref, giteaCheckRepo); err != nil {
		return CommitChecks{}, err
	}
	addr := &giteaAddress{named: repo}
	out, err := c.foldAt(ctx, op, addr, ref, c.core.Budget().StatusPages)
	if err != nil {
		return CommitChecks{}, err
	}
	moved, err := c.listMoved(ctx, op, addr)
	if err != nil {
		return CommitChecks{}, err
	}
	out.Moved = moved
	return out, nil
}

// foldAt folds ref's latest statuses at addr over at most bound pages, with
// no verdict where a page past bound holds more.
func (c *giteaClient) foldAt(ctx context.Context, op string, addr *giteaAddress, ref string, bound int) (CommitChecks, error) {
	out := CommitChecks{Ref: ref}
	if bound <= 0 {
		out.Partial = c.partial(PartialPaginationCap, 0)
		return out, nil
	}
	limit, err := c.statedMaximum(ctx, op)
	if err != nil {
		return CommitChecks{}, err
	}
	for page := 1; ; page++ {
		more, failed := c.statusPage(ctx, op, addr, ref, page, limit, &out)
		if failed != nil {
			return CommitChecks{}, failed
		}
		if !more {
			break
		}
		if page >= bound {
			out.Partial = c.partial(PartialPaginationCap, len(out.Contexts))
			break
		}
	}
	if out.Partial != nil {
		out.unfolded(out.Partial)
		return out, nil
	}
	out.countContexts()
	return out, nil
}

// statusPage reads one page of ref's latest statuses into out, reporting
// whether a further page holds more: a full page short of X-Total-Count.
// Later pages ask for the commit the first answered, so that a push between
// two pages cannot change it. A page holding no status ([giteaNoStatus])
// folds nothing; every other answer names a full commit id, the one a full
// commit id ref or the first page names.
func (c *giteaClient) statusPage(ctx context.Context, op string, addr *giteaAddress, ref string, page, limit int, out *CommitChecks) (bool, error) {
	if page > 1 {
		ref = out.Ref
	}
	var body giteawire.CombinedStatus
	query := url.Values{giteaKeyPage: {strconv.Itoa(page)}, giteaKeyLimit: {strconv.Itoa(limit)}}
	if err := c.readRefAt(ctx, op, "GET /repos/{owner}/{repo}/commits/{ref}/status", addr, "/commits/", ref, "/status", query, &body); err != nil {
		return false, err
	}
	total, ok := statedTotal(addr.answer.Header, "X-Total-Count")
	if !ok {
		return false, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeValidation,
			codes.KindUpstream, "the commit status answered an X-Total-Count that is not a count")
	}
	switch {
	case giteaNoStatus(&body, addr.answer.Header):
		return false, nil
	case body.SHA == "":
		return false, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeAnswerMismatch, codes.KindUpstream,
			"the statuses named no commit")
	case !fullCommitID(body.SHA):
		return false, commitMismatch(ctx, c.core, op, transport.REST(http.MethodGet), addr.answer)
	case (page > 1 || fullCommitID(ref)) && body.SHA != ref:
		return false, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeAnswerMismatch, codes.KindUpstream,
			"the statuses answered another commit than the one asked or the first page's")
	default:
		out.Ref = body.SHA
	}
	for i := range body.Statuses {
		out.Contexts = append(out.Contexts, c.giteaCheck(&body.Statuses[i]))
	}
	return len(body.Statuses) >= limit && (total == nil || len(out.Contexts) < *total), nil
}

// giteaNoStatus reports whether a combined status answer is the one Forgejo
// and Gitea before 1.25 send for a page holding no status, every field zero
// (routers/api/v1/repo/status.go at Forgejo v17.0.1 and Gitea v1.24.0): no
// sha, no status and a total_count of 0, with no X-Total-Count or Link.
func giteaNoStatus(body *giteawire.CombinedStatus, header http.Header) bool {
	return body.SHA == "" && len(body.Statuses) == 0 && body.TotalCount == 0 &&
		len(header.Values("X-Total-Count")) == 0 && len(header.Values(headerLink)) == 0
}

func (c *giteaClient) setCommitStatus(ctx context.Context, repo RepoRef, sha string, req *NewCommitStatus) (CheckContext, error) {
	const op = "SetCommitStatus"
	ctx = call(ctx, c.core, op, op)
	if err := checkStatusTarget(repo, sha, giteaCheckRepo); err != nil {
		return CheckContext{}, err
	}
	state, err := giteaStatusSent.spell(req.State)
	if err != nil {
		return CheckContext{}, err
	}
	body := struct {
		State       string `json:"state"`
		TargetURL   string `json:"target_url,omitempty"`
		Description string `json:"description,omitempty"`
		Context     string `json:"context,omitempty"`
	}{state, req.TargetURL, req.Description, req.Context}
	path, err := transport.BuildPath(transport.Literal("/repos/"+repo.Selector+"/statuses/"), transport.Ref(sha))
	if err != nil {
		return CheckContext{}, err
	}
	var record giteawire.Status
	if _, err := c.send(ctx, "POST /repos/{owner}/{repo}/statuses/{sha}", &transport.Request{
		Op: op, Method: http.MethodPost, Built: path, Body: body, Into: &record,
	}); err != nil {
		return CheckContext{}, err
	}
	return c.giteaCheck(&record), nil
}
