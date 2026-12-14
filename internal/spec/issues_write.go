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

// issueEditsEntries is the issue edits, locks and comments on every product.
func issueEditsEntries() []Entry {
	const (
		githubIssue    = "PATCH /repos/{owner}/{repo}/issues/{number}"
		githubLock     = "PUT /repos/{owner}/{repo}/issues/{number}/lock"
		githubUnlock   = "DELETE /repos/{owner}/{repo}/issues/{number}/lock"
		githubComment  = "POST /repos/{owner}/{repo}/issues/{number}/comments"
		gitlabIssue    = "PUT /projects/{id}/issues/{iid}"
		gitlabNote     = "POST /projects/{id}/issues/{iid}/notes"
		giteaIssue     = "PATCH /repos/{owner}/{repo}/issues/{index}"
		giteaDeadline  = "POST /repos/{owner}/{repo}/issues/{index}/deadline"
		giteaLock      = "PUT /repos/{owner}/{repo}/issues/{index}/lock"
		giteaUnlock    = "DELETE /repos/{owner}/{repo}/issues/{index}/lock"
		giteaComment   = "POST /repos/{owner}/{repo}/issues/{index}/comments"
		giteaLockRoute = " /api/v1/repos/{owner}/{repo}/issues/{index}/lock"
		giteaLockText  = ", which needs repository admin on Gitea and write on Forgejo; Forgejo answers 409 where the issue is already in the state asked, read as done"
		giteaEditText  = "PATCH /api/v1/repos/{owner}/{repo}/issues/{index} with title and body where the edit sets them; for a due date, POST /api/v1/repos/{owner}/{repo}/issues/{index}/deadline with due_date first, null to clear it, which refuses an account that cannot write issues where the edit would drop it with no error, then the edit, whose answer carries it"
		giteaComments  = "POST /api/v1/repos/{owner}/{repo}/issues/{index}/comments with body"
		authorKindNone = "AccountKindUnknown: the note's author is a UserBasic, which carries no bot key (lib/api/entities/note.rb, user_basic.rb)"
	)
	none := func(e Entry) Entry {
		e.Departures = nil
		return e
	}
	comment := func(e Entry, ds ...Departure) Entry {
		e.Departures = ds
		return e
	}
	giteaEdit := func(p Product) Entry {
		e := Entry{
			Method: methodEditIssue, Product: p, Variants: one("EditIssue", giteaIssue),
			Rows: []Row{baseWrite(p, giteaIssue), baseWrite(p, giteaDeadline)}, Exercises: giteaEditText + giteaWriteMoved,
			Requests: Requests{Min: 1, Max: 2}, Support: Supported, Departures: issueAnswer(p),
		}
		return e
	}
	giteaAuthor := func(p Product) Departure {
		d := issueGitea[0]
		if p == Forgejo {
			d = issueForgejo[0]
		}
		return d
	}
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
	gitea := func(p Product, method, row, text string) Entry {
		return Entry{
			Method: method, Product: p, Variants: one(method[len("Client."):], row),
			Rows: []Row{baseWrite(p, row)}, Exercises: text + giteaWriteMoved,
			Requests: Requests{Min: 1, Max: 1}, Support: Supported,
		}
	}
	// giteaLockEntry gates the lock on the API document, or on the version
	// where the instance serves none: Gitea from 1.24, Forgejo from 17.
	giteaLockEntry := func(p Product, method, row, verb, rest string) Entry {
		floor := FloorGiteaLock
		if p == Forgejo {
			floor = FloorForgejoLock
		}
		served := ", served from " + floor + " as the document declares or, where the instance serves no document, as the version answers"
		e := gitea(p, method, row, giteaDocumentRead+"then "+verb+giteaLockRoute+served+giteaLockText+rest)
		e.Rows = append(e.Rows, giteaDocument)
		e.Requests, e.Preflights, e.Needs = Requests{Min: 1, Max: 2}, 1, needsLock
		if p == Forgejo {
			e.Departures = []Departure{{Field: verbAbsentBefore17, Kind: CannotSupply, Says: "no issue lock route before Forgejo 17, which its API document settles, or its version where it serves none"}}
		}
		return e
	}
	out := []Entry{
		github(methodEditIssue, githubIssue, "PATCH /repos/{owner}/{repo}/issues/{number} with title and body where the edit sets them; a due date refused before any request, GitHub's issues carrying none"),
		gitlab(methodEditIssue, gitlabIssue, "PUT /api/v4/projects/{id}/issues/{iid} with title, description and due_date where the edit sets them, the due date as its day in UTC, null to clear it"),
		giteaEdit(Gitea), giteaEdit(Forgejo),
		none(github(methodLockIssue, githubLock, "PUT /repos/{owner}/{repo}/issues/{number}/lock with lock_reason off-topic, too heated, resolved or spam where the lock names a reason")),
		none(gitlab(methodLockIssue, gitlabIssue, "PUT /api/v4/projects/{id}/issues/{iid} with discussion_locked=true; a reason refused before any request, GitLab recording none")),
		giteaLockEntry(Gitea, methodLockIssue, giteaLock, "PUT", "; lock_reason in the words of Gitea's default lock reasons where the lock names one"),
		giteaLockEntry(Forgejo, methodLockIssue, giteaLock, "PUT", "; reason in the words of the default lock reasons, which Forgejo requires, so a lock naming none is refused before any request"),
		none(github(methodUnlockIssue, githubUnlock, "DELETE /repos/{owner}/{repo}/issues/{number}/lock")),
		none(gitlab(methodUnlockIssue, gitlabIssue, "PUT /api/v4/projects/{id}/issues/{iid} with discussion_locked=false")),
		giteaLockEntry(Gitea, methodUnlockIssue, giteaUnlock, "DELETE", ""),
		giteaLockEntry(Forgejo, methodUnlockIssue, giteaUnlock, "DELETE", ""),
		comment(github(methodAddComment, githubComment, "POST /repos/{owner}/{repo}/issues/{number}/comments with body")),
		comment(gitlab(methodAddComment, gitlabNote, "POST /api/v4/projects/{id}/issues/{iid}/notes with body"),
			Departure{Field: "WebURL", Kind: CannotSupply, Says: "empty: the note record carries no web address (lib/api/entities/note.rb)"},
			Departure{Field: fieldAuthorKind, Kind: CannotSupply, Says: authorKindNone}),
		comment(gitea(Gitea, methodAddComment, giteaComment, giteaComments), giteaAuthor(Gitea)),
		comment(gitea(Forgejo, methodAddComment, giteaComment, giteaComments), giteaAuthor(Forgejo)),
	}
	return out
}

// The issue writes' methods.
const (
	methodCreateIssue = "Client.CreateIssue"
	methodCloseIssue  = "Client.CloseIssue"
	methodReopenIssue = "Client.ReopenIssue"
	methodEditIssue   = "Client.EditIssue"
	methodLockIssue   = "Client.LockIssue"
	methodUnlockIssue = "Client.UnlockIssue"
	methodAddComment  = "Client.AddComment"
)
