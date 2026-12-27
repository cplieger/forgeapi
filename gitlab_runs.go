package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// gitlabRunStates maps a pipeline's status onto its state, totally over
// AVAILABLE_STATUSES (app/models/concerns/ci/has_status.rb:9-23 at
// v19.6.3-ee), each status in one state. A pipeline held on a manual job
// waits for a person to play it.
var gitlabRunStates = map[string]RunState{
	memberCreated: RunQueued, "waiting_for_resource": RunQueued, memberPreparing: RunQueued, memberPending: RunQueued, "scheduled": RunQueued,
	memberRunning: RunInProgress, "waiting_for_callback": RunInProgress, "canceling": RunInProgress,
	memberManual:  RunWaiting,
	memberSuccess: RunCompleted, memberFailed: RunCompleted, memberCanceled: RunCompleted, memberSkipped: RunCompleted,
}

// gitlabRunResults is a completed pipeline's result by its status
// (COMPLETED_STATUSES, app/models/concerns/ci/has_status.rb:26).
var gitlabRunResults = map[string]CheckState{
	memberSuccess: CheckPassing, memberFailed: CheckFailing, memberCanceled: CheckCancelled, memberSkipped: CheckSkipped,
}

// gitlabRunSources maps a pipeline's source onto its trigger, totally over
// Ci::Pipeline.sources (app/models/concerns/enums/ci/pipeline.rb:43-66 at
// v19.6.3-ee), whose unknown member is declared and so counts nothing.
var gitlabRunSources = map[string]RunTrigger{
	nameUnknown:                             TriggerUnknown,
	memberPush:                              TriggerPush,
	"merge_request_event":                   TriggerPullRequest,
	"external_pull_request_event":           TriggerPullRequest,
	memberSchedule:                          TriggerSchedule,
	"pipeline_execution_policy_schedule":    TriggerSchedule,
	"web":                                   TriggerManual,
	"api":                                   TriggerManual,
	"trigger":                               TriggerManual,
	"chat":                                  TriggerManual,
	"webide":                                TriggerManual,
	"external":                              TriggerOther,
	"pipeline":                              TriggerOther,
	"parent_pipeline":                       TriggerOther,
	"ondemand_dast_scan":                    TriggerOther,
	"ondemand_dast_validation":              TriggerOther,
	"security_orchestration_policy":         TriggerOther,
	"container_registry_push":               TriggerOther,
	"duo_workflow":                          TriggerOther,
	"dependency_management_security_update": TriggerOther,
}

// gitlabTrainRef is the ref a merge train's pipeline runs on, which is how
// GitLab tells one (MergeRequest.merge_train_ref?,
// app/models/merge_request.rb:2303-2305 at v19.6.3-ee).
var gitlabTrainRef = regexp.MustCompile(`^refs/merge-requests/\d+/train$`)

func (c *gitlabClient) listRuns(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Run], error) {
	const op = "ListRuns"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Page[Run]{}, err
	}
	set, err := gitlabListing(opts)
	if err == nil {
		err = gitlabRunListing(&set, op)
	}
	if err != nil {
		return Page[Run]{}, err
	}
	walk, err := runWalkAt(c.core.PageCall(transport.CallName{Op: op, Scope: repo.Encode()}, &set), Cursor(set.After), true)
	if err != nil {
		return Page[Run]{}, err
	}
	if bounded, ok := c.unpagedList[Run](walk.here()); ok {
		return bounded, nil
	}
	var rows []gitlabwire.RestPipeline
	resp, err := c.readListed(ctx, op, "GET /projects/{id}/pipelines", gitlabProjectRoute(repo, "/pipelines"), gitlabRunQuery(&walk, &set), nil, &rows)
	if err != nil {
		return Page[Run]{}, err
	}
	moved, err := c.listMoved(ctx, op, resp)
	if err != nil {
		return Page[Run]{}, err
	}
	home := repo
	if moved != nil {
		home = moved.To.Ref
	}
	runs, err := c.listedRuns(ctx, op, resp, rows, home, &set)
	if err != nil {
		return Page[Run]{}, err
	}
	items := walk.keep(&set, runs)
	more, err := c.statesNext(ctx, op, resp, walk.page)
	if err != nil {
		return Page[Run]{}, err
	}
	var next Cursor
	if more {
		next = walk.after(len(rows))
	}
	page := Page[Run]{Items: items, Next: next, Partial: c.pagePartial(len(items), next, walk.page), Moved: moved}
	if !set.RunStateSet && !set.SinceSet {
		total, ok := statedTotal(resp.Header, "X-Total")
		if !ok {
			return Page[Run]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation,
				codes.KindUpstream, "the pipeline list answered an X-Total that is not a count")
		}
		page.Total = total
	}
	return page, nil
}

