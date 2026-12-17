package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubLatestSent is the make_latest value each mark sends
// (https://docs.github.com/en/rest/releases/releases?apiVersion=2026-03-10#create-a-release).
var githubLatestSent = map[LatestMark]string{LatestYes: memberTrue, LatestNo: memberFalse, LatestLegacy: "legacy"}

// githubReleaseTakes is the release inputs GitHub's creation takes.
var githubReleaseTakes = releaseTakes{draft: true, latest: true, githubNotes: true, retag: true}

func (c *githubClient) listReleases(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Release], error) {
	const op = "ListReleases"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Page[Release]{}, err
	}
	set, err := githubListOptions(opts)
	if err == nil {
		err = fixedListing(&set, op)
	}
	if err != nil {
		return Page[Release]{}, err
	}
	var rows []githubwire.RestRelease
	var items []Release
	var moved githubRename
	req := &transport.Request{Op: op, Method: http.MethodGet, Path: githubRepoRoute(repo, "/releases"), Into: &rows}
	next, partial, err := c.restList(ctx, "GET /repos/{owner}/{repo}/releases", repo.Encode(), &set, req, func(resp *transport.Response) (link.PageRows, error) {
		if stale := c.followMove(ctx, op, resp, nil, &moved); stale != nil {
			return link.PageRows{}, stale
		}
		items = make([]Release, 0, len(rows))
		for i := range rows {
			items = append(items, c.normalizeRelease(&rows[i]))
		}
		return link.PageRows{Answered: len(rows)}, nil
	})
	if err != nil {
		return Page[Release]{}, err
	}
	page := Page[Release]{Items: items, Next: next, Partial: partial}
	if moved.read {
		page.Moved = &Move{ForgeID: moved.forgeID, To: moved.to}
	}
	return page, nil
}

func (c *githubClient) latestRelease(ctx context.Context, repo RepoRef) (Release, error) {
	const op = "LatestRelease"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Release{}, err
	}
	path, err := transport.BuildPath(transport.Literal(githubRepoRoute(repo, "/releases/latest")))
	if err != nil {
		return Release{}, err
	}
	return c.readRelease(ctx, op, "GET /repos/{owner}/{repo}/releases/latest", path)
}

func (c *githubClient) releaseByTag(ctx context.Context, repo RepoRef, tag string) (Release, error) {
	const op = "ReleaseByTag"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Release{}, err
	}
	path, err := transport.BuildPath(transport.Literal(githubRepoRoute(repo, "/releases/tags/")), transport.Ref(tag))
	if err != nil {
		return Release{}, err
	}
	return c.readRelease(ctx, op, "GET /repos/{owner}/{repo}/releases/tags/{tag}", path)
}

// readRelease reads one release at path, declared as row, refusing a
// repository that moved with its new home.
func (c *githubClient) readRelease(ctx context.Context, op, row string, path transport.Path) (Release, error) {
	var record githubwire.RestRelease
	resp, err := c.send(ctx, row, &transport.Request{Op: op, Method: http.MethodGet, Built: path, Into: &record})
	var moved githubRename
	if stale := c.followMove(ctx, op, resp, err, &moved); stale != nil {
		return Release{}, stale
	}
	if moved.read {
		return Release{}, c.stale(ctx, op, resp, &moved)
	}
	return c.normalizeRelease(&record), nil
}

func (c *githubClient) createRelease(ctx context.Context, repo RepoRef, req *NewRelease) (Release, error) {
	const op = "CreateRelease"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Release{}, err
	}
	if err := checkNewRelease(req, githubReleaseTakes); err != nil {
		return Release{}, err
	}
	body := struct {
		TagName       string `json:"tag_name"`
		Target        string `json:"target_commitish,omitempty"`
		Name          string `json:"name,omitempty"`
		Body          string `json:"body,omitempty"`
		MakeLatest    string `json:"make_latest,omitempty"`
		Category      string `json:"discussion_category_name,omitempty"`
		Draft         bool   `json:"draft"`
		Prerelease    bool   `json:"prerelease"`
		GenerateNotes bool   `json:"generate_release_notes,omitempty"`
	}{
		TagName: req.TagName, Target: req.Target, Name: req.Name, Body: req.Body, MakeLatest: githubLatestSent[req.MakeLatest],
		Category: req.DiscussionCategory, Draft: req.Draft, Prerelease: req.Prerelease, GenerateNotes: req.GenerateNotes,
	}
	var record githubwire.RestRelease
	if _, err := c.send(ctx, "POST /repos/{owner}/{repo}/releases", &transport.Request{
		Op: op, Method: http.MethodPost, Path: githubRepoRoute(repo, "/releases"), Body: body, Into: &record,
	}); err != nil {
		return Release{}, err
	}
	return c.normalizeRelease(&record), nil
}

