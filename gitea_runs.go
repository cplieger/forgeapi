package forgeapi

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// giteaRunStates maps a run's status onto its state, totally over what
// each product's run record sends. Gitea sends queued, in_progress or
// completed, and for a run held for approval or by a concurrency group
// waiting before 28 and pending from 28, requested for one not yet picked up
// (services/convert/convert.go ToActionsStatus, v1.27.3:427-451,
// v28.4.0:445-471). Forgejo sends its status name, its own waiting being a
// run queued for a runner (models/actions/status.go:28-38 at v17.0.3).
var giteaRunStates = map[string]RunState{
	memberQueued: RunQueued, memberWaiting: RunQueued, memberPending: RunQueued, memberRequested: RunQueued, memberBlocked: RunQueued,
	memberInProgress: RunInProgress, memberRunning: RunInProgress,
	memberCompleted: RunCompleted, memberSuccess: RunCompleted, memberFailure: RunCompleted,
	memberCancelled: RunCompleted, memberSkipped: RunCompleted,
}

// giteaRunResults is a completed run's result: Gitea's conclusion, Forgejo's
// status.
var giteaRunResults = map[string]CheckState{
	memberSuccess: CheckPassing, memberFailure: CheckFailing, memberCancelled: CheckCancelled, memberSkipped: CheckSkipped,
}

// giteaRunFilters is the status filter each product's run list sends for a
// state, where the values it takes select every run the state holds; a
// state absent here is walked unfiltered. Both take several values. Gitea's
// pending selects a held run at both pins and in_progress misses one being
// cancelled (routers/api/v1/shared/action.go convertToInternal,
// v1.27.3:120-146, v28.4.0:120-146); Forgejo's names select its statuses,
// a run awaiting approval among waiting and blocked
// (routers/api/v1/repo/action.go:941-948 at v17.0.3).
var giteaRunFilters = map[Product]map[transport.RunState][]string{
	ProductGitea: {
		transport.RunQueued:    {memberQueued, memberPending},
		transport.RunCompleted: {memberCompleted},
	},
	ProductForgejo: {
		transport.RunQueued:     {memberWaiting, memberBlocked},
		transport.RunWaiting:    {memberWaiting, memberBlocked},
		transport.RunInProgress: {memberRunning},
		transport.RunCompleted:  {memberSuccess, memberFailure, memberCancelled, memberSkipped},
	},
}

// giteaRunOrderSkew is how far a run's creation stamp may fall behind an
// older-id run's: a host clock stepped back between the two inserts.
const giteaRunOrderSkew = time.Minute

func (c *giteaClient) listRuns(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Run], error) {
	const op = "ListRuns"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Page[Run]{}, err
	}
	set, err := giteaListOptions(opts)
	if err == nil {
		err = runListing(&set, op)
	}
	if err != nil {
		return Page[Run]{}, err
	}
	product := c.heldProduct()
	if set.RunStateSet && set.RunState == transport.RunWaiting && product == ProductGitea {
		return Page[Run]{}, localError(CodeRequestInvalid,
			"Gitea's run record does not tell a run held for approval from one held by a concurrency group, so ListRuns reads none as waiting (FieldRunWaitingOn); such a run is RunQueued")
	}
	return c.runPage(ctx, op, repo, &set, product)
}

