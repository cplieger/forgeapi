package spec

import "slices"

// The release and tag operations' rows: every product's REST release and
// tag routes, every read served anonymously.

// The release and tag operations' methods.
const (
	methodListReleases  = "Client.ListReleases"
	methodLatestRelease = "Client.LatestRelease"
	methodReleaseByTag  = "Client.ReleaseByTag"
	methodCreateRelease = "Client.CreateRelease"
	methodListTags      = "Client.ListTags"
	methodEditRelease   = "Client.EditRelease"
	methodDeleteRelease = "Client.DeleteRelease"
	methodCreateTag     = "Client.CreateTag"
	methodDeleteTag     = "Client.DeleteTag"
	methodAddAsset      = "Client.AddReleaseAsset"
	methodDeleteAsset   = "Client.DeleteReleaseAsset"
	// githubReleasePageMax is the most releases one GitHub page asks for,
	// whatever the page bound: a release carries its assets inline, and a
	// busy page of 50 passes the decoder's element bound.
	githubReleasePageMax = 25
	// githubDraft is how a GitHub release write finds a draft, which the
	// by-tag read does not serve.
	githubDraft = "where that read answers 404, as it does for a draft, GET /repos/{owner}/{repo}/releases at 25 a page up to the list page budget for the one release of the tag, refused list_incomplete where the budget ends the list before any release of the tag and request_invalid where two drafts the lookup read carry the tag, nothing written"
	// githubDraftPreflights is a GitHub release write's preflight
	// allowance: the by-tag read and either the moved repository's read or
	// a draft's lookup at the default list page budget.
	githubDraftPreflights = 1 + 3
)

// githubDraftPrice is a GitHub release write's requests, each page of a
// draft's lookup one more.
var githubDraftPrice = Requests{Min: 2, Max: 4, PerNameCeiling: 1, Named: "release list page a draft's lookup reads"}

// githubDraftList is the release list row a GitHub release write reads a
// draft's record from.
func githubDraftList() Row {
	row := preflight(GitHub, "GET /repos/{owner}/{repo}/releases")
	row.Query, row.PageMax = []string{queryPage, queryPerPage}, githubReleasePageMax
	return row
}

// anonRead is a read row of product p served on an anonymous connection
// too.
func anonRead(p Product, name string, query ...string) Row {
	row := baseRead(p, name, query...)
	row.Credential = CredentialOptional
	return row
}

// preflight is a read row of product p a write sends before it, which a
// read-only client never sends.
func preflight(p Product, name string) Row {
	row := baseRead(p, name)
	row.Exchange = ExchangePreflight
	return row
}

// githubVersionsAnon is [githubVersions] on an entry an anonymous
// connection may send.
var githubVersionsAnon = func() Row {
	row := githubVersions
	row.Credential = CredentialOptional
	return row
}()

