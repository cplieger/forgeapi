package githubtest

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Release is one release as GitHub's release routes answer it
// (https://docs.github.com/en/rest/releases/releases).
type Release struct {
	CreatedAt time.Time
	// PublishedAt is the zero time answered as null, a draft's.
	PublishedAt time.Time
	UpdatedAt   time.Time
	TagName     string
	Target      string
	Name        string
	Body        string
	Author      string
	Assets      []Asset
	ID          int64
	Draft       bool
	Prerelease  bool
	Immutable   bool
	// Latest marks the release the latest route answers; where none is
	// marked, the newest by creation that is neither a draft nor a
	// prerelease.
	Latest bool
}

// Asset is one file a [Release] carries
// (https://docs.github.com/en/rest/releases/assets).
type Asset struct {
	CreatedAt     time.Time
	UpdatedAt     time.Time
	Name          string
	Label         string
	ContentType   string
	ID            int64
	Size          int64
	DownloadCount int
}

// Tag is one tag of a repository. Annotated makes it a tag object, whose
// matching-refs row names the object rather than Commit, and Message is
// that object's message.
type Tag struct {
	Name      string
	Commit    string
	Annotated bool
}

// tagObject is the tag object id the ref of an annotated tag names.
const tagObject = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// Releases is the release and tag state a [Fake] serves.
type Releases struct {
	f        *Fake
	releases map[string][]Release
	tags     map[string][]Tag
	mu       sync.Mutex
	lastID   int64
}

// Add adds a copy of release to repository repo, "owner/name", newest
// last.
func (s *Releases) Add(repo string, release *Release) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.releases == nil {
		s.releases = map[string][]Release{}
	}
	held := *release
	held.Assets = slices.Clone(release.Assets)
	s.releases[repo] = append(s.releases[repo], held)
	s.lastID = max(s.lastID, release.ID)
	for _, a := range release.Assets {
		s.lastID = max(s.lastID, a.ID)
	}
}

// AddTag adds tag to repository repo, "owner/name".
func (s *Releases) AddTag(repo string, tag Tag) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tags == nil {
		s.tags = map[string][]Tag{}
	}
	s.tags[repo] = append(s.tags[repo], tag)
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

func (s *Releases) routes(m *seam.Mux) {
	m.HandleFunc("GET /repos/{owner}/{repo}/releases", withRepo(s.list))
	m.HandleFunc("POST /repos/{owner}/{repo}/releases", writing(s.create))
	m.HandleFunc("GET /repos/{owner}/{repo}/releases/latest", withRepo(s.latest))
	m.HandleFunc("GET /repos/{owner}/{repo}/releases/tags/{tag}", withRepo(s.byTag))
	m.HandleFunc("GET /repos/{owner}/{repo}/tags", withRepo(s.listTags))
	m.HandleFunc("GET /repos/{owner}/{repo}/git/matching-refs/{ref...}", withRepo(s.matchingRefs))
}

// list answers the repository's releases newest first, its drafts only to
// a caller with push access ([Fake.pushes];
// https://docs.github.com/en/rest/releases/releases#list-releases: "Only
// users with push access will receive listings for draft releases").
func (s *Releases) list(w http.ResponseWriter, r *http.Request, repo *Repo) {
	drafts := s.f.pushes(s.f.callerOf(r), repo)
	s.mu.Lock()
	held := s.releases[repoOf(r)]
	rows := make([]map[string]any, 0, len(held))
	for i := len(held) - 1; i >= 0; i-- {
		if held[i].Draft && !drafts {
			continue
		}
		rows = append(rows, s.f.releaseRecord(repoOf(r), &held[i]))
	}
	s.mu.Unlock()
	send(w, append([]map[string]any{}, paged(w, r, rows)...))
}

