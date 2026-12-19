package spec

import "slices"

const (
	methodResolveRef = "Client.ResolveRef"
	methodReadFile   = "Client.ReadFile"
	methodListDir    = "Client.ListDir"
)

func repoReadsEntries() []Entry {
	const (
		githubResolve  = "GET /repos/{owner}/{repo}/commits/{ref}"
		githubCommit   = "GET /repos/{owner}/{repo}/git/commits/{sha}"
		githubTree     = "GET /repos/{owner}/{repo}/git/trees/{sha}"
		githubBlob     = "GET /repos/{owner}/{repo}/git/blobs/{sha}"
		githubWalk     = "GET /repos/{owner}/{repo}/commits/{ref} with the application/vnd.github.sha media type and GET /repos/{owner}/{repo}/git/commits/{sha} resolve the ref as ResolveRef does; then GET /repos/{owner}/{repo}/git/trees/{sha} without recursion for each path component, from the commit's root tree, every component but the last a directory; a component a tree answered truncated lacks refused list_incomplete; a commit naming no root tree of its own id width, or a tree answer missing its entry list or cut flag, naming another tree, or holding an entry no read may hand out, refused answer_mismatch"
		githubFresh    = "each count is of fresh answers, since an authorized read GitHub answers not modified bills none"
		pathComponent  = "path component"
		walkPage       = "tree listing page the walk reads"
		githubRepoID   = "GET /repositories/{id}"
		githubMoved    = "where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read its new home"
		gitlabResolve  = "GET /projects/{id}/repository/commits/{sha}"
		gitlabRepoID   = "GET /projects/{id}"
		gitlabTree     = "GET /projects/{id}/repository/tree"
		gitlabBlob     = "GET /projects/{id}/repository/blobs/{sha}/raw"
		gitlabWalk     = "GET /api/v4/projects/{id}/repository/commits/{ref} with stats=false resolves the ref as ResolveRef does; then GET /api/v4/projects/{id}/repository/tree with ref the resolved id, pagination=keyset, per_page=100 and path the listed directory's (none for the root) for each path component, from the root, every component but the last a directory, each listing read in keyset pages by the page_token its next link names, at most the list page budget's per listing; a component its listing lacks is not found, one the budget ended the listing before refused list_incomplete; a listing answering no entry list, a row whose path is not the listed directory's joined with its name, a next link naming no page token after the page's own, or a tree entry no read may hand out, refused answer_mismatch"
		gitlabMoved    = "where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home"
		giteaResolve   = "GET /repos/{owner}/{repo}/git/commits/{ref}"
		giteaRepo      = "GET /repos/{owner}/{repo}"
		giteaMoved     = "where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home"
		giteaTree      = "GET /repos/{owner}/{repo}/git/trees/{sha}"
		giteaRaw       = "GET /repos/{owner}/{repo}/raw/{filepath}"
		giteaSettings  = "GET /settings/api"
		giteaRefused   = "; a read the new path refuses after the hop refused repo_ref_stale naming no new home, 1 more"
		giteaWalk      = "GET /api/v1/repos/{owner}/{repo}/git/commits/{ref} with stat, verification and files false resolves the ref as ResolveRef does; then GET /api/v1/repos/{owner}/{repo}/git/trees/{sha} with page and per_page the instance's default_git_trees_per_page for each path component, from the commit's own id, which both products read as its root tree, every component but the last a directory, each tree read in pages until its total_count is covered, at most the list page budget's per tree; GET /api/v1/settings/api before the first tree page where the client holds no default_git_trees_per_page, which Open's walk reads and a pinned connection does not, 1 more; a component its tree lacks is not found, one the budget ended the reading before refused list_incomplete; a tree page stating an entry count below zero refused validation; one missing its entry count or stating another than the tree's earlier pages, naming another tree or page, holding other than the entries its page size and count leave it, or holding a tree entry no read may hand out, refused answer_mismatch"
		staleNote      = ", which the stale refusal carries"
		answerMismatch = "; an answer naming no full commit id, for the commit or a parent, or another commit than a full id asked for, is refused answer_mismatch"
	)
	entry := func(method string, p Product, start string, rows []Row, text string, requests Requests) Entry {
		return Entry{
			Method: method, Product: p, Variants: one(method[len("Client."):], start), Rows: rows,
			Exercises: text, Requests: requests, Support: Supported,
		}
	}
	gitea := func(p Product) []Entry {
		walkRows := []Row{anonRead(p, giteaResolve, "stat", "verification", "files"), anonRead(p, giteaTree, "page", "per_page"), anonRead(p, giteaSettings), anonRead(p, giteaRepo)}
		return []Entry{
			entry(methodReadFile, p, giteaResolve, append(slices.Clone(walkRows), anonRead(p, giteaRaw, "ref")),
				giteaWalk+"; then GET /api/v1/repos/{owner}/{repo}/raw/{filepath} with ref the resolved id for a regular file alone, each path component escaped once, its bytes as stored, an answer over the cap refused response_too_large and bytes that are not the blob its tree named refused answer_mismatch; a path of n components costs n + 2 requests, each further page of a tree 1 more; "+giteaMoved+staleNote+", 2 more"+giteaRefused+"; a SHA-1 repository, in a process under Go's FIPS 140-only mode, refused unsupported with no code after the ref's first read",
				Requests{Min: 1, Max: 4, PerName: 1, Named: walkPage}),
			entry(methodListDir, p, giteaResolve, walkRows,
				giteaWalk+"; then the directory's own tree, a page of the smaller of the page bound and default_git_trees_per_page entries, the next while total_count is not covered, which states the page's Total; a page at or past the list page budget that names a next page marked pagination_cap; the first page of a path of n components costs n + 2 requests, a later page reads the tree the first pinned alone, 1 request, each further page of a walked tree 1 more, and a zero page budget sends none; a continuation recording another page bound refused cursor_invalid before any request, one whose page size the connection's tree page size no longer gives refused cursor_invalid under a page budget above zero, once that size is known from the settings the client holds or reads; "+giteaMoved+staleNote+", 2 more"+giteaRefused,
				Requests{Min: 0, Max: 4, PerNameCeiling: 1, Named: walkPage}),
			entry(methodResolveRef, p, giteaResolve,
				[]Row{anonRead(p, giteaResolve, "stat", "verification", "files"), anonRead(p, giteaRepo)},
				"GET /api/v1/repos/{owner}/{repo}/git/commits/{ref} with stat, verification and files false, the ref sent as one argument; "+giteaMoved+staleNote+giteaRefused+answerMismatch,
				Requests{Min: 1, Max: 3}),
		}
	}
	githubWalkRows := []Row{anonRead(GitHub, githubResolve), anonRead(GitHub, githubCommit), anonRead(GitHub, githubTree), anonRead(GitHub, githubRepoID), githubVersionsAnon}
	gitlabWalkRows := []Row{anonRead(GitLab, gitlabResolve, "stats"), anonRead(GitLab, gitlabTree, "ref", "pagination", "per_page", "path", "page_token"), anonRead(GitLab, gitlabRepoID)}
	gitlabDir := entry(methodListDir, GitLab, gitlabResolve, gitlabWalkRows,
		gitlabWalk+"; then the directory's own listing, a page of the page bound up to 100 entries, the next by the page_token its next link names; the continuation counts no pages, so a positive page budget marks no page pagination_cap; the first page of a path of n components costs n + 2 requests, a later page reads the pinned commit's listing alone, 1 request, each further page of a walked listing 1 more, and a zero page budget sends none; a page token too long for a continuation refused answer_mismatch; "+gitlabMoved+staleNote+", 2 more",
		Requests{Min: 0, Max: 4, PerNameCeiling: 1, Named: walkPage})
	gitlabDir.Departures = []Departure{
		{Field: "Items[].Size", Kind: CannotSupply, Says: "CountUnknown: the tree route answers no entry's size"},
		{Field: fieldTotal, Kind: CannotSupply, Says: "nil: the keyset tree listing states no count"},
	}
	githubDir := entry(methodListDir, GitHub, githubResolve, githubWalkRows,
		githubWalk+"; then the directory's own tree, cut into pages of the page bound; a tree answered truncated marks its last page partial_result_window; the continuation counts no pages, so a positive page budget marks no page pagination_cap; the first page of a path of n components costs n + 3 requests, a later page reads the tree the first pinned alone, 1 request, and a zero page budget sends none; "+githubFresh+"; "+githubMoved+staleNote+", 2 more; "+githubVersionsNote+", 1 more",
		Requests{Min: 0, Max: 6, PerNameCeiling: 1, Named: pathComponent})
	githubDir.Departures = []Departure{{Field: fieldTotal, Kind: CannotSupply, Says: "nil: the tree route states no entry count"}}
	return slices.Concat([]Entry{
		entry(methodReadFile, GitHub, githubResolve, append(slices.Clone(githubWalkRows), anonRead(GitHub, githubBlob)),
			githubWalk+"; then GET /repos/{owner}/{repo}/git/blobs/{sha} with the application/vnd.github.raw+json media type for a regular file alone, its bytes as stored, an answer over the cap refused response_too_large and bytes that are not the blob its tree named refused answer_mismatch; a path of n components costs n + 3 requests; "+githubFresh+"; "+githubMoved+staleNote+", 2 more; "+githubVersionsNote+", 1 more; a SHA-1 repository, in a process under Go's FIPS 140-only mode, refused unsupported with no code after the ref's first read",
			Requests{Min: 1, Max: 6, PerNameCeiling: 1, Named: pathComponent}),
		githubDir,
		entry(methodResolveRef, GitHub, githubResolve,
			[]Row{anonRead(GitHub, githubResolve), anonRead(GitHub, githubCommit), anonRead(GitHub, githubRepoID), githubVersionsAnon},
			"GET /repos/{owner}/{repo}/commits/{ref} with the application/vnd.github.sha media type, which answers the commit's id alone, an answer over 128 bytes refused response_too_large, the ref sent as one argument, the 422 it answers a ref naming no commit read as not found; then GET /repos/{owner}/{repo}/git/commits/{sha}, the commit with no diff, which must answer that id; "+githubMoved+staleNote+answerMismatch+"; "+githubVersionsNote+"; a move met on the second read costs both reads, the hop and the new home's",
			Requests{Min: 1, Max: 5}),
		entry(methodReadFile, GitLab, gitlabResolve, append(slices.Clone(gitlabWalkRows), anonRead(GitLab, gitlabBlob)),
			gitlabWalk+"; then GET /api/v4/projects/{id}/repository/blobs/{sha}/raw for a regular file alone, its bytes as stored, an answer over the cap refused response_too_large and bytes that are not the blob its tree named refused answer_mismatch; a path of n components costs n + 2 requests, each further page of a listing 1 more; "+gitlabMoved+staleNote+", 2 more; a SHA-1 repository, in a process under Go's FIPS 140-only mode, refused unsupported with no code after the ref's first read",
			Requests{Min: 1, Max: 4, PerName: 1, Named: walkPage}),
		gitlabDir,
		entry(methodResolveRef, GitLab, gitlabResolve,
			[]Row{anonRead(GitLab, gitlabResolve, "stats"), anonRead(GitLab, gitlabRepoID)},
			"GET /api/v4/projects/{id}/repository/commits/{ref} with stats=false, the ref sent as one argument with its / encoded; "+gitlabMoved+staleNote+answerMismatch,
			Requests{Min: 1, Max: 3}),
	}, gitea(Gitea), gitea(Forgejo))
}
