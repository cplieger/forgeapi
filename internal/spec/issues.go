package spec

import "slices"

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
	methodListIssues     = "Client.ListIssues"
	methodReadIssue      = "Client.ReadIssue"
	methodMyIssues       = "Client.ListMyIssues"
	totalOnUser          = "Total, under a user's owner scope"
	fieldTotal           = "Total"
	fieldRef             = "Ref"
	ownerLookupRow       = "OwnerLookup"
	fieldAuthorKind      = "AuthorKind"
	fieldEditedAt        = "BodyEditedAt"
	fieldPublishedAt     = "PublishedAt"
	fieldDueDate         = "DueDate"
	fieldOwnerUnresolved = "error, owner unresolved"
	fieldLabelColor      = "Labels[].Color"
	fieldLabelDesc       = "Labels[].Description"
)

// The departures every product's issue rows share by field.
var (
	issueBodyTimesGitHub = []Departure{
		{Field: fieldEditedAt, Kind: CannotSupply, Says: "zero: the REST issue record carries no edit time, which the GraphQL Issue's lastEditedAt holds"},
		{Field: fieldPublishedAt, Kind: CannotSupply, Says: "zero: the REST issue record carries no publish time, which the GraphQL Issue's publishedAt holds"},
		{Field: fieldDueDate, Kind: CannotSupply, Says: "zero: GitHub's issues carry no due date"},
		{Field: "RepoForgeID", Kind: CannotSupply, Says: "zero: the REST issue record names its repository by address alone; ListMyIssues's document names the id"},
	}
	issueGitLabOnly = []Departure{
		{Field: "DuplicateOf", Kind: CannotSupply, Says: "zero: no record names a duplicate"},
		{Field: "MovedTo", Kind: CannotSupply, Says: "zero: no record names an issue it moved to"},
		{Field: "Type", Kind: CannotSupply, Says: "IssueTypeUnknown: no record carries a work item type"},
	}
	issueGitHubOnly = []Departure{
		{Field: fieldEditedAt, Kind: CannotSupply, Says: "zero: the issue record carries no edit time"},
		{Field: fieldPublishedAt, Kind: CannotSupply, Says: "zero: the issue record carries no publish time"},
		{Field: "CloseReason", Kind: CannotSupply, Says: "CloseReasonUnknown: the issue record carries no reason"},
		{Field: "TypeName", Kind: CannotSupply, Says: "empty: the issue record carries no organization-defined type"},
		{Field: "LockReason", Kind: CannotSupply, Says: "LockReasonUnknown: the issue record carries no lock reason"},
	}
	issueGitLab = []Departure{
		{Field: fieldRef, Kind: DiffersInSpelling, Says: "iid int, the project's own sequence"},
		{Field: "State", Kind: DiffersInSpelling, Says: "state string, opened"},
		{Field: fieldAuthorKind, Kind: CannotSupply, Says: "AccountKindUnknown: the author is a UserBasic, which carries no bot key (lib/api/entities/issue_basic.rb:25, user_basic.rb)"},
	}
	issueGitea = []Departure{
		{Field: fieldAuthorKind + ", before 28", Kind: CannotSupply, Says: "AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type"},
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
		giteaHome    = "GET /api/v1/repos/{owner}/{repo}/issues with type=issues, state open, closed or all and labels, the issue search's any-label filter, which drops a name the repository does not define; before the first page, GET /api/v1/settings/api where the client read no max_response_items within the last minute, which Open's walk reads and a pinned connection does not; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home; X-Total-Count states the page's Total; the route reads the issue indexer (routers/api/v1/repo/issue.go ListIssues), so every page is Indexed"
		giteaRead    = "GET /api/v1/repos/{owner}/{repo}/issues/{index}, whose population is issues and pull requests both, so a record carrying a pull_request key answers not found; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read the new home the stale refusal carries"
	)
	githubListRow := baseRead(GitHub, githubIssues, "page", "per_page", "state", "labels", "since")
	githubListRow.Spans = SpansOne
	giteaList := func(p Product, own []Departure) Entry {
		return Entry{
			Method: methodListIssues, Product: p, Variants: one("ListIssues", giteaIssues),
			Rows: []Row{
				baseRead(p, giteaIssues, "page", "limit", "state", "type", "labels", "since"),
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
				Departure{Field: fieldTotal, Kind: CannotSupply, Says: "nil: the route states no total"}),
		},
		{
			Method: methodListIssues, Product: GitLab, Variants: one("ListIssues", gitlabIssues),
			Rows:      []Row{baseRead(GitLab, gitlabIssues, "page", "per_page", "state", "with_labels_details", "labels", "updated_after"), baseRead(GitLab, gitlabRepoID)},
			Exercises: "GET /api/v4/projects/{id}/issues with state opened, closed or all, since the route's own default is all, with_labels_details=true for the labels' colours, and labels, every one of which a row carries; no issue_type filter, so an incident, a test case or a task is a row whose Type says so; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home; X-Total states the page's Total",
			Requests:  Requests{Min: 1, Max: 2, Paged: true}, Support: Supported,
			Departures: items(issueGitLab, issueGitHubOnly),
		},
		giteaList(Gitea, issueGitea),
		giteaList(Forgejo, issueForgejo),
		{
			Method: methodReadIssue, Product: GitHub, Variants: one("ReadIssue", githubIssue),
			Rows:      []Row{baseRead(GitHub, githubIssue), baseRead(GitHub, githubRepoID), githubVersions},
			Exercises: "GET /repos/{owner}/{repo}/issues/{number}, whose population is issues and pull requests both, so a record carrying a pull_request key answers not found; a 410, the issue deleted from a repository the caller reads, answers gone; where the issue was transferred, the redirect its old address answers, whose name-addressed location is the issue where it now lives, read there; where the repository moved, the redirect to its id-addressed location, followed, then GET /repositories/{id} once to read the new home the stale refusal carries; " + githubVersionsNote,
			Requests:  Requests{Min: 0, Max: 3}, Support: Supported,
			Departures: whole(issueBodyTimesGitHub, issueGitLabOnly),
		},
		{
			Method: methodReadIssue, Product: GitLab, Variants: one("ReadIssue", gitlabIssue),
			Rows:      []Row{baseRead(GitLab, gitlabIssue), baseRead(GitLab, gitlabRepoID)},
			Exercises: "GET /api/v4/projects/{id}/issues/{iid}; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read the new home the stale refusal carries",
			Requests:  Requests{Min: 1, Max: 2}, Support: Supported,
			Departures: whole(issueGitLab, issueGitHubOnly, []Departure{
				{Field: fieldLabelColor, Kind: CannotSupply, Says: "empty: the single read answers its labels as names (lib/api/entities/issue_basic.rb:13-19), the label detail parameter belonging to the list routes"},
				{Field: fieldLabelDesc, Kind: CannotSupply, Says: "empty: the single read answers its labels as names"},
			}),
		},
		giteaReadEntry(Gitea, issueGitea),
		giteaReadEntry(Forgejo, issueForgejo),
	}
}

