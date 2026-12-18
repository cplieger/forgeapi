package giteatest

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Release is one release a [Fake] serves
// (gitea-src modules/structs/release.go:11-44,
// forgejo-src modules/structs/release.go:12-31).
type Release struct {
	CreatedAt time.Time
	// PublishedAt is a draft's zero time.
	PublishedAt time.Time
	TagName     string
	// Target is the branch or commit the tag is made at.
	Target string
	Name   string
	Body   string
	// Author is the publisher's login.
	Author     string
	Assets     []Asset
	ID         int64
	Draft      bool
	Prerelease bool
	// HideArchiveLinks and the archive counts are Forgejo's alone.
	HideArchiveLinks bool
	ZipDownloads     int64
	TarDownloads     int64
}

// Asset is one attachment of a [Release]
// (gitea-src modules/structs/attachment.go:12-28).
type Asset struct {
	CreatedAt time.Time
	Name      string
	UUID      string
	// ExternalURL makes it a Forgejo external link.
	ExternalURL   string
	ID            int64
	Size          int64
	DownloadCount int64
}

// Tag is one tag of a repository
// (gitea-src modules/structs/repo_tag.go:9-22).
type Tag struct {
	CreatedAt time.Time
	Name      string
	// Message is an annotated tag's message, empty for a lightweight one.
	Message string
	Commit  string
}

// Releases is the release and tag state a [Fake] serves, by repository
// "owner/name".
type Releases struct {
	f        *Fake
	releases map[string][]Release
	tags     map[string][]Tag
	mu       sync.Mutex
}

// Add adds a copy of rel to repository repo.
func (s *Releases) Add(repo string, rel *Release) {
	held := *rel
	held.Assets = slices.Clone(rel.Assets)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.releases == nil {
		s.releases = map[string][]Release{}
	}
	s.releases[repo] = append(s.releases[repo], held)
	s.f.mu.Lock()
	s.f.lastID = max(s.f.lastID, rel.ID)
	for _, a := range rel.Assets {
		s.f.lastID = max(s.f.lastID, a.ID)
	}
	s.f.mu.Unlock()
}

// AddTag adds a copy of tag to repository repo.
func (s *Releases) AddTag(repo string, tag *Tag) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tags == nil {
		s.tags = map[string][]Tag{}
	}
	s.tags[repo] = append(s.tags[repo], *tag)
}

// Release is the release of repo tagged tag as the fake holds it now,
// false where it holds none.
func (s *Releases) Release(repo, tag string) (Release, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.releases[repo], func(rel Release) bool { return rel.TagName == tag })
	if i < 0 {
		return Release{}, false
	}
	out := s.releases[repo][i]
	out.Assets = slices.Clone(out.Assets)
	return out, true
}

// Tags is repo's tags as the fake holds them now.
func (s *Releases) Tags(repo string) []Tag {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.tags[repo])
}

// tagCommits takes s.mu alone: a reader takes it before Checks.mu, never
// under it.
func (s *Releases) tagCommits(repo string) map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.tags[repo]))
	for _, t := range s.tags[repo] {
		out[t.Name] = t.Commit
	}
	return out
}

func (s *Releases) routes(m *seam.Mux) {
	const base = "/repos/{owner}/{repo}/releases"
	in := s.f.inRepo
	m.HandleFunc("GET "+base, in(s.list))
	m.HandleFunc("POST "+base, s.f.writing(in(s.create)))
	m.HandleFunc("GET "+base+"/latest", in(s.latest))
	m.HandleFunc("GET "+base+"/tags/{tag}", in(s.withTag(s.read)))
	m.HandleFunc("DELETE "+base+"/tags/{tag}", authed(in(s.withTag(s.remove))))
	m.HandleFunc("PATCH "+base+"/{id}", authed(in(s.withID(s.edit))))
	m.HandleFunc("POST "+base+"/{id}/assets", authed(in(s.withID(s.upload))))
	m.HandleFunc("DELETE "+base+"/{id}/assets/{attachment_id}", authed(in(s.withID(s.deleteAsset))))
	m.HandleFunc("GET /repos/{owner}/{repo}/tags", in(s.listTags))
	m.HandleFunc("POST /repos/{owner}/{repo}/tags", s.f.writing(in(s.createTag)))
	m.HandleFunc("DELETE /repos/{owner}/{repo}/tags/{tag...}", s.f.writing(in(s.deleteTag)))
}