func gitlabRunListing(set *transport.ListSettings, list string) error {
	if set.WorkflowSet {
		return localError(CodeRequestInvalid, "GitLab has pipelines and no workflows, so "+list+" takes no WithWorkflow there")
	}
	return runListing(set, list)
}

// gitlabRunQuery is the pipeline list's query for the page walk stands at.
func gitlabRunQuery(walk *runWalk, set *transport.ListSettings) url.Values {
	query := url.Values{
		gitlabKeyPage: {strconv.Itoa(walk.page)}, gitlabKeyPerPage: {strconv.Itoa(set.PageBound)},
		gitlabKeyOrderBy: {"id"}, gitlabKeySort: {gitlabSortDesc},
	}
	if set.RunStateSet && set.RunState == transport.RunWaiting {
		// The one state GitLab spells with one status, the most its status
		// filter takes (lib/api/ci/pipelines.rb:44-46).
		query.Set(keyStatus, memberManual)
	}
	if set.BranchSet {
		query.Set("ref", set.Branch)
	}
	if set.SinceSet {
		// created_after is strictly after (app/finders/concerns/created_at_filter.rb:6).
		query.Set("created_after", set.Since.Add(-time.Second).Format(time.RFC3339))
	}
	return query
}

// listedRuns decodes one page's pipelines, refusing a row
// [gitlabClient.checkPipeline] refuses.
func (c *gitlabClient) listedRuns(ctx context.Context, op string, resp *transport.Response, rows []gitlabwire.RestPipeline, repo RepoRef, set *transport.ListSettings) ([]Run, error) {
	runs := make([]Run, 0, len(rows))
	for i := range rows {
		if refused := c.checkPipeline(ctx, op, resp, &rows[i], set); refused != nil {
			return nil, refused
		}
		runs = append(runs, c.normalizeRun(&rows[i], repo))
	}
	return runs, nil
}

// checkPipeline refuses a pipeline row this family will not answer: no id,
// a negative iid, or no creation time under a since bound.
func (c *gitlabClient) checkPipeline(ctx context.Context, op string, resp *transport.Response, p *gitlabwire.RestPipeline, set *transport.ListSettings) error {
	ex := transport.REST(http.MethodGet)
	switch {
	case p.ID <= 0:
		return c.core.Fail(ctx, op, ex, resp, CodeValidation, codes.KindUpstream, "the pipeline list answered a pipeline with no id")
	case p.IID < 0:
		return c.core.Fail(ctx, op, ex, resp, CodeValidation, codes.KindUpstream, "the pipeline list answered a negative iid")
	case set.SinceSet && p.CreatedAt.IsZero():
		return c.core.Fail(ctx, op, ex, resp, CodeRunUndated, codes.KindUpstream,
			"the pipeline list answered a pipeline with no creation time, so it cannot be held to the since bound")
	}
	return nil
}

func (c *gitlabClient) readRun(ctx context.Context, repo RepoRef, run RunRef) (Run, error) {
	const op = "ReadRun"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Run{}, err
	}
	if err := checkRunRef(run); err != nil {
		return Run{}, err
	}
	var record gitlabwire.RestPipeline
	resp, err := c.readJSON(ctx, op, "GET /projects/{id}/pipelines/{run}",
		gitlabProjectRoute(repo, "/pipelines/"+strconv.FormatInt(run.ID, 10)), &record)
	if err != nil {
		return Run{}, err
	}
	moved, err := c.listMoved(ctx, op, resp)
	if err != nil {
		return Run{}, err
	}
	if moved != nil {
		fe := c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeRepoRefStale, codes.KindMoved,
			"this project answered from another address, which on this product is a rename or a transfer; its new home is named here, so re-point the reference that was stored")
		return Run{}, movedError(fe, moved.ForgeID, moved.To)
	}
	return c.normalizeRun(&record, repo), nil
}

