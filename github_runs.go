package forgeapi

import (
	"context"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubRunStatuses maps a workflow run's status, totally over the values the
// runs route's status filter lists as statuses
// (https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository).
// waiting is a run held on an environment's protection rules
// (https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/review-deployments).
var githubRunStatuses = map[string]RunState{
	memberQueued:     RunQueued,
	memberRequested:  RunQueued,
	memberPending:    RunQueued,
	memberInProgress: RunInProgress,
	memberWaiting:    RunWaiting,
	memberCompleted:  RunCompleted,
}

// githubConclusions maps a run's or a job's conclusion, totally over the
// conclusions the runs route's status filter lists, plus startup_failure, which
// the check-suite conclusion a run reports also takes
// (https://docs.github.com/en/rest/checks/suites#get-a-check-suite).
// action_required is absent: on a run it is the fork wait [githubClient.runState]
// reads, never a result.
var githubConclusions = map[string]CheckState{
	memberSuccess:     CheckPassing,
	memberFailure:     CheckFailing,
	"timed_out":       CheckFailing,
	"startup_failure": CheckFailing,
	memberNeutral:     CheckNeutral,
	memberSkipped:     CheckSkipped,
	memberCancelled:   CheckCancelled,
	"stale":           CheckNeutral,
}

// githubForkWait is the conclusion of a completed run from a fork that waits
// for a maintainer's approval and ran no job
// (https://docs.github.com/en/actions/how-tos/manage-workflow-runs/approve-runs-from-forks).
const githubForkWait = "action_required"

// githubWorkflowEvents maps a workflow run's event onto its trigger, totally over the
// events https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows
// lists plus dynamic, the event GitHub-managed workflows report. issue_comment is
// other because it fires for issues and pull requests alike.
var githubWorkflowEvents = map[string]RunTrigger{
	memberPush:                    TriggerPush,
	memberPull:                    TriggerPullRequest,
	"pull_request_target":         TriggerPullRequest,
	"pull_request_review":         TriggerPullRequest,
	"pull_request_review_comment": TriggerPullRequest,
	"merge_group":                 TriggerMergeQueue,
	memberSchedule:                TriggerSchedule,
	"workflow_dispatch":           TriggerManual,
	"repository_dispatch":         TriggerManual,
	"branch_protection_rule":      TriggerOther,
	"check_run":                   TriggerOther,
	"check_suite":                 TriggerOther,
	"create":                      TriggerOther,
	"delete":                      TriggerOther,
	"deployment":                  TriggerOther,
	"deployment_status":           TriggerOther,
	"discussion":                  TriggerOther,
	"discussion_comment":          TriggerOther,
	"fork":                        TriggerOther,
	"gollum":                      TriggerOther,
	"image_version":               TriggerOther,
	"issue_comment":               TriggerOther,
	memberIssues:                  TriggerOther,
	"label":                       TriggerOther,
	"milestone":                   TriggerOther,
	"page_build":                  TriggerOther,
	memberPublic:                  TriggerOther,
	"registry_package":            TriggerOther,
	"release":                     TriggerOther,
	keyStatus:                     TriggerOther,
	"watch":                       TriggerOther,
	"workflow_call":               TriggerOther,
	"workflow_run":                TriggerOther,
	"dynamic":                     TriggerOther,
}

// normalizeRun is the workflow-run normalizer.
func (c *githubClient) normalizeRun(r *githubwire.WorkflowRun, repo RepoRef) Run {
	run := Run{
		Ref:          RunRef{ID: r.ID, Number: r.RunNumber},
		Repo:         repo,
		Name:         r.Name,
		Title:        r.DisplayTitle,
		WorkflowPath: githubDefinition(r),
		Branch:       r.HeadBranch,
		HeadSHA:      r.HeadSHA,
		WebURL:       r.WebURL,
		CreatedAt:    r.CreatedAt,
		StartedAt:    r.StartedAt,
		UpdatedAt:    r.UpdatedAt,
		Trigger:      c.runTrigger(r.Event),
	}
	if r.HeadCommit != nil {
		run.CommittedAt = r.HeadCommit.Timestamp
	}
	run.State, run.Conclusion, run.WaitingOn = c.runState(r.Status, r.Conclusion)
	return run
}

// runState reads a run's status and conclusion as its state, its result and
// what it waits on. A value outside its table is counted; an absent one, which
// the schema allows as null, is unknown with nothing to count.
func (c *githubClient) runState(status, conclusion string) (RunState, CheckState, WaitReason) {
	state, ok := githubRunStatuses[githubMember(status)]
	switch {
	case !ok:
		if githubMember(status) != "" {
			c.unmapped("workflow run status (rest)", status)
		}
		return RunUnknown, CheckUnknown, WaitUnknown
	case state == RunWaiting:
		return RunWaiting, CheckUnknown, WaitApproval
	case state != RunCompleted:
		return state, CheckUnknown, WaitUnknown
	case githubMember(conclusion) == githubForkWait:
		return RunWaiting, CheckUnknown, WaitForkApproval
	}
	return RunCompleted, c.conclusion("workflow run conclusion (rest)", conclusion), WaitUnknown
}

// conclusion maps one conclusion read in field through [githubConclusions].
func (c *githubClient) conclusion(field, raw string) CheckState {
	if result, ok := githubConclusions[githubMember(raw)]; ok {
		return result
	}
	if githubMember(raw) != "" {
		c.unmapped(field, raw)
	}
	return CheckUnknown
}

// runTrigger maps one workflow run's event.
func (c *githubClient) runTrigger(raw string) RunTrigger {
	if trigger, ok := githubWorkflowEvents[githubMember(raw)]; ok {
		return trigger
	}
	if githubMember(raw) != "" {
		c.unmapped("workflow run event (rest)", raw)
	}
	return TriggerUnknown
}

// githubDefinition is the run's path without the ref the route's documented example
// appends after an @ (https://docs.github.com/en/rest/actions/workflow-runs#get-a-workflow-run),
// which is how the workflows listing names the definition. A workflow file's
// name may itself hold an @, so the ref is cut only where what precedes it is a
// .yml or .yaml file: the run's own branch or commit first, else the last such @.
func githubDefinition(r *githubwire.WorkflowRun) string {
	for _, ref := range []string{r.HeadBranch, r.HeadSHA} {
		if def, ok := strings.CutSuffix(r.Path, "@"+ref); ok && ref != "" && githubWorkflowFile(def) {
			return def
		}
	}
	if githubWorkflowFile(r.Path) {
		return r.Path
	}
	for at := strings.LastIndexByte(r.Path, '@'); at > 0; at = strings.LastIndexByte(r.Path[:at], '@') {
		if githubWorkflowFile(r.Path[:at]) {
			return r.Path[:at]
		}
	}
	return r.Path
}

// githubWorkflowFile reports whether path names a workflow file, which GitHub reads
// only with a .yml or .yaml extension
// (https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax).
func githubWorkflowFile(path string) bool {
	return strings.HasSuffix(path, ".yml") || strings.HasSuffix(path, ".yaml")
}

// githubRunFilters is each run state's status filter values, each in the
// state its rows decode to and in the order a run goes through them; the runs route's status filter takes one value
// (https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository).
var githubRunFilters = map[transport.RunState][]string{
	transport.RunQueued:     {memberRequested, memberPending, memberQueued},
	transport.RunInProgress: {memberInProgress},
	transport.RunWaiting:    {githubForkWait, memberWaiting},
	transport.RunCompleted:  {memberCompleted},
}

// The rows of the runs route and of one workflow's.
const (
	githubRunsRow         = "GET /repos/{owner}/{repo}/actions/runs"
	githubWorkflowRunsRow = "GET /repos/{owner}/{repo}/actions/workflows/{workflow_id}/runs"
)

// githubRunsAt is the row and the path of the run list set asks for, and its
// query's first filter, the branch.
func githubRunsAt(repo RepoRef, set *transport.ListSettings) (row string, route transport.Path, query url.Values, err error) {
	query = url.Values{}
	if set.BranchSet {
		query.Set("branch", set.Branch)
	}
	if set.WorkflowSet {
		route, err = transport.BuildPath(transport.Literal(githubRepoRoute(repo, "/actions/workflows/")), transport.Name(set.Workflow), transport.Literal("/runs"))
		return githubWorkflowRunsRow, route, query, err
	}
	route, err = transport.BuildPath(transport.Literal(githubRepoRoute(repo, "/actions/runs")))
	return githubRunsRow, route, query, err
}

func (c *githubClient) listRuns(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Run], error) {
	const op = "ListRuns"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Page[Run]{}, err
	}
	set, err := githubListOptions(opts)
	if err == nil {
		err = runListing(&set, op)
	}
	if err != nil {
		return Page[Run]{}, err
	}
	var statuses []string
	if set.RunStateSet {
		statuses = githubRunFilters[set.RunState]
	}
	var page Page[Run]
	switch {
	case len(statuses) > 1:
		page, err = c.stagedRuns(ctx, op, repo, &set, statuses)
	case set.SinceSet:
		page, err = c.runsSince(ctx, op, repo, &set, statuses)
	default:
		page, err = c.runsPage(ctx, op, repo, &set, statuses)
	}
	if err == nil && set.WaitReasons {
		err = c.waitReasons(ctx, op, page.Items)
	}
	if err != nil {
		return Page[Run]{}, err
	}
	return page, nil
}