// visible reports whether r reads rel: a draft only under a token.
func visible(r *http.Request, rel *Release) bool { return !rel.Draft || authorized(r) }

// list answers the repository's releases newest first
// (gitea-src routers/api/v1/repo/release.go ListReleases).
func (s *Releases) list(w http.ResponseWriter, r *http.Request, repo string) {
	s.mu.Lock()
	held := s.releases[repo]
	rows := make([]map[string]any, 0, len(held))
	for i := len(held) - 1; i >= 0; i-- {
		if visible(r, &held[i]) {
			rows = append(rows, s.record(repo, &held[i]))
		}
	}
	s.mu.Unlock()
	send(w, paged(w, r, rows))
}

// latest answers the newest release that is neither a draft nor a
// prerelease, 404 where none (gitea-src routers/api/v1/api.go:1398).
func (s *Releases) latest(w http.ResponseWriter, _ *http.Request, repo string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	held := s.releases[repo]
	for i := len(held) - 1; i >= 0; i-- {
		if !held[i].Draft && !held[i].Prerelease {
			send(w, s.record(repo, &held[i]))
			return
		}
	}
	notFound(w)
}

// withTag answers the release the route's tag names to next with s.mu
// held, 404 where none.
func (s *Releases) withTag(next func(http.ResponseWriter, *http.Request, string, int)) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, repo string) {
		s.mu.Lock()
		defer s.mu.Unlock()
		i := slices.IndexFunc(s.releases[repo], func(rel Release) bool { return rel.TagName == r.PathValue("tag") })
		if i < 0 || !visible(r, &s.releases[repo][i]) {
			notFound(w)
			return
		}
		next(w, r, repo, i)
	}
}

// withID answers the release of the route's id to next with s.mu held,
// 404 where none.
func (s *Releases) withID(next func(http.ResponseWriter, *http.Request, string, int)) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, repo string) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		s.mu.Lock()
		defer s.mu.Unlock()
		i := slices.IndexFunc(s.releases[repo], func(rel Release) bool { return err == nil && rel.ID == id })
		if i < 0 {
			notFound(w)
			return
		}
		next(w, r, repo, i)
	}
}

func (s *Releases) read(w http.ResponseWriter, _ *http.Request, repo string, i int) {
	send(w, s.record(repo, &s.releases[repo][i]))
}

