package spec

import "slices"

// The label operations' rows: GitHub's labels document and REST label
// routes, and every other product's REST label routes.

// The label operations' methods.
const (
	methodListLabels   = "Client.ListLabels"
	methodAddLabels    = "Client.AddLabels"
	methodRemoveLabels = "Client.RemoveLabels"
	methodCreateLabel  = "Client.CreateLabel"
	methodEditLabel    = "Client.EditLabel"
	methodDeleteLabel  = "Client.DeleteLabel"
	labelName          = "label name"
)

// labelOnly is the departure of each label field only other forges send,
// by the products that send it, on the label rows of product p, prefixed
// with prefix; counted reports a read that carries GitLab's counts.
func labelOnly(p Product, prefix string, counted bool) []Departure {
	var out []Departure
	add := func(field, says string) {
		out = append(out, Departure{Field: prefix + field, Kind: CannotSupply, Says: says})
	}
	if p != GitLab {
		add("TextColor", "empty: only GitLab renders a label's name in a colour of its own")
	}
	if p != GitHub {
		add("IsDefault", "false: only GitHub gives a new repository default labels")
	}
	if p != Gitea && p != Forgejo {
		add("Exclusive", "false: only Gitea and Forgejo have scoped labels")
	}
	if p == GitHub {
		add("Archived", "false: GitHub archives no label")
	}
	if p != GitLab || !counted {
		for _, f := range []string{"OpenIssues", "ClosedIssues", "OpenPullRequests"} {
			add(f, "CountUnknown: only GitLab's label list counts the items carrying a label, under with_counts")
		}
	}
	if p != GitHub || prefix == "" {
		add("CreatedAt", "zero: only GitHub's GraphQL Label carries a label's times, which the labels document reads")
		add("UpdatedAt", "zero: only GitHub's GraphQL Label carries a label's times, which the labels document reads")
	}
	return out
}

