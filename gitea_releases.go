package forgeapi

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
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
		return releaseTakes{draft: true, hideArchives: true, retag: true}
	}
	return releaseTakes{draft: true, tagMessage: true, retag: true}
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
	next, err := c.next(ctx, op, walk, len(rows), total)
	if err != nil {
		return Page[Release]{}, err
	}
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
	next, err := c.next(ctx, op, walk, len(rows), total)
	if err != nil {
		return Page[Tag]{}, err
	}
	if set.TagPrefixSet {
		items, total = prefixed(items, set.TagPrefix), nil
	}
	return Page[Tag]{Items: items, Next: next, Partial: c.pagePartial(len(rows), next, walk.page), Moved: moved, Total: total}, nil
}

// giteaTagMessage is an annotated tag's message less the one trailing
// newline git keeps, which Gitea 28 answers and earlier versions trim. A
// newline the caller ended the message with is not represented.
func giteaTagMessage(stored string) string { return strings.TrimSuffix(stored, "\n") }

func (c *giteaClient) createTag(ctx context.Context, repo RepoRef, req *NewTag) (Tag, error) {
	const op = "CreateTag"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Tag{}, err
	}
	if err := checkNewTag(req); err != nil {
		return Tag{}, err
	}
	body := struct {
		TagName string `json:"tag_name"`
		Message string `json:"message,omitempty"`
		Target  string `json:"target,omitempty"`
	}{req.Name, req.Message, req.Target}
	var record giteawire.Tag
	if _, err := c.send(ctx, "POST /repos/{owner}/{repo}/tags", &transport.Request{
		Op: op, Method: http.MethodPost, Path: "/repos/" + repo.Selector + "/tags", Body: body, Into: &record,
	}); err != nil {
		return Tag{}, err
	}
	out := Tag{Name: record.Name, Message: giteaTagMessage(record.Message)}
	if record.Commit != nil {
		out.Commit = record.Commit.SHA
	}
	return out, nil
}

func (c *giteaClient) deleteTag(ctx context.Context, repo RepoRef, name string) error {
	const op = "DeleteTag"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return err
	}
	if err := checkTagName(name); err != nil {
		return err
	}
	path, err := transport.BuildPath(tagSegments("/repos/"+repo.Selector+"/tags/", name)...)
	if err != nil {
		return err
	}
	_, err = c.send(ctx, "DELETE /repos/{owner}/{repo}/tags/{tag}", &transport.Request{Op: op, Method: http.MethodDelete, Built: path})
	return err
}

func (c *giteaClient) editRelease(ctx context.Context, repo RepoRef, tag string, req *ReleaseEdit) (Release, error) {
	const op = "EditRelease"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Release{}, err
	}
	if err := checkReleaseEdit(tag, req, c.releaseTakes()); err != nil {
		return Release{}, err
	}
	current, err := c.releaseRecord(ctx, op, repo, tag)
	if err != nil {
		return Release{}, err
	}
	body := struct {
		TagName          *string `json:"tag_name,omitempty"`
		Target           *string `json:"target_commitish,omitempty"`
		Title            *string `json:"name,omitempty"`
		Note             *string `json:"body,omitempty"`
		IsDraft          *bool   `json:"draft,omitempty"`
		IsPrerelease     *bool   `json:"prerelease,omitempty"`
		HideArchiveLinks *bool   `json:"hide_archive_links,omitempty"`
	}{req.TagName, req.Target, req.Name, req.Body, req.Draft, req.Prerelease, req.HideArchiveLinks}
	var record giteawire.Release
	if _, err := c.send(ctx, "PATCH /repos/{owner}/{repo}/releases/{id}", &transport.Request{
		Op: op, Method: http.MethodPatch, Path: "/repos/" + repo.Selector + "/releases/" + strconv.FormatInt(current.ID, 10), Body: body, Into: &record,
	}); err != nil {
		return Release{}, err
	}
	return c.normalizeRelease(&record), nil
}

func (c *giteaClient) deleteRelease(ctx context.Context, repo RepoRef, tag string) error {
	const op = "DeleteRelease"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return err
	}
	if err := checkTagName(tag); err != nil {
		return err
	}
	path, err := transport.BuildPath(transport.Literal("/repos/"+repo.Selector+"/releases/tags/"), transport.Ref(tag))
	if err != nil {
		return err
	}
	_, err = c.send(ctx, "DELETE /repos/{owner}/{repo}/releases/tags/{tag}", &transport.Request{Op: op, Method: http.MethodDelete, Built: path})
	return err
}