// releaseFields is the departure of each release field product p does not
// send, or sends its own way, prefixed with prefix.
func releaseFields(p Product, prefix string) []Departure {
	var out []Departure
	add := func(field string, kind Kind, says string) {
		out = append(out, Departure{Field: prefix + field, Kind: kind, Says: says})
	}
	none := func(field, says string) { add(field, CannotSupply, says) }
	if p != GitHub {
		none("UpdatedAt", "zero: only GitHub's release record carries updated_at")
		none("Immutable", "false: only GitHub makes a release immutable")
		none("Assets[].ContentType", "empty: only GitHub's asset record carries content_type")
		none("Assets[].Digest", "empty: only GitHub's asset record carries digest")
		none("Assets[].UpdatedAt", "zero: only GitHub's asset record carries updated_at")
	}
	if p != GitLab {
		none("Kind", "ReleaseKindUnknown: only GitLab dates a release apart from its creation (app/models/release.rb:141-147)")
		none("Assets[].LinkType", "AssetLinkUnknown: only GitLab's release assets are typed links")
	}
	if p != Forgejo {
		none("HideArchiveLinks", "false: only Forgejo hides a release's source archives")
		none("ZipDownloads", "CountUnknown: only Forgejo counts a release's archive downloads (archive_download_count)")
		none("TarDownloads", "CountUnknown: only Forgejo counts a release's archive downloads (archive_download_count)")
		none("Assets[].External", "false: only Forgejo's assets link to bytes another server holds (type external)")
	}
	switch p {
	case GitLab:
		none("AuthorKind", "AccountKindUnknown: the author is a UserBasic, which carries no bot key (lib/api/entities/release.rb:11)")
		none("Draft", "false: GitLab has no draft release (lib/api/entities/basic_release_details.rb)")
		none("Prerelease", "false: GitLab has no prerelease (lib/api/entities/basic_release_details.rb)")
		none("Assets[].Size", "zero: a release link carries no size (lib/api/entities/releases/link.rb)")
		none("Assets[].Downloads", "CountUnknown: a release link counts no download (lib/api/entities/releases/link.rb)")
		none("Assets[].CreatedAt", "zero: a release link carries no time (lib/api/entities/releases/link.rb)")
		add("Target", DiffersInShape, "commit.id, the commit the tag points to (lib/api/entities/release.rb:12), which a reader without code access is not sent, where the others answer the branch or commit the release was created at")
		add("PublishedAt", DiffersInSpelling, "released_at, which lies ahead of now on an upcoming release")
	case Gitea:
		none("AuthorKind, before 28", "AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type")
		add("PublishedAt", DiffersInShape, "before 28 the creation time, the release record holding no publication time (services/convert/release.go:29 at v1.27.3); from 28 the publication time; zero for a draft")
	case Forgejo:
		none("AuthorKind", "AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3)")
		add("PublishedAt", DiffersInShape, "the creation time, the release record holding no publication time (services/convert/release.go:30 at v17.0.3); zero for a draft")
	case GitHub:
	}
	return out
}

// tagFields is the departure of each tag field product p does not send,
// prefixed with prefix.
func tagFields(p Product, prefix string) []Departure {
	var out []Departure
	none := func(field, says string) {
		out = append(out, Departure{Field: prefix + field, Kind: CannotSupply, Says: says})
	}
	if p != GitLab {
		none("CreatedAt", "zero: only GitLab's tag record carries the tag's time (lib/api/entities/tag.rb:30)")
		none("Protected", "false: only GitLab's tag record says whether a protection rule covers it")
	}
	if p == GitHub {
		none("Message", "empty: the tag row carries no message (REST tag: commit, name, node_id, tarball_url, zipball_url)")
	}
	return out
}

// tagVariants is ListTags' two variants, starting on all and on prefixed,
// the same row on a product whose prefix rides the list's own route.
func tagVariants(all, prefixed string) []Variant {
	return []Variant{
		{Name: "ListTags:all", Selects: "without WithTagPrefix", Row: all},
		{Name: "ListTags:prefix", Selects: "WithTagPrefix", Row: prefixed},
	}
}

