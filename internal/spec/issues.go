package spec

// The issue operations' rows, which every product serves on its REST issue
// routes.

// githubVersions is GitHub's versions read, which every REST operation sends
// before its first REST request on the connection.
var githubVersions = Row{Name: versionsRow, Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolCore, Estimate: 1, Points: 1, Redirect: RedirectNone}

// githubVersionsNote is the versions read as every GitHub REST entry's
// Exercises closes on it.
const githubVersionsNote = "on the connection's first REST request, GET /versions first, which decides the API version pin"

// baseRead is a credentialed read row of product p's pool, following a
// redirect inside its boundary.
func baseRead(p Product, name string, query ...string) Row {
	row := Row{Name: name, Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Estimate: 1, Redirect: RedirectFollow, Query: query}
	switch p {
	case GitHub:
		row.Pool, row.Points = PoolCore, 1
	case GitLab:
		row.Pool = PoolGitLabAPI
	case Gitea, Forgejo:
		row.Pool = PoolService
	}
	return row
}

// one is the sole variant of operation op, starting on row.
func one(op, row string) []Variant { return []Variant{{Name: op, Row: row}} }

// The work-item operations and the fields their departures name.
const (
	methodListIssues = "Client.ListIssues"
	methodReadIssue  = "Client.ReadIssue"
	fieldAuthorKind  = "AuthorKind"
)

// The departures every product's issue rows share by field.
var (
	issueBodyTimesGitHub = []Departure{
		{Field: "BodyEditedAt", Kind: CannotSupply, Says: "zero: the REST issue record carries no edit time, which the GraphQL Issue's lastEditedAt holds"},
		{Field: "PublishedAt", Kind: CannotSupply, Says: "zero: the REST issue record carries no publish time, which the GraphQL Issue's publishedAt holds"},
		{Field: "DueDate", Kind: CannotSupply, Says: "zero: GitHub's issues carry no due date"},
	}
	issueGitLabOnly = []Departure{
		{Field: "DuplicateOf", Kind: CannotSupply, Says: "zero: no record names a duplicate"},
		{Field: "MovedTo", Kind: CannotSupply, Says: "zero: no record names an issue it moved to"},
		{Field: "Type", Kind: CannotSupply, Says: "IssueTypeUnknown: no record carries a work item type"},
	}
	issueGitHubOnly = []Departure{
		{Field: "BodyEditedAt", Kind: CannotSupply, Says: "zero: the issue record carries no edit time"},
		{Field: "PublishedAt", Kind: CannotSupply, Says: "zero: the issue record carries no publish time"},
		{Field: "CloseReason", Kind: CannotSupply, Says: "CloseReasonUnknown: the issue record carries no reason"},
		{Field: "TypeName", Kind: CannotSupply, Says: "empty: the issue record carries no organization-defined type"},
		{Field: "LockReason", Kind: CannotSupply, Says: "LockReasonUnknown: the issue record carries no lock reason"},
	}
	issueGitLab = []Departure{
		{Field: "Ref", Kind: DiffersInSpelling, Says: "iid int, the project's own sequence"},
		{Field: "State", Kind: DiffersInSpelling, Says: "state string, opened"},
		{Field: fieldAuthorKind, Kind: CannotSupply, Says: "AccountKindUnknown: the author is a UserBasic, which carries no bot key (lib/api/entities/issue_basic.rb:25, user_basic.rb)"},
	}
	issueGitea = []Departure{
		{Field: fieldAuthorKind, Kind: CannotSupply, Says: "AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type"},
	}
	issueForgejo = []Departure{
		{Field: fieldAuthorKind, Kind: CannotSupply, Says: "AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3); its bot mark where a later release sends one"},
	}
)

// items is each departure of ds on a list's rows.
func items(ds ...[]Departure) []Departure {
	var out []Departure
	for _, d := range ds {
		for _, one := range d {
			one.Field = "Items[]." + one.Field
			out = append(out, one)
		}
	}
	return out
}

// whole is ds joined.
func whole(ds ...[]Departure) []Departure {
	var out []Departure
	for _, d := range ds {
		out = append(out, d...)
	}
	return out
}