// runsPage is one page of the runs route under at most one status.
func (c *githubClient) runsPage(ctx context.Context, op string, repo RepoRef, set *transport.ListSettings, statuses []string) (Page[Run], error) {
	row, route, query, err := githubRunsAt(repo, set)
	if err != nil {
		return Page[Run]{}, err
	}
	if len(statuses) == 1 {
		query.Set(keyStatus, statuses[0])
	}
	var runs githubwire.WorkflowRuns
	var items []Run
	var total *int
	var moved githubRename
	req := &transport.Request{Op: op, Method: http.MethodGet, Built: route, Query: query, Into: &runs}
	next, partial, err := c.restList(ctx, row, repo.Encode(), set, req, func(resp *transport.Response) (link.PageRows, error) {
		home, failed := c.runsHome(ctx, op, repo, resp, &moved)
		if failed != nil {
			return link.PageRows{}, failed
		}
		items, failed = c.listedRuns(ctx, op, resp, &runs, home, set, nil)
		var window *int
		if set.RunStateSet || set.BranchSet {
			window = &runs.TotalCount
		} else {
			total = &runs.TotalCount
		}
		return link.PageRows{Answered: len(runs.WorkflowRuns), Window: window}, failed
	})
	if err != nil {
		return Page[Run]{}, err
	}
	page := Page[Run]{Items: items, Next: next, Partial: partial, Total: total}
	if moved.read {
		page.Moved = &Move{ForgeID: moved.forgeID, To: moved.to}
	}
	return page, nil
}