// normalizeRelease is the release record normalizer.
func (c *githubClient) normalizeRelease(r *githubwire.RestRelease) Release {
	author, kind := c.restAuthor(r.Author)
	out := Release{
		TagName: r.TagName, Name: r.Name, Body: r.Body, WebURL: r.WebURL, Target: r.Target,
		Author: author, AuthorKind: kind,
		CreatedAt: r.CreatedAt, PublishedAt: timeOf(r.PublishedAt), UpdatedAt: timeOf(r.UpdatedAt),
		Draft: r.Draft, Prerelease: r.Prerelease, Immutable: r.Immutable,
		ZipDownloads: CountUnknown, TarDownloads: CountUnknown,
	}
	if len(r.Assets) > 0 {
		out.Assets = make([]Asset, 0, len(r.Assets))
	}
	for i := range r.Assets {
		out.Assets = append(out.Assets, githubAsset(&r.Assets[i]))
	}
	return out
}

// githubAsset is the release asset record normalizer.
func githubAsset(a *githubwire.RestAsset) Asset {
	return Asset{
		Name: a.Name, DownloadURL: a.DownloadURL, ContentType: a.ContentType, Size: a.Size,
		Downloads: a.DownloadCount, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
	}
}

func (c *githubClient) listTags(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Tag], error) {
	const op = "ListTags"
	if err := githubCheckRepo(repo); err != nil {
		return Page[Tag]{}, err
	}
	set, err := githubListOptions(opts)
	if err == nil {
		err = tagListing(&set)
	}
	if err != nil {
		return Page[Tag]{}, err
	}
	if set.TagPrefixSet {
		return c.matchingTags(call(ctx, c.core, op, tagVariant(&set)), op, repo, &set)
	}
	ctx = call(ctx, c.core, op, tagVariant(&set))
	var rows []githubwire.RestTag
	var items []Tag
	var moved githubRename
	req := &transport.Request{Op: op, Method: http.MethodGet, Path: githubRepoRoute(repo, "/tags"), Into: &rows}
	next, partial, err := c.restList(ctx, "GET /repos/{owner}/{repo}/tags", repo.Encode(), &set, req, func(resp *transport.Response) (link.PageRows, error) {
		if stale := c.followMove(ctx, op, resp, nil, &moved); stale != nil {
			return link.PageRows{}, stale
		}
		items = make([]Tag, 0, len(rows))
		for i := range rows {
			items = append(items, Tag{Name: rows[i].Name, Commit: rows[i].Commit.SHA})
		}
		return link.PageRows{Answered: len(rows)}, nil
	})
	if err != nil {
		return Page[Tag]{}, err
	}
	page := Page[Tag]{Items: items, Next: next, Partial: partial}
	if moved.read {
		page.Moved = &Move{ForgeID: moved.forgeID, To: moved.to}
	}
	return page, nil
}

// matchingTags is ListTags under a prefix: the matching-refs route, which
// takes no page and answers every ref under it at once
// (https://docs.github.com/en/rest/git/refs?apiVersion=2026-03-10#list-matching-references).
func (c *githubClient) matchingTags(ctx context.Context, op string, repo RepoRef, set *transport.ListSettings) (Page[Tag], error) {
	pc := c.core.PageCall(op, repo.Encode(), set)
	walk, err := githubRestWalkAt(pc, Cursor(set.After))
	if err != nil {
		return Page[Tag]{}, err
	}
	if walk.page != 1 {
		return Page[Tag]{}, localError(CodeCursorInvalid, "continuation names a page the matching-refs route, which serves one, does not have")
	}
	if bounded, ok := c.unpagedList[Tag](walk.here()); ok {
		return bounded, nil
	}
	parts := []transport.Part{transport.Literal(githubRepoRoute(repo, "/git/matching-refs/tags"))}
	for component := range strings.SplitSeq(tagPrefixSent(set.TagPrefix), "/") {
		parts = append(parts, transport.Literal("/"), transport.Segment(component))
	}
	path, err := transport.BuildPath(parts...)
	if err != nil {
		return Page[Tag]{}, err
	}
	var rows []githubwire.RestRef
	resp, err := c.send(ctx, "GET /repos/{owner}/{repo}/git/matching-refs/tags/{prefix}", &transport.Request{Op: op, Method: http.MethodGet, Built: path, Into: &rows})
	var moved githubRename
	if stale := c.followMove(ctx, op, resp, err, &moved); stale != nil {
		return Page[Tag]{}, stale
	}
	items := make([]Tag, 0, len(rows))
	for i := range rows {
		t := Tag{Name: strings.TrimPrefix(rows[i].Ref, "refs/tags/")}
		if rows[i].Object.Type == "commit" {
			t.Commit = rows[i].Object.SHA
		}
		items = append(items, t)
	}
	page := Page[Tag]{Items: prefixed(items, set.TagPrefix)}
	if moved.read {
		page.Moved = &Move{ForgeID: moved.forgeID, To: moved.to}
	}
	return page, nil
}