// runPage is one page of repo's run list on product.
func (c *giteaClient) runPage(ctx context.Context, op string, repo RepoRef, set *transport.ListSettings, product Product) (Page[Run], error) {
	walk, err := runWalkAt(c.core.PageCall(transport.CallName{Op: op, Scope: repo.Encode()}, set), Cursor(set.After), false)
	if err != nil {
		return Page[Run]{}, err
	}
	if bounded, ok := c.unpagedList[Run](walk.here()); ok {
		return bounded, nil
	}
	limit, err := c.pageLimit(ctx, op, set.PageBound)
	if err == nil {
		err = giteaFixLimit(&walk.limit, limit)
	}
	if err != nil {
		return Page[Run]{}, err
	}
	query := url.Values{giteaKeyPage: {strconv.Itoa(walk.page)}, giteaKeyLimit: {strconv.Itoa(limit)}}
	if set.RunStateSet {
		if values := giteaRunFilters[product][set.RunState]; len(values) > 0 {
			query[keyStatus] = values
		}
	}
	giteaRunPlace(query, set, product)
	var runs giteawire.Runs
	addr := &giteaAddress{named: repo}
	if failed := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/actions/runs", addr, "/actions/runs", query, &runs); failed != nil {
		return Page[Run]{}, failed
	}
	if runs.TotalCount == nil || *runs.TotalCount < 0 {
		return Page[Run]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeValidation,
			codes.KindUpstream, "the run list answered no total_count, which decides whether a further page exists")
	}
	moved, err := c.listMoved(ctx, op, addr)
	if err != nil {
		return Page[Run]{}, err
	}
	home := repo
	if moved != nil {
		home = moved.To.Ref
	}
	decoded, passed, err := c.listedRuns(ctx, op, addr.answer, runs.WorkflowRuns, home, set)
	if err != nil {
		return Page[Run]{}, err
	}
	page := Page[Run]{Items: walk.keep(set, decoded), Moved: moved}
	c.runPageEnd(&page, &walk, set, len(runs.WorkflowRuns), *runs.TotalCount, passed)
	return page, nil
}

// giteaRunPlace asks product for set's branch and workflow, where its run list
// can be asked: Gitea's by branch alone, served from 1.25, Forgejo's by ref and
// workflow_id, from 15.
func giteaRunPlace(query url.Values, set *transport.ListSettings, product Product) {
	switch {
	case set.BranchSet && product == ProductForgejo:
		query.Set("ref", "refs/heads/"+set.Branch)
	case set.BranchSet:
		query.Set("branch", set.Branch)
	}
	if set.WorkflowSet && product == ProductForgejo {
		query.Set("workflow_id", set.Workflow)
	}
}

// runPageEnd sets page's total, continuation and marker after a page that
// served rows of the walk's stated total, passed reporting a page wholly
// before the since bound.
func (c *giteaClient) runPageEnd(page *Page[Run], walk *runWalk, set *transport.ListSettings, rows, total int, passed bool) {
	if !set.RunStateSet && !set.SinceSet && !set.BranchSet && !set.WorkflowSet {
		page.Total = &total
	}
	served := walk.served + rows
	if !passed && rows > 0 && served < total {
		page.Next = walk.after(rows)
	}
	page.Partial = c.pagePartial(len(page.Items), page.Next, walk.page)
	if page.Next == "" && !passed && served < total {
		page.Partial = c.partial(PartialResultWindow, served)
		page.Partial.OmittedAtLeast = total - served
	}
}

// listedRuns decodes one page's runs, refusing a row with no id or a
// negative number, and under a since bound one with no creation time.
// passed reports, under a bound, a page whose every run was created more
// than [giteaRunOrderSkew] before it: both products answer runs newest id
// first and stamp a run's creation once, at insert (models/actions/run.go,
// models/actions/run_list.go FindRunOptions.ToOrders), so no later page
// holds one inside it.
func (c *giteaClient) listedRuns(ctx context.Context, op string, answer *transport.Response, rows []giteawire.Run, repo RepoRef, set *transport.ListSettings) ([]Run, bool, error) {
	ex := transport.REST(http.MethodGet)
	out := make([]Run, 0, len(rows))
	floor := set.Since.Add(-giteaRunOrderSkew)
	passed := set.SinceSet && len(rows) > 0
	for i := range rows {
		run := c.normalizeRun(&rows[i], repo)
		switch {
		case run.Ref.ID <= 0:
			return nil, false, c.core.Fail(ctx, op, ex, answer, CodeValidation, codes.KindUpstream, "the run list answered a run with no id")
		case run.Ref.Number < 0:
			return nil, false, c.core.Fail(ctx, op, ex, answer, CodeValidation, codes.KindUpstream, "the run list answered a negative run number")
		case set.SinceSet && run.CreatedAt.IsZero():
			return nil, false, c.core.Fail(ctx, op, ex, answer, CodeRunUndated, codes.KindUpstream,
				"the run list answered a run with no creation time, which Gitea before 28 never sends, so it cannot be held to the since bound")
		}
		passed = passed && run.CreatedAt.Before(floor)
		out = append(out, run)
	}
	return out, passed, nil
}