// releasesEntries is the release and tag operations on every product.
func releasesEntries() []Entry {
	const (
		githubReleases = "GET /repos/{owner}/{repo}/releases"
		githubLatest   = "GET /repos/{owner}/{repo}/releases/latest"
		githubByTag    = "GET /repos/{owner}/{repo}/releases/tags/{tag}"
		githubCreate   = "POST /repos/{owner}/{repo}/releases"
		githubTags     = "GET /repos/{owner}/{repo}/tags"
		githubRefs     = "GET /repos/{owner}/{repo}/git/matching-refs/tags/{prefix}"
		githubRepoID   = "GET /repositories/{id}"
		githubMoved    = "where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read its new home"
		gitlabReleases = "GET /projects/{id}/releases"
		gitlabByTag    = "GET /projects/{id}/releases/{tag}"
		gitlabCreate   = "POST /projects/{id}/releases"
		gitlabTags     = "GET /projects/{id}/repository/tags"
		gitlabRepoID   = "GET /projects/{id}"
		gitlabMoved    = "where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home"
		giteaReleases  = "GET /repos/{owner}/{repo}/releases"
		giteaLatest    = "GET /repos/{owner}/{repo}/releases/latest"
		giteaByTag     = "GET /repos/{owner}/{repo}/releases/tags/{tag}"
		giteaCreate    = "POST /repos/{owner}/{repo}/releases"
		giteaTags      = "GET /repos/{owner}/{repo}/tags"
		giteaRepo      = "GET /repos/{owner}/{repo}"
		giteaSettings  = "GET /settings/api"
		giteaSetupNote = "GET /api/v1/settings/api first where the client read no max_response_items within the last minute"
		giteaMoved     = "where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home"
		staleNote      = ", which the stale refusal carries"
		underPrefix    = "Items[].Commit, under WithTagPrefix"
		nextPrefix     = "Next, under WithTagPrefix"
		totalPrefix    = "Total, under WithTagPrefix"
	)
	entry := func(method string, p Product, start string, rows []Row, text string, requests Requests, ds []Departure) Entry {
		return Entry{
			Method: method, Product: p, Variants: one(method[len("Client."):], start), Rows: rows,
			Exercises: text, Requests: requests, Support: Supported, Departures: ds,
		}
	}
	githubList := anonRead(GitHub, githubReleases, "page", "per_page")
	githubList.PageMax = githubReleasePageMax
	noTotal := Departure{Field: fieldTotal, Kind: CannotSupply, Says: "nil: the route states no total"}
	githubTagsEntry := entry(methodListTags, GitHub, githubTags,
		[]Row{anonRead(GitHub, githubTags, "page", "per_page"), anonRead(GitHub, githubRefs), anonRead(GitHub, githubRepoID), githubVersionsAnon},
		"GET /repos/{owner}/{repo}/tags with the page bound as its page size; under WithTagPrefix GET /repos/{owner}/{repo}/git/matching-refs/tags/{prefix}, the prefix without its one trailing /, which answers every tag under it in one page whatever the page bound, the rows whose name lacks the whole prefix dropped; its one continuation records the page bound as a page-numbered list's does; "+githubMoved+"; "+githubVersionsNote,
		Requests{Min: 0, Max: 3, Paged: true}, append(tagFields(GitHub, "Items[]."), noTotal,
			Departure{Field: underPrefix, Kind: DiffersInShape, Says: "empty for an annotated tag, whose ref names its tag object rather than a commit (REST git-ref object.type tag), where the list without a prefix names the commit"},
			Departure{Field: nextPrefix, Kind: DiffersInShape, Says: "empty after the matching-refs read, which takes no page and answers every matching tag at once, whatever the page bound; only a zero page budget, which sends no read, hands back the continuation"}))
	githubTagsEntry.Variants = tagVariants(githubTags, githubRefs)
	gitea := func(p Product, latestFrom string) []Entry {
		readRows := func(start string, query ...string) []Row {
			return []Row{anonRead(p, start, query...), anonRead(p, giteaSettings), anonRead(p, giteaRepo)}
		}
		return []Entry{
			entry(methodListReleases, p, giteaReleases, readRows(giteaReleases, "page", "limit"),
				"GET /api/v1/repos/{owner}/{repo}/releases at the smaller of the page bound and the instance's max_response_items; "+giteaSetupNote+"; "+giteaMoved+"; X-Total-Count states the page's Total",
				Requests{Min: 1, Max: 3, Paged: true}, releaseFields(p, "Items[].")),
			entry(methodLatestRelease, p, giteaLatest, []Row{anonRead(p, giteaLatest), anonRead(p, giteaRepo)},
				"GET /api/v1/repos/{owner}/{repo}/releases/latest, served "+latestFrom+", the newest release that is neither a draft nor a prerelease; "+giteaMoved+staleNote,
				Requests{Min: 1, Max: 2}, releaseFields(p, "")),
			entry(methodReleaseByTag, p, giteaByTag, []Row{anonRead(p, giteaByTag), anonRead(p, giteaRepo)},
				"GET /api/v1/repos/{owner}/{repo}/releases/tags/{tag}, the tag sent as one argument; "+giteaMoved+staleNote,
				Requests{Min: 1, Max: 2}, releaseFields(p, "")),
			entry(methodCreateRelease, p, giteaCreate, []Row{baseWrite(p, giteaCreate)},
				"POST /api/v1/repos/{owner}/{repo}/releases with tag_name, target_commitish, name, body, draft and prerelease, and tag_message on Gitea, hide_archive_links on Forgejo"+giteaWriteMoved,
				Requests{Min: 1, Max: 1}, releaseFields(p, "")),
			entry(methodListTags, p, giteaTags, readRows(giteaTags, "page", "limit"),
				"GET /api/v1/repos/{owner}/{repo}/tags at the smaller of the page bound and the instance's max_response_items; under WithTagPrefix the same pages, the route taking no filter, the rows whose name lacks the prefix dropped, so a page can hold fewer rows than its bound; "+giteaSetupNote+"; "+giteaMoved+"; X-Total-Count states the page's Total",
				Requests{Min: 1, Max: 3, Paged: true}, append(tagFields(p, "Items[]."),
					Departure{Field: totalPrefix, Kind: CannotSupply, Says: "nil: X-Total-Count counts every tag, the route taking no filter"})),
		}
	}
	out := slices.Concat([]Entry{
		entry(methodListReleases, GitHub, githubReleases, []Row{githubList, anonRead(GitHub, githubRepoID), githubVersionsAnon},
			"GET /repos/{owner}/{repo}/releases with the smaller of the page bound and 25 as its page size, since a release carries its assets inline; "+githubMoved+"; "+githubVersionsNote,
			Requests{Min: 0, Max: 3, Paged: true}, append(releaseFields(GitHub, "Items[]."), noTotal)),
		entry(methodLatestRelease, GitHub, githubLatest, []Row{anonRead(GitHub, githubLatest), anonRead(GitHub, githubRepoID), githubVersionsAnon},
			"GET /repos/{owner}/{repo}/releases/latest, the release marked latest, else the newest that is neither a draft nor a prerelease; "+githubMoved+staleNote+"; "+githubVersionsNote,
			Requests{Min: 0, Max: 3}, releaseFields(GitHub, "")),
		entry(methodReleaseByTag, GitHub, githubByTag, []Row{anonRead(GitHub, githubByTag), anonRead(GitHub, githubRepoID), githubVersionsAnon},
			"GET /repos/{owner}/{repo}/releases/tags/{tag}, the tag sent as one argument; "+githubMoved+staleNote+"; "+githubVersionsNote,
			Requests{Min: 0, Max: 3}, releaseFields(GitHub, "")),
		entry(methodCreateRelease, GitHub, githubCreate, []Row{baseWrite(GitHub, githubCreate), githubVersions},
			"POST /repos/{owner}/{repo}/releases with tag_name, target_commitish, name, body, draft, prerelease, make_latest, generate_release_notes and discussion_category_name"+githubWriteMoved+githubVersionsNote,
			Requests{Min: 1, Max: 2}, releaseFields(GitHub, "")),
		githubTagsEntry,
		entry(methodListReleases, GitLab, gitlabReleases, []Row{anonRead(GitLab, gitlabReleases, "page", "per_page", "order_by", "sort"), anonRead(GitLab, gitlabRepoID)},
			"GET /api/v4/projects/{id}/releases with the page bound as its page size, newest release time first; "+gitlabMoved+"; X-Total states the page's Total",
			Requests{Min: 1, Max: 2, Paged: true}, releaseFields(GitLab, "Items[].")),
		entry(methodLatestRelease, GitLab, gitlabReleases, []Row{anonRead(GitLab, gitlabReleases, "page", "per_page", "order_by", "sort"), anonRead(GitLab, gitlabRepoID)},
			"GET /api/v4/projects/{id}/releases with order_by=released_at, sort=desc and per_page=1, the finder permalink/latest reads (lib/api/releases.rb:449-451), whose own answer is a redirect to /projects/{id}/releases/{tag} that a moved project's cannot be told from; an empty page is no release only where it states the list ends, one naming a page after it refused answer_mismatch; "+gitlabMoved+staleNote,
			Requests{Min: 1, Max: 2}, releaseFields(GitLab, "")),
		entry(methodReleaseByTag, GitLab, gitlabByTag, []Row{anonRead(GitLab, gitlabByTag), anonRead(GitLab, gitlabRepoID)},
			"GET /api/v4/projects/{id}/releases/{tag}, the tag sent as one argument with its / encoded; "+gitlabMoved+staleNote,
			Requests{Min: 1, Max: 2}, releaseFields(GitLab, "")),
		entry(methodCreateRelease, GitLab, gitlabCreate, []Row{baseWrite(GitLab, gitlabCreate)},
			"POST /api/v4/projects/{id}/releases with tag_name, name, description, ref, tag_message, milestones, assets.links and released_at (lib/api/releases.rb:262-302)"+gitlabWriteMoved,
			Requests{Min: 1, Max: 1}, releaseFields(GitLab, "")),
		entry(methodListTags, GitLab, gitlabTags, []Row{anonRead(GitLab, gitlabTags, "page", "per_page", "search"), anonRead(GitLab, gitlabRepoID)},
			"GET /api/v4/projects/{id}/repository/tags with the page bound as its page size; under WithTagPrefix search=^ and the prefix without its one trailing /, the rows whose name lacks the whole prefix dropped; "+gitlabMoved,
			Requests{Min: 1, Max: 2, Paged: true}, append(tagFields(GitLab, "Items[]."), noTotal)),
	}, gitea(Gitea, "from 1.19"), gitea(Forgejo, "from 1.19, its numbering before 7.0"))
	out = append(out, releaseWritesEntries()...)
	out = append(out, tagWritesEntries()...)
	out = append(out, assetEntries()...)
	for i := range out {
		if e := &out[i]; e.Method == methodListTags && e.Product != GitHub {
			e.Variants = tagVariants(e.Variants[0].Row, e.Variants[0].Row)
		}
	}
	return out
}