// waitReasons reads the pending deployments of each of runs held on an
// environment, and sets [WaitTimer] on one that nobody has to approve: every
// environment it waits for has a timer and no reviewer
// (https://docs.github.com/en/rest/actions/workflow-runs#get-pending-deployments-for-a-workflow-run).
func (c *githubClient) waitReasons(ctx context.Context, op string, runs []Run) error {
	for i := range runs {
		run := &runs[i]
		if run.WaitingOn != WaitApproval {
			continue
		}
		var pending []githubwire.PendingDeployment
		_, err := c.readJSON(ctx, op, "GET /repos/{owner}/{repo}/actions/runs/{run_id}/pending_deployments",
			githubRepoRoute(run.Repo, "/actions/runs/"+strconv.FormatInt(run.Ref.ID, 10)+"/pending_deployments"), nil, &pending)
		if err != nil && !refusedAlone(err) {
			return err
		}
		person := func(d githubwire.PendingDeployment) bool {
			return d.WaitTimer <= 0 || d.Reviewers == nil || len(d.Reviewers) > 0
		}
		if len(pending) > 0 && !slices.ContainsFunc(pending, person) {
			run.WaitingOn = WaitTimer
		}
	}
	return nil
}

// runsHome is the repository a run page answered for: repo, or the new home
// a followed move names.
func (c *githubClient) runsHome(ctx context.Context, op string, repo RepoRef, resp *transport.Response, moved *githubRename) (RepoRef, error) {
	if stale := c.followMove(ctx, op, resp, nil, moved); stale != nil {
		return RepoRef{}, stale
	}
	if moved.to != nil {
		return moved.to.Ref, nil
	}
	return repo, nil
}