func (c *giteaClient) readRun(ctx context.Context, repo RepoRef, run RunRef) (Run, error) {
	const op = "ReadRun"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Run{}, err
	}
	if err := checkRunRef(run); err != nil {
		return Run{}, err
	}
	got, _, err := c.runAt(ctx, op, repo, run)
	return got, err
}

// runAt reads run as op's row of the run route, with the answer it came in,
// refusing a repository that moved with its new home.
func (c *giteaClient) runAt(ctx context.Context, op string, repo RepoRef, run RunRef) (Run, *transport.Response, error) {
	var record giteawire.Run
	addr := &giteaAddress{named: repo}
	if failed := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/actions/runs/{run}", addr, "/actions/runs/"+strconv.FormatInt(run.ID, 10), nil, &record); failed != nil {
		return Run{}, nil, failed
	}
	if err := c.movedAt(ctx, op, addr); err != nil {
		return Run{}, nil, err
	}
	return c.normalizeRun(&record, repo), addr.answer, nil
}

// normalizeRun is the run normalizer, every field read under whichever of
// the two products' spellings arrived.
func (c *giteaClient) normalizeRun(r *giteawire.Run, repo RepoRef) Run {
	run := Run{
		Ref:          RunRef{ID: r.ID, Number: cmp.Or(r.RunNumber, r.IndexInRepo)},
		Repo:         repo,
		Name:         giteaRunName(r),
		Title:        cmp.Or(r.DisplayTitle, r.Title),
		WorkflowPath: giteaRunFile(r),
		Branch:       cmp.Or(r.HeadBranch, r.PrettyRef),
		HeadSHA:      cmp.Or(r.HeadSHA, r.CommitSHA),
		WebURL:       r.WebURL,
		CreatedAt:    giteaStamp(cmp.Or(r.CreatedAt, r.Created)),
		StartedAt:    giteaStamp(cmp.Or(r.StartedAt, timeOf(r.Started))),
		UpdatedAt:    giteaStamp(cmp.Or(r.UpdatedAt, r.Updated)),
		Duration:     time.Duration(max(r.Duration, 0)),
		Trigger:      c.runTrigger(cmp.Or(r.TriggerEvent, r.Event)),
	}
	status := transport.FoldASCII(strings.TrimSpace(r.Status))
	state, ok := giteaRunStates[status]
	switch {
	case status == nameUnknown || status == "":
	case !ok:
		unmappedOn(c.core, "actions run status", r.Status)
	case r.NeedApproval && state != RunCompleted:
		run.State, run.WaitingOn = RunWaiting, WaitForkApproval
	case state == RunCompleted:
		run.State = RunCompleted
		run.FinishedAt = giteaStamp(cmp.Or(r.CompletedAt, timeOf(r.Stopped)))
		result := status
		if status == memberCompleted {
			result = transport.FoldASCII(strings.TrimSpace(r.Conclusion))
		}
		run.Conclusion = stateOn(c.core, giteaRunResults, "actions run conclusion", result)
	default:
		run.State = state
	}
	return run
}

// giteaStamp is a run time as sent, zero where the product sent none:
// Gitea writes an unset time as the Unix epoch
// (modules/timeutil/timestamp.go:63-65 at v1.27.3).
func giteaStamp(t time.Time) time.Time {
	if t.Unix() <= 0 {
		return time.Time{}
	}
	return t
}

