package gitlabtest

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Release is one release a [Fake] serves
// (gitlab-src lib/api/entities/release.rb:8-47,
// basic_release_details.rb).
type Release struct {
	CreatedAt  time.Time
	ReleasedAt time.Time
	TagName    string
	Name       string
	// Description is the release notes.
	Description string
	// Commit is the tagged commit's id.
	Commit string
	// Author is the username that made it.
	Author string
	Links  []Link
}

// Link is one asset link of a [Release]
// (gitlab-src lib/api/entities/releases/link.rb:7-21).
type Link struct {
	Name            string
	URL             string
	DirectAssetPath string
	// LinkType is "other", "runbook", "image" or "package".
	LinkType string
	ID       int64
}

// Tag is one tag of a project
// (gitlab-src lib/api/entities/tag.rb:8-30).
type Tag struct {
	CreatedAt time.Time
	Name      string
	// Message is an annotated tag's message, empty for a lightweight tag.
	Message string
	// Target is the tag object's id for an annotated tag, else Commit.
	Target    string
	Commit    string
	Protected bool
}

// Releases is the release and tag state a [Fake] serves, by project id.
type Releases struct {
	f        *Fake
	releases map[int64][]Release
	tags     map[int64][]Tag
	mu       sync.Mutex
}

// Add adds a copy of rel to project projectID.
func (s *Releases) Add(projectID int64, rel *Release) {
	held := *rel
	held.Links = slices.Clone(rel.Links)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.releases == nil {
		s.releases = map[int64][]Release{}
	}
	s.releases[projectID] = append(s.releases[projectID], held)
	s.f.mu.Lock()
	for _, l := range rel.Links {
		s.f.lastID = max(s.f.lastID, l.ID)
	}
	s.f.mu.Unlock()
}

// AddTag adds tag to project projectID.
func (s *Releases) AddTag(projectID int64, tag *Tag) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tags == nil {
		s.tags = map[int64][]Tag{}
	}
	s.tags[projectID] = append(s.tags[projectID], *tag)
}

// Release is the release of project projectID tagged tag as the fake holds
// it now, false where it holds none.
func (s *Releases) Release(projectID int64, tag string) (Release, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.releases[projectID], func(rel Release) bool { return rel.TagName == tag })
	if i < 0 {
		return Release{}, false
	}
	out := s.releases[projectID][i]
	out.Links = slices.Clone(out.Links)
	return out, true
}

// Tags is project projectID's tags as the fake holds them now.
func (s *Releases) Tags(projectID int64) []Tag {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.tags[projectID])
}

// tagCommits takes s.mu alone: a reader takes it before Pipelines.mu,
// never under it.
func (s *Releases) tagCommits(projectID int64) map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return tagIndex(s.tags[projectID])
}

func tagIndex(tags []Tag) map[string]string {
	out := make(map[string]string, len(tags))
	for _, t := range tags {
		out[t.Name] = t.Commit
	}
	return out
}

func (s *Releases) routes(m *seam.Mux) {
	const one = "/projects/{id}/releases/{tag_name}"
	in := s.f.inProject
	m.HandleFunc("GET /projects/{id}/releases", in(s.list))
	m.HandleFunc("POST /projects/{id}/releases", s.f.writing(in(s.create)))
	m.HandleFunc("GET "+one, in(s.withRelease(s.read)))
	m.HandleFunc("GET /projects/{id}/repository/tags", in(s.listTags))
}

// list answers the project's releases by released_at, or created_at where
// order_by names it, newest first unless sort=asc
// (gitlab-src lib/api/releases.rb:112, :30-60,
// app/finders/releases_finder.rb).
func (s *Releases) list(w http.ResponseWriter, r *http.Request, p project) {
	q := r.URL.Query()
	byCreated, ascending := q.Get("order_by") == "created_at", q.Get("sort") == sortAsc
	s.mu.Lock()
	held := slices.Clone(s.releases[p.id])
	s.mu.Unlock()
	slices.SortStableFunc(held, func(a, b Release) int {
		at, bt := a.ReleasedAt, b.ReleasedAt
		if byCreated {
			at, bt = a.CreatedAt, b.CreatedAt
		}
		if ascending {
			return at.Compare(bt)
		}
		return bt.Compare(at)
	})
	rows := make([]map[string]any, 0, len(held))
	for i := range held {
		rows = append(rows, s.record(p, &held[i]))
	}
	send(w, paged(w, r, rows))
}