// normalizeRun is the pipeline normalizer.
func (c *gitlabClient) normalizeRun(p *gitlabwire.RestPipeline, repo RepoRef) Run {
	run := Run{
		Ref:            RunRef{ID: p.ID, Number: p.IID},
		Repo:           repo,
		Name:           p.Name,
		Branch:         p.Ref,
		HeadSHA:        p.SHA,
		WebURL:         p.WebURL,
		CreatedAt:      p.CreatedAt,
		StartedAt:      timeOf(p.StartedAt),
		UpdatedAt:      p.UpdatedAt,
		FinishedAt:     timeOf(p.FinishedAt),
		CommittedAt:    timeOf(p.CommittedAt),
		Duration:       gitlabSeconds(p.Duration),
		QueuedDuration: gitlabSeconds(p.QueuedDuration),
		Trigger:        c.runTrigger(p.Source, p.Ref),
	}
	status := transport.FoldASCII(strings.TrimSpace(p.Status))
	state, ok := gitlabRunStates[status]
	switch {
	case !ok:
		if status != "" {
			unmappedOn(c.core, "pipeline status (rest)", p.Status)
		}
	case state == RunWaiting:
		run.State, run.WaitingOn = RunWaiting, WaitManualJob
	case state == RunCompleted:
		run.State, run.Conclusion = RunCompleted, gitlabRunResults[status]
	default:
		run.State = state
	}
	return run
}

// runTrigger maps one pipeline's source, a merge train's pipeline read by
// its ref.
func (c *gitlabClient) runTrigger(source, ref string) RunTrigger {
	if gitlabTrainRef.MatchString(ref) {
		return TriggerMergeQueue
	}
	key := transport.FoldASCII(strings.TrimSpace(source))
	if trigger, ok := gitlabRunSources[key]; ok {
		return trigger
	}
	if key != "" {
		unmappedOn(c.core, "pipeline source (rest)", source)
	}
	return TriggerUnknown
}

// gitlabSeconds is a duration GitLab sends in whole seconds, zero where it
// sends null.
func gitlabSeconds(n *int64) time.Duration {
	if n == nil || *n < 0 {
		return 0
	}
	return time.Duration(*n) * time.Second
}

// gitlabCheckRun refuses a project or a run id no request may carry.
func gitlabCheckRun(repo RepoRef, run RunRef) error {
	if err := gitlabCheckRepo(repo); err != nil {
		return err
	}
	return checkRunRef(run)
}

// rerunFailedRun is refused where the metadata read this connection made
// answered a re-run verdict short of yes; a connection that made none, a
// pinned one, sends the retry, GitLab serving it on every release.
func (c *gitlabClient) rerunFailedRun(ctx context.Context, repo RepoRef, run RunRef) error {
	const op = "RerunFailedRun"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRun(repo, run); err != nil {
		return err
	}
	if caps := c.cachedCaps(); caps != nil {
		if refused := capRefused(ctx, c.core, op, caps, CapRerunChecks); refused != nil {
			return refused
		}
	}
	return c.pipelineWrite(ctx, op, "POST /projects/{id}/pipelines/{run}/retry", repo, run, "/retry")
}

func (c *gitlabClient) cancelRun(ctx context.Context, repo RepoRef, run RunRef, req RunCancel) error {
	const op = "CancelRun"
	variant := op + ":cancel"
	if req.Force {
		variant = op + ":force-cancel"
	}
	ctx = call(ctx, c.core, op, variant)
	if err := gitlabCheckRun(repo, run); err != nil {
		return err
	}
	if req.Force {
		return localError(CodeRequestInvalid, "GitLab has no forced cancel: its cancel route takes no such member")
	}
	return c.pipelineWrite(ctx, op, "POST /projects/{id}/pipelines/{run}/cancel", repo, run, "/cancel")
}

// pipelineWrite posts to verb below run's pipeline route, declared as row.
func (c *gitlabClient) pipelineWrite(ctx context.Context, op, row string, repo RepoRef, run RunRef, verb string) error {
	path, err := transport.BuildPath(gitlabProjectRoute(repo, "/pipelines/"+strconv.FormatInt(run.ID, 10)+verb)...)
	if err != nil {
		return err
	}
	_, err = c.send(ctx, row, &transport.Request{Op: op, Method: http.MethodPost, Built: path})
	return err
}
