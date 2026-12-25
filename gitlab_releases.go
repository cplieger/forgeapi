package forgeapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// gitlabLinkTypes maps a release link's link_type, totally over the
// values app/models/releases/link.rb:34-39 declares.
var gitlabLinkTypes = map[string]AssetLinkType{
	memberOther: AssetLinkOther, "runbook": AssetLinkRunbook, "image": AssetLinkImage, memberPackage: AssetLinkPackage,
}

// gitlabReleaseTakes is the release inputs GitLab's creation takes
// (lib/api/releases.rb:262-302).
var gitlabReleaseTakes = releaseTakes{tagMessage: true, gitlabInputs: true}

func (c *gitlabClient) listReleases(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Release], error) {
	const op = "ListReleases"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Page[Release]{}, err
	}
	set, err := gitlabListing(opts)
	if err == nil {
		err = fixedListing(&set, op)
	}
	if err != nil {
		return Page[Release]{}, err
	}
	query, walk, err := c.restQuery(op, repo, &set)
	if err != nil {
		return Page[Release]{}, err
	}
	if bounded, ok := c.unpagedList[Release](walk.here()); ok {
		return bounded, nil
	}
	rows, resp, moved, err := c.releasePage(ctx, op, repo, query)
	if err != nil {
		return Page[Release]{}, err
	}
	total, ok := statedTotal(resp.Header, "X-Total")
	if !ok {
		return Page[Release]{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation,
			codes.KindUpstream, "the release list answered an X-Total that is not a count")
	}
	more, err := c.statesNext(ctx, op, resp, walk.page)
	if err != nil {
		return Page[Release]{}, err
	}
	next := walk.next(more)
	items := make([]Release, 0, len(rows))
	for i := range rows {
		items = append(items, c.normalizeRelease(&rows[i]))
	}
	return Page[Release]{Items: items, Next: next, Partial: c.pagePartial(len(rows), next, walk.page), Moved: moved, Total: total}, nil
}

// releasePage reads one page of the release list under query, with the
// move its answer showed.
func (c *gitlabClient) releasePage(ctx context.Context, op string, repo RepoRef, query url.Values) ([]gitlabwire.RestRelease, *transport.Response, *Move, error) {
	var rows []gitlabwire.RestRelease
	resp, err := c.readListed(ctx, op, "GET /projects/{id}/releases", gitlabProjectRoute(repo, "/releases"), query, nil, &rows)
	if err != nil {
		return nil, nil, nil, err
	}
	moved, err := c.listMoved(ctx, op, resp)
	return rows, resp, moved, err
}

// latestRelease reads the release list's first row by release time, the
// finder the permalink/latest route reads (lib/api/releases.rb:449-451),
// since that route answers a redirect to /projects/{id}/releases/{tag}
// that a moved project's redirect cannot be told from
// (lib/api/helpers.rb:200-203).
func (c *gitlabClient) latestRelease(ctx context.Context, repo RepoRef) (Release, error) {
	const op = "LatestRelease"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Release{}, err
	}
	query := url.Values{gitlabKeyOrderBy: {"released_at"}, gitlabKeySort: {gitlabSortDesc}, gitlabKeyPage: {"1"}, gitlabKeyPerPage: {"1"}}
	rows, resp, moved, err := c.releasePage(ctx, op, repo, query)
	if err != nil {
		return Release{}, err
	}
	if moved != nil {
		return Release{}, c.movedRead(ctx, op, resp, moved)
	}
	if len(rows) != 0 {
		return c.normalizeRelease(&rows[0]), nil
	}
	more, err := c.statesNext(ctx, op, resp, 1)
	switch {
	case err != nil:
		return Release{}, err
	case more:
		return Release{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeAnswerMismatch, codes.KindUpstream, "the forge answered an empty first page of releases that names a page after it")
	}
	return Release{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, "", codes.KindNotFound, "the project has no release")
}

func (c *gitlabClient) releaseByTag(ctx context.Context, repo RepoRef, tag string) (Release, error) {
	const op = "ReleaseByTag"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Release{}, err
	}
	var record gitlabwire.RestRelease
	resp, err := c.readJSON(ctx, op, "GET /projects/{id}/releases/{tag}",
		append(gitlabProjectRoute(repo, "/releases/"), transport.Ref(tag)), &record)
	if err != nil {
		return Release{}, err
	}
	moved, err := c.listMoved(ctx, op, resp)
	if err != nil {
		return Release{}, err
	}
	if moved != nil {
		return Release{}, c.movedRead(ctx, op, resp, moved)
	}
	return c.normalizeRelease(&record), nil
}

