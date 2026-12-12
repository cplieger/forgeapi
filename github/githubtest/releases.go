package githubtest

import (
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"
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
	ContentType   string
	ID            int64
	Size          int64
	DownloadCount int
}

// Tag is one tag of a repository. Annotated makes it a tag object, whose
// matching-refs row names the object rather than Commit.
type Tag struct {
	Name      string
	Commit    string
	Annotated bool
}

// tagObject is the tag object id an annotated tag's ref names.
const tagObject = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// Releases is the release and tag state a [Fake] serves.
type Releases struct {
	f        *Fake
	releases map[string][]Release
	tags     map[string][]Tag
	mu       sync.Mutex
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

func (s *Releases) routes(m *http.ServeMux) {
	m.HandleFunc("GET /repos/{owner}/{repo}/releases", s.list)
	m.HandleFunc("GET /repos/{owner}/{repo}/releases/latest", s.latest)
	m.HandleFunc("GET /repos/{owner}/{repo}/releases/tags/{tag}", s.byTag)
	m.HandleFunc("GET /repos/{owner}/{repo}/tags", s.listTags)
	m.HandleFunc("GET /repos/{owner}/{repo}/git/matching-refs/{ref...}", s.matchingRefs)
}

// list answers the repository's releases newest first.
func (s *Releases) list(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	held := s.releases[repoOf(r)]
	rows := make([]map[string]any, 0, len(held))
	for i := len(held) - 1; i >= 0; i-- {
		rows = append(rows, s.f.releaseRecord(repoOf(r), &held[i]))
	}
	s.mu.Unlock()
	send(w, append([]map[string]any{}, paged(w, r, rows)...))
}

// latest answers the release marked latest, else the newest that is
// neither a draft nor a prerelease.
func (s *Releases) latest(w http.ResponseWriter, r *http.Request) {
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

func (s *Releases) byTag(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	held := s.releases[repoOf(r)]
	i := slices.IndexFunc(held, func(rel Release) bool { return rel.TagName == r.PathValue("tag") })
	if i < 0 {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	send(w, s.f.releaseRecord(repoOf(r), &held[i]))
}

func (s *Releases) listTags(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	rows := make([]map[string]any, 0, len(s.tags[repoOf(r)]))
	for _, t := range s.tags[repoOf(r)] {
		rows = append(rows, map[string]any{
			keyName: t.Name, "commit": map[string]any{keySHA: t.Commit, keyURL: s.f.APIURL() + "/repos/" + repoOf(r) + "/commits/" + t.Commit},
			"zipball_url": s.f.APIURL() + "/repos/" + repoOf(r) + "/zipball/" + t.Name,
			"tarball_url": s.f.APIURL() + "/repos/" + repoOf(r) + "/tarball/" + t.Name, "node_id": "MDM6UmVmMQ==",
		})
	}
	s.mu.Unlock()
	send(w, append([]map[string]any{}, paged(w, r, rows)...))
}

// matchingRefs answers every tag ref whose path starts with the route's,
// at once, as the matching-refs route takes no page
// (https://docs.github.com/en/rest/git/refs#list-matching-references).
func (s *Releases) matchingRefs(w http.ResponseWriter, r *http.Request) {
	prefix := "refs/" + r.PathValue("ref")
	s.mu.Lock()
	rows := []map[string]any{}
	for _, t := range s.tags[repoOf(r)] {
		ref := "refs/tags/" + t.Name
		if len(ref) < len(prefix) || ref[:len(prefix)] != prefix {
			continue
		}
		object := map[string]any{keyType: "commit", keySHA: t.Commit}
		if t.Annotated {
			object = map[string]any{keyType: "tag", keySHA: tagObject}
		}
		rows = append(rows, map[string]any{"ref": ref, "node_id": "MDM6UmVmMQ==", keyURL: s.f.APIURL() + "/repos/" + repoOf(r) + "/git/" + ref, "object": object})
	}
	s.mu.Unlock()
	send(w, rows)
}

func (f *Fake) releaseRecord(repo string, rel *Release) map[string]any {
	assets := make([]map[string]any, 0, len(rel.Assets))
	for _, a := range rel.Assets {
		assets = append(assets, map[string]any{
			keyID: a.ID, keyName: a.Name, "content_type": a.ContentType, "size": a.Size, "download_count": a.DownloadCount,
			keyCreatedAt: stamp(a.CreatedAt), keyUpdatedAt: stamp(a.UpdatedAt), keyState: "uploaded",
			"browser_download_url": f.web + "/" + repo + "/releases/download/" + rel.TagName + "/" + a.Name,
		})
	}
	return map[string]any{
		keyID: rel.ID, "tag_name": rel.TagName, "target_commitish": rel.Target, keyName: rel.Name, "body": rel.Body,
		keyWebURL: f.web + "/" + repo + "/releases/tag/" + rel.TagName, "draft": rel.Draft, "prerelease": rel.Prerelease,
		"immutable": rel.Immutable, keyCreatedAt: stamp(rel.CreatedAt), "published_at": stamp(rel.PublishedAt),
		keyUpdatedAt: stamp(rel.UpdatedAt), "author": map[string]any{keyLogin: rel.Author, keyID: 1, keyType: typeUser}, "assets": assets,
		"upload_url": f.web + "/api/uploads/repos/" + repo + "/releases/" + strconv.FormatInt(rel.ID, 10) + "/assets{?name,label}",
	}
}