// tagWritesEntries is the tag create and delete on every product.
func tagWritesEntries() []Entry {
	const (
		githubRepo    = "GET /repos/{owner}/{repo}"
		githubCommit  = "GET /repos/{owner}/{repo}/commits/{ref}"
		githubObject  = "POST /repos/{owner}/{repo}/git/tags"
		githubRefs    = "POST /repos/{owner}/{repo}/git/refs"
		githubDelete  = "DELETE /repos/{owner}/{repo}/git/refs/tags/{tag}"
		gitlabProject = "GET /projects/{id}"
		gitlabCreate  = "POST /projects/{id}/repository/tags"
		gitlabDelete  = "DELETE /projects/{id}/repository/tags/{tag}"
		giteaCreate   = "POST /repos/{owner}/{repo}/tags"
		giteaDelete   = "DELETE /repos/{owner}/{repo}/tags/{tag}"
	)
	entry := func(method string, p Product, start string, rows []Row, text string, requests Requests, ds []Departure) Entry {
		return Entry{
			Method: method, Product: p, Variants: one(method[len("Client."):], start), Rows: rows,
			Exercises: text, Requests: requests, Support: Supported, Departures: ds,
		}
	}
	created := func(p Product) []Departure {
		var out []Departure
		for _, d := range tagFields(p, "") {
			if d.Field != "Message" {
				out = append(out, d)
			}
		}
		return out
	}
	gitea := func(p Product) []Entry {
		return []Entry{
			entry(methodCreateTag, p, giteaCreate, []Row{baseWrite(p, giteaCreate)},
				"POST /api/v1/repos/{owner}/{repo}/tags with tag_name, message and target, which the instance resolves, the default branch where empty; a name the repository carries answers 409"+giteaWriteMoved,
				Requests{Min: 1, Max: 1}, created(p)),
			entry(methodDeleteTag, p, giteaDelete, []Row{baseWrite(p, giteaDelete)},
				"DELETE /api/v1/repos/{owner}/{repo}/tags/{tag}, the tag's / kept; a tag a release names answers 409, a release's tag being deleted with the release alone (routers/api/v1/repo/tag.go)"+giteaWriteMoved,
				Requests{Min: 1, Max: 1}, nil),
		}
	}
	out := slices.Concat([]Entry{
		entry(methodCreateTag, GitHub, githubRefs, []Row{preflight(GitHub, githubRepo), preflight(GitHub, githubCommit), baseWrite(GitHub, githubObject), baseWrite(GitHub, githubRefs), githubVersions},
			"where the target is not a full commit id, GET /repos/{owner}/{repo}/commits/{ref} with the application/vnd.github.sha media type for the id of the commit it names, the ref sent as one argument, an answer over 128 bytes refused response_too_large and one naming no full commit id answer_mismatch, after GET /repos/{owner}/{repo} for the default branch where it is empty, since the routes below take a commit id alone; for an annotated tag POST /repos/{owner}/{repo}/git/tags with tag, message, object and type commit, then POST /repos/{owner}/{repo}/git/refs with refs/tags/ and the name and the tag object's id or the commit's"+githubWriteMoved+githubVersionsNote,
			Requests{Min: 1, Max: 5}, created(GitHub)),
		entry(methodDeleteTag, GitHub, githubDelete, []Row{baseWrite(GitHub, githubDelete), githubVersions},
			"DELETE /repos/{owner}/{repo}/git/refs/tags/{tag}, the tag's / kept, which deletes the ref alone"+githubWriteMoved+githubVersionsNote,
			Requests{Min: 1, Max: 2}, nil),
		entry(methodCreateTag, GitLab, gitlabCreate, []Row{preflight(GitLab, gitlabProject), baseWrite(GitLab, gitlabCreate)},
			"POST /api/v4/projects/{id}/repository/tags with tag_name, ref and message (lib/api/tags.rb:127-129), after GET /api/v4/projects/{id} for the default branch where the target is empty, ref being required; a name the project carries answers 400"+gitlabWriteMoved,
			Requests{Min: 1, Max: 2}, created(GitLab)),
		entry(methodDeleteTag, GitLab, gitlabDelete, []Row{baseWrite(GitLab, gitlabDelete)},
			"DELETE /api/v4/projects/{id}/repository/tags/{tag}, the tag sent as one argument with its / encoded, which deletes the tag's releases with it (app/services/tags/destroy_service.rb:19-21)"+gitlabWriteMoved,
			Requests{Min: 1, Max: 1}, nil),
	}, gitea(Gitea), gitea(Forgejo))
	for i := range out {
		switch e := &out[i]; {
		case e.Method == methodCreateTag && e.Product == GitHub:
			e.Preflights = 2
		case e.Method == methodCreateTag && e.Product == GitLab:
			e.Preflights = 1
		}
	}
	return out
}