// movedRead is the refusal of a single read whose project moved, carrying
// its new home.
func (c *gitlabClient) movedRead(ctx context.Context, op string, resp *transport.Response, moved *Move) error {
	fe := c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeRepoRefStale, codes.KindMoved,
		"this project answered from another address, which on this product is a rename or a transfer; its new home is named here, so re-point the reference that was stored")
	return movedError(fe, moved.ForgeID, moved.To)
}

// gitlabLinkSent is a link's link_type as GitLab spells it, empty for
// [AssetLinkUnknown].
func gitlabLinkSent(t AssetLinkType) string {
	if t == AssetLinkUnknown {
		return ""
	}
	return t.String()
}

func (c *gitlabClient) createRelease(ctx context.Context, repo RepoRef, req *NewRelease) (Release, error) {
	const op = "CreateRelease"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Release{}, err
	}
	if err := checkNewRelease(req, gitlabReleaseTakes); err != nil {
		return Release{}, err
	}
	type link struct {
		Name       string `json:"name"`
		URL        string `json:"url"`
		DirectPath string `json:"direct_asset_path,omitempty"`
		LinkType   string `json:"link_type,omitempty"`
	}
	body := struct {
		ReleasedAt *time.Time `json:"released_at,omitempty"`
		Assets     *struct {
			Links []link `json:"links"`
		} `json:"assets,omitempty"`
		TagName     string   `json:"tag_name"`
		Name        string   `json:"name,omitempty"`
		Description string   `json:"description,omitempty"`
		Ref         string   `json:"ref,omitempty"`
		TagMessage  string   `json:"tag_message,omitempty"`
		Milestones  []string `json:"milestones,omitempty"`
	}{TagName: req.TagName, Name: req.Name, Description: req.Body, Ref: req.Target, TagMessage: req.TagMessage, Milestones: req.Milestones}
	if !req.ReleasedAt.IsZero() {
		at := req.ReleasedAt.UTC()
		body.ReleasedAt = &at
	}
	if len(req.AssetLinks) > 0 {
		body.Assets = &struct {
			Links []link `json:"links"`
		}{}
		for _, l := range req.AssetLinks {
			body.Assets.Links = append(body.Assets.Links, link{Name: l.Name, URL: l.URL, DirectPath: l.DirectPath, LinkType: gitlabLinkSent(l.LinkType)})
		}
	}
	path, err := transport.BuildPath(gitlabProjectRoute(repo, "/releases")...)
	if err != nil {
		return Release{}, err
	}
	var record gitlabwire.RestRelease
	if _, err := c.send(ctx, "POST /projects/{id}/releases", &transport.Request{Op: op, Method: http.MethodPost, Built: path, Body: body, Into: &record}); err != nil {
		return Release{}, err
	}
	return c.normalizeRelease(&record), nil
}

// normalizeRelease is the release record normalizer. Its kind follows
// app/models/release.rb:141-147: upcoming as the answer's upcoming_release
// says, historical where released_at is a whole second or more before
// created_at.
func (c *gitlabClient) normalizeRelease(r *gitlabwire.RestRelease) Release {
	out := Release{
		TagName: r.TagName, Name: r.Name, Body: r.Description, WebURL: r.Links.Self,
		CreatedAt: r.CreatedAt, PublishedAt: timeOf(r.ReleasedAt), Kind: ReleaseKindCurrent,
		ZipDownloads: CountUnknown, TarDownloads: CountUnknown,
	}
	switch {
	case r.UpcomingRelease:
		out.Kind = ReleaseKindUpcoming
	case r.ReleasedAt != nil && r.ReleasedAt.Unix() < r.CreatedAt.Unix():
		out.Kind = ReleaseKindHistorical
	}
	if r.Author != nil {
		out.Author = r.Author.Username
	}
	if r.Commit != nil {
		out.Target = r.Commit.ID
	}
	if len(r.Assets.Links) > 0 {
		out.Assets = make([]Asset, 0, len(r.Assets.Links))
	}
	for i := range r.Assets.Links {
		out.Assets = append(out.Assets, c.normalizeLink(&r.Assets.Links[i]))
	}
	return out
}

// normalizeLink is the release link record normalizer.
func (c *gitlabClient) normalizeLink(l *gitlabwire.RestReleaseLink) Asset {
	return Asset{
		Name: l.Name, DownloadURL: l.URL, Downloads: CountUnknown,
		LinkType: memberOf(c.core, "release link type (rest)", l.LinkType, gitlabLinkTypes),
	}
}

