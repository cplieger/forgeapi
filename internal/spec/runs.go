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
	githubList := baseRead(GitHub, githubRuns, "page", "per_page", "status", "created")
	githubList.Spans = SpansOne
	listDepartures := func(p Product) []Departure {
		ds := append(runShapes(p, "Items[]."), runTimes(p, "Items[].", true)...)
		if p == GitHub {
			ds = append(ds, Departure{
				Field: "Next, under a since bound", Kind: DiffersInShape,
				Says: "the route serves a created-filtered listing through the first whole page that reaches its 1,000th run (https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository), so a walk goes on below the oldest second that page served; where runs of a second remain that neither the walk nor that second's own range served, the walk's last page carries result_window counting them",
			})
		}
		return ds
	}
	gitea := func(p Product, from string) []Entry {
		return []Entry{
			entry(methodListRuns, p, giteaRuns, []Row{baseRead(p, giteaRuns, "page", "limit", "status"), baseRead(p, giteaSettings), baseRead(p, giteaRepo)},
				"GET /api/v1/repos/{owner}/{repo}/actions/runs, served "+from+", newest id first, page by page at the smaller of the page bound and the instance's max_response_items until total_count is served, a row whose id is not below the lowest the walk answered dropped; under WithRunState the status values that select every run of the state, where some do, and the rows of other states dropped; under WithSince no time filter, the route declaring none, the rows created before the bound dropped, and a page whose every run was created more than a minute before the bound ends the walk; GET /api/v1/settings/api first where the client holds no max_response_items; "+giteaMoved,
				Requests{Min: 0, Max: 3, Paged: true}, listDepartures(p)),
			entry(methodReadRun, p, giteaRun, []Row{baseRead(p, giteaRun), baseRead(p, giteaRepo)},
				"GET /api/v1/repos/{owner}/{repo}/actions/runs/{run}, served "+from+"; "+giteaMoved+", which the stale refusal carries",
				Requests{Min: 1, Max: 2}, append(runShapes(p, ""), runTimes(p, "", false)...)),
		}
	}
	entries := make([]Entry, 0, 8)
	entries = append(entries,
		entry(methodListRuns, GitHub, githubRuns, []Row{githubList, baseRead(GitHub, githubRepoID), githubVersions},
			"GET /repos/{owner}/{repo}/actions/runs with the page bound as its page size; under WithRunState the state's one status value, or for a state GitHub spells several ways (queued, requested and pending; waiting and action_required) one walk per value, each to its end, the union answered as one page; under WithSince created>= the bound at whole seconds, and where a page reaches the 1,000-run window a created-filtered listing serves, created=<bound>..<the oldest second served>, that second alone, or the bound to the second before it; where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read its new home; "+githubVersionsNote,
			Requests{Min: 0, Max: 3, Paged: true}, listDepartures(GitHub)),
		entry(methodReadRun, GitHub, githubRun, []Row{baseRead(GitHub, githubRun), baseRead(GitHub, githubRepoID), githubVersions},
			"GET /repos/{owner}/{repo}/actions/runs/{run}; where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read the new home the stale refusal carries; "+githubVersionsNote,
			Requests{Min: 0, Max: 3}, append(runShapes(GitHub, ""), runTimes(GitHub, "", false)...)),
		entry(methodListRuns, GitLab, gitlabRuns, []Row{baseRead(GitLab, gitlabRuns, "page", "per_page", "order_by", "sort", "status", "created_after"), baseRead(GitLab, gitlabRepoID)},
			"GET /api/v4/projects/{id}/pipelines with order_by=id and sort=desc, the page bound as its page size, while x-next-page names a page, a row whose id is not below the lowest the walk answered dropped; never scope, which names no pipeline held on a manual job; under WithRunState(RunWaiting) status=manual, and under any other state no status, GitLab's filter taking one value, the rows of other states dropped; under WithSince created_after one second before the bound, the filter being strictly after (app/finders/concerns/created_at_filter.rb:6), the rows created before the bound dropped; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home",
			Requests{Min: 0, Max: 2, Paged: true}, listDepartures(GitLab)),
		entry(methodReadRun, GitLab, gitlabRun, []Row{baseRead(GitLab, gitlabRun), baseRead(GitLab, gitlabRepoID)},
			"GET /api/v4/projects/{id}/pipelines/{run}, the PipelineWithMetadata carrying started_at, finished_at, committed_at, duration and queued_duration (lib/api/entities/ci/pipeline.rb:12-20); where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read the new home the stale refusal carries",
			Requests{Min: 1, Max: 2}, append(runShapes(GitLab, ""), runTimes(GitLab, "", false)...)),
	)
	entries = append(entries, gitea(Gitea, "from 1.25")...)
	return append(entries, gitea(Forgejo, "from 12")...)
}