// labelsEntries is the label operations on every product.
func labelsEntries() []Entry {
	const (
		githubDoc      = "RepoLabels"
		githubLabels   = "GET /repos/{owner}/{repo}/labels"
		githubItem     = "POST /repos/{owner}/{repo}/issues/{number}/labels"
		githubRemove   = "DELETE /repos/{owner}/{repo}/issues/{number}/labels/{name}"
		githubIssue    = "GET /repos/{owner}/{repo}/issues/{number}"
		githubCreate   = "POST /repos/{owner}/{repo}/labels"
		githubLabel    = "/repos/{owner}/{repo}/labels/{name}"
		githubRepoID   = "GET /repositories/{id}"
		gitlabLabels   = "GET /projects/{id}/labels"
		gitlabIssue    = "PUT /projects/{id}/issues/{iid}"
		gitlabMR       = "PUT /projects/{id}/merge_requests/{iid}"
		gitlabCreate   = "POST /projects/{id}/labels"
		gitlabLabel    = "/projects/{id}/labels/{name}"
		gitlabRepoID   = "GET /projects/{id}"
		giteaLabels    = "GET /repos/{owner}/{repo}/labels"
		giteaOrg       = "GET /orgs/{org}/labels"
		giteaItem      = "/repos/{owner}/{repo}/issues/{index}/labels"
		giteaCreate    = "POST /repos/{owner}/{repo}/labels"
		giteaLabel     = "/repos/{owner}/{repo}/labels/{id}"
		giteaRepo      = "GET /repos/{owner}/{repo}"
		giteaSettings  = "GET /settings/api"
		giteaSetupNote = "GET /api/v1/settings/api first where the client read no max_response_items within the last minute"
		giteaMovedRead = "where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once"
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
			entry(methodListLabels, p, giteaLabels, []Row{baseRead(p, giteaLabels, "page", "limit"), baseRead(p, giteaSettings), baseRead(p, giteaRepo)},
				"GET /api/v1/repos/{owner}/{repo}/labels; "+giteaSetupNote+"; "+giteaMovedRead+" to read its new home; X-Total-Count states the page's Total",
				Requests{Min: 1, Max: 3, Paged: true}, labelOnly(p, "Items[].", false)),
			entry(methodAddLabels, p, giteaLabels, []Row{
				baseRead(p, giteaLabels, "page", "limit"), baseRead(p, giteaOrg, "page", "limit"), baseWrite(p, "POST "+giteaItem),
				baseRead(p, giteaSettings), baseRead(p, giteaRepo),
			},
				"GET /api/v1/repos/{owner}/{repo}/labels, its first page at the instance's max_response_items, and for a name it lacks the same page of GET /api/v1/orgs/{org}/labels, each name resolved to the id the write takes, a name neither holds refused validation, or label_page_truncated where a page came back full; then POST /api/v1/repos/{owner}/{repo}/issues/{index}/labels with the ids, the issue route a pull request shares, where an exclusive label removes the item's other label of its scope; "+giteaSetupNote+"; "+giteaMovedRead+", refused repo_ref_stale with its new home and nothing written",
				Requests{Min: 0, Max: 5}, nil),
			entry(methodRemoveLabels, p, "GET "+giteaItem, []Row{baseRead(p, "GET "+giteaItem), baseWrite(p, "DELETE "+giteaItem+"/{id}"), baseRead(p, giteaRepo)},
				"GET /api/v1/repos/{owner}/{repo}/issues/{index}/labels, every label the item carries, an organization's included, then DELETE /api/v1/repos/{owner}/{repo}/issues/{index}/labels/{id} for each name it carries, by every carried label's id on Gitea and by the name on Forgejo, a 404 or 422 for a label or item gone since the read read as a name not carried; "+giteaMovedRead+", refused repo_ref_stale with its new home and nothing removed",
				Requests{Min: 0, Max: 2, PerNameCeiling: 2, Named: labelName}, nil),
			entry(methodCreateLabel, p, giteaCreate, []Row{baseWrite(p, giteaCreate)},
				"POST /api/v1/repos/{owner}/{repo}/labels with name, color, description, exclusive and is_archived"+giteaWriteMoved,
				Requests{Min: 1, Max: 1}, labelOnly(p, "", false)),
			entry(methodEditLabel, p, giteaLabels, []Row{baseRead(p, giteaLabels, "page", "limit"), baseWrite(p, "PATCH "+giteaLabel), baseRead(p, giteaSettings), baseRead(p, giteaRepo)},
				"GET /api/v1/repos/{owner}/{repo}/labels, its first page at the instance's max_response_items, for the id of the repository's label of the name, then PATCH /api/v1/repos/{owner}/{repo}/labels/{id} with the fields the edit sets; a name the page lacks refused validation, or label_page_truncated where it came back full; "+giteaSetupNote+"; "+giteaMovedRead+", refused repo_ref_stale with its new home and nothing written",
				Requests{Min: 1, Max: 4}, labelOnly(p, "", false)),
			entry(methodDeleteLabel, p, giteaLabels, []Row{baseRead(p, giteaLabels, "page", "limit"), baseWrite(p, "DELETE "+giteaLabel), baseRead(p, giteaSettings), baseRead(p, giteaRepo)},
				"GET /api/v1/repos/{owner}/{repo}/labels, its first page at the instance's max_response_items, for the id of the repository's label of the name, then DELETE /api/v1/repos/{owner}/{repo}/labels/{id}; a name the page lacks refused validation, or label_page_truncated where it came back full; "+giteaSetupNote+"; "+giteaMovedRead+", refused repo_ref_stale with its new home and nothing deleted",
				Requests{Min: 1, Max: 4}, nil),
		}
	}
	return slices.Concat([]Entry{
		entry(methodListLabels, GitHub, githubDoc, []Row{githubDocRow, baseRead(GitHub, githubRepoID)},
			"the RepoLabels document, repository(owner, name).labels with each label's isDefault, createdAt and updatedAt, which the REST label record lacks, and its totalCount; "+resumesUnderAnyBound+"; where the answer names the repository under another nameWithOwner, a rename the document resolved, GET /repositories/{id} once reads its new home",
			Requests{Min: 0, Max: 2, Paged: true}, labelOnly(GitHub, "Items[].", false)),
		entry(methodAddLabels, GitHub, githubLabels, []Row{baseRead(GitHub, githubLabels, "page", "per_page"), baseWrite(GitHub, githubItem), baseRead(GitHub, githubRepoID), githubVersions},
			"GET /repos/{owner}/{repo}/labels, its first page of 100, since the item route creates a label for a name the repository lacks, a name the page lacks refused validation, or label_page_truncated where it came back full; then POST /repos/{owner}/{repo}/issues/{number}/labels with the names, the issue route a pull request shares; where the repository moved, the read's redirect, followed, then GET /repositories/{id} once, refused repo_ref_stale with its new home and nothing written; "+githubVersionsNote,
			Requests{Min: 0, Max: 4}, nil),
		entry(methodRemoveLabels, GitHub, githubRemove, []Row{baseWrite(GitHub, githubRemove), baseRead(GitHub, githubIssue), githubVersions},
			"DELETE /repos/{owner}/{repo}/issues/{number}/labels/{name} for each name, the issue route a pull request shares; its 404 answers a label the item lacks and a missing item alike, so the first one is followed by GET /repos/{owner}/{repo}/issues/{number}, which finding the item makes that removal and every later 404 a name not carried"+githubWriteMoved+githubVersionsNote,
			Requests{Min: 0, Max: 2, PerName: 1, Named: labelName}, nil),
		entry(methodCreateLabel, GitHub, githubCreate, []Row{baseWrite(GitHub, githubCreate), githubVersions},
			"POST /repos/{owner}/{repo}/labels with name, color as six hex digits without its # and description"+githubWriteMoved+githubVersionsNote,
			Requests{Min: 1, Max: 2}, labelOnly(GitHub, "", false)),
		entry(methodEditLabel, GitHub, "PATCH "+githubLabel, []Row{baseWrite(GitHub, "PATCH "+githubLabel), githubVersions},
			"PATCH /repos/{owner}/{repo}/labels/{name} with new_name, color and description where the edit sets them"+githubWriteMoved+githubVersionsNote,
			Requests{Min: 1, Max: 2}, labelOnly(GitHub, "", false)),
		entry(methodDeleteLabel, GitHub, "DELETE "+githubLabel, []Row{baseWrite(GitHub, "DELETE "+githubLabel), githubVersions},
			"DELETE /repos/{owner}/{repo}/labels/{name}"+githubWriteMoved+githubVersionsNote,
			Requests{Min: 1, Max: 2}, nil),
		entry(methodListLabels, GitLab, gitlabLabels, []Row{baseRead(GitLab, gitlabLabels, "page", "per_page", "with_counts"), baseRead(GitLab, gitlabRepoID)},
			"GET /api/v4/projects/{id}/labels with with_counts=true, the project's labels and its groups'; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home; X-Total states the page's Total",
			Requests{Min: 1, Max: 2, Paged: true}, labelOnly(GitLab, "Items[].", true)),
		entry(methodAddLabels, GitLab, gitlabLabels, []Row{baseRead(GitLab, gitlabLabels, "page", "per_page"), baseWrite(GitLab, gitlabIssue), baseWrite(GitLab, gitlabMR), baseRead(GitLab, gitlabRepoID)},
			"GET /api/v4/projects/{id}/labels, its first page of 100, since add_labels creates a project label for a name the project lacks, a name the page lacks refused validation, or label_page_truncated where it names a page after it; then PUT /api/v4/projects/{id}/issues/{iid} or /api/v4/projects/{id}/merge_requests/{iid} with add_labels; where the project moved, the read's 301, followed, then GET /api/v4/projects/{id} once, refused repo_ref_stale with its new home and nothing written",
			Requests{Min: 0, Max: 3}, nil),
		entry(methodRemoveLabels, GitLab, gitlabIssue, []Row{baseWrite(GitLab, gitlabIssue), baseWrite(GitLab, gitlabMR)},
			"PUT /api/v4/projects/{id}/issues/{iid} or /api/v4/projects/{id}/merge_requests/{iid} with remove_labels, which ignores a name the item does not carry"+gitlabWriteMoved,
			Requests{Min: 0, Max: 1}, nil),
		entry(methodCreateLabel, GitLab, gitlabCreate, []Row{baseWrite(GitLab, gitlabCreate)},
			"POST /api/v4/projects/{id}/labels with name, color, description and archived"+gitlabWriteMoved,
			Requests{Min: 1, Max: 1}, labelOnly(GitLab, "", false)),
		entry(methodEditLabel, GitLab, "PUT "+gitlabLabel, []Row{baseWrite(GitLab, "PUT "+gitlabLabel)},
			"PUT /api/v4/projects/{id}/labels/{name} with new_name, color, description and archived where the edit sets them"+gitlabWriteMoved,
			Requests{Min: 1, Max: 1}, labelOnly(GitLab, "", false)),
		entry(methodDeleteLabel, GitLab, "DELETE "+gitlabLabel, []Row{baseWrite(GitLab, "DELETE "+gitlabLabel)},
			"DELETE /api/v4/projects/{id}/labels/{name}"+gitlabWriteMoved,
			Requests{Min: 1, Max: 1}, nil),
	}, gitea(Gitea), gitea(Forgejo))
}
