package spec

const (
	methodResolveRef = "Client.ResolveRef"
)

// repoReadsEntries is the repository reads on every product, each served
// anonymously.
func repoReadsEntries() []Entry {
	const (
		githubResolve  = "GET /repos/{owner}/{repo}/commits/{ref}"
		githubCommit   = "GET /repos/{owner}/{repo}/git/commits/{sha}"
		githubRepoID   = "GET /repositories/{id}"
		githubMoved    = "where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read its new home"
		gitlabResolve  = "GET /projects/{id}/repository/commits/{sha}"
		gitlabRepoID   = "GET /projects/{id}"
		gitlabMoved    = "where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home"
		giteaResolve   = "GET /repos/{owner}/{repo}/git/commits/{ref}"
		giteaRepo      = "GET /repos/{owner}/{repo}"
		giteaMoved     = "where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home"
		staleNote      = ", which the stale refusal carries"
		answerMismatch = "; an answer naming no full commit id, for the commit or a parent, or another commit than a full id asked for, is refused answer_mismatch"
	)
	entry := func(method string, p Product, start string, rows []Row, text string, requests Requests) Entry {
		return Entry{
			Method: method, Product: p, Variants: one(method[len("Client."):], start), Rows: rows,
			Exercises: text, Requests: requests, Support: Supported,
		}
	}
	gitea := func(p Product) Entry {
		return entry(methodResolveRef, p, giteaResolve,
			[]Row{anonRead(p, giteaResolve, "stat", "verification", "files"), anonRead(p, giteaRepo)},
			"GET /api/v1/repos/{owner}/{repo}/git/commits/{ref} with stat, verification and files false, the ref sent as one argument; "+giteaMoved+staleNote+answerMismatch,
			Requests{Min: 1, Max: 3})
	}
	return []Entry{
		entry(methodResolveRef, GitHub, githubResolve,
			[]Row{anonRead(GitHub, githubResolve), anonRead(GitHub, githubCommit), anonRead(GitHub, githubRepoID), githubVersionsAnon},
			"GET /repos/{owner}/{repo}/commits/{ref} with the application/vnd.github.sha media type, which answers the commit's id alone, an answer over 128 bytes refused response_too_large, the ref sent as one argument, the 422 it answers a ref naming no commit read as not found; then GET /repos/{owner}/{repo}/git/commits/{sha}, the commit with no diff, which must answer that id; "+githubMoved+staleNote+answerMismatch+"; "+githubVersionsNote+"; a move met on the second read costs both reads, the hop and the new home's",
			Requests{Min: 1, Max: 5}),
		entry(methodResolveRef, GitLab, gitlabResolve,
			[]Row{anonRead(GitLab, gitlabResolve, "stats"), anonRead(GitLab, gitlabRepoID)},
			"GET /api/v4/projects/{id}/repository/commits/{ref} with stats=false, the ref sent as one argument with its / encoded; "+gitlabMoved+staleNote+answerMismatch,
			Requests{Min: 1, Max: 3}),
		gitea(Gitea),
		gitea(Forgejo),
	}
}
