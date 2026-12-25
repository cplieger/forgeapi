package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// releaseTakes is the release inputs each product's creation takes:
// Gitea's tag_message, Forgejo's hide_archive_links
// (modules/structs/release.go at v1.27.3 and v17.0.3).
func (c *giteaClient) releaseTakes() releaseTakes {
	if c.heldProduct() == ProductForgejo {
		return releaseTakes{draft: true, hideArchives: true}
	}
	return releaseTakes{draft: true, tagMessage: true}
}

func (c *giteaClient) listReleases(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Release], error) {
	const op = "ListReleases"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Page[Release]{}, err
	}
	set, err := giteaListOptions(opts)
	if err == nil {
		err = fixedListing(&set, op)
	}
	if err != nil {
		return Page[Release]{}, err
	}
	walk, err := giteaPageWalkAt(c.core.PageCall(transport.CallName{Op: op, Scope: repo.Encode()}, &set), Cursor(set.After))
	if err != nil {
		return Page[Release]{}, err
	}
	if bounded, ok := c.unpagedList[Release](walk.here()); ok {
		return bounded, nil
	}
	query := url.Values{}
	if refused := c.pageQuery(ctx, op, query, &walk, set.PageBound); refused != nil {
		return Page[Release]{}, refused
	}
	var rows []giteawire.Release
	addr := &giteaAddress{named: repo}
	if failed := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/releases", addr, "/releases", query, &rows); failed != nil {
		return Page[Release]{}, failed
	}
	total, ok := statedTotal(addr.answer.Header, "X-Total-Count")
	if !ok {
		return Page[Release]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeValidation,
			codes.KindUpstream, "the release list answered an X-Total-Count that is not a count")
	}
	moved, err := c.listMoved(ctx, op, addr)
	if err != nil {
		return Page[Release]{}, err
	}
	items := make([]Release, 0, len(rows))
	for i := range rows {
		items = append(items, c.normalizeRelease(&rows[i]))
	}
	next := walk.next(len(rows))
	return Page[Release]{Items: items, Next: next, Partial: c.pagePartial(len(rows), next, walk.page), Moved: moved, Total: total}, nil
}

func (c *giteaClient) latestRelease(ctx context.Context, repo RepoRef) (Release, error) {
	const op = "LatestRelease"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Release{}, err
	}
	var record giteawire.Release
	addr := &giteaAddress{named: repo}
	failed := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/releases/latest", addr, "/releases/latest", nil, &record)
	return c.releaseAt(ctx, op, addr, &record, failed)
}

func (c *giteaClient) releaseByTag(ctx context.Context, repo RepoRef, tag string) (Release, error) {
	const op = "ReleaseByTag"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Release{}, err
	}
	var record giteawire.Release
	addr := &giteaAddress{named: repo}
	failed := c.readRefAt(ctx, op, "GET /repos/{owner}/{repo}/releases/tags/{tag}", addr, "/releases/tags/", tag, "", nil, &record)
	return c.releaseAt(ctx, op, addr, &record, failed)
}

// releaseAt is one release read's answer: record, or the read's refusal,
// or the stale refusal of a repository that moved with its new home.
func (c *giteaClient) releaseAt(ctx context.Context, op string, addr *giteaAddress, record *giteawire.Release, failed error) (Release, error) {
	if failed != nil {
		return Release{}, failed
	}
	if err := c.movedAt(ctx, op, addr); err != nil {
		return Release{}, err
	}
	return c.normalizeRelease(record), nil
}

func (c *giteaClient) createRelease(ctx context.Context, repo RepoRef, req *NewRelease) (Release, error) {
	const op = "CreateRelease"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Release{}, err
	}
	if err := checkNewRelease(req, c.releaseTakes()); err != nil {
		return Release{}, err
	}
	body := struct {
		TagName          string `json:"tag_name"`
		TagMessage       string `json:"tag_message,omitempty"`
		Target           string `json:"target_commitish,omitempty"`
		Title            string `json:"name,omitempty"`
		Note             string `json:"body,omitempty"`
		IsDraft          bool   `json:"draft"`
		IsPrerelease     bool   `json:"prerelease"`
		HideArchiveLinks bool   `json:"hide_archive_links,omitempty"`
	}{req.TagName, req.TagMessage, req.Target, req.Name, req.Body, req.Draft, req.Prerelease, req.HideArchiveLinks}
	var record giteawire.Release
	if _, err := c.send(ctx, "POST /repos/{owner}/{repo}/releases", &transport.Request{
		Op: op, Method: http.MethodPost, Path: "/repos/" + repo.Selector + "/releases", Body: body, Into: &record,
	}); err != nil {
		return Release{}, err
	}
	return c.normalizeRelease(&record), nil
}