func (c *githubClient) createTag(ctx context.Context, repo RepoRef, req *NewTag) (Tag, error) {
	const op = "CreateTag"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Tag{}, err
	}
	if err := checkNewTag(req); err != nil {
		return Tag{}, err
	}
	commit, err := c.tagCommit(ctx, op, repo, req.Target)
	if err != nil {
		return Tag{}, err
	}
	out, ref := Tag{Name: req.Name, Commit: commit}, commit
	if req.Message != "" {
		var object githubwire.RestTagObject
		body := struct {
			Message string `json:"message"`
			Object  string `json:"object"`
			Tag     string `json:"tag"`
			Type    string `json:"type"`
		}{req.Message, commit, req.Name, "commit"}
		if _, sent := c.send(ctx, "POST /repos/{owner}/{repo}/git/tags", &transport.Request{
			Op: op, Method: http.MethodPost, Path: githubRepoRoute(repo, "/git/tags"), Body: body, Into: &object,
		}); sent != nil {
			return Tag{}, sent
		}
		out.Message, ref = object.Message, object.SHA
	}
	_, err = c.send(ctx, "POST /repos/{owner}/{repo}/git/refs", &transport.Request{
		Op: op, Method: http.MethodPost, Path: githubRepoRoute(repo, "/git/refs"),
		Body: map[string]string{"ref": "refs/tags/" + req.Name, "sha": ref},
	})
	return out, err
}

// tagCommit is the full commit id target names, read where it is not one:
// the default branch's for an empty target, since the ref and tag object
// routes take a commit id alone.
func (c *githubClient) tagCommit(ctx context.Context, op string, repo RepoRef, target string) (string, error) {
	if fullCommitID(target) {
		return target, nil
	}
	if target == "" {
		var record githubwire.RestRepo
		if err := c.readRepoJSON(ctx, op, "GET /repos/{owner}/{repo}", githubRepoRoute(repo, ""), nil, &record); err != nil {
			return "", err
		}
		target = record.DefaultBranch
	}
	path, err := transport.BuildPath(transport.Literal(githubRepoRoute(repo, "/commits/")), transport.Ref(target))
	if err != nil {
		return "", err
	}
	var commit githubwire.RestCommitID
	resp, err := c.send(ctx, "GET /repos/{owner}/{repo}/commits/{ref}", &transport.Request{Op: op, Method: http.MethodGet, Built: path, Into: &commit})
	var moved githubRename
	if stale := c.followMove(ctx, op, resp, err, &moved); stale != nil {
		return "", stale
	}
	if moved.read {
		return "", c.stale(ctx, op, resp, &moved)
	}
	return commit.SHA, nil
}

func (c *githubClient) deleteTag(ctx context.Context, repo RepoRef, name string) error {
	const op = "DeleteTag"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return err
	}
	if err := checkTagName(name); err != nil {
		return err
	}
	path, err := transport.BuildPath(tagSegments(githubRepoRoute(repo, "/git/refs/tags/"), name)...)
	if err != nil {
		return err
	}
	_, err = c.send(ctx, "DELETE /repos/{owner}/{repo}/git/refs/tags/{tag}", &transport.Request{Op: op, Method: http.MethodDelete, Built: path})
	return err
}

// githubReleaseEdit is a release edit's body, a nil field sent as none.
type githubReleaseEdit struct {
	TagName    *string `json:"tag_name,omitempty"`
	Target     *string `json:"target_commitish,omitempty"`
	Name       *string `json:"name,omitempty"`
	Body       *string `json:"body,omitempty"`
	Draft      *bool   `json:"draft,omitempty"`
	Prerelease *bool   `json:"prerelease,omitempty"`
	Category   *string `json:"discussion_category_name,omitempty"`
	MakeLatest string  `json:"make_latest,omitempty"`
}