// lastWords is what WithLastWords has a read of product p send beside itself, of
// pull requests where pull is set: its rows, the requests they come to for each
// item, and the words for them. document says that the read is a GitHub
// document, which carries the words itself.
func lastWords(p Product, pull, document bool) (rows []Row, more int, text string) {
	const (
		githubComments = "GET /repos/{owner}/{repo}/issues/{number}/comments"
		gitlabNotes    = "GET /projects/{id}/issues/{iid}/notes"
		gitlabMRNotes  = "GET /projects/{id}/merge_requests/{iid}/notes"
		giteaComments  = "GET /repos/{owner}/{repo}/issues/{index}/comments"
		giteaReviews   = "GET /repos/{owner}/{repo}/pulls/{index}/reviews"
		giteaThread    = giteaReviews + "/{id}/comments"
	)
	notes := func(name string) []Row {
		return []Row{baseRead(GitLab, name, "activity_filter", "order_by", "sort", "page", "per_page")}
	}
	switch {
	case document && pull:
		return nil, 0, "the document's last ten comments and last ten submitted reviews"
	case document:
		return nil, 0, "the document's last ten comments"
	case p == GitHub:
		return []Row{baseRead(GitHub, githubComments, "page", "per_page")}, 1,
			githubComments + " for each issue with a comment, the page that its count of them says holds the last ten, with room for five written since"
	case p == GitLab && pull:
		return notes(gitlabMRNotes), 1, "GET /api/v4/projects/{id}/merge_requests/{iid}/notes with activity_filter=only_comments, newest first and per_page=10, for each merge request with a note, which leaves out an approval without one"
	case p == GitLab:
		return notes(gitlabNotes), 1, "GET /api/v4/projects/{id}/issues/{iid}/notes with activity_filter=only_comments, newest first and per_page=10, for each issue with a note"
	case pull:
		return []Row{baseRead(p, giteaComments), baseRead(p, giteaReviews, "page", "limit"), baseRead(p, giteaThread)}, 14,
			"GET /api/v1/repos/{owner}/{repo}/issues/{index}/comments for each pull request with a comment, and the first page of GET /api/v1/repos/{owner}/{repo}/pulls/{index}/reviews, past it the last two, and /{id}/comments of each of the ten newest submitted ones with comments on code, whose replies stand nowhere else"
	}
	return []Row{baseRead(p, giteaComments)}, 1, "GET /api/v1/repos/{owner}/{repo}/issues/{index}/comments for each issue with a comment"
}