// create adds a release by the fake's user, its tag made at the revision
// the target names, the default branch where none is named, where the
// repository lacks it; a release of that tag answers 409, a target naming
// no commit 404 (gitea-src routers/api/v1/repo/release.go:241-275,
// services/release/release.go:104 GetCommit).
func (s *Releases) create(w http.ResponseWriter, r *http.Request, repo string) {
	var body struct {
		TagName          string `json:"tag_name"`
		TagMessage       string `json:"tag_message"`
		Target           string `json:"target_commitish"`
		Name             string `json:"name"`
		Body             string `json:"body"`
		Draft            bool   `json:"draft"`
		Prerelease       bool   `json:"prerelease"`
		HideArchiveLinks bool   `json:"hide_archive_links"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.TagName == "" {
		apiError(w, http.StatusUnprocessableEntity, "[TagName]: Required")
		return
	}
	if body.Target == "" {
		owner, name, _ := strings.Cut(repo, "/")
		x, _ := s.f.Repo(owner, name)
		body.Target = x.DefaultBranch
	}
	now, login, id, refs := s.f.now(), s.f.login(), s.f.nextID(), s.f.headsOf(repo)
	s.f.Checks.mu.Lock()
	c, ok := s.f.Checks.revisions(repo, refs).Revision(body.Target)
	s.f.Checks.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.releases[repo], func(rel Release) bool { return rel.TagName == body.TagName }) {
		apiError(w, http.StatusConflict, "release tag already exist [tag_name: "+body.TagName+"]")
		return
	}
	tagged := slices.ContainsFunc(s.tags[repo], func(t Tag) bool { return t.Name == body.TagName })
	if !tagged && !ok {
		apiError(w, http.StatusNotFound, "target not found")
		return
	}
	if !tagged {
		s.addTag(repo, Tag{Name: body.TagName, Commit: c.SHA, Message: body.TagMessage, CreatedAt: now})
	}
	rel := Release{
		ID: id, TagName: body.TagName, Target: body.Target, Name: body.Name, Body: body.Body, Author: login, CreatedAt: now,
		Draft: body.Draft, Prerelease: body.Prerelease, HideArchiveLinks: body.HideArchiveLinks && s.f.forgejo(),
	}
	if !rel.Draft {
		rel.PublishedAt = now
	}
	if s.releases == nil {
		s.releases = map[string][]Release{}
	}
	s.releases[repo] = append(s.releases[repo], rel)
	sendAt(w, http.StatusCreated, s.record(repo, &rel))
}

// addTag adds t; s.mu is held.
func (s *Releases) addTag(repo string, t Tag) {
	if s.tags == nil {
		s.tags = map[string][]Tag{}
	}
	s.tags[repo] = append(s.tags[repo], t)
}

// edit writes the fields the body names, a draft's publication stamped
// when it is published (gitea-src routers/api/v1/api.go:1401,
// modules/structs/release.go:65-78).
func (s *Releases) edit(w http.ResponseWriter, r *http.Request, repo string, i int) {
	var body struct {
		TagName          *string `json:"tag_name"`
		Target           *string `json:"target_commitish"`
		Name             *string `json:"name"`
		Body             *string `json:"body"`
		Draft            *bool   `json:"draft"`
		Prerelease       *bool   `json:"prerelease"`
		HideArchiveLinks *bool   `json:"hide_archive_links"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil {
		apiError(w, http.StatusUnprocessableEntity, "the body is no release edit")
		return
	}
	rel := &s.releases[repo][i]
	for field, value := range map[*string]*string{&rel.TagName: body.TagName, &rel.Target: body.Target, &rel.Name: body.Name, &rel.Body: body.Body} {
		if value != nil {
			*field = *value
		}
	}
	if body.Draft != nil {
		rel.Draft = *body.Draft
	}
	if body.Prerelease != nil {
		rel.Prerelease = *body.Prerelease
	}
	if body.HideArchiveLinks != nil && s.f.forgejo() {
		rel.HideArchiveLinks = *body.HideArchiveLinks
	}
	if !rel.Draft && rel.PublishedAt.IsZero() {
		rel.PublishedAt = s.f.now()
	}
	send(w, s.record(repo, rel))
}

// remove deletes the release, keeping its tag, and answers 204
// (gitea-src routers/api/v1/api.go:1414).
func (s *Releases) remove(w http.ResponseWriter, _ *http.Request, repo string, i int) {
	s.releases[repo] = slices.Delete(s.releases[repo], i, i+1)
	noContent(w)
}

// upload adds an attachment of the request's bytes, raw or a multipart
// form's attachment, or on Forgejo the form's external_url, under the
// query's name, answering it 201; no name answers 400
// (gitea-src routers/api/v1/repo/release_attachment.go:219-260,
// forgejo-src routers/api/v1/repo/release_attachment.go:218-260).
func (s *Releases) upload(w http.ResponseWriter, r *http.Request, repo string, i int) {
	name, size, external := r.URL.Query().Get(keyName), int64(0), ""
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			apiError(w, http.StatusBadRequest, err.Error())
			return
		}
		switch file, header, err := r.FormFile("attachment"); {
		case err == nil:
			size = header.Size
			_ = file.Close()
			if name == "" {
				name = header.Filename
			}
		case s.f.forgejo() && r.FormValue("external_url") != "":
			external = r.FormValue("external_url")
		default:
			apiError(w, http.StatusBadRequest, "no attachment")
			return
		}
	} else {
		content, err := io.ReadAll(r.Body)
		if err != nil {
			apiError(w, http.StatusBadRequest, err.Error())
			return
		}
		size = int64(len(content))
	}
	if name == "" {
		apiError(w, http.StatusBadRequest, "Could not determine name of attachment.")
		return
	}
	id := s.f.nextID()
	a := Asset{ID: id, Name: name, Size: size, ExternalURL: external, UUID: "0b8a7e2c-3f1d-4c5e-9a6b-" + strconv.FormatInt(1e11+id, 10)[:12], CreatedAt: s.f.now()}
	rel := &s.releases[repo][i]
	rel.Assets = append(rel.Assets, a)
	sendAt(w, http.StatusCreated, s.assetRecord(repo, rel, &a))
}