// releaseWritesEntries is the release edit and delete on every product.
func releaseWritesEntries() []Entry {
	const (
		githubByTag  = "GET /repos/{owner}/{repo}/releases/tags/{tag}"
		githubRepoID = "GET /repositories/{id}"
		githubEdit   = "PATCH /repos/{owner}/{repo}/releases/{id}"
		githubDelete = "DELETE /repos/{owner}/{repo}/releases/{id}"
		githubRead   = "GET /repos/{owner}/{repo}/releases/tags/{tag} for the id the write routes take; where the repository moved, the redirect that read answers, followed, then GET /repositories/{id} once, refused repo_ref_stale with its new home and nothing written; " + githubDraft + "; then "
		gitlabEdit   = "PUT /projects/{id}/releases/{tag}"
		gitlabDelete = "DELETE /projects/{id}/releases/{tag}"
		giteaByTag   = "GET /repos/{owner}/{repo}/releases/tags/{tag}"
		giteaRepo    = "GET /repos/{owner}/{repo}"
		giteaEdit    = "PATCH /repos/{owner}/{repo}/releases/{id}"
		giteaDelete  = "DELETE /repos/{owner}/{repo}/releases/tags/{tag}"
	)
	entry := func(method string, p Product, start string, rows []Row, text string, requests Requests, preflights int, ds []Departure) Entry {
		return Entry{
			Method: method, Product: p, Variants: one(method[len("Client."):], start), Rows: rows,
			Exercises: text, Requests: requests, Preflights: preflights, Support: Supported, Departures: ds,
		}
	}
	gitea := func(p Product) []Entry {
		return []Entry{
			entry(methodEditRelease, p, giteaByTag, []Row{preflight(p, giteaByTag), preflight(p, giteaRepo), baseWrite(p, giteaEdit)},
				"GET /api/v1/repos/{owner}/{repo}/releases/tags/{tag} for the id the edit route takes, then PATCH /api/v1/repos/{owner}/{repo}/releases/{id} with tag_name, target_commitish, name, body, draft and prerelease where the edit sets them, and hide_archive_links on Forgejo; where the repository moved, the 301 the read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written",
				Requests{Min: 2, Max: 3}, 2, releaseFields(p, "")),
			entry(methodDeleteRelease, p, giteaDelete, []Row{baseWrite(p, giteaDelete)},
				"DELETE /api/v1/repos/{owner}/{repo}/releases/tags/{tag}, which keeps the tag (routers/api/v1/repo/release_tags.go:122)"+giteaWriteMoved,
				Requests{Min: 1, Max: 1}, 0, nil),
		}
	}
	return slices.Concat([]Entry{
		entry(methodEditRelease, GitHub, githubByTag, []Row{preflight(GitHub, githubByTag), preflight(GitHub, githubRepoID), githubDraftList(), baseWrite(GitHub, githubEdit), githubVersions},
			githubRead+"PATCH /repos/{owner}/{repo}/releases/{id} with tag_name, target_commitish, name, body, draft, prerelease, make_latest and discussion_category_name where the edit sets them; "+githubVersionsNote,
			githubDraftPrice, githubDraftPreflights, releaseFields(GitHub, "")),
		entry(methodDeleteRelease, GitHub, githubByTag, []Row{preflight(GitHub, githubByTag), preflight(GitHub, githubRepoID), githubDraftList(), baseWrite(GitHub, githubDelete), githubVersions},
			githubRead+"DELETE /repos/{owner}/{repo}/releases/{id}, which keeps the tag; "+githubVersionsNote,
			githubDraftPrice, githubDraftPreflights, nil),
		entry(methodEditRelease, GitLab, gitlabEdit, []Row{baseWrite(GitLab, gitlabEdit)},
			"PUT /api/v4/projects/{id}/releases/{tag} with name, description, released_at and milestones where the edit sets them (lib/api/releases.rb:337-358), the tag sent as one argument"+gitlabWriteMoved,
			Requests{Min: 1, Max: 1}, 0, releaseFields(GitLab, "")),
		entry(methodDeleteRelease, GitLab, gitlabDelete, []Row{baseWrite(GitLab, gitlabDelete)},
			"DELETE /api/v4/projects/{id}/releases/{tag}, which keeps the tag (lib/api/releases.rb:373)"+gitlabWriteMoved,
			Requests{Min: 1, Max: 1}, 0, nil),
	}, gitea(Gitea), gitea(Forgejo))
}