// withRelease answers the route's release to next with s.mu held, 404 "Not
// Found" where the project holds none (gitlab-src lib/api/releases.rb:152).
func (s *Releases) withRelease(next func(http.ResponseWriter, *http.Request, project, int)) func(http.ResponseWriter, *http.Request, project) {
	return func(w http.ResponseWriter, r *http.Request, p project) {
		s.mu.Lock()
		defer s.mu.Unlock()
		i := slices.IndexFunc(s.releases[p.id], func(rel Release) bool { return rel.TagName == r.PathValue(keyTagName) })
		if i < 0 {
			notFound(w, "")
			return
		}
		next(w, r, p, i)
	}
}

func (s *Releases) read(w http.ResponseWriter, _ *http.Request, p project, i int) {
	send(w, s.record(p, &s.releases[p.id][i]))
}

// linkBody is an asset link's create body
// (gitlab-src lib/api/release_links.rb:73).
type linkBody struct {
	Name            string `json:"name"`
	URL             string `json:"url"`
	DirectAssetPath string `json:"direct_asset_path"`
	LinkType        string `json:"link_type"`
}

func (s *Releases) linkOf(body *linkBody) Link {
	kind := body.LinkType
	if kind == "" {
		kind = "other"
	}
	return Link{ID: s.f.nextID(), Name: body.Name, URL: body.URL, DirectAssetPath: body.DirectAssetPath, LinkType: kind}
}

