package spec

// The run operations' rows: every product's REST run list and run read.

// The run operations' methods.
const (
	methodListRuns = "Client.ListRuns"
	methodReadRun  = "Client.ReadRun"
)

// runTimes is the departure of each run time and figure product p does not
// send on the route its read takes, prefixed with prefix; listed reports a
// list row, which on GitLab carries fewer than the run's own route.
func runTimes(p Product, prefix string, listed bool) []Departure {
	var out []Departure
	add := func(field, says string) {
		out = append(out, Departure{Field: prefix + field, Kind: CannotSupply, Says: says})
	}
	const gitlabBasic = "zero: the list row is a PipelineBasic, which carries created_at and updated_at alone (lib/api/entities/ci/pipeline_basic.rb:48-51); ReadRun carries it"
	switch p {
	case GitHub:
		add("FinishedAt", "zero: the run record carries no finish time")
		add("Duration", "zero: the run record carries no duration, which the run's timing route holds")
		add("QueuedDuration", "zero: the run record carries no queue time")
	case GitLab:
		add("Title", "empty: a pipeline carries no display title; Name is its own")
		add("WorkflowPath", "empty: a pipeline names no configuration file, every pipeline of a project running its one configuration")
		if listed {
			for _, f := range []string{"StartedAt", "FinishedAt", "CommittedAt", "Duration", "QueuedDuration"} {
				add(f, gitlabBasic)
			}
		}
	case Gitea:
		add("CommittedAt", "zero: the run record carries no commit time (modules/structs/repo_actions.go)")
		add("Duration", "zero: the run record carries no duration (modules/structs/repo_actions.go)")
		add("QueuedDuration", "zero: the run record carries no queue time")
		add("CreatedAt, before 28", "zero: the run record carries no created_at before 28 (modules/structs/repo_actions.go at v1.27.3)")
		add("UpdatedAt, before 28", "zero: the run record carries no updated_at before 28 (modules/structs/repo_actions.go at v1.27.3)")
	case Forgejo:
		add("CommittedAt", "zero: the run record carries no commit time (modules/structs/action.go)")
		add("QueuedDuration", "zero: the run record carries no queue time (modules/structs/action.go)")
	}
	return out
}

// runShapes is the departure of each run field product p spells its own
// way, prefixed with prefix.
func runShapes(p Product, prefix string) []Departure {
	var out []Departure
	add := func(field string, kind Kind, says string) {
		out = append(out, Departure{Field: prefix + field, Kind: kind, Says: says})
	}
	switch p {
	case GitHub:
		add("Ref.Number", DiffersInShape, "run_number, numbered per workflow rather than per repository, so two runs of one repository can share it")
	case GitLab:
		add("Branch", DiffersInSpelling, "ref string: a branch, or a refs/ path on the pipelines a merge request or a merge train runs")
	case Gitea:
		add("Name", DiffersInSpelling, "path string, the workflow file without its extension: the run record carries no workflow name")
		add("WorkflowPath", DiffersInShape, "the workflow file's name, path string before its ref with no directory")
		add("WaitingOn", CannotSupply, "WaitUnknown: the run record tells a run held for approval from one held by a concurrency group nowhere, so such a run reads RunQueued (services/convert/convert.go ToActionsStatus)")
	case Forgejo:
		add("Name", DiffersInSpelling, "workflow_id string, the workflow file without its extension: the run record carries no workflow name")
		add("WorkflowPath", DiffersInShape, "workflow_id string, the workflow file's name with no directory")
		add("Branch", DiffersInSpelling, "prettyref string: the branch on a push run and a pull request's number on a pull-request run")
	}
	return out
}