// issuesEntries is the issue operations on every product.
func issuesEntries() []Entry {
	const (
		githubIssues = "GET /repos/{owner}/{repo}/issues"
		githubIssue  = "GET /repos/{owner}/{repo}/issues/{number}"
		githubRepoID = "GET /repositories/{id}"
		gitlabIssues = "GET /projects/{id}/issues"
		gitlabIssue  = "GET /projects/{id}/issues/{iid}"
		gitlabRepoID = "GET /projects/{id}"
		giteaIssues  = "GET /repos/{owner}/{repo}/issues"
		giteaIssue   = "GET /repos/{owner}/{repo}/issues/{index}"
		giteaRepo    = "GET /repos/{owner}/{repo}"
		giteaHome    = "GET /api/v1/repos/{owner}/{repo}/issues with type=issues, state open, closed or all and labels, the issue search's any-label filter, which drops a name the repository does not define; before the first page, GET /api/v1/settings/api where the client holds no max_response_items, which Open's walk reads and a pinned connection does not; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home; X-Total-Count states the page's Total"
		giteaRead    = "GET /api/v1/repos/{owner}/{repo}/issues/{index}, whose population is issues and pull requests both, so a record carrying a pull_request key answers not found; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read the new home the stale refusal carries"
	)
	githubListRow := baseRead(GitHub, githubIssues, "page", "per_page", "state", "labels")
	githubListRow.Spans = SpansOne
	giteaList := func(p Product, own []Departure) Entry {
		return Entry{
			Method: methodListIssues, Product: p, Variants: one("ListIssues", giteaIssues),
			Rows: []Row{
				baseRead(p, giteaIssues, "page", "limit", "state", "type", "labels"),
				baseRead(p, "GET /settings/api"), baseRead(p, giteaRepo),
			},
			Exercises: giteaHome, Requests: Requests{Min: 1, Max: 3, Paged: true}, Support: Supported,
			Departures: items(own, issueGitLabOnly, issueGitHubOnly),
		}
	}
	giteaReadEntry := func(p Product, own []Departure) Entry {
		return Entry{
			Method: methodReadIssue, Product: p, Variants: one("ReadIssue", giteaIssue),
			Rows:      []Row{baseRead(p, giteaIssue), baseRead(p, giteaRepo)},
			Exercises: giteaRead, Requests: Requests{Min: 1, Max: 2}, Support: Supported,
			Departures: whole(own, issueGitLabOnly, issueGitHubOnly),
		}
	}
	return []Entry{
		{
			Method: methodListIssues, Product: GitHub, Variants: one("ListIssues", githubIssues),
			Rows:      []Row{githubListRow, baseRead(GitHub, githubRepoID), githubVersions},
			Exercises: "GET /repos/{owner}/{repo}/issues with state open, closed or all and labels, GitHub's comma-separated label filter, whose population is issues and pull requests both, so a row carrying a pull_request key is dropped and a page can hold fewer rows than its bound; where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read its new home; " + githubVersionsNote,
			Requests:  Requests{Min: 0, Max: 3, Paged: true}, Support: Supported,
			Departures: append(items(issueBodyTimesGitHub, issueGitLabOnly),
				Departure{Field: "Total", Kind: CannotSupply, Says: "nil: the route states no total"}),
		},
		{
			Method: methodListIssues, Product: GitLab, Variants: one("ListIssues", gitlabIssues),
			Rows:      []Row{baseRead(GitLab, gitlabIssues, "page", "per_page", "state", "with_labels_details", "labels"), baseRead(GitLab, gitlabRepoID)},
			Exercises: "GET /api/v4/projects/{id}/issues with state opened, closed or all, since the route's own default is all, with_labels_details=true for the labels' colours, and labels, every one of which a row carries; no issue_type filter, so an incident, a test case or a task is a row whose Type says so; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home; X-Total states the page's Total",
			Requests:  Requests{Min: 1, Max: 2, Paged: true}, Support: Supported,
			Departures: items(issueGitLab, issueGitHubOnly),
		},
		giteaList(Gitea, issueGitea),
		giteaList(Forgejo, issueForgejo),
		{
			Method: methodReadIssue, Product: GitHub, Variants: one("ReadIssue", githubIssue),
			Rows:      []Row{baseRead(GitHub, githubIssue), baseRead(GitHub, githubRepoID), githubVersions},
			Exercises: "GET /repos/{owner}/{repo}/issues/{number}, whose population is issues and pull requests both, so a record carrying a pull_request key answers not found; where the issue was transferred, the redirect its old address answers, whose name-addressed location is the issue where it now lives, read there; where the repository moved, the redirect to its id-addressed location, followed, then GET /repositories/{id} once to read the new home the stale refusal carries; " + githubVersionsNote,
			Requests:  Requests{Min: 0, Max: 3}, Support: Supported,
			Departures: whole(issueBodyTimesGitHub, issueGitLabOnly),
		},
		{
			Method: methodReadIssue, Product: GitLab, Variants: one("ReadIssue", gitlabIssue),
			Rows:      []Row{baseRead(GitLab, gitlabIssue), baseRead(GitLab, gitlabRepoID)},
			Exercises: "GET /api/v4/projects/{id}/issues/{iid}; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read the new home the stale refusal carries",
			Requests:  Requests{Min: 1, Max: 2}, Support: Supported,
			Departures: whole(issueGitLab, issueGitHubOnly, []Departure{
				{Field: "Labels[].Color", Kind: CannotSupply, Says: "empty: the single read answers its labels as names (lib/api/entities/issue_basic.rb:13-19), the label detail parameter belonging to the list routes"},
				{Field: "Labels[].Description", Kind: CannotSupply, Says: "empty: the single read answers its labels as names"},
			}),
		},
		giteaReadEntry(Gitea, issueGitea),
		giteaReadEntry(Forgejo, issueForgejo),
	}
}