func (c *gitlabClient) listTags(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Tag], error) {
	const op = "ListTags"
	if err := gitlabCheckRepo(repo); err != nil {
		return Page[Tag]{}, err
	}
	set, err := gitlabListing(opts)
	if err == nil {
		err = tagListing(&set)
	}
	if err != nil {
		return Page[Tag]{}, err
	}
	ctx = call(ctx, c.core, op, tagVariant(&set))
	query, walk, err := c.restQuery(op, repo, &set)
	if err != nil {
		return Page[Tag]{}, err
	}
	if bounded, ok := c.unpagedList[Tag](walk.here()); ok {
		return bounded, nil
	}
	if set.TagPrefixSet {
		query.Set("search", "^"+tagPrefixSent(set.TagPrefix))
	}
	var rows []gitlabwire.RestTag
	resp, err := c.readListed(ctx, op, "GET /projects/{id}/repository/tags", gitlabProjectRoute(repo, "/repository/tags"), query, nil, &rows)
	if err != nil {
		return Page[Tag]{}, err
	}
	moved, err := c.listMoved(ctx, op, resp)
	if err != nil {
		return Page[Tag]{}, err
	}
	items := make([]Tag, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		t := Tag{Name: r.Name, Message: r.Message, Protected: r.Protected, CreatedAt: timeOf(r.CreatedAt)}
		if r.Commit != nil {
			t.Commit = r.Commit.ID
		}
		items = append(items, t)
	}
	if set.TagPrefixSet {
		items = prefixed(items, set.TagPrefix)
	}
	more, err := c.statesNext(ctx, op, resp, walk.page)
	if err != nil {
		return Page[Tag]{}, err
	}
	next := walk.next(more)
	return Page[Tag]{Items: items, Next: next, Partial: c.pagePartial(len(rows), next, walk.page), Moved: moved}, nil
}

func (c *gitlabClient) createTag(ctx context.Context, repo RepoRef, req *NewTag) (Tag, error) {
	const op = "CreateTag"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Tag{}, err
	}
	if err := checkNewTag(req); err != nil {
		return Tag{}, err
	}
	ref := req.Target
	if ref == "" {
		var project gitlabwire.RestProject
		resp, err := c.readJSON(ctx, op, "GET /projects/{id}", gitlabProjectRoute(repo, ""), &project)
		if err != nil {
			return Tag{}, err
		}
		if moved, err := c.listMoved(ctx, op, resp); err != nil || moved != nil {
			if err == nil {
				err = c.movedRead(ctx, op, resp, moved)
			}
			return Tag{}, err
		}
		ref = project.DefaultBranch
	}
	path, err := transport.BuildPath(gitlabProjectRoute(repo, "/repository/tags")...)
	if err != nil {
		return Tag{}, err
	}
	body := struct {
		TagName string `json:"tag_name"`
		Ref     string `json:"ref"`
		Message string `json:"message,omitempty"`
	}{req.Name, ref, req.Message}
	var record gitlabwire.RestTag
	if _, err := c.send(ctx, "POST /projects/{id}/repository/tags", &transport.Request{Op: op, Method: http.MethodPost, Built: path, Body: body, Into: &record}); err != nil {
		return Tag{}, err
	}
	out := Tag{Name: record.Name, Message: record.Message, Protected: record.Protected, CreatedAt: timeOf(record.CreatedAt)}
	if record.Commit != nil {
		out.Commit = record.Commit.ID
	}
	return out, nil
}

func (c *gitlabClient) deleteTag(ctx context.Context, repo RepoRef, name string) error {
	const op = "DeleteTag"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return err
	}
	if err := checkTagName(name); err != nil {
		return err
	}
	path, err := transport.BuildPath(append(gitlabProjectRoute(repo, "/repository/tags/"), transport.Ref(name))...)
	if err != nil {
		return err
	}
	_, err = c.send(ctx, "DELETE /projects/{id}/repository/tags/{tag}", &transport.Request{Op: op, Method: http.MethodDelete, Built: path})
	return err
}

