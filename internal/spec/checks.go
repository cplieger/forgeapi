package spec

// The commit status operations' rows: GitHub's rollup document and REST
// status route, and every other product's REST status routes.

// The commit status operations' methods.
const (
	methodCommitStatus    = "Client.CommitStatus"
	methodSetCommitStatus = "Client.SetCommitStatus"
)

// The check times only some products send, by the prefix of their path.
func checkTimes(p Product, prefix string, answer bool) []Departure {
	var out []Departure
	add := func(field, says string) {
		out = append(out, Departure{Field: prefix + field, Kind: CannotSupply, Says: says})
	}
	switch p {
	case GitHub:
		add("StartedAt", "zero on a commit status, which carries no start; a check run carries startedAt")
		add("FinishedAt", "zero on a commit status, which carries no finish; a check run carries completedAt")
		if !answer {
			add("UpdatedAt", "zero: StatusContext.updatedAt is served only from Enterprise Server 3.22, so the document selects none")
		}
	case GitLab:
		add("UpdatedAt", "zero: the status record carries no updated_at (lib/api/entities/commit_status.rb)")
	case Gitea, Forgejo:
		add("StartedAt", "zero: the status record carries no start (modules/structs/status.go)")
		add("FinishedAt", "zero: the status record carries no finish (modules/structs/status.go)")
	}
	return out
}