// latest answers the release marked latest, else the newest that is
// neither a draft nor a prerelease.
func (s *Releases) latest(w http.ResponseWriter, r *http.Request, _ *Repo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	held := s.releases[repoOf(r)]
	pick := slices.IndexFunc(held, func(rel Release) bool { return rel.Latest })
	for i := len(held) - 1; pick < 0 && i >= 0; i-- {
		if !held[i].Draft && !held[i].Prerelease {
			pick = i
		}
	}
	if pick < 0 {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	send(w, s.f.releaseRecord(repoOf(r), &held[pick]))
}

// byTag answers the published release of the tag, 404 for a draft
// (https://docs.github.com/en/rest/releases/releases?apiVersion=2026-03-10#get-a-release-by-tag-name:
// "Get a published release with the specified tag").
func (s *Releases) byTag(w http.ResponseWriter, r *http.Request, _ *Repo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	held := s.releases[repoOf(r)]
	i := slices.IndexFunc(held, func(rel Release) bool { return rel.TagName == r.PathValue(keyTag) && !rel.Draft })
	if i < 0 {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	send(w, s.f.releaseRecord(repoOf(r), &held[i]))
}

// releaseBody is the release create and update body
// (https://docs.github.com/en/rest/releases/releases#create-a-release).
type releaseBody struct {
	TagName    *string `json:"tag_name"`
	Target     *string `json:"target_commitish"`
	Name       *string `json:"name"`
	Body       *string `json:"body"`
	Draft      *bool   `json:"draft"`
	Prerelease *bool   `json:"prerelease"`
	MakeLatest string  `json:"make_latest"`
}

// create adds a release by the fake's user, 422 where the tag is missing
// or a published release already carries it, drafts sharing a tag as on
// GitHub (https://github.com/orgs/community/discussions/51299); a published
// release whose tag the repository lacks adds the tag at its target, as
// GitHub tags it on publication.
func (s *Releases) create(w http.ResponseWriter, r *http.Request) {
	var body releaseBody
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.TagName == nil || *body.TagName == "" || !latestValue(body.MakeLatest) {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	now, author := s.f.now(), s.f.login()
	s.mu.Lock()
	defer s.mu.Unlock()
	repo := repoOf(r)
	draft := body.Draft != nil && *body.Draft
	if !draft && slices.ContainsFunc(s.releases[repo], func(rel Release) bool { return rel.TagName == *body.TagName && !rel.Draft }) {
		raw(w, http.StatusUnprocessableEntity, `{"message":"Validation Failed","errors":[{"resource":"Release","code":"already_exists","field":"tag_name"}],`+
			`"documentation_url":"https://docs.github.com/rest/releases/releases#create-a-release","status":"422"}`)
		return
	}
	s.lastID++
	rel := Release{ID: s.lastID, TagName: *body.TagName, Author: author, CreatedAt: now, UpdatedAt: now}
	s.apply(repo, &rel, &body)
	if s.releases == nil {
		s.releases = map[string][]Release{}
	}
	s.releases[repo] = append(s.releases[repo], rel)
	sendAt(w, http.StatusCreated, s.f.releaseRecord(repo, &s.releases[repo][len(s.releases[repo])-1]))
}

// latestValue reports a make_latest the route takes, "" sending none.
func latestValue(v string) bool { return slices.Contains([]string{"", "true", "false", "legacy"}, v) }

// apply writes body's fields to rel, stamping its publication when it
// leaves draft and moving the latest mark where make_latest is "true";
// s.mu is held.
func (s *Releases) apply(repo string, rel *Release, body *releaseBody) {
	if body.TagName != nil {
		rel.TagName = *body.TagName
	}
	for field, value := range map[*string]*string{&rel.Target: body.Target, &rel.Name: body.Name, &rel.Body: body.Body} {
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
	if !rel.Draft && rel.PublishedAt.IsZero() {
		s.publish(repo, rel)
	}
	if body.MakeLatest == "true" {
		for i := range s.releases[repo] {
			s.releases[repo][i].Latest = false
		}
		rel.Latest = true
	}
}

// publish stamps rel's publication and adds its tag at its target where
// the repository lacks it; s.mu is held.
func (s *Releases) publish(repo string, rel *Release) {
	rel.PublishedAt = rel.UpdatedAt
	if slices.ContainsFunc(s.tags[repo], func(t Tag) bool { return t.Name == rel.TagName }) {
		return
	}
	if s.tags == nil {
		s.tags = map[string][]Tag{}
	}
	s.tags[repo] = append(s.tags[repo], Tag{Name: rel.TagName, Commit: rel.Target})
}

func (s *Releases) listTags(w http.ResponseWriter, r *http.Request, _ *Repo) {
	s.mu.Lock()
	rows := make([]map[string]any, 0, len(s.tags[repoOf(r)]))
	for _, t := range s.tags[repoOf(r)] {
		rows = append(rows, map[string]any{
			keyName: t.Name, keyCommit: map[string]any{keySHA: t.Commit, keyURL: s.f.APIURL() + "/repos/" + repoOf(r) + "/commits/" + t.Commit},
			"zipball_url": s.f.APIURL() + "/repos/" + repoOf(r) + "/zipball/" + t.Name,
			"tarball_url": s.f.APIURL() + "/repos/" + repoOf(r) + "/tarball/" + t.Name, keyNodeID: "MDM6UmVmMQ==",
		})
	}
	s.mu.Unlock()
	send(w, append([]map[string]any{}, paged(w, r, rows)...))
}

// matchingRefs answers every tag ref whose path starts with the route's,
// at once, as the matching-refs route takes no page
// (https://docs.github.com/en/rest/git/refs#list-matching-references).
func (s *Releases) matchingRefs(w http.ResponseWriter, r *http.Request, _ *Repo) {
	prefix := "refs/" + r.PathValue("ref")
	s.mu.Lock()
	rows := []map[string]any{}
	for _, t := range s.tags[repoOf(r)] {
		ref := "refs/tags/" + t.Name
		if len(ref) < len(prefix) || ref[:len(prefix)] != prefix {
			continue
		}
		rows = append(rows, s.f.refRecord(repoOf(r), &t))
	}
	s.mu.Unlock()
	send(w, rows)
}

func (f *Fake) refRecord(repo string, t *Tag) map[string]any {
	ref := "refs/tags/" + t.Name
	object := map[string]any{keyType: keyCommit, keySHA: t.Commit, keyURL: f.APIURL() + "/repos/" + repo + "/git/commits/" + t.Commit}
	if t.Annotated {
		object = map[string]any{keyType: keyTag, keySHA: tagObject, keyURL: f.APIURL() + "/repos/" + repo + "/git/tags/" + tagObject}
	}
	return map[string]any{"ref": ref, keyNodeID: "MDM6UmVmMQ==", keyURL: f.APIURL() + "/repos/" + repo + "/git/" + ref, keyObject: object}
}

func (f *Fake) assetRecord(repo, tag string, a *Asset) map[string]any {
	return map[string]any{
		keyID: a.ID, keyName: a.Name, "label": a.Label, "content_type": a.ContentType, "size": a.Size, "download_count": a.DownloadCount,
		keyCreatedAt: stamp(a.CreatedAt), keyUpdatedAt: stamp(a.UpdatedAt), keyState: "uploaded",
		"browser_download_url": f.web + "/" + repo + "/releases/download/" + tag + "/" + a.Name,
	}
}

func (f *Fake) releaseRecord(repo string, rel *Release) map[string]any {
	assets := make([]map[string]any, 0, len(rel.Assets))
	for i := range rel.Assets {
		assets = append(assets, f.assetRecord(repo, rel.TagName, &rel.Assets[i]))
	}
	return map[string]any{
		keyID: rel.ID, "tag_name": rel.TagName, "target_commitish": rel.Target, keyName: rel.Name, keyBody: rel.Body,
		keyWebURL: f.web + "/" + repo + "/releases/tag/" + rel.TagName, "draft": rel.Draft, "prerelease": rel.Prerelease,
		"immutable": rel.Immutable, keyCreatedAt: stamp(rel.CreatedAt), "published_at": stamp(rel.PublishedAt),
		keyUpdatedAt: stamp(rel.UpdatedAt), keyAuthor: map[string]any{keyLogin: rel.Author, keyID: 1, keyType: typeUser}, "assets": assets,
		"upload_url": f.uploadRoot() + "/repos/" + repo + "/releases/" + strconv.FormatInt(rel.ID, 10) + "/assets{?name,label}",
	}
}