// deleteAsset removes the attachment of that id and answers 204, 404
// where the release carries none
// (gitea-src routers/api/v1/api.go:1408).
func (s *Releases) deleteAsset(w http.ResponseWriter, r *http.Request, repo string, i int) {
	id, err := strconv.ParseInt(r.PathValue("attachment_id"), 10, 64)
	rel := &s.releases[repo][i]
	j := slices.IndexFunc(rel.Assets, func(a Asset) bool { return err == nil && a.ID == id })
	if j < 0 {
		notFound(w)
		return
	}
	rel.Assets = slices.Delete(rel.Assets, j, j+1)
	noContent(w)
}

func (s *Releases) assetRecord(repo string, rel *Release, a *Asset) map[string]any {
	download := s.f.WebURL() + "/" + repo + "/releases/download/" + rel.TagName + "/" + a.Name
	rec := map[string]any{
		keyID: a.ID, keyName: a.Name, "size": a.Size, "download_count": a.DownloadCount, keyCreatedAt: stamp(a.CreatedAt),
		"uuid": a.UUID, "browser_download_url": download,
	}
	if s.f.forgejo() {
		rec["type"] = "attachment"
		if a.ExternalURL != "" {
			rec["type"], rec["browser_download_url"] = "external", a.ExternalURL
		}
	}
	return rec
}

// record is rel as the release record answers it, Forgejo's archive
// fields beside; s.mu is held.
func (s *Releases) record(repo string, rel *Release) map[string]any {
	assets := make([]map[string]any, 0, len(rel.Assets))
	for i := range rel.Assets {
		assets = append(assets, s.assetRecord(repo, rel, &rel.Assets[i]))
	}
	api := s.f.APIURL() + "/repos/" + repo + "/releases/" + strconv.FormatInt(rel.ID, 10)
	rec := map[string]any{
		keyID: rel.ID, keyTagName: rel.TagName, "target_commitish": rel.Target, keyName: rel.Name, keyBody: rel.Body,
		keyURL: api, keyWebURL: s.f.WebURL() + "/" + repo + "/releases/tag/" + rel.TagName,
		"tarball_url": s.f.WebURL() + "/" + repo + "/archive/" + rel.TagName + ".tar.gz",
		"zipball_url": s.f.WebURL() + "/" + repo + "/archive/" + rel.TagName + ".zip", "upload_url": api + "/assets",
		keyDraft: rel.Draft, "prerelease": rel.Prerelease, keyCreatedAt: stamp(rel.CreatedAt), "published_at": stamp(rel.PublishedAt),
		"author": s.f.person(rel.Author), keyAssets: assets,
	}
	if s.f.forgejo() {
		rec["hide_archive_links"] = rel.HideArchiveLinks
		rec["archive_download_count"] = map[string]any{"zip": rel.ZipDownloads, "tar_gz": rel.TarDownloads}
	}
	return rec
}