// runTrigger maps one run's trigger.
func (c *giteaClient) runTrigger(raw string) RunTrigger {
	key := transport.FoldASCII(strings.TrimSpace(raw))
	if trigger, ok := giteaRunEvents[key]; ok {
		return trigger
	}
	if key != "" {
		unmappedOn(c.core, "actions run event", raw)
	}
	return TriggerUnknown
}

// giteaRunFile is the workflow file a run came from, without its directory.
// Gitea spells it as the path before the ref the run ran on, file@ref
// (services/convert/convert.go:332 at v28.4.0), Forgejo names it alone. No
// file name holds a /, so the ref is cut at the first @refs/, else at the
// last @.
func giteaRunFile(r *giteawire.Run) string {
	file := r.WorkflowID
	if r.Path != "" {
		at := strings.Index(r.Path, "@refs/")
		if at < 0 {
			at = strings.LastIndexByte(r.Path, '@')
		}
		file = r.Path
		if at >= 0 {
			file = r.Path[:at]
		}
	}
	file = path.Base(file)
	if file == "." || file == "/" {
		return ""
	}
	return file
}

// giteaRunName is [giteaRunFile] without its YAML extension, the name a
// workflow that declares none shows under: neither run record carries the
// workflow's name.
func giteaRunName(r *giteawire.Run) string {
	file := giteaRunFile(r)
	for _, ext := range []string{".yaml", ".yml"} {
		if stem, ok := strings.CutSuffix(file, ext); ok {
			return stem
		}
	}
	return file
}

// giteaRunEvents maps a run's trigger, totally over the union of both
// products' spellings: the webhook event types (modules/webhook/type.go),
// the names their Event method serializes, which Forgejo sends as a run's
// event (services/convert/action.go:40), and the workflow on: keys
// (modules/actions/github.go) its trigger_event and Gitea's event carry.
var giteaRunEvents = map[string]RunTrigger{
	memberPush:                     TriggerPush,
	memberPull:                     TriggerPullRequest,
	"pull_request_target":          TriggerPullRequest,
	"pull_request_review":          TriggerPullRequest,
	"pull_request_review_comment":  TriggerPullRequest,
	"pull_request_sync":            TriggerPullRequest,
	"pull_request_assign":          TriggerPullRequest,
	"pull_request_label":           TriggerPullRequest,
	"pull_request_milestone":       TriggerPullRequest,
	"pull_request_comment":         TriggerPullRequest,
	"pull_request_review_approved": TriggerPullRequest,
	"pull_request_review_rejected": TriggerPullRequest,
	"pull_request_review_request":  TriggerPullRequest,
	"pull_request_approved":        TriggerPullRequest,
	"pull_request_rejected":        TriggerPullRequest,
	memberSchedule:                 TriggerSchedule,
	"workflow_dispatch":            TriggerManual,
	"create":                       TriggerOther,
	"delete":                       TriggerOther,
	"fork":                         TriggerOther,
	memberIssues:                   TriggerOther,
	"issue_assign":                 TriggerOther,
	"issue_label":                  TriggerOther,
	"issue_milestone":              TriggerOther,
	"issue_comment":                TriggerOther,
	"wiki":                         TriggerOther,
	"gollum":                       TriggerOther,
	"repository":                   TriggerOther,
	"release":                      TriggerOther,
	memberPackage:                  TriggerOther,
	"registry_package":             TriggerOther,
	keyStatus:                      TriggerOther,
	"workflow_run":                 TriggerOther,
	"workflow_job":                 TriggerOther,
	"action_run_failure":           TriggerOther,
	"action_run_recover":           TriggerOther,
	"action_run_success":           TriggerOther,
	"workflow_run_blocked":         TriggerOther,
	"workflow_run_cancelled":       TriggerOther,
	"workflow_run_failure":         TriggerOther,
	"workflow_run_running":         TriggerOther,
	"workflow_run_skipped":         TriggerOther,
	"workflow_run_success":         TriggerOther,
	"workflow_run_waiting":         TriggerOther,
	"workflow_job_blocked":         TriggerOther,
	"workflow_job_cancelled":       TriggerOther,
	"workflow_job_failure":         TriggerOther,
	"workflow_job_running":         TriggerOther,
	"workflow_job_skipped":         TriggerOther,
	"workflow_job_success":         TriggerOther,
	"workflow_job_waiting":         TriggerOther,
}