// runsEntries is the run operations on every product.
func runsEntries() []Entry {
	const (
		githubRuns    = "GET /repos/{owner}/{repo}/actions/runs"
		githubRun     = "GET /repos/{owner}/{repo}/actions/runs/{run}"
		githubRepoID  = "GET /repositories/{id}"
		githubFlow    = "GET /repos/{owner}/{repo}/actions/workflows/{workflow_id}/runs"
		githubPending = "GET /repos/{owner}/{repo}/actions/runs/{run_id}/pending_deployments"
		gitlabRuns    = "GET /projects/{id}/pipelines"
		gitlabRun     = "GET /projects/{id}/pipelines/{run}"
		gitlabRepoID  = "GET /projects/{id}"
		giteaRuns     = "GET /repos/{owner}/{repo}/actions/runs"
		giteaRun      = "GET /repos/{owner}/{repo}/actions/runs/{run}"
		giteaRepo     = "GET /repos/{owner}/{repo}"
		giteaSettings = "GET /settings/api"
		giteaMoved    = "where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home"
	)
	entry := func(method string, p Product, start string, rows []Row, text string, requests Requests, ds []Departure) Entry {
		return Entry{
			Method: method, Product: p, Variants: one(method[len("Client."):], start), Rows: rows,
			Exercises: text, Requests: requests, Support: Supported, Departures: ds,
		}
	}
	githubList := baseRead(GitHub, githubRuns, "page", "per_page", "status", "created", "branch")
	githubList.Spans = SpansOne
	githubFlowList := baseRead(GitHub, githubFlow, "page", "per_page", "status", "created", "branch")
	githubFlowList.Spans = SpansOne
	listDepartures := func(p Product) []Departure {
		ds := append(runShapes(p, "Items[]."), runTimes(p, "Items[].", true)...)
		if p == GitHub {
			ds = append(ds, Departure{
				Field: "Next, under a since bound", Kind: DiffersInShape,
				Says: "the route serves a created-filtered listing through the first whole page that reaches its 1,000th run (https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository), so a walk goes on below the oldest second that page served; where runs of a second remain that neither the walk nor that second's own range served, the walk's last page carries result_window, its Fetched the runs the walk answered before the WithRunState filter and its OmittedAtLeast summing those runs over every such second",
			})
		}
		return ds
	}
	gitea := func(p Product, from string) []Entry {
		waiting, place, asked := "", []string{"ref", "workflow_id"}, "ref and workflow_id, served from 15"
		if p == Gitea {
			place, asked = []string{"branch"}, "branch, and no filter for the workflow, so a page can hold fewer rows than its bound"
			waiting = ", and RunWaiting refused request_invalid before any request where the client holds the product as Gitea, whose run record names no run waiting"
		}
		list := baseRead(p, giteaRuns, "page", "limit", "status")
		list.Query = append(list.Query, place...)
		return []Entry{
			entry(methodListRuns, p, giteaRuns, []Row{list, baseRead(p, giteaSettings), baseRead(p, giteaRepo)},
				"GET /api/v1/repos/{owner}/{repo}/actions/runs, served "+from+", newest id first, page by page at the smaller of the page bound and the instance's max_response_items until total_count is served, a page serving no row while total_count says more ending the walk marked result_window, a row whose id is not below the lowest the walk answered dropped; under WithRunState the status values that select every run of the state, where some do, and the rows of other states dropped"+waiting+"; under WithSince no time filter, the route declaring none, the rows created before the bound dropped, and a page whose every run was created more than a minute before the bound ends the walk; under WithBranch and WithWorkflow "+asked+", every row held to them here too and the total left out; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; "+giteaMoved,
				Requests{Min: 0, Max: 3, Paged: true}, listDepartures(p)),
			entry(methodReadRun, p, giteaRun, []Row{baseRead(p, giteaRun), baseRead(p, giteaRepo)},
				"GET /api/v1/repos/{owner}/{repo}/actions/runs/{run}, served "+from+"; "+giteaMoved+", which the stale refusal carries",
				Requests{Min: 1, Max: 2}, append(runShapes(p, ""), runTimes(p, "", false)...)),
		}
	}
	entries := make([]Entry, 0, 8)
	entries = append(entries,
		entry(methodListRuns, GitHub, githubRuns, []Row{githubList, githubFlowList, baseRead(GitHub, githubPending), baseRead(GitHub, githubRepoID), githubVersions},
			"GET /repos/{owner}/{repo}/actions/runs with the page bound as its page size; under WithRunState the state's one status value, or for a state GitHub spells several ways (requested, pending and queued; action_required and waiting) one walk per value, each page after its first asking for created up to the oldest second served, or for the next page number inside a second that fills a page, so each walk goes to its end past the 1,000 runs GitHub serves for one filter, but for a second that holds more, the union answered as one page, which takes no continuation, a nonempty one that ValidateCursor passes refused request_invalid even under a zero page budget, the page keeping the first marker a walk's page carried other than pagination_cap, else marked budget where the list page budget cut one of its walks, else result_window where a walk ended with total_count unserved, Fetched the rows the walks read and OmittedAtLeast the unserved sum; under one status value and no WithSince, a last page carrying no other marker that leaves total_count unserved marked result_window, Fetched the walk's rows counted from the page number and size and OmittedAtLeast the rest, the walk ending at the 1,000-run window whatever page GitHub links past it; under WithSince created>=<bound> at whole seconds first, and on a walk of at most one status value closed created ranges after it, since GitHub serves a created filter through its 1,000-run window: created=<bound>..<a second the walk reached>, that second alone, or <bound>..<the second before it>; under WithBranch branch, which a run for a pull request from a fork whose branch has the same name also answers, and the total left out, as GitHub serves at most 1,000 of such a filter; under WithWorkflow GET /repos/{owner}/{repo}/actions/workflows/{workflow_id}/runs by the file name in its place; under WithWaitReasons GET /repos/{owner}/{repo}/actions/runs/{run_id}/pending_deployments for each run of the page held on an environment, WaitTimer where every environment it waits for has a timer and no reviewer; where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read its new home; "+githubVersionsNote,
			Requests{Min: 0, Max: 3, PerItemCeiling: 1, Paged: true}, listDepartures(GitHub)),
		entry(methodReadRun, GitHub, githubRun, []Row{baseRead(GitHub, githubRun), baseRead(GitHub, githubRepoID), githubVersions},
			"GET /repos/{owner}/{repo}/actions/runs/{run}; where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read the new home the stale refusal carries; "+githubVersionsNote,
			Requests{Min: 0, Max: 3}, append(runShapes(GitHub, ""), runTimes(GitHub, "", false)...)),
		entry(methodListRuns, GitLab, gitlabRuns, []Row{baseRead(GitLab, gitlabRuns, "page", "per_page", "order_by", "sort", "status", "created_after", "ref"), baseRead(GitLab, gitlabRepoID)},
			"GET /api/v4/projects/{id}/pipelines with order_by=id and sort=desc, the page bound as its page size, "+gitlabNextPage+", a row whose id is not below the lowest the walk answered dropped; never scope, which names no pipeline held on a manual job; under WithRunState(RunWaiting) status=manual, and under any other state no status, GitLab's filter taking one value, the rows of other states dropped; under WithSince created_after one second before the bound, the filter being strictly after (app/finders/concerns/created_at_filter.rb:6), the rows created before the bound dropped; under WithBranch ref, which names no merge request's pipeline; WithWorkflow refused request_invalid before any request; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home",
			Requests{Min: 0, Max: 2, Paged: true}, listDepartures(GitLab)),
		entry(methodReadRun, GitLab, gitlabRun, []Row{baseRead(GitLab, gitlabRun), baseRead(GitLab, gitlabRepoID)},
			"GET /api/v4/projects/{id}/pipelines/{run}, the PipelineWithMetadata carrying started_at, finished_at, committed_at, duration and queued_duration (lib/api/entities/ci/pipeline.rb:12-20); where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read the new home the stale refusal carries",
			Requests{Min: 1, Max: 2}, append(runShapes(GitLab, ""), runTimes(GitLab, "", false)...)),
	)
	entries = append(entries, gitea(Gitea, "from 1.25")...)
	return append(entries, gitea(Forgejo, "from 12")...)
}

