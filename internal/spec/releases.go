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
	// githubReleasePageMax is the most releases one GitHub page asks for,
	// whatever the page bound: a release carries its assets inline, and a
	// busy page of 50 passes the decoder's element bound.
	githubReleasePageMax = 25
)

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
		giteaSetupNote = "GET /api/v1/settings/api first where the client holds no max_response_items"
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
	for i := range out {
		if e := &out[i]; e.Method == methodListTags && e.Product != GitHub {
			e.Variants = tagVariants(e.Variants[0].Row, e.Variants[0].Row)
		}
	}
	return out
}