func (c *githubClient) listedRuns(ctx context.Context, op string, resp *transport.Response, runs *githubwire.WorkflowRuns, repo RepoRef, set *transport.ListSettings, span *githubSpan) ([]Run, error) {
	if refused := c.checkRuns(ctx, op, resp, runs, span); refused != nil {
		return nil, refused
	}
	out := make([]Run, 0, len(runs.WorkflowRuns))
	for i := range runs.WorkflowRuns {
		if run := c.normalizeRun(&runs.WorkflowRuns[i], repo); runSelected(set, &run) {
			out = append(out, run)
		}
	}
	return out, nil
}

func (c *githubClient) checkRuns(ctx context.Context, op string, resp *transport.Response, runs *githubwire.WorkflowRuns, span *githubSpan) error {
	ex := transport.REST(http.MethodGet)
	if runs.TotalCount < 0 {
		return c.core.Fail(ctx, op, ex, resp, CodeValidation, codes.KindUpstream, "the run list answered a total_count that is not a count")
	}
	for i := range runs.WorkflowRuns {
		switch r := &runs.WorkflowRuns[i]; {
		case r.ID <= 0:
			return c.core.Fail(ctx, op, ex, resp, CodeValidation, codes.KindUpstream, "the run list answered a run with no id")
		case r.RunNumber < 0:
			return c.core.Fail(ctx, op, ex, resp, CodeValidation, codes.KindUpstream, "the run list answered a negative run number")
		case span != nil && r.CreatedAt.IsZero():
			return c.core.Fail(ctx, op, ex, resp, CodeRunUndated, codes.KindUpstream,
				"the run list answered a run with no creation time, so it cannot be held to the since bound")
		}
	}
	for i := range runs.WorkflowRuns {
		if span != nil && !span.holds(runs.WorkflowRuns[i].CreatedAt) {
			return c.core.Fail(ctx, op, ex, resp, CodeAnswerMismatch, codes.KindUpstream,
				"the run list served a run created outside the range the page asked for")
		}
	}
	return nil
}

// stagedRuns is the one page of repo's runs in set's state, a state GitHub
// spells several ways, which states no order across them: each status is
// walked to its end, a run two walks meet answered once as the later read
// it, one that left the state since dropped.
func (c *githubClient) stagedRuns(ctx context.Context, op string, repo RepoRef, set *transport.ListSettings, statuses []string) (Page[Run], error) {
	if set.After != "" {
		return Page[Run]{}, localError(CodeRequestInvalid, "a run state GitHub spells several ways answers one page, which no continuation resumes")
	}
	u := githubRunUnion{set: set}
	if set.SinceSet {
		u.span = &githubSpan{lo: set.Since.Unix(), open: true}
	}
	for _, status := range statuses {
		if err := u.walk(ctx, c, op, repo, status); err != nil {
			return Page[Run]{}, err
		}
	}
	page := Page[Run]{Items: u.rows, Partial: u.partial(c)}
	if u.moved.read {
		page.Moved = &Move{ForgeID: u.moved.forgeID, To: u.moved.to}
	}
	return page, nil
}