func (c *gitlabClient) editRelease(ctx context.Context, repo RepoRef, tag string, req *ReleaseEdit) (Release, error) {
	const op = "EditRelease"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Release{}, err
	}
	if err := checkReleaseEdit(tag, req, gitlabReleaseTakes); err != nil {
		return Release{}, err
	}
	body := struct {
		Name        *string    `json:"name,omitempty"`
		Description *string    `json:"description,omitempty"`
		ReleasedAt  *time.Time `json:"released_at,omitempty"`
		Milestones  *[]string  `json:"milestones,omitempty"`
	}{Name: req.Name, Description: req.Body, Milestones: req.Milestones}
	if req.ReleasedAt != nil {
		at := req.ReleasedAt.UTC()
		body.ReleasedAt = &at
	}
	path, err := transport.BuildPath(append(gitlabProjectRoute(repo, "/releases/"), transport.Ref(tag))...)
	if err != nil {
		return Release{}, err
	}
	var record gitlabwire.RestRelease
	if _, err := c.send(ctx, "PUT /projects/{id}/releases/{tag}", &transport.Request{Op: op, Method: http.MethodPut, Built: path, Body: body, Into: &record}); err != nil {
		return Release{}, err
	}
	return c.normalizeRelease(&record), nil
}

func (c *gitlabClient) deleteRelease(ctx context.Context, repo RepoRef, tag string) error {
	const op = "DeleteRelease"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return err
	}
	if err := checkTagName(tag); err != nil {
		return err
	}
	path, err := transport.BuildPath(append(gitlabProjectRoute(repo, "/releases/"), transport.Ref(tag))...)
	if err != nil {
		return err
	}
	_, err = c.send(ctx, "DELETE /projects/{id}/releases/{tag}", &transport.Request{Op: op, Method: http.MethodDelete, Built: path})
	return err
}

// gitlabAssetTakes is the asset inputs GitLab's release link creation takes
// (lib/api/release/links.rb:58-69): a link alone, its release assets being
// links.
var gitlabAssetTakes = assetTakes{link: true, linkDetail: true}

func (c *gitlabClient) addReleaseAsset(ctx context.Context, repo RepoRef, tag string, req *NewAsset) (Asset, error) {
	const op = "AddReleaseAsset"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return Asset{}, err
	}
	if err := checkNewAsset(tag, req, gitlabAssetTakes); err != nil {
		return Asset{}, err
	}
	path, err := transport.BuildPath(append(gitlabProjectRoute(repo, "/releases/"), transport.Ref(tag), transport.Literal("/assets/links"))...)
	if err != nil {
		return Asset{}, err
	}
	body := struct {
		Name       string `json:"name"`
		URL        string `json:"url"`
		DirectPath string `json:"direct_asset_path,omitempty"`
		LinkType   string `json:"link_type,omitempty"`
	}{req.Name, req.URL, req.DirectPath, gitlabLinkSent(req.LinkType)}
	var record gitlabwire.RestReleaseLink
	if _, err := c.send(ctx, "POST /projects/{id}/releases/{tag}/assets/links", &transport.Request{Op: op, Method: http.MethodPost, Built: path, Body: body, Into: &record}); err != nil {
		return Asset{}, err
	}
	return c.normalizeLink(&record), nil
}

func (c *gitlabClient) deleteReleaseAsset(ctx context.Context, repo RepoRef, tag, name string) error {
	const op = "DeleteReleaseAsset"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckRepo(repo); err != nil {
		return err
	}
	if err := checkAssetDelete(tag, name); err != nil {
		return err
	}
	var record gitlabwire.RestRelease
	resp, err := c.readJSON(ctx, op, "GET /projects/{id}/releases/{tag}",
		append(gitlabProjectRoute(repo, "/releases/"), transport.Ref(tag)), &record)
	if err != nil {
		return err
	}
	moved, err := c.listMoved(ctx, op, resp)
	if err != nil {
		return err
	}
	if moved != nil {
		return c.movedRead(ctx, op, resp, moved)
	}
	links := record.Assets.Links
	names := make([]string, len(links))
	for i := range links {
		names[i] = links[i].Name
	}
	at, err := assetNamed(ctx, c.core, op, names, name)
	if err != nil {
		return err
	}
	if links[at].ID <= 0 {
		return c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeValidation, codes.KindUpstream, "the release read answered a link with no id")
	}
	path, err := transport.BuildPath(append(gitlabProjectRoute(repo, "/releases/"), transport.Ref(tag),
		transport.Literal("/assets/links/"+strconv.FormatInt(links[at].ID, 10)))...)
	if err != nil {
		return err
	}
	_, err = c.send(ctx, "DELETE /projects/{id}/releases/{tag}/assets/links/{link_id}", &transport.Request{Op: op, Method: http.MethodDelete, Built: path})
	return err
}