// normalizeRelease is the release record normalizer. A draft's
// PublishedAt is zero whatever the record sends, since Gitea before 28
// and Forgejo send its creation time (services/convert/release.go:29).
func (c *giteaClient) normalizeRelease(r *giteawire.Release) Release {
	out := Release{
		TagName: r.TagName, Name: r.Title, Body: r.Note, WebURL: r.WebURL, Target: r.Target,
		CreatedAt: giteaStamp(r.CreatedAt), Draft: r.IsDraft, Prerelease: r.IsPrerelease,
		HideArchiveLinks: r.HideArchiveLinks, ZipDownloads: CountUnknown, TarDownloads: CountUnknown,
	}
	if !r.IsDraft {
		out.PublishedAt = giteaStamp(timeOf(r.PublishedAt))
	}
	out.Author, out.AuthorKind = c.author(r.Publisher)
	if r.ArchiveDownloadCount != nil {
		out.ZipDownloads, out.TarDownloads = r.ArchiveDownloadCount.Zip, r.ArchiveDownloadCount.TarGz
	}
	if len(r.Attachments) > 0 {
		out.Assets = make([]Asset, 0, len(r.Attachments))
	}
	for i := range r.Attachments {
		out.Assets = append(out.Assets, giteaAsset(&r.Attachments[i]))
	}
	return out
}

// giteaAsset is the release attachment record normalizer.
func giteaAsset(a *giteawire.Attachment) Asset {
	return Asset{
		Name: a.Name, DownloadURL: a.DownloadURL, Size: a.Size, Downloads: a.DownloadCount,
		CreatedAt: giteaStamp(a.Created), External: a.Type == "external",
	}
}

func (c *giteaClient) listTags(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Tag], error) {
	const op = "ListTags"
	if err := giteaCheckRepo(repo); err != nil {
		return Page[Tag]{}, err
	}
	set, err := giteaListOptions(opts)
	if err == nil {
		err = tagListing(&set)
	}
	if err != nil {
		return Page[Tag]{}, err
	}
	ctx = call(ctx, c.core, op, tagVariant(&set))
	walk, err := giteaPageWalkAt(c.core.PageCall(transport.CallName{Op: op, Scope: repo.Encode()}, &set), Cursor(set.After))
	if err != nil {
		return Page[Tag]{}, err
	}
	if bounded, ok := c.unpagedList[Tag](walk.here()); ok {
		return bounded, nil
	}
	query := url.Values{}
	if refused := c.pageQuery(ctx, op, query, &walk, set.PageBound); refused != nil {
		return Page[Tag]{}, refused
	}
	var rows []giteawire.Tag
	addr := &giteaAddress{named: repo}
	if failed := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/tags", addr, "/tags", query, &rows); failed != nil {
		return Page[Tag]{}, failed
	}
	total, ok := statedTotal(addr.answer.Header, "X-Total-Count")
	if !ok {
		return Page[Tag]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeValidation,
			codes.KindUpstream, "the tag list answered an X-Total-Count that is not a count")
	}
	moved, err := c.listMoved(ctx, op, addr)
	if err != nil {
		return Page[Tag]{}, err
	}
	items := make([]Tag, 0, len(rows))
	for i := range rows {
		t := Tag{Name: rows[i].Name, Message: giteaTagMessage(rows[i].Message)}
		if rows[i].Commit != nil {
			t.Commit = rows[i].Commit.SHA
		}
		items = append(items, t)
	}
	if set.TagPrefixSet {
		items, total = prefixed(items, set.TagPrefix), nil
	}
	next := walk.next(len(rows))
	return Page[Tag]{Items: items, Next: next, Partial: c.pagePartial(len(rows), next, walk.page), Moved: moved, Total: total}, nil
}

// giteaTagMessage is an annotated tag's message less the one trailing
// newline git keeps, which Gitea 28 answers and earlier versions trim. A
// newline the caller ended the message with is not represented.
func giteaTagMessage(stored string) string { return strings.TrimSuffix(stored, "\n") }