// githubRunUnion is the runs a staged list's walks answered and how
// complete they were.
type githubRunUnion struct {
	set   *transport.ListSettings
	span  *githubSpan
	held  *Partial
	moved githubRename
	rows  []Run
	// served is the rows every walk was served, a run two walks met counted
	// twice; omitted is the stated runs the walks that ended did not serve.
	served, omitted int
	cut             bool
}

// walk adds every run of one status to the union, page by page.
func (u *githubRunUnion) walk(ctx context.Context, c *githubClient, op string, repo RepoRef, status string) error {
	sub := *u.set
	sub.RunStateSet, sub.SinceSet = false, false
	row, route, filters, err := githubRunsAt(repo, &sub)
	if err != nil {
		return err
	}
	filters.Set(keyStatus, status)
	var at githubRunPlace
	for range c.core.Budget().ListPages {
		sub.After = at.after
		query := maps.Clone(filters)
		span := at.span(u.span)
		if span != nil {
			query.Set("created", span.created())
		}
		var runs githubwire.WorkflowRuns
		var got []Run
		req := &transport.Request{Op: op, Method: http.MethodGet, Built: route, Query: query, Into: &runs}
		next, partial, err := c.restList(ctx, row, repo.Encode(), &sub, req, func(resp *transport.Response) (link.PageRows, error) {
			home, err := c.runsHome(ctx, op, repo, resp, &u.moved)
			if err == nil {
				got, err = c.listedRuns(ctx, op, resp, &runs, home, &sub, span)
			}
			return link.PageRows{Answered: len(runs.WorkflowRuns), Window: &runs.TotalCount}, err
		})
		if err != nil {
			return err
		}
		u.served += len(runs.WorkflowRuns)
		u.add(got)
		if partial != nil && partial.Reason != PartialPaginationCap && partial.Reason != PartialResultWindow && u.held == nil {
			u.held = partial
		}
		more, omitted := at.follow(&runs, next, partial)
		u.omitted += min(omitted, math.MaxInt-u.omitted)
		if !more {
			return nil
		}
	}
	u.cut = true
	return nil
}

// githubRunPlace is where a status's walk stands. GitHub lists the newest run
// first, and a run that leaves the status moves the later ones up a page, so
// each page asks for the runs created up to until, the oldest second served,
// and only a second that fills a page goes on by page number, at after. That
// also reads past the 1,000 runs GitHub serves for one filter, but for a second
// that holds more. github/actions walks its unfinished runs alike.
type githubRunPlace struct {
	after transport.Cursor
	until int64
	// stated is the count GitHub stated for the runs up to until.
	stated  int
	bounded bool
}

// span is the created range of the place's page inside since, nil for none.
func (p *githubRunPlace) span(since *githubSpan) *githubSpan {
	switch {
	case !p.bounded:
		return since
	case since == nil:
		return &githubSpan{hi: p.until, below: true}
	}
	return &githubSpan{lo: since.lo, hi: p.until}
}

// follow moves p past a page, and reports whether a page follows it and how
// many runs GitHub's result window kept from the walk.
func (p *githubRunPlace) follow(page *githubwire.WorkflowRuns, next Cursor, partial *Partial) (more bool, omitted int) {
	full := partial != nil && partial.Reason == PartialResultWindow
	left := p.after != "" && page.TotalCount < p.stated
	p.stated = page.TotalCount
	oldest, dated := githubOldestDated(page.WorkflowRuns)
	switch {
	case left:
		// A run of the second left, which moved the others up a page.
		p.after = ""
	case next == "" && !full:
		return false, 0
	case dated && (!p.bounded || oldest < p.until):
		p.until, p.bounded, p.after = oldest, true, ""
	case full:
		return false, partial.OmittedAtLeast
	default:
		p.after = transport.Cursor(next)
	}
	return true, 0
}