func (c *githubClient) editRelease(ctx context.Context, repo RepoRef, tag string, req *ReleaseEdit) (Release, error) {
	const op = "EditRelease"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Release{}, err
	}
	if err := checkReleaseEdit(tag, req, githubReleaseTakes); err != nil {
		return Release{}, err
	}
	current, err := c.releaseRecord(ctx, op, repo, tag)
	if err != nil {
		return Release{}, err
	}
	body := githubReleaseEdit{
		TagName: req.TagName, Target: req.Target, Name: req.Name, Body: req.Body, Draft: req.Draft, Prerelease: req.Prerelease,
		Category: req.DiscussionCategory, MakeLatest: githubLatestSent[req.MakeLatest],
	}
	var record githubwire.RestRelease
	if _, err := c.send(ctx, "PATCH /repos/{owner}/{repo}/releases/{id}", &transport.Request{
		Op: op, Method: http.MethodPatch, Path: githubRepoRoute(repo, "/releases/"+strconv.FormatInt(current.ID, 10)), Body: body, Into: &record,
	}); err != nil {
		return Release{}, err
	}
	return c.normalizeRelease(&record), nil
}

func (c *githubClient) deleteRelease(ctx context.Context, repo RepoRef, tag string) error {
	const op = "DeleteRelease"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return err
	}
	if err := checkTagName(tag); err != nil {
		return err
	}
	current, err := c.releaseRecord(ctx, op, repo, tag)
	if err != nil {
		return err
	}
	_, err = c.send(ctx, "DELETE /repos/{owner}/{repo}/releases/{id}", &transport.Request{
		Op: op, Method: http.MethodDelete, Path: githubRepoRoute(repo, "/releases/"+strconv.FormatInt(current.ID, 10)),
	})
	return err
}

// releaseRecord is repo's release of tag as its read by tag answers it, or
// where that read answers 404, a draft's as the release list answers it,
// its id positive, which the release write routes address it by. GitHub
// reads a published release alone by tag, lists drafts to a token that can
// push, and lets drafts share a tag
// (https://docs.github.com/en/rest/releases/releases?apiVersion=2026-03-10#get-a-release-by-tag-name).
func (c *githubClient) releaseRecord(ctx context.Context, op string, repo RepoRef, tag string) (githubwire.RestRelease, error) {
	path, err := transport.BuildPath(transport.Literal(githubRepoRoute(repo, "/releases/tags/")), transport.Ref(tag))
	if err != nil {
		return githubwire.RestRelease{}, err
	}
	var record githubwire.RestRelease
	resp, err := c.send(ctx, "GET /repos/{owner}/{repo}/releases/tags/{tag}", &transport.Request{Op: op, Method: http.MethodGet, Built: path, Into: &record})
	var moved githubRename
	var fe *transport.Failure
	switch stale := c.followMove(ctx, op, resp, err, &moved); {
	case moved.read && stale == nil:
		return githubwire.RestRelease{}, c.stale(ctx, op, resp, &moved)
	case githubAsForgeError(stale, &fe) && fe.Status == http.StatusNotFound && !moved.read:
		return c.draftRecord(ctx, op, repo, tag, stale)
	case stale != nil:
		return githubwire.RestRelease{}, stale
	}
	if record.ID <= 0 {
		return githubwire.RestRelease{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation, codes.KindUpstream, "the release read answered no id")
	}
	return record, nil
}

// draftRecord is repo's one draft of tag on the release list, read up to
// the list page budget: the by-tag read's refusal unread where the whole
// list carries no such row, [CodeListIncomplete] where the budget ended the
// list before any release of the tag, and [CodeRequestInvalid] where two
// drafts the lookup read carry the tag, each with nothing written. A draft
// read before the budget ends the list is written, since refusing every cut
// list would refuse each draft write past the budget's releases.
func (c *githubClient) draftRecord(ctx context.Context, op string, repo RepoRef, tag string, unread error) (githubwire.RestRelease, error) {
	set := transport.ListSettings{PageBound: githubRestPerPageMax}
	var cut bool
	var found []githubwire.RestRelease
	for {
		var rows []githubwire.RestRelease
		req := &transport.Request{Op: op, Method: http.MethodGet, Path: githubRepoRoute(repo, "/releases"), Into: &rows}
		next, partial, err := c.restList(ctx, "GET /repos/{owner}/{repo}/releases", repo.Encode(), &set, req, func(*transport.Response) (link.PageRows, error) {
			return link.PageRows{Answered: len(rows)}, nil
		})
		if err != nil {
			return githubwire.RestRelease{}, err
		}
		for i := range rows {
			if rows[i].TagName == tag {
				found = append(found, rows[i])
			}
		}
		if next == "" || partial != nil {
			cut = partial != nil
			break
		}
		set.After = transport.Cursor(next)
	}
	switch {
	case len(found) == 0 && cut:
		return githubwire.RestRelease{}, localError(CodeListIncomplete, "the list page budget ended the release list before a draft of this tag was found")
	case len(found) == 0:
		return githubwire.RestRelease{}, unread
	case len(found) > 1:
		return githubwire.RestRelease{}, localError(CodeRequestInvalid, "more than one draft release carries this tag, so the tag names no one release to write")
	case found[0].ID <= 0:
		return githubwire.RestRelease{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), nil, CodeValidation, codes.KindUpstream, "the release list answered a release with no id")
	}
	return found[0], nil
}