// withLastWords is entries, the reads of issues and pull requests, with [lastWords]
// added to each.
func withLastWords(entries []Entry) []Entry {
	for i := range entries {
		e := &entries[i]
		pull := e.Method == methodListPRs || e.Method == methodReadPR || e.Method == methodMyPRs
		rows, more, text := lastWords(e.Product, pull, e.Product == GitHub && (pull || e.Method == methodMyIssues))
		e.Exercises += "; under WithLastWords " + text
		for _, r := range rows {
			if !slices.ContainsFunc(e.Rows, func(held Row) bool { return held.Name == r.Name }) {
				e.Rows = append(e.Rows, r)
			}
		}
		if e.Requests.Paged {
			e.Requests.PerItemCeiling += more
		} else {
			e.Requests.Max += more
		}
	}
	return entries
}

// ownerVariants is a cross-repository list's three variants, each starting
// on the row its product names for it.
func ownerVariants(op, credential, owner, digits string) []Variant {
	return []Variant{
		{Name: op + ":credential", Selects: selectsNoOwner, Row: credential},
		{Name: op + ":owner", Selects: selectsOwner, Row: owner},
		{Name: op + ":digitowner", Selects: selectsDigits, Row: digits},
	}
}

// myIssuesEntries is ListMyIssues on every product.
func myIssuesEntries() []Entry {
	const (
		search      = "IssueMine"
		giteaSearch = "GET /repos/issues/search"
		giteaText   = "GET /api/v1/repos/issues/search with type=issues and state=open or WithState's, under WithUpdatedSince since, and created=true, the account's own, or owner={owner} under an owner scope, every open issue in that owner's repositories, or assigned=true under WithAssigned; before the first page, GET /api/v1/settings/api where the client read no max_response_items within the last minute, which Open's walk reads and a pinned connection does not; the route reads the issue indexer (routers/api/v1/repo/issue.go SearchIssues), so every page is Indexed; X-Total-Count states the page's Total"
	)
	giteaEntry := func(p Product, own []Departure) Entry {
		return Entry{
			Method: methodMyIssues, Product: p, Variants: ownerVariants("ListMyIssues", giteaSearch, giteaSearch, giteaSearch),
			Rows:      []Row{baseRead(p, giteaSearch, "page", "limit", "type", "state", "created", "owner", "assigned", "since"), baseRead(p, "GET /settings/api")},
			Exercises: giteaText, Requests: Requests{Min: 1, Max: 2, Paged: true}, Support: Supported,
			Departures: items(own, issueGitLabOnly, issueGitHubOnly),
		}
	}
	gitlabDoc := Row{Name: ownerLookupRow, Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: PoolGitLabAPI, Document: true, Estimate: 1, Redirect: RedirectFollow}
	githubDoc := Row{Name: search, Exchange: ExchangeRead, Replay: ReplayRead, Credential: CredentialRequired, Pool: poolGraphQL, Document: true, Estimate: 4, Points: 1, Redirect: RedirectFollow}
	return []Entry{
		{
			Method: methodMyIssues, Product: GitHub, Variants: ownerVariants("ListMyIssues", search, search, search),
			Rows:      []Row{githubDoc},
			Exercises: "the IssueMine search document, search(type: ISSUE) for type:issue author:@me state:open or WithState's, updated:>= under WithUpdatedSince, or user:{owner} in the author keyword's place under an owner scope, every open issue in that owner's repositories, or assignee:@me under WithAssigned; every page is Indexed, and a walk past the search's 1,000th result ends with result_window; " + resumesUnderAnyBound,
			Requests:  Requests{Min: 0, Max: 1, Paged: true}, Support: Supported,
			Departures: append(items([]Departure{
				{Field: fieldDueDate, Kind: CannotSupply, Says: "zero: GitHub's issues carry no due date"},
				{Field: "MovedTo", Kind: CannotSupply, Says: "zero: no record names an issue it moved to"},
				{Field: "Type", Kind: CannotSupply, Says: "IssueTypeUnknown: no record carries a work item type"},
			}),
				Departure{Field: fieldTotal, Kind: CannotSupply, Says: "nil: the issueCount counts results the search's window does not serve past the 1,000th"},
				Departure{Field: fieldOwnerUnresolved, Kind: CannotSupply, Says: "empty: an owner the search index holds no account for answers issueCount 0 and no error"}),
		},
		{
			Method: methodMyIssues, Product: GitLab, Variants: ownerVariants("ListMyIssues", "GET /issues", ownerLookupRow, ownerLookupRow),
			Rows: []Row{
				baseRead(GitLab, "GET /issues", "page", "per_page", "scope", "state", "with_labels_details", "updated_after"),
				gitlabDoc,
				baseRead(GitLab, "GET /groups/{id}/issues", "page", "per_page", "scope", "state", "with_labels_details", "updated_after"),
				baseRead(GitLab, "GET /users/{owner}/projects", "simple", "order_by", "sort", "id_before", "page", "per_page"),
				baseRead(GitLab, "GET /projects/{id}/issues", "page", "per_page", "scope", "state", "with_labels_details", "updated_after"),
			},
			Exercises: "GET /api/v4/issues with scope=created_by_me and state=opened or WithState's, updated_after under WithUpdatedSince, or scope=assigned_to_me under WithAssigned, which every route below then takes too; under an owner scope the owner's kind first, by name through the OwnerLookup document, which answers any group or user the token can see where GET /api/v4/namespaces/{owner} answers only the token's own user and its groups, a group before a user, a continuation recording another kind of owner than the lookup now finds refused cursor_invalid and one whose owner the lookup now resolves to neither answered owner_unresolved, both under a positive page budget, since a zero one sends no lookup; a group's open issues by GET /api/v4/groups/{id}/issues with state=opened; a user's by one page of its projects, GET /api/v4/users/{owner}/projects with simple=true, order_by=id, sort=desc and per_page=20, from the project the walk stands at by id_before, so a project created or removed between two pages moves no other, an answer out of that order or past that project refused answer_mismatch, then each project's GET /api/v4/projects/{id}/issues with state=opened and per_page=100, the page ending at a project whose issues continue, so a page can hold more rows than its bound, and its continuation records the page bound though these sizes are fixed; an empty first page of a user's projects that states the list ends, GitLab's answer for a private profile too, is marked profile_hidden; every route with with_labels_details=true; each row names its project by its full reference",
			Requests:  Requests{Min: 1, Max: 22, Paged: true}, Support: Supported,
			Departures: append(items(issueGitLab, issueGitHubOnly),
				Departure{Field: totalOnUser, Kind: CannotSupply, Says: "nil: the walk reads one route per project and none states the user's total"}),
		},
		giteaEntry(Gitea, issueGitea),
		giteaEntry(Forgejo, issueForgejo),
	}
}