// githubOldestDated is the second the oldest of rows was created in, false
// where one names no time: a filter by time would leave it out.
func githubOldestDated(rows []githubwire.WorkflowRun) (int64, bool) {
	if len(rows) == 0 || slices.ContainsFunc(rows, func(r githubwire.WorkflowRun) bool { return r.CreatedAt.IsZero() }) {
		return 0, false
	}
	return githubOldestSecond(rows), true
}

// add keeps each run once, a run already held replaced by its later answer,
// and drops one no longer in the union's state.
func (u *githubRunUnion) add(runs []Run) {
	for i := range runs {
		at := slices.IndexFunc(u.rows, func(r Run) bool { return r.Ref.ID == runs[i].Ref.ID })
		kept := runSelected(u.set, &runs[i])
		switch {
		case at >= 0 && !kept:
			u.rows = slices.Delete(u.rows, at, at+1)
		case at >= 0:
			u.rows[at] = runs[i]
		case kept:
			u.rows = append(u.rows, runs[i])
		}
	}
}

// partial is the union's marker: a page's own first, then a walk the page
// cap cut, then a walk GitHub's 1,000-result window stopped.
func (u *githubRunUnion) partial(c *githubClient) *Partial {
	switch {
	case u.held != nil:
		return u.held
	case u.cut:
		return c.partial(PartialBudget, len(u.rows))
	case u.omitted > 0:
		p := c.partial(PartialResultWindow, u.served)
		p.OmittedAtLeast = u.omitted
		return p
	}
	return nil
}

// runsSince is [githubClient.listRuns] under a since bound and at most one
// status; [githubSinceWalk.step] owns where each page takes the walk.
func (c *githubClient) runsSince(ctx context.Context, op string, repo RepoRef, set *transport.ListSettings, statuses []string) (Page[Run], error) {
	walk, err := githubSinceWalkAt(c.core.PageCall(transport.CallName{Op: op, Scope: repo.Encode()}, set), set)
	if err != nil {
		return Page[Run]{}, err
	}
	if bounded, ok := c.unpagedList[Run](walk.mint()); ok {
		return bounded, nil
	}
	row, route, query, err := githubRunsAt(repo, set)
	if err != nil {
		return Page[Run]{}, err
	}
	maps.Copy(query, walk.query(set))
	if len(statuses) == 1 {
		query.Set(keyStatus, statuses[0])
	}
	var runs githubwire.WorkflowRuns
	var moved githubRename
	resp, err := c.send(ctx, row, &transport.Request{Op: op, Method: http.MethodGet, Built: route, Query: query, Into: &runs})
	if stale := c.followMove(ctx, op, resp, err, &moved); stale != nil {
		return Page[Run]{}, stale
	}
	home := repo
	if moved.to != nil {
		home = moved.to.Ref
	}
	if refused := c.sinceAnswer(ctx, op, resp, &runs, &walk, set); refused != nil {
		return Page[Run]{}, refused
	}
	n := min(set.PageBound, githubRestPerPageMax)
	served := (walk.window-1)*n + len(runs.WorkflowRuns)
	linked, err := readNextLink(ctx, c.core, op, resp)
	if err != nil {
		return Page[Run]{}, err
	}
	answer, next, short := walk.step(runs.WorkflowRuns, served, runs.TotalCount, linked != nil, n)
	if short {
		return Page[Run]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation, codes.KindUpstream,
			"the run list stated more runs than it served where no second holds more than its result window, so the rest cannot be reached")
	}
	items := make([]Run, 0, len(answer))
	for i := range answer {
		if run := c.normalizeRun(&answer[i], home); runSelected(set, &run) {
			items = append(items, run)
		}
	}
	page := Page[Run]{Items: items}
	if moved.read {
		page.Moved = &Move{ForgeID: moved.forgeID, To: moved.to}
	}
	walk.end(c, &page, next, len(answer))
	return page, nil
}