// The run writes' methods and the fields their departures name.
const (
	methodRerunFailedRun = "Client.RerunFailedRun"
	methodCancelRun      = "Client.CancelRun"
	fieldJobsRerun       = "jobs re-run"
	needsRerun           = "rerun_checks"
	needsLock            = "lock_issues"
	giteaVersionServed   = " as the version answers, a recognized build past a release's tag checked against that release; refused before any request where the connection holds no version or one it cannot place, such as an unreleased build of that release; GET /api/v1/version is read first where the connection holds no version answer or its answer has lapsed, a version after a day and a refusal or failure after 10 minutes"
	// verbAbsentBefore17 is the Forgejo departure of a verb whose route
	// Forgejo serves from 17 alone.
	verbAbsentBefore17 = "error, verb absent, before 17"
)

// runWritesEntries is the run writes on every product.
func runWritesEntries() []Entry {
	const (
		githubRerun      = "POST /repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs"
		githubCancel     = "POST /repos/{owner}/{repo}/actions/runs/{run}/cancel"
		githubForce      = "POST /repos/{owner}/{repo}/actions/runs/{run}/force-cancel"
		gitlabRetry      = "POST /projects/{id}/pipelines/{run}/retry"
		gitlabCancel     = "POST /projects/{id}/pipelines/{run}/cancel"
		giteaFailedJobs  = "POST /repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs"
		giteaWholeRun    = "POST /repos/{owner}/{repo}/actions/runs/{run}/rerun"
		giteaCancel      = "POST /repos/{owner}/{repo}/actions/runs/{run}/cancel"
		giteaForce       = "POST /repos/{owner}/{repo}/actions/runs/{run}/force-cancel"
		giteaRun         = "GET /repos/{owner}/{repo}/actions/runs/{run}"
		giteaRepo        = "GET /repos/{owner}/{repo}"
		finishedConflict = "a run that has finished answers 409, read as KindConflict"
	)
	preflight := func(p Product, name string) Row {
		row := baseRead(p, name)
		row.Exchange = ExchangePreflight
		return row
	}
	// One family client declares both products' requests by Gitea's rows,
	// so each entry carries every row either product's re-run sends.
	giteaRerunRows := func(p Product) []Row {
		return []Row{baseWrite(p, giteaFailedJobs), baseWrite(p, giteaWholeRun), preflight(p, giteaRun), preflight(p, giteaRepo)}
	}
	jobs := func(says string) []Departure {
		return []Departure{{Field: fieldJobsRerun, Kind: DiffersInShape, Says: says}}
	}
	cancels := func(cancel, force string) []Variant {
		return []Variant{
			{Name: "CancelRun:cancel", Selects: "with Force false", Row: cancel},
			{Name: "CancelRun:force-cancel", Selects: "with Force", Row: force},
		}
	}
	cancelOnly := func(cancel string) []Variant {
		return []Variant{
			{Name: "CancelRun:cancel", Selects: "with Force false", Row: cancel},
			{Name: "CancelRun:force-cancel", Selects: "with Force, refused before any request", Row: cancel},
		}
	}
	return []Entry{
		{
			Method: methodRerunFailedRun, Product: GitHub, Variants: one("RerunFailedRun", githubRerun),
			Rows:      []Row{baseWrite(GitHub, githubRerun), githubVersions},
			Exercises: githubRerun + githubWriteMoved + githubVersionsNote,
			Requests:  Requests{Min: 1, Max: 2}, Support: Supported,
			Departures: jobs("the failed jobs and their dependent jobs, as the route documents (https://docs.github.com/en/rest/actions/workflow-runs#re-run-failed-jobs-from-a-workflow-run)"),
		},
		{
			Method: methodRerunFailedRun, Product: GitLab, Variants: one("RerunFailedRun", gitlabRetry),
			Rows:      []Row{baseWrite(GitLab, gitlabRetry)},
			Exercises: "POST /api/v4/projects/{id}/pipelines/{run}/retry" + gitlabWriteMoved,
			Requests:  Requests{Min: 1, Max: 1}, Needs: needsRerun, Support: Supported,
			Departures: jobs("failed or canceled jobs, as the route documents; a retry of a pipeline whose retry is in flight answers 409, read as KindConflict, from 19.6 (doc/api/pipelines.md:602-619)"),
		},
		{
			Method: methodRerunFailedRun, Product: Gitea, Variants: one("RerunFailedRun", giteaFailedJobs),
			Rows: giteaRerunRows(Gitea),
			Exercises: "POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs, served from " + FloorGiteaRerun + giteaVersionServed + "; a run with no failed job answers 400 (routers/api/v1/repo/action.go:1507-1510 at v1.27.3)" +
				giteaWriteMoved,
			Requests: Requests{Min: 1, Max: 2}, Preflights: 2, Needs: needsRerun, Support: Supported,
		},
		{
			Method: methodRerunFailedRun, Product: Forgejo, Variants: one("RerunFailedRun", giteaRun),
			Rows:      giteaRerunRows(Forgejo),
			Exercises: "GET /api/v1/repos/{owner}/{repo}/actions/runs/{run}, since this product's whole-run re-run starts any finished run again, so a run that neither failed nor was cancelled is refused run_not_failed before any write, then POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/rerun, served from " + FloorForgejoRerun + giteaVersionServed + "; where the repository moved, the 301 the run read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written",
			Requests:  Requests{Min: 2, Max: 4}, Preflights: 2, Needs: needsRerun, Support: Supported,
			Departures: append(jobs("the whole finished run starts again, its passed jobs included: this product has no failed-jobs route, and its per-job route cannot be aimed at the failed roots alone, because a job's needs name workflow job keys the job list does not carry beside the integer id"),
				Departure{Field: verbAbsentBefore17, Kind: CannotSupply, Says: "no re-run verb before Forgejo 17, which its version settles"}),
		},
		{
			Method: methodCancelRun, Product: GitHub, Variants: cancels(githubCancel, githubForce),
			Rows: []Row{baseWrite(GitHub, githubCancel), baseWrite(GitHub, githubForce), githubVersions},
			Exercises: "POST /repos/{owner}/{repo}/actions/runs/{run}/cancel, or under Force its force-cancel route beside it, which skips the conditions that would let a job go on, such as always(); " +
				finishedConflict + githubWriteMoved + githubVersionsNote,
			Requests: Requests{Min: 1, Max: 2}, Support: Supported,
		},
		{
			Method: methodCancelRun, Product: GitLab, Variants: cancelOnly(gitlabCancel),
			Rows: []Row{baseWrite(GitLab, gitlabCancel)},
			Exercises: "POST /api/v4/projects/{id}/pipelines/{run}/cancel, which answers success whatever the pipeline's state, a finished one left as it was (doc/api/pipelines.md:684-686); Force refused request_invalid before any request, the route taking none" +
				gitlabWriteMoved,
			Requests: Requests{Min: 1, Max: 1}, Support: Supported,
		},
		{
			Method: methodCancelRun, Product: Gitea, Variants: cancels(giteaCancel, giteaForce),
			Rows: []Row{baseWrite(Gitea, giteaCancel), baseWrite(Gitea, giteaForce)},
			Exercises: "POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/cancel, or under Force its force-cancel route beside it, which marks the jobs cancelled without waiting for the runners, both served from 28, an older release answering 404; " +
				finishedConflict + " (routers/api/v1/repo/actions_run.go:135-145 at v28.4.0)" + giteaWriteMoved,
			Requests: Requests{Min: 1, Max: 1}, Support: Supported,
		},
		{
			Method: methodCancelRun, Product: Forgejo, Variants: cancelOnly(giteaCancel),
			Rows: []Row{baseWrite(Forgejo, giteaCancel)},
			Exercises: "POST /api/v1/repos/{owner}/{repo}/actions/runs/{run}/cancel, served from 16, which answers 204 whatever the run's state, a finished one left as it was (routers/api/v1/repo/action.go:1106-1163 at v17.0.3); Force refused request_invalid before any request, the route declaring none" +
				giteaWriteMoved,
			Requests: Requests{Min: 1, Max: 1}, Support: Supported,
		},
	}
}