// releaseRecord is repo's release of tag as its read by tag answers it, its
// id positive, which the release write routes address it by.
func (c *giteaClient) releaseRecord(ctx context.Context, op string, repo RepoRef, tag string) (giteawire.Release, error) {
	var record giteawire.Release
	addr := &giteaAddress{named: repo}
	failed := c.readRefAt(ctx, op, "GET /repos/{owner}/{repo}/releases/tags/{tag}", addr, "/releases/tags/", tag, "", nil, &record)
	if _, err := c.releaseAt(ctx, op, addr, &record, failed); err != nil {
		return giteawire.Release{}, err
	}
	if record.ID <= 0 {
		return giteawire.Release{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeValidation, codes.KindUpstream, "the release read answered no id")
	}
	return record, nil
}

// assetTakes is the asset inputs each product's attachment upload takes:
// bytes, and on Forgejo an external_url link
// (routers/api/v1/repo/release_attachment.go at v1.27.3 and v17.0.3).
func (c *giteaClient) assetTakes() assetTakes {
	return assetTakes{content: true, link: c.heldProduct() == ProductForgejo}
}

func (c *giteaClient) addReleaseAsset(ctx context.Context, repo RepoRef, tag string, req *NewAsset) (Asset, error) {
	const op = "AddReleaseAsset"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return Asset{}, err
	}
	if err := checkNewAsset(tag, req, c.assetTakes()); err != nil {
		return Asset{}, err
	}
	current, err := c.releaseRecord(ctx, op, repo, tag)
	if err != nil {
		return Asset{}, err
	}
	raw, contentType := req.Content, sentContentType(req)
	if req.URL != "" {
		if raw, contentType, err = externalLinkForm(req.URL); err != nil {
			return Asset{}, err
		}
	}
	var record giteawire.Attachment
	if _, err := c.send(ctx, "POST /repos/{owner}/{repo}/releases/{id}/assets", &transport.Request{
		Op: op, Method: http.MethodPost, Path: "/repos/" + repo.Selector + "/releases/" + strconv.FormatInt(current.ID, 10) + "/assets",
		Query: url.Values{paramName: {req.Name}}, Raw: raw, ContentType: contentType, Into: &record,
	}); err != nil {
		return Asset{}, err
	}
	return giteaAsset(&record), nil
}

// externalLinkForm is Forgejo's link upload body: a multipart form holding
// external_url and no attachment part, since a body of any other type is
// read as the attachment's bytes beside it and refused
// (routers/api/v1/repo/release_attachment.go:218-233 at v17.0.3).
func externalLinkForm(link string) (body []byte, contentType string, err error) {
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	err = errors.Join(form.WriteField("external_url", link), form.Close())
	if err != nil {
		return nil, "", err
	}
	return buf.Bytes(), form.FormDataContentType(), nil
}

func (c *giteaClient) deleteReleaseAsset(ctx context.Context, repo RepoRef, tag, name string) error {
	const op = "DeleteReleaseAsset"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return err
	}
	if err := checkAssetDelete(tag, name); err != nil {
		return err
	}
	current, err := c.releaseRecord(ctx, op, repo, tag)
	if err != nil {
		return err
	}
	names := make([]string, len(current.Attachments))
	for i := range current.Attachments {
		names[i] = current.Attachments[i].Name
	}
	at, err := assetNamed(ctx, c.core, op, names, name)
	if err != nil {
		return err
	}
	id := current.Attachments[at].ID
	if id <= 0 {
		return c.core.Fail(ctx, op, transport.REST(http.MethodGet), nil, CodeValidation, codes.KindUpstream, "the release read answered an asset with no id")
	}
	_, err = c.send(ctx, "DELETE /repos/{owner}/{repo}/releases/{id}/assets/{attachment_id}", &transport.Request{
		Op: op, Method: http.MethodDelete,
		Path: "/repos/" + repo.Selector + "/releases/" + strconv.FormatInt(current.ID, 10) + "/assets/" + strconv.FormatInt(id, 10),
	})
	return err
}