// listTags answers the repository's tags
// (gitea-src routers/api/v1/api.go:1328).
func (s *Releases) listTags(w http.ResponseWriter, r *http.Request, repo string) {
	s.mu.Lock()
	rows := make([]map[string]any, 0, len(s.tags[repo]))
	for i := range s.tags[repo] {
		rows = append(rows, s.tagRecord(repo, &s.tags[repo][i]))
	}
	s.mu.Unlock()
	send(w, paged(w, r, rows))
}

func (s *Releases) tagRecord(repo string, t *Tag) map[string]any {
	id := t.Commit
	if t.Message != "" {
		id = strings.Repeat("a", 40)
	}
	message := t.Message
	if message != "" && s.f.gitea28() {
		message += "\n" // Gitea 28 answers the message as git stores it (measured on 28.0.0)
	}
	return map[string]any{
		keyName: t.Name, keyMessage: message, keyID: id,
		keyCommit:     map[string]any{keySHA: t.Commit, keyURL: s.f.APIURL() + "/repos/" + repo + "/git/commits/" + t.Commit, keyCreated: stamp(t.CreatedAt)},
		"zipball_url": s.f.WebURL() + "/" + repo + "/archive/" + t.Name + ".zip",
		"tarball_url": s.f.WebURL() + "/" + repo + "/archive/" + t.Name + ".tar.gz",
	}
}

// createTag adds a tag at the revision target names, another tag
// included, the default branch where none is named, answering it 201; an
// existing tag answers 409 and a target naming no commit 404 (gitea-src
// routers/api/v1/repo/tag.go:200-215 reads the target through GetCommit,
// which takes any revision though modules/structs/repo_tag.go:53-61 names
// a commit or a branch).
func (s *Releases) createTag(w http.ResponseWriter, r *http.Request, repo string) {
	var body struct {
		TagName string `json:"tag_name"`
		Message string `json:"message"`
		Target  string `json:"target"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.TagName == "" {
		apiError(w, http.StatusUnprocessableEntity, "[TagName]: Required")
		return
	}
	if body.Target == "" {
		owner, name, _ := strings.Cut(repo, "/")
		x, _ := s.f.Repo(owner, name)
		body.Target = x.DefaultBranch
	}
	refs := s.f.headsOf(repo)
	s.f.Checks.mu.Lock()
	c, ok := s.f.Checks.revisions(repo, refs).Revision(body.Target)
	s.f.Checks.mu.Unlock()
	if !ok {
		apiError(w, http.StatusNotFound, "target not found: "+body.Target)
		return
	}
	now := s.f.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.tags[repo], func(t Tag) bool { return t.Name == body.TagName }) {
		apiError(w, http.StatusConflict, "tag already exists")
		return
	}
	t := Tag{Name: body.TagName, Commit: c.SHA, Message: body.Message, CreatedAt: now}
	s.addTag(repo, t)
	sendAt(w, http.StatusCreated, s.tagRecord(repo, &t))
}

// deleteTag removes the tag and answers 204; a tag a release holds
// answers 409 and none 404 (gitea-src routers/api/v1/repo/tag.go:262-288).
func (s *Releases) deleteTag(w http.ResponseWriter, r *http.Request, repo string) {
	name := r.PathValue("tag")
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.tags[repo], func(t Tag) bool { return t.Name == name })
	switch {
	case i < 0:
		notFound(w)
	case slices.ContainsFunc(s.releases[repo], func(rel Release) bool { return rel.TagName == name }):
		apiError(w, http.StatusConflict, "a tag attached to a release cannot be deleted directly")
	default:
		s.tags[repo] = slices.Delete(s.tags[repo], i, i+1)
		noContent(w)
	}
}
