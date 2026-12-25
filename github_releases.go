package forgeapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

const githubObjectCommit = "commit"

// githubLatestSent is the make_latest value each mark sends
// (https://docs.github.com/en/rest/releases/releases?apiVersion=2026-03-10#create-a-release).
var githubLatestSent = map[LatestMark]string{LatestYes: memberTrue, LatestNo: memberFalse, LatestLegacy: "legacy"}

// githubReleaseTakes is the release inputs GitHub's creation takes.
var githubReleaseTakes = releaseTakes{draft: true, latest: true, githubNotes: true}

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
	if refused := c.repoAnswer(ctx, op, resp, err, &moved); refused != nil {
		return Release{}, refused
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
	pc := c.core.PageCall(transport.CallName{Op: op, Scope: repo.Encode()}, set)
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
		if rows[i].Object.Type == githubObjectCommit {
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