// checksEntries is the commit status operations on every product.
func checksEntries() []Entry {
	const (
		githubDoc      = "CommitRollup"
		githubCreate   = "POST /repos/{owner}/{repo}/statuses/{sha}"
		githubRepoID   = "GET /repositories/{id}"
		gitlabCommit   = "GET /projects/{id}/repository/commits/{sha}"
		gitlabStatuses = "GET /projects/{id}/repository/commits/{sha}/statuses"
		gitlabCreate   = "POST /projects/{id}/statuses/{sha}"
		gitlabRepoID   = "GET /projects/{id}"
		giteaStatus    = "GET /repos/{owner}/{repo}/commits/{ref}/status"
		giteaCreate    = "POST /repos/{owner}/{repo}/statuses/{sha}"
		giteaRepo      = "GET /repos/{owner}/{repo}"
		giteaSettings  = "GET /settings/api"
	)
	githubDocRow := Row{Name: githubDoc, Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: poolGraphQL, Document: true, Estimate: 1, Points: 1, Redirect: RedirectFollow}
	entry := func(method string, p Product, start string, rows []Row, text string, requests Requests, ds []Departure) Entry {
		return Entry{
			Method: method, Product: p, Variants: one(method[len("Client."):], start), Rows: rows,
			Exercises: text, Requests: requests, Support: Supported, Departures: ds,
		}
	}
	gitea := func(p Product) []Entry {
		return []Entry{
			entry(methodCommitStatus, p, giteaStatus, []Row{baseRead(p, giteaStatus, "page", "limit"), baseRead(p, giteaSettings), baseRead(p, giteaRepo)},
				"GET /api/v1/repos/{owner}/{repo}/commits/{ref}/status, the latest status per context, each page at the instance's max_response_items until X-Total-Count is read, every later page at the sha the first answered and refused answer_mismatch where it states another, its combined state never read since it is computed over the page; each context kept once, and the first page read again within the same page bound while fewer are read than X-Total-Count states and no page is left, since the route lists the context that changed last first and a change between two pages moves it to the page read; a page with no sha, no status and a total_count of 0, and no X-Total-Count or Link, which Forgejo and Gitea before 1.25 answer for a page holding no status (routers/api/v1/repo/status.go at Forgejo v17.0.1 and Gitea v1.24.0), folds nothing, leaving Ref as asked on the first page and ending the fold on a later one; any other page stating no sha, one that is no full commit id, or another than a full commit id ref asks for, or than the first page's, refused answer_mismatch; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home",
				Requests{Min: 0, Max: 5}, checkTimes(p, "Contexts[].", false)),
			entry(methodSetCommitStatus, p, giteaCreate, []Row{baseWrite(p, giteaCreate)},
				"POST /api/v1/repos/{owner}/{repo}/statuses/{sha} with state pending, success, error, failure, warning or skipped, context, description and target_url"+giteaWriteMoved,
				Requests{Min: 1, Max: 1}, checkTimes(p, "", true)),
		}
	}
	entries := make([]Entry, 0, 8)
	entries = append(entries,
		entry(methodCommitStatus, GitHub, githubDoc, []Row{githubDocRow, baseRead(GitHub, githubRepoID), githubVersions},
			"the CommitRollup document, repository(owner, name).object(expression: ref) as a Commit with its statusCheckRollup contexts, 100 a page, status contexts and check runs both, whose per-state count arrays describe the whole collection, so the verdict and counts stay exact past the page bound; every later page at the commit id the first answered, held to that commit's node id and oid, and refused answer_mismatch where it answers no contexts; each page's repository checked for its name and id first, a repository answered without them refused validation and a later page's other than the first page's answer_mismatch; then its commit: one an error naming no path, the repository or the commit left null fails a first page upstream rather than ref_invalid and ends the fold on a later page, the contexts read so far kept; else a later page answering no commit or another than the first is refused answer_mismatch, a first page's object that is no commit ref_invalid, and a commit whose oid is no full commit id answer_mismatch; then a page whose answer carries an error that can reach the fold (one naming no path, the repository, the commit or a field at or under its rollup) ends it with no verdict and no count, the earlier pages' contexts kept, forbidden where each such error is a FORBIDDEN, else graphql_partial, and an error beside the fold, at rateLimit, leaves it whole; a page's contexts and pageInfo are read only after these; where the answer names the repository under another nameWithOwner, a rename the document resolved, GET /repositories/{id} once reads its new home after every page validated; "+githubVersionsNote,
			Requests{Min: 0, Max: 5}, append(checkTimes(GitHub, "Contexts[].", false),
				Departure{Field: "Partial", Kind: DiffersInShape, Says: "forbidden with State unknown and no count where a fine-grained token holds no Checks permission: the document answers the rollup's contexts null beside a FORBIDDEN error"})),
		entry(methodSetCommitStatus, GitHub, githubCreate, []Row{baseWrite(GitHub, githubCreate), githubVersions},
			"POST /repos/{owner}/{repo}/statuses/{sha} with state error, failure, pending or success, context, description and target_url"+githubWriteMoved+githubVersionsNote,
			Requests{Min: 1, Max: 2}, checkTimes(GitHub, "", true)),
		entry(methodCommitStatus, GitLab, gitlabCommit, []Row{
			baseRead(GitLab, gitlabCommit, "stats"), baseRead(GitLab, gitlabStatuses, "all", "page", "per_page"), baseRead(GitLab, gitlabRepoID),
		},
			"GET /api/v4/projects/{id}/repository/commits/{ref} with stats=false, sent only where ref is not a full commit id, since the statuses route matches pipelines on their sha and answers a branch, a tag or a short id no row (lib/api/commit_statuses.rb:64), an answer naming no full commit id refused answer_mismatch; then GET /api/v4/projects/{id}/repository/commits/{sha}/statuses, 100 a page, "+gitlabNextPage+", every attempt of each pipeline's jobs by all=true, since the route without it leaves out a job run again and moves the later ones up a place between two pages, kept once per name, the last attempt in the newest pipeline; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home",
			Requests{Min: 0, Max: 5}, checkTimes(GitLab, "Contexts[].", false)),
		entry(methodSetCommitStatus, GitLab, gitlabCreate, []Row{baseWrite(GitLab, gitlabCreate)},
			"POST /api/v4/projects/{id}/statuses/{sha} with state pending, running, success, failed, canceled or skipped (lib/api/commit_statuses.rb:98-100), name, description and target_url"+gitlabWriteMoved,
			Requests{Min: 1, Max: 1}, checkTimes(GitLab, "", true)),
	)
	return append(append(entries, gitea(Gitea)...), gitea(Forgejo)...)
}