// githubAssetTakes is the asset inputs GitHub's upload takes
// (https://docs.github.com/en/rest/releases/assets?apiVersion=2026-03-10#upload-a-release-asset).
var githubAssetTakes = assetTakes{content: true, label: true}

func (c *githubClient) addReleaseAsset(ctx context.Context, repo RepoRef, tag string, req *NewAsset) (Asset, error) {
	const op = "AddReleaseAsset"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return Asset{}, err
	}
	if err := checkNewAsset(tag, req, githubAssetTakes); err != nil {
		return Asset{}, err
	}
	current, err := c.releaseRecord(ctx, op, repo, tag)
	if err != nil {
		return Asset{}, err
	}
	target, err := c.uploadTarget(ctx, op, repo, &current, req)
	if err != nil {
		return Asset{}, err
	}
	var record githubwire.RestAsset
	if _, err := c.send(ctx, "POST /repos/{owner}/{repo}/releases/{id}/assets", &transport.Request{
		Op: op, Method: http.MethodPost, AbsoluteURL: target, Raw: req.Content, ContentType: sentContentType(req), Into: &record,
	}); err != nil {
		return Asset{}, err
	}
	return githubAsset(&record), nil
}

// uploadTarget is the address req's bytes are sent to: the connection's
// upload root, refused [CodeAnswerMismatch] with nothing sent where the
// release's upload_url names another origin, since a token follows the
// bytes there.
func (c *githubClient) uploadTarget(ctx context.Context, op string, repo RepoRef, release *githubwire.RestRelease, req *NewAsset) (string, error) {
	root, err := url.Parse(c.uploadRoot)
	if err != nil {
		return "", localError(CodeConnectionInvalid, "the connection's upload root does not parse")
	}
	named, _, _ := strings.Cut(release.UploadURL, "{")
	answered, err := url.Parse(named)
	if err != nil || !sameOrigin(root, answered) {
		return "", c.core.Fail(ctx, op, transport.REST(http.MethodGet), nil, CodeAnswerMismatch, codes.KindUpstream,
			"the release names an upload address on another origin than this connection's upload root, which is never followed")
	}
	query := url.Values{paramName: {req.Name}}
	if req.Label != "" {
		query.Set("label", req.Label)
	}
	// Joined as text: assigning a decoded Path would drop the root's escaped mount.
	return c.uploadRoot + githubRepoRoute(repo, "/releases/"+strconv.FormatInt(release.ID, 10)+"/assets") + "?" + query.Encode(), nil
}

// sameOrigin reports whether a and b name one scheme, host and port, a
// scheme's default port spelled or not, where b's host must be ASCII.
func sameOrigin(a, b *url.URL) bool {
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if transport.EqualASCIIFold(u.Scheme, "http") {
			return "80"
		}
		return "443"
	}
	return transport.ASCIIHost(b.Hostname()) && transport.EqualASCIIFold(a.Scheme, b.Scheme) &&
		transport.EqualASCIIFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
}

func (c *githubClient) deleteReleaseAsset(ctx context.Context, repo RepoRef, tag, name string) error {
	const op = "DeleteReleaseAsset"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return err
	}
	if err := checkAssetDelete(tag, name); err != nil {
		return err
	}
	current, err := c.releaseRecord(ctx, op, repo, tag)
	if err != nil {
		return err
	}
	names := make([]string, len(current.Assets))
	for i := range current.Assets {
		names[i] = current.Assets[i].Name
	}
	at, err := assetNamed(ctx, c.core, op, names, name)
	if err != nil {
		return err
	}
	id := current.Assets[at].ID
	if id <= 0 {
		return c.core.Fail(ctx, op, transport.REST(http.MethodGet), nil, CodeValidation, codes.KindUpstream, "the release read answered an asset with no id")
	}
	_, err = c.send(ctx, "DELETE /repos/{owner}/{repo}/releases/assets/{id}", &transport.Request{
		Op: op, Method: http.MethodDelete, Path: githubRepoRoute(repo, "/releases/assets/"+strconv.FormatInt(id, 10)),
	})
	return err
}