// create adds a release by the fake's user, its tag made at ref where the
// project lacks it, released now unless released_at names a time, with
// the asset links it names; 409 where the tag already has a release, 422
// where its tag is missing and no ref names one
// (gitlab-src lib/api/releases.rb:309, app/services/releases/create_service.rb:9,:42).
func (s *Releases) create(w http.ResponseWriter, r *http.Request, p project) {
	var body struct {
		ReleasedAt *time.Time `json:"released_at"`
		TagName    string     `json:"tag_name"`
		Name       string     `json:"name"`
		Desc       string     `json:"description"`
		Ref        string     `json:"ref"`
		TagMessage string     `json:"tag_message"`
		Assets     struct {
			Links []linkBody `json:"links"`
		} `json:"assets"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.TagName == "" {
		sendAt(w, http.StatusBadRequest, map[string]any{keyError: "tag_name is missing"})
		return
	}
	now, login := s.f.now(), s.f.login()
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.releases[p.id], func(rel Release) bool { return rel.TagName == body.TagName }) {
		apiError(w, http.StatusConflict, "Release already exists")
		return
	}
	t, tagged := s.tagNamed(p.id, body.TagName)
	if !tagged {
		if body.Ref == "" {
			apiError(w, http.StatusUnprocessableEntity, "Ref is not specified")
			return
		}
		var ok bool
		if t, ok = s.makeTag(p, s.f.Pipelines.revisions(p, tagIndex(s.tags[p.id])), tagRequest{name: body.TagName, ref: body.Ref, message: body.TagMessage}, now); !ok {
			apiError(w, http.StatusBadRequest, "Target "+body.Ref+" is invalid")
			return
		}
	}
	rel := Release{TagName: body.TagName, Name: body.Name, Description: body.Desc, Commit: t.Commit, Author: login, CreatedAt: now, ReleasedAt: now}
	if body.Name == "" {
		rel.Name = body.TagName
	}
	if body.ReleasedAt != nil {
		rel.ReleasedAt = body.ReleasedAt.UTC()
	}
	for i := range body.Assets.Links {
		rel.Links = append(rel.Links, s.linkOf(&body.Assets.Links[i]))
	}
	if s.releases == nil {
		s.releases = map[int64][]Release{}
	}
	s.releases[p.id] = append(s.releases[p.id], rel)
	sendAt(w, http.StatusCreated, s.record(p, &rel))
}

func (s *Releases) linkRecord(p project, rel *Release, l *Link) map[string]any {
	direct := l.URL
	if l.DirectAssetPath != "" {
		direct = s.f.WebURL() + "/" + p.path + "/-/releases/" + rel.TagName + "/downloads" + l.DirectAssetPath
	}
	return map[string]any{keyID: l.ID, keyName: l.Name, keyURL: l.URL, "direct_asset_url": direct, "link_type": l.LinkType}
}

// record is rel as Entities::Release answers it, upcoming where released
// after now; s.mu is held.
func (s *Releases) record(p project, rel *Release) map[string]any {
	links := make([]map[string]any, 0, len(rel.Links))
	for i := range rel.Links {
		links = append(links, s.linkRecord(p, rel, &rel.Links[i]))
	}
	page := s.f.WebURL() + "/" + p.path + "/-/releases/" + rel.TagName
	return map[string]any{
		keyTagName: rel.TagName, keyName: rel.Name, keyDescription: rel.Description, keyCreatedAt: stamp(rel.CreatedAt),
		"released_at": stamp(rel.ReleasedAt), "upcoming_release": rel.ReleasedAt.After(time.Now()), keyAuthor: s.f.person(rel.Author),
		keyCommit: s.f.commitRecord(p, &Commit{SHA: rel.Commit}), "tag_path": "/" + p.path + "/-/tags/" + rel.TagName,
		"assets": map[string]any{keyCount: len(links), "sources": []any{}, "links": links},
		keyLinks: map[string]any{keySelf: page},
	}
}

// tagNamed is the project's tag name; s.mu is held.
func (s *Releases) tagNamed(projectID int64, name string) (Tag, bool) {
	i := slices.IndexFunc(s.tags[projectID], func(t Tag) bool { return t.Name == name })
	if i < 0 {
		return Tag{}, false
	}
	return s.tags[projectID][i], true
}

type tagRequest struct {
	name, ref, message string
}

// makeTag runs with s.mu held. A tag's ref may name a commit, another tag
// or a branch (https://docs.gitlab.com/api/tags/#create-a-tag: "Create a tag
// from a commit SHA, another tag name, or branch name").
func (s *Releases) makeTag(p project, revs seam.Revisions[Commit], req tagRequest, now time.Time) (Tag, bool) {
	c, ok := revs.Revision(req.ref)
	if !ok {
		return Tag{}, false
	}
	t := Tag{Name: req.name, Commit: c.SHA, Target: c.SHA, Message: req.message, CreatedAt: now}
	if req.message != "" {
		t.Target = strings.Repeat("a", 40)
	}
	if s.tags == nil {
		s.tags = map[int64][]Tag{}
	}
	s.tags[p.id] = append(s.tags[p.id], t)
	return t, true
}

// listTags answers the project's tags, those whose name starts with the
// search's text after a leading ^ (gitlab-src lib/api/tags.rb:56,
// doc/api/tags.md "search").
func (s *Releases) listTags(w http.ResponseWriter, r *http.Request, p project) {
	prefix, anchored := strings.CutPrefix(r.URL.Query().Get("search"), "^")
	send(w, paged(w, r, s.tagRows(p, func(name string) bool {
		return anchored && strings.HasPrefix(name, prefix) || !anchored && strings.Contains(name, prefix)
	})))
}

// tagRows is the record of each of the project's tags whose name keep
// admits. It takes the commit snapshot under s.mu, so a tag created meanwhile
// is never paired with a snapshot older than its commit.
func (s *Releases) tagRows(p project, keep func(string) bool) []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	revs := s.f.Pipelines.revisions(p, nil)
	var rows []map[string]any
	for i := range s.tags[p.id] {
		if t := &s.tags[p.id][i]; keep(t.Name) {
			rows = append(rows, s.tagRecord(p, t, revs))
		}
	}
	return rows
}

// tagRecord runs with s.mu held.
func (s *Releases) tagRecord(p project, t *Tag, revs seam.Revisions[Commit]) map[string]any {
	var release any
	if i := slices.IndexFunc(s.releases[p.id], func(rel Release) bool { return rel.TagName == t.Name }); i >= 0 {
		release = map[string]any{keyTagName: t.Name, keyDescription: s.releases[p.id][i].Description}
	}
	c, ok := revs.Commit(t.Commit)
	if !ok {
		c = Commit{SHA: t.Commit}
	}
	return map[string]any{
		keyName: t.Name, keyMessage: nullable(t.Message), "target": t.Target, keyCommit: s.f.commitRecord(p, &c),
		"release": release, "protected": t.Protected, keyCreatedAt: stamp(t.CreatedAt),
	}
}
