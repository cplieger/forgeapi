package githubtest

import (
	"encoding/base64"
	"net/http"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

func (s *Commits) treeRoutes(m *seam.Mux) {
	m.HandleFunc("GET /repos/{owner}/{repo}/git/trees/{sha}", s.f.withRepo(s.readTree))
	m.HandleFunc("GET /repos/{owner}/{repo}/git/blobs/{sha}", s.f.withRepo(s.readBlob))
}

// inTrees is found's answer from the first of the repository's commits'
// trees it finds in.
func inTrees[T any](s *Commits, repo *Repo, found func(*seam.Tree) (T, bool)) (T, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	commits := s.commits[repo.Owner.Login+"/"+repo.Name]
	for i := range commits {
		if v, ok := found(&commits[i].tree); ok {
			return v, true
		}
	}
	var zero T
	return zero, false
}

// readTree answers the tree object a whole id names, its entries in git's
// order and never truncated, 404 where the repository holds none
// (https://docs.github.com/en/rest/git/trees#get-a-tree).
func (s *Commits) readTree(w http.ResponseWriter, r *http.Request, repo *Repo) {
	id := seam.GitID(r.PathValue(keySHA))
	entries, ok := inTrees(s, repo, func(t *seam.Tree) ([]seam.Entry, bool) { return t.Entries(id) })
	if !ok {
		raw(w, http.StatusNotFound, errorBody(http.StatusNotFound))
		return
	}
	at := s.f.APIURL() + "/repos/" + repoOf(r) + "/git/"
	rows := make([]map[string]any, len(entries))
	for i, e := range entries {
		rows[i] = map[string]any{"path": e.Name, "mode": e.Mode, keyType: e.Type, keySHA: e.ID}
		switch e.Type {
		case "blob":
			rows[i]["size"], rows[i][keyURL] = e.Size, at+"blobs/"+e.ID
		case keyTree:
			rows[i][keyURL] = at + "trees/" + e.ID
		}
	}
	send(w, map[string]any{keySHA: id, keyURL: at + "trees/" + id, keyTree: rows, "truncated": false})
}

// rawMedia is the media type under which the blob route answers the
// blob's bytes alone, as it does under rawMedia+json.
const rawMedia = "application/vnd.github.raw"

// readBlob answers the blob a whole id names, its bytes alone under a raw
// media type and its base64 content otherwise, 404 where the repository
// holds none (https://docs.github.com/en/rest/git/blobs#get-a-blob).
func (s *Commits) readBlob(w http.ResponseWriter, r *http.Request, repo *Repo) {
	id := seam.GitID(r.PathValue(keySHA))
	b, ok := inTrees(s, repo, func(t *seam.Tree) ([]byte, bool) { return t.Blob(id) })
	switch {
	case !ok:
		raw(w, http.StatusNotFound, errorBody(http.StatusNotFound))
		return
	case r.Header.Get("Accept") == rawMedia, r.Header.Get("Accept") == rawMedia+"+json":
		w.Header().Set("Content-Type", rawMedia)
		raw(w, http.StatusOK, string(b))
		return
	}
	send(w, map[string]any{
		keySHA: id, keyNodeID: "B_" + id, "size": len(b), keyURL: s.f.APIURL() + "/repos/" + repoOf(r) + "/git/blobs/" + id,
		"content": base64.StdEncoding.EncodeToString(b), "encoding": "base64",
	})
}