func (w *githubSinceWalk) end(c *githubClient, page *Page[Run], next *githubSinceWalk, answered int) {
	switch {
	case next == nil && w.omitted > 0:
		page.Partial = c.partial(PartialResultWindow, w.fetched+answered)
		page.Partial.OmittedAtLeast = w.omitted
	case next != nil:
		page.Next = next.mint()
		page.Partial = c.pagePartial(len(page.Items), page.Next, w.page)
	}
}

// sinceAnswer refuses, beside what [githubClient.checkRuns] refuses, a page
// breaking a fact the walk mints its state from.
func (c *githubClient) sinceAnswer(ctx context.Context, op string, resp *transport.Response, runs *githubwire.WorkflowRuns, walk *githubSinceWalk, set *transport.ListSettings) error {
	span := walk.span()
	if refused := c.checkRuns(ctx, op, resp, runs, &span); refused != nil {
		return refused
	}
	mismatch := func(message string) error {
		return c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream, message)
	}
	rows := runs.WorkflowRuns
	if size := min(set.PageBound, githubRestPerPageMax); len(rows) > size {
		return mismatch("the run list served " + strconv.Itoa(len(rows)) + " runs on a page of at most " + strconv.Itoa(size))
	}
	ids := make(map[int64]bool, len(rows))
	for i := range rows {
		if ids[rows[i].ID] {
			return mismatch("the run list served one run twice on a page")
		}
		ids[rows[i].ID] = true
	}
	return nil
}

func (c *githubClient) readRun(ctx context.Context, repo RepoRef, run RunRef) (Run, error) {
	const op = "ReadRun"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Run{}, err
	}
	if err := checkRunRef(run); err != nil {
		return Run{}, err
	}
	var record githubwire.WorkflowRun
	resp, err := c.readJSON(ctx, op, "GET /repos/{owner}/{repo}/actions/runs/{run}",
		githubRepoRoute(repo, "/actions/runs/"+strconv.FormatInt(run.ID, 10)), nil, &record)
	var moved githubRename
	if refused := c.repoAnswer(ctx, op, resp, err, &moved); refused != nil {
		return Run{}, refused
	}
	return c.normalizeRun(&record, repo), nil
}

// githubCheckRun refuses a repository or a run id no request may carry.
func githubCheckRun(repo RepoRef, run RunRef) error {
	if err := githubCheckRepo(repo); err != nil {
		return err
	}
	return checkRunRef(run)
}

// githubRunPath is one run's route below its repository.
func githubRunPath(run RunRef) string { return "/actions/runs/" + strconv.FormatInt(run.ID, 10) }

func (c *githubClient) rerunFailedRun(ctx context.Context, repo RepoRef, run RunRef) error {
	const op = "RerunFailedRun"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRun(repo, run); err != nil {
		return err
	}
	_, err := c.send(ctx, "POST /repos/{owner}/{repo}/actions/runs/{run}/"+githubRerunFailedJobs, &transport.Request{
		Op: op, Method: http.MethodPost, Path: githubRepoRoute(repo, githubRunPath(run)+"/"+githubRerunFailedJobs),
	})
	return err
}

func (c *githubClient) cancelRun(ctx context.Context, repo RepoRef, run RunRef, req RunCancel) error {
	const op = "CancelRun"
	verb := "cancel"
	if req.Force {
		verb = "force-cancel"
	}
	ctx = call(ctx, c.core, op, op+":"+verb)
	if err := githubCheckRun(repo, run); err != nil {
		return err
	}
	_, err := c.send(ctx, "POST /repos/{owner}/{repo}/actions/runs/{run}/"+verb, &transport.Request{
		Op: op, Method: http.MethodPost, Path: githubRepoRoute(repo, githubRunPath(run)+"/"+verb),
	})
	return err
}
