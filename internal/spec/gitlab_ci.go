package spec

const pkgGitLabCI = "gitlab/ci"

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

// gitlabCIEntries is gitlab/ci's rows.
func gitlabCIEntries() []Entry {
	const (
		jobs    = "GET /projects/{id}/pipelines/{pipeline_id}/jobs"
		bridges = "GET /projects/{id}/pipelines/{pipeline_id}/bridges"
		play    = "POST /projects/{id}/jobs/{job_id}/play"
	)
	query := []string{"scope", queryPage, queryPerPage}
	return gitlabOnly(pkgGitLabCI, "ci.PlayManualJobs", &Entry{
		Variants: []Variant{{Name: "ci.PlayManualJobs", Row: jobs}},
		Rows:     []Row{baseRead(GitLab, jobs, query...), baseRead(GitLab, bridges, query...), baseWrite(GitLab, play)},
		Exercises: jobs + " and " + bridges + ", each scope=manual in 100-row pages to its end, at most 20 pages, " + gitlabNextPage + ", " +
			"then " + play + " for each job whose allow_failure is false, a page per 100 manual jobs of each list",
		Requests: Requests{Min: 2, Max: 40, PerItem: 1},
	})
}