// giteaCheckRun refuses a repository or a run id no request may carry.
func giteaCheckRun(repo RepoRef, run RunRef) error {
	if err := giteaCheckRepo(repo); err != nil {
		return err
	}
	return checkRunRef(run)
}

// giteaRunPath is one run's route.
func giteaRunPath(repo RepoRef, run RunRef) string {
	return "/repos/" + repo.Selector + "/actions/runs/" + strconv.FormatInt(run.ID, 10)
}

// rerunFailedRun posts to the re-run route the version serves. Forgejo's
// whole-run route starts any finished run again (RerunActionRun,
// routers/api/v1/repo/action.go at v17.0.3), so there the run is read first and
// one that neither failed nor was cancelled is refused before any write.
func (c *giteaClient) rerunFailedRun(ctx context.Context, repo RepoRef, run RunRef) error {
	const op = "RerunFailedRun"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRun(repo, run); err != nil {
		return err
	}
	ctx, verb, err := c.rerunVerb(ctx, op)
	if err != nil {
		return err
	}
	if verb == giteaWholeRun {
		got, answer, failed := c.runAt(ctx, op, repo, run)
		if failed != nil {
			return failed
		}
		if got.Conclusion != CheckFailing && got.Conclusion != CheckCancelled {
			return c.core.Fail(ctx, op, transport.REST(http.MethodGet), answer, CodeRunNotFailed, codes.KindConflict,
				"run "+strconv.FormatInt(run.ID, 10)+" neither failed nor was cancelled, and this product's re-run would start it again")
		}
	}
	_, err = c.send(ctx, "POST /repos/{owner}/{repo}/actions/runs/{run}/"+verb, &transport.Request{
		Op: op, Method: http.MethodPost, Path: giteaRunPath(repo, run) + "/" + verb,
	})
	return err
}

// rerunVerb is the last segment of the re-run route [giteaRerunCapability]
// answers at the version [giteaClient.writeVersion] answers, with the context
// the re-run is sent on; where it answers none, op is refused with nothing of
// its own sent.
func (c *giteaClient) rerunVerb(ctx context.Context, op string) (context.Context, string, error) {
	ctx, product, version, err := c.writeVersion(ctx, op, http.MethodPost)
	if err != nil {
		return ctx, "", err
	}
	support, ev, verb := giteaRerunCapability(product, version)
	caps := ConnectionCaps{}
	caps.hold(CapRerunChecks, support, ev)
	if refused := capRefused(ctx, c.core, op, &caps, CapRerunChecks); refused != nil {
		return ctx, "", refused
	}
	return ctx, verb, nil
}

func (c *giteaClient) cancelRun(ctx context.Context, repo RepoRef, run RunRef, req RunCancel) error {
	const op = "CancelRun"
	verb := "cancel"
	if req.Force {
		verb = "force-cancel"
	}
	ctx = call(ctx, c.core, op, op+":"+verb)
	if err := giteaCheckRun(repo, run); err != nil {
		return err
	}
	if req.Force && c.heldProduct() == ProductForgejo {
		return localError(CodeRequestInvalid, "Forgejo has no forced cancel: its run routes declare none")
	}
	_, err := c.send(ctx, "POST /repos/{owner}/{repo}/actions/runs/{run}/"+verb, &transport.Request{
		Op: op, Method: http.MethodPost, Path: giteaRunPath(repo, run) + "/" + verb,
	})
	return err
}