// assetFields is the departure of each asset field product p does not
// send, or sends its own way: [releaseFields]' asset rows, on an asset
// answered alone.
func assetFields(p Product) []Departure {
	const under = "Assets[]."
	var out []Departure
	for _, d := range releaseFields(p, "") {
		if len(d.Field) > len(under) && d.Field[:len(under)] == under {
			d.Field = d.Field[len(under):]
			out = append(out, d)
		}
	}
	return out
}

// assetEntries is the release asset add and delete on every product.
func assetEntries() []Entry {
	const (
		githubByTag   = "GET /repos/{owner}/{repo}/releases/tags/{tag}"
		githubRepoID  = "GET /repositories/{id}"
		githubUpload  = "POST /repos/{owner}/{repo}/releases/{id}/assets"
		githubDelete  = "DELETE /repos/{owner}/{repo}/releases/assets/{id}"
		githubRead    = "GET /repos/{owner}/{repo}/releases/tags/{tag} for the release's id, its upload_url and its assets; where the repository moved, the redirect that read answers, followed, then GET /repositories/{id} once, refused repo_ref_stale with its new home and nothing written; " + githubDraft + "; then "
		gitlabAdd     = "POST /projects/{id}/releases/{tag}/assets/links"
		gitlabByTag   = "GET /projects/{id}/releases/{tag}"
		gitlabProject = "GET /projects/{id}"
		gitlabDelete  = "DELETE /projects/{id}/releases/{tag}/assets/links/{link_id}"
		giteaByTag    = "GET /repos/{owner}/{repo}/releases/tags/{tag}"
		giteaRepo     = "GET /repos/{owner}/{repo}"
		giteaAdd      = "POST /repos/{owner}/{repo}/releases/{id}/assets"
		giteaDelete   = "DELETE /repos/{owner}/{repo}/releases/{id}/assets/{attachment_id}"
		giteaRead     = "GET /api/v1/repos/{owner}/{repo}/releases/tags/{tag} for the release's id and its assets; where the repository moved, the 301 the read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written; then "
		named         = "; an asset name the release lacks answers not found, and one it carries twice is refused request_invalid, with nothing deleted"
	)
	entry := func(method string, p Product, start string, rows []Row, text string, requests Requests, preflights int, ds []Departure) Entry {
		return Entry{
			Method: method, Product: p, Variants: one(method[len("Client."):], start), Rows: rows,
			Exercises: text, Requests: requests, Preflights: preflights, Support: Supported, Departures: ds,
		}
	}
	upload := baseWrite(GitHub, githubUpload)
	upload.Query = []string{"name", "label"}
	giteaUpload := func(p Product) Row {
		row := baseWrite(p, giteaAdd)
		row.Query = []string{"name"}
		return row
	}
	gitea := func(p Product, link string) []Entry {
		return []Entry{
			entry(methodAddAsset, p, giteaByTag, []Row{preflight(p, giteaByTag), preflight(p, giteaRepo), giteaUpload(p)},
				giteaRead+"POST /api/v1/repos/{owner}/{repo}/releases/{id}/assets?name= with the bytes as the body under their media type"+link+" (routers/api/v1/repo/release_attachment.go), answered 201 with the attachment",
				Requests{Min: 2, Max: 3}, 2, assetFields(p)),
			entry(methodDeleteAsset, p, giteaByTag, []Row{preflight(p, giteaByTag), preflight(p, giteaRepo), baseWrite(p, giteaDelete)},
				giteaRead+"DELETE /api/v1/repos/{owner}/{repo}/releases/{id}/assets/{attachment_id} for the attachment of the name, answered 204"+named,
				Requests{Min: 2, Max: 3}, 2, nil),
		}
	}
	return slices.Concat([]Entry{
		entry(methodAddAsset, GitHub, githubByTag, []Row{preflight(GitHub, githubByTag), preflight(GitHub, githubRepoID), githubDraftList(), upload, githubVersions},
			githubRead+"POST /repos/{owner}/{repo}/releases/{id}/assets with name and label in the query and the bytes as the body under their media type, sent to the connection's upload root, never to the upload_url the answer names: https://uploads.github.com on github.com, https://uploads.SUBDOMAIN.ghe.com on GHE.com and the instance's /api/uploads on Enterprise Server; an upload_url on another origin refused answer_mismatch with nothing uploaded; "+githubVersionsNote,
			githubDraftPrice, githubDraftPreflights, assetFields(GitHub)),
		entry(methodDeleteAsset, GitHub, githubByTag, []Row{preflight(GitHub, githubByTag), preflight(GitHub, githubRepoID), githubDraftList(), baseWrite(GitHub, githubDelete), githubVersions},
			githubRead+"DELETE /repos/{owner}/{repo}/releases/assets/{id} for the asset of the name"+named+"; "+githubVersionsNote,
			githubDraftPrice, githubDraftPreflights, nil),
		entry(methodAddAsset, GitLab, gitlabAdd, []Row{baseWrite(GitLab, gitlabAdd)},
			"POST /api/v4/projects/{id}/releases/{tag}/assets/links with name, url, direct_asset_path and link_type (lib/api/release/links.rb:58-85), the tag sent as one argument, a release's assets being links: bytes are refused request_invalid before any request"+gitlabWriteMoved,
			Requests{Min: 1, Max: 1}, 0, assetFields(GitLab)),
		entry(methodDeleteAsset, GitLab, gitlabByTag, []Row{preflight(GitLab, gitlabByTag), preflight(GitLab, gitlabProject), baseWrite(GitLab, gitlabDelete)},
			"GET /api/v4/projects/{id}/releases/{tag} for its links' ids, then DELETE /api/v4/projects/{id}/releases/{tag}/assets/links/{link_id} for the link of the name (lib/api/release/links.rb:150-174)"+named+"; where the project moved, the read's 301, followed, then GET /api/v4/projects/{id} once, refused repo_ref_stale with its new home and nothing written",
			Requests{Min: 2, Max: 3}, 2, nil),
	}, gitea(Gitea, ""), gitea(Forgejo, ", or a link as a multipart form holding external_url and no attachment part"))
}
