package spec

// The issue writes' rows, which every product serves on its REST issue
// routes.

// baseWrite is a credentialed write row of product p's pool, sent once and
// following no redirect.
func baseWrite(p Product, name string) Row {
	row := Row{Name: name, Exchange: ExchangeWrite, Replay: ReplayNone, Credential: CredentialRequired, Estimate: 1, Redirect: RedirectNone}
	switch p {
	case GitHub:
		row.Pool, row.Points = PoolCore, 5
	case GitLab:
		row.Pool = PoolGitLabAPI
	case Gitea, Forgejo:
		row.Pool = PoolService
	}
	return row
}

// The texts every product's issue writes share.
const (
	githubWriteMoved = "; a repository that moved answers its redirect, which a write never follows, so nothing is written; "
	gitlabWriteMoved = "; a project that moved answers its old path 405, refused repo_ref_stale with nothing written"
	giteaWriteMoved  = "; a repository that moved answers its 301, which a write never follows, so nothing is written"
)

// issueAnswer is the departures of the issue a product's write answers,
// which its issue record carries as a single read's does.
func issueAnswer(p Product) []Departure {
	switch p {
	case GitHub:
		return whole(issueBodyTimesGitHub, issueGitLabOnly)
	case GitLab:
		return whole(issueGitLab, issueGitHubOnly, []Departure{
			{Field: fieldLabelColor, Kind: CannotSupply, Says: "empty: the write answers its labels as names (lib/api/entities/issue_basic.rb:13-19)"},
			{Field: fieldLabelDesc, Kind: CannotSupply, Says: "empty: the write answers its labels as names"},
		})
	case Gitea:
		return whole(issueGitea, issueGitLabOnly, issueGitHubOnly)
	case Forgejo:
	}
	return whole(issueForgejo, issueGitLabOnly, issueGitHubOnly)
}

// issueWritesEntries is the issue writes on every product.
func issueWritesEntries() []Entry {
	const (
		githubIssues = "POST /repos/{owner}/{repo}/issues"
		githubIssue  = "PATCH /repos/{owner}/{repo}/issues/{number}"
		gitlabIssues = "POST /projects/{id}/issues"
		gitlabIssue  = "PUT /projects/{id}/issues/{iid}"
		giteaIssues  = "POST /repos/{owner}/{repo}/issues"
		giteaIssue   = "PATCH /repos/{owner}/{repo}/issues/{index}"
		giteaLabels  = "GET /repos/{owner}/{repo}/labels"
		giteaOrg     = "GET /orgs/{org}/labels"
	)
	github := func(method, row, text string) Entry {
		return Entry{
			Method: method, Product: GitHub, Variants: one(method[len("Client."):], row),
			Rows: []Row{baseWrite(GitHub, row), githubVersions}, Exercises: text + githubWriteMoved + githubVersionsNote,
			Requests: Requests{Min: 1, Max: 2}, Support: Supported, Departures: issueAnswer(GitHub),
		}
	}
	gitlab := func(method, row, text string) Entry {
		return Entry{
			Method: method, Product: GitLab, Variants: one(method[len("Client."):], row),
			Rows: []Row{baseWrite(GitLab, row)}, Exercises: text + gitlabWriteMoved,
			Requests: Requests{Min: 1, Max: 1}, Support: Supported, Departures: issueAnswer(GitLab),
		}
	}
	creating := func(e Entry, labels string) Entry {
		e.Variants = []Variant{
			{Name: "CreateIssue:nolabels", Selects: "with no Labels", Row: e.Variants[0].Row},
			{Name: "CreateIssue:labels", Selects: "with Labels", Row: labels},
		}
		return e
	}
	gitea := func(p Product, method, row, text string) Entry {
		return Entry{
			Method: method, Product: p, Variants: one(method[len("Client."):], row),
			Rows: []Row{baseWrite(p, row)}, Exercises: text + giteaWriteMoved,
			Requests: Requests{Min: 1, Max: 1}, Support: Supported, Departures: issueAnswer(p),
		}
	}
	giteaCreate := func(p Product) Entry {
		e := gitea(p, methodCreateIssue, giteaIssues, "")
		e.Exercises = "POST /api/v1/repos/{owner}/{repo}/issues with title, body and labels by id, which it drops with no error where the account cannot write issues (routers/api/v1/repo/issue.go CreateIssue); for labels, first one page of GET /api/v1/repos/{owner}/{repo}/labels at the instance's max_response_items and, for a name it lacks, the same page of GET /api/v1/orgs/{org}/labels, each name resolved to its id, a name neither holds refused validation, or label_page_truncated where a page came back full; GET /api/v1/settings/api first where the client holds no max_response_items; where the repository moved, the 301 its labels read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written"
		e.Rows = append(e.Rows, baseRead(p, giteaLabels, "page", "limit"), baseRead(p, giteaOrg, "page", "limit"),
			baseRead(p, "GET /settings/api"), baseRead(p, "GET /repos/{owner}/{repo}"))
		e.Requests = Requests{Min: 1, Max: 5}
		return creating(e, giteaLabels)
	}
	return []Entry{
		creating(github(methodCreateIssue, githubIssues, "POST /repos/{owner}/{repo}/issues with title, body and labels by name, which it drops with no error where the account lacks push access"), githubIssues),
		creating(gitlab(methodCreateIssue, gitlabIssues, "POST /api/v4/projects/{id}/issues with title, description and labels by name, which creates a project label for a name the project lacks and drops the labels with no error where the account may not set them"), gitlabIssues),
		giteaCreate(Gitea),
		giteaCreate(Forgejo),
		github(methodCloseIssue, githubIssue, "PATCH /repos/{owner}/{repo}/issues/{number} with state=closed, and state_reason completed, not_planned or duplicate where the close names a reason, with duplicate_issue_id where it names a duplicate"),
		gitlab(methodCloseIssue, gitlabIssue, "PUT /api/v4/projects/{id}/issues/{iid} with state_event=close"),
		gitea(Gitea, methodCloseIssue, giteaIssue, "PATCH /api/v1/repos/{owner}/{repo}/issues/{index} with state=closed"),
		gitea(Forgejo, methodCloseIssue, giteaIssue, "PATCH /api/v1/repos/{owner}/{repo}/issues/{index} with state=closed"),
		github(methodReopenIssue, githubIssue, "PATCH /repos/{owner}/{repo}/issues/{number} with state=open"),
		gitlab(methodReopenIssue, gitlabIssue, "PUT /api/v4/projects/{id}/issues/{iid} with state_event=reopen"),
		gitea(Gitea, methodReopenIssue, giteaIssue, "PATCH /api/v1/repos/{owner}/{repo}/issues/{index} with state=open"),
		gitea(Forgejo, methodReopenIssue, giteaIssue, "PATCH /api/v1/repos/{owner}/{repo}/issues/{index} with state=open"),
	}
}

// The issue writes' methods.
const (
	methodCreateIssue = "Client.CreateIssue"
	methodCloseIssue  = "Client.CloseIssue"
	methodReopenIssue = "Client.ReopenIssue"
)
