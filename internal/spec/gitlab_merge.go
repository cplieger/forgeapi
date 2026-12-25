package spec

// The rows of gitlab/merge: a project's merge trains read and joined, every
// read and write addressed by the project's id.

const pkgGitLabMerge = "gitlab/merge"

// floorMergeTrain is the first GitLab release whose merge trains API adds a
// merge request to a train (doc/api/merge_trains.md:224 at v15.10.0-ee; the
// v15.9.0-ee page has no such section).
const floorMergeTrain = "15.10"

// The train rows' routes.
const (
	trainProject = "GET /projects/{id}"
	trainActive  = "GET /projects/{id}/merge_trains"
	trainBranch  = "GET /projects/{id}/merge_trains/{target_branch}"
	trainCar     = "GET /projects/{id}/merge_trains/merge_requests/{merge_request_iid}"
	trainMR      = "GET /projects/{id}/merge_requests/{iid}"
	trainAdd     = "POST /projects/{id}/merge_trains/merge_requests/{merge_request_iid}"
)

// The page keys of a GitLab offset-paged list.
const (
	queryPage    = "page"
	queryPerPage = "per_page"
)

// gitlabOnly is a GitLab extension operation's four entries: g on GitLab,
// and the operation unsupported on every other product.
func gitlabOnly(pkg, method string, g *Entry) []Entry {
	out := make([]Entry, 0, len(Products))
	for _, p := range Products {
		e := Entry{Method: method, Package: pkg, Product: p, Support: Unsupported}
		if p == GitLab {
			e = *g
			e.Method, e.Package, e.Product, e.Support = method, pkg, GitLab, Supported
		}
		out = append(out, e)
	}
	return out
}

// gitlabMergeTrainEntries is gitlab/merge's operations on every product.
func gitlabMergeTrainEntries() []Entry {
	floored := func(row Row) Row {
		row.Floor = floorMergeTrain
		return row
	}
	listed := []string{"scope", "sort", queryPage, queryPerPage}
	read := func(name string, query ...string) Row { return floored(baseRead(GitLab, name, query...)) }
	pre := func(name string) Row { return floored(preflight(GitLab, name)) }
	const (
		byID    = "every read by the project's id, so a project now at the address is never read; "
		project = "GET /projects/{id} for merge_trains_enabled, its id compared with the stored one, another refused moved, repo_ref_stale; "
		car     = "GET /projects/{id}/merge_trains/merge_requests/{merge_request_iid}, a car merging answering open and merging, merged or skip_merged merged, a 404 then GET /projects/{id}/merge_requests/{iid} for the merge request's state and head with no entry"
		place   = "an active car's place from GET /projects/{id}/merge_trains/{target_branch}?scope=active&sort=asc&per_page=100, the branch sent as one argument and checked as a ref first, an answered branch that is no ref upstream"
		cars    = "each car's merge_request.project_id compared with the project's id, another refused moved, repo_ref_stale"
		fresh   = "on self-managed GitLab with AutoMerge, GET /metadata first, sent fresh whatever version is held, its version choosing the parameter, a refused or failed read answered before any write; "
	)
	ops := []extensionOp{
		{"merge.ListTargets", Entry{
			Variants: one("merge.ListTargets", trainProject),
			Rows:     []Row{read(trainProject), read(trainActive, listed...), read(trainCar), read(trainMR)},
			Exercises: byID + project + "where it is true GET /projects/{id}/merge_trains?scope=active&sort=asc&per_page=100 to its end, at most 20 pages, " + gitlabNextPage + ", " + cars + ", one row per car in ascending id; then for each named merge request the walk lacks " + car +
				", an active car the walk lacked refused list_changed, retryable, with no rows, and a 404 on both reads no row; where merge_trains_enabled is not true no train read and each named merge request's own read; a project at another path answers Moved",
			Requests: Requests{Min: 1, Max: 21, PerName: 2, Named: "named merge request the active list lacks"},
		}},
		{"merge.ReadTarget", Entry{
			Variants:  one("merge.ReadTarget", trainProject),
			Rows:      []Row{read(trainProject), read(trainCar), read(trainBranch, listed...), read(trainMR)},
			Exercises: "GET /projects/{id} by the reference's path, a project answering another path refused moved, repo_ref_stale, with its new home, then by its id " + car + ", a 404 there too refused repo_or_pr_not_visible; " + place + "; " + cars,
			Requests:  Requests{Min: 2, Max: 22},
		}},
		{methodQueueMerge, Entry{
			Variants: one(methodQueueMerge, "GET /metadata"),
			Rows:     []Row{pre("GET /metadata"), pre(trainProject), pre(trainMR), floored(baseWrite(GitLab, trainAdd))},
			Exercises: fresh + byID + project + "a path other than the reference's refused moved with its new home, merge_trains_enabled not true capability_unsupported naming MergePR; then GET /projects/{id}/merge_requests/{iid}: merged answers merged, another state than opened not_mergeable, a sha other than HeadSHA stale_head, another target_branch merge_target_changed, a squash its flags would not apply strategy_not_allowed, all before any write; " +
				"POST /projects/{id}/merge_trains/merge_requests/{merge_request_iid} with sha, never squash, and with AutoMerge auto_merge=true from 17.11, when_pipeline_succeeds=true below it; 201 enqueued with the car the answer's list holds for the merge request, 202 armed, 409 naming the head stale_head, other 400, 405, 409 and 422 not_mergeable with GitLab's message (ee/lib/api/merge_trains.rb:119-184, lib/api/helpers.rb:643-647 at v19.6.3-ee)",
			Requests: Requests{Min: 1, Max: 4}, Preflights: 3,
		}},
		{methodQueueStatus, Entry{
			Variants:  one(methodQueueStatus, trainCar),
			Rows:      []Row{read(trainCar), read(trainBranch, listed...), read(trainMR)},
			Exercises: byID + "GET /projects/{id}/merge_trains/merge_requests/{merge_request_iid}: an active or merging car enqueued with its entry, merged or skip_merged merged; " + place + "; a 404 then GET /projects/{id}/merge_requests/{iid}: merged, set to merge when its pipeline succeeds armed, else not queued; " + cars,
			Requests:  Requests{Min: 1, Max: 22},
		}},
		{"merge.ListCompleted", Entry{
			Variants:  one("merge.ListCompleted", trainActive),
			Rows:      []Row{read(trainActive, listed...)},
			Exercises: byID + "GET /projects/{id}/merge_trains?scope=complete&sort=desc, one page of the cars merging, merged and skipped as merged, newest first, " + cars,
			Requests:  Requests{Min: 1, Max: 1, Paged: true},
		}},
	}
	out := make([]Entry, 0, len(ops)*len(Products))
	for i := range ops {
		out = append(out, gitlabOnly(pkgGitLabMerge, ops[i].method, &ops[i].entry)...)
	}
	return out
}
