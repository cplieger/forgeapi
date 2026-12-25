package spec

import "slices"

// The repository writes' methods.
const (
	methodEditRepo      = "Client.EditRepo"
	methodArchiveRepo   = "Client.ArchiveRepo"
	methodUnarchiveRepo = "Client.UnarchiveRepo"
)

// gitlabProjectSpelling is the departure of a GitLab project's reference,
// which carries its namespace path.
var gitlabProjectSpelling = Departure{Field: fieldRef, Kind: DiffersInSpelling, Says: "namespace path selector"}

// repoAnswer is the departures of the repository product p's write answers,
// on ArchiveRepo where archive is set, whose archived answer reads no push.
func repoAnswer(p Product, archive bool) []Departure {
	out := repoFields(p, "", false)
	switch p {
	case GitLab:
		out = append(out, gitlabProjectSpelling, Departure{Field: "Affordances.Support(CapHasIssues).Evidence", Kind: CannotSupply, Says: "no source on the row"})
		if !archive {
			out = append(out, Departure{
				Field: "Affordances.Support(CapCanPush)", Kind: CannotSupply,
				Says: "SupportUnknown: the write answers the Project entity, which carries no project or group access (lib/api/entities/project_with_access.rb:5-6 adds them on the read)",
			})
		}
	case Gitea:
		out = append(out, Departure{Field: "Owner.Kind, before 28", Kind: CannotSupply, Says: "OwnerUnknown before 28, whose repository record states no owner type, where ReadRepo reads the owner; from 28 the record's"})
	case Forgejo:
		out = append(out, Departure{Field: "Owner.Kind", Kind: CannotSupply, Says: "OwnerUnknown: the repository record states no owner type, where ReadRepo reads the owner"})
	case GitHub:
	}
	return out
}

// reposWriteEntries is the repository edit, archive and unarchive on every
// product.
func reposWriteEntries() []Entry {
	const (
		githubRepo     = "GET /repos/{owner}/{repo}"
		githubEdit     = "PATCH /repos/{owner}/{repo}"
		githubTopics   = "PUT /repos/{owner}/{repo}/topics"
		gitlabEdit     = "PUT /projects/{id}"
		gitlabArchive  = "POST /projects/{id}/archive"
		gitlabRestore  = "POST /projects/{id}/unarchive"
		giteaRepo      = "GET /repos/{owner}/{repo}"
		giteaEdit      = "PATCH /repos/{owner}/{repo}"
		giteaTopics    = "PUT /repos/{owner}/{repo}/topics"
		githubArchived = "; an archived repository refuses every change but its unarchive 403, refused repo_archived"
	)
	entry := func(method string, p Product, start string, rows []Row, text string, requests Requests) Entry {
		return Entry{
			Method: method, Product: p, Variants: one(method[len("Client."):], start), Rows: rows,
			Exercises: text, Requests: requests, Support: Supported, Departures: repoAnswer(p, method == methodArchiveRepo),
		}
	}
	withDropped := func(row Row, dropped ...string) Row {
		row.Dropped = dropped
		return row
	}
	githubRecord := withDropped(baseWrite(GitHub, githubEdit), "temp_clone_token")
	gitlabRecord := func(name string) Row { return withDropped(baseWrite(GitLab, name), "runners_token") }
	gitea := func(p Product) []Entry {
		return []Entry{
			entry(methodEditRepo, p, giteaEdit, []Row{baseWrite(p, giteaTopics), baseWrite(p, giteaEdit), preflight(p, giteaRepo)},
				"for topics, PUT /api/v1/repos/{owner}/{repo}/topics with topics first, which the instance lowercases and trims, more than 25 answering 422 (routers/api/v1/repo/topic.go); then PATCH /api/v1/repos/{owner}/{repo} with description, private and default_branch where the edit sets them, private false for public, internal refused before any request, being the owner's visibility; a fork's private follows its parent's and a default branch the repository lacks is left as it is, both with no error (routers/api/v1/repo/repo.go updateBasicProperties), the answer carrying what the instance holds; an edit of the topics alone reads GET /api/v1/repos/{owner}/{repo} after; an archived repository takes the edit"+giteaWriteMoved,
				Requests{Min: 1, Max: 2}),
			entry(methodArchiveRepo, p, giteaEdit, []Row{baseWrite(p, giteaEdit)},
				"PATCH /api/v1/repos/{owner}/{repo} with archived=true; a mirror answers 422 (routers/api/v1/repo/repo.go updateRepoArchivedState)"+giteaWriteMoved,
				Requests{Min: 1, Max: 1}),
			entry(methodUnarchiveRepo, p, giteaEdit, []Row{baseWrite(p, giteaEdit)},
				"PATCH /api/v1/repos/{owner}/{repo} with archived=false; a mirror answers 422 (routers/api/v1/repo/repo.go updateRepoArchivedState)"+giteaWriteMoved,
				Requests{Min: 1, Max: 1}),
		}
	}
	out := slices.Concat([]Entry{
		entry(methodEditRepo, GitHub, githubEdit, []Row{baseWrite(GitHub, githubTopics), githubRecord, withDropped(preflight(GitHub, githubRepo), "temp_clone_token"), githubVersions},
			"for topics, PUT /repos/{owner}/{repo}/topics with names first, which GitHub saves lowercase; then PATCH /repos/{owner}/{repo} with description, visibility and default_branch where the edit sets them, github.com's description listing public and private alone, so internal answers the forge's refusal where the instance has none; an edit of the topics alone reads GET /repos/{owner}/{repo} after"+githubArchived+githubWriteMoved+githubVersionsNote,
			Requests{Min: 1, Max: 3}),
		entry(methodArchiveRepo, GitHub, githubEdit, []Row{githubRecord, githubVersions},
			"PATCH /repos/{owner}/{repo} with archived=true"+githubWriteMoved+githubVersionsNote,
			Requests{Min: 1, Max: 2}),
		entry(methodUnarchiveRepo, GitHub, githubEdit, []Row{githubRecord, githubVersions},
			"PATCH /repos/{owner}/{repo} with archived=false"+githubWriteMoved+githubVersionsNote,
			Requests{Min: 1, Max: 2}),
		entry(methodEditRepo, GitLab, gitlabEdit, []Row{gitlabRecord(gitlabEdit)},
			"PUT /api/v4/projects/{id} with description, visibility, topics and default_branch where the edit sets them (lib/api/projects.rb:780, lib/api/helpers/projects_helpers.rb:71, topics replacing the project's); an archived project takes the edit but a visibility change, which answers 403 (config/authz/permission_groups/internal/project/archived.yml:41)"+gitlabWriteMoved,
			Requests{Min: 1, Max: 1}),
		entry(methodArchiveRepo, GitLab, gitlabArchive, []Row{gitlabRecord(gitlabArchive)},
			"POST /api/v4/projects/{id}/archive, which needs the Owner role; an archived project answers 400 (app/services/projects/archive_service.rb:11, lib/api/projects.rb:839)"+gitlabWriteMoved,
			Requests{Min: 1, Max: 1}),
		entry(methodUnarchiveRepo, GitLab, gitlabRestore, []Row{gitlabRecord(gitlabRestore)},
			"POST /api/v4/projects/{id}/unarchive, which needs the Owner role and leaves a project that is not archived as it is (lib/api/projects.rb:843-845)"+gitlabWriteMoved,
			Requests{Min: 1, Max: 1}),
	}, gitea(Gitea), gitea(Forgejo))
	for i := range out {
		if e := &out[i]; e.Method == methodEditRepo && e.Product != GitLab {
			e.Preflights = 1
		}
	}
	return out
}
