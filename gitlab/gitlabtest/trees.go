package gitlabtest

import (
	"net/http"
	"path"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// File is one file of a [Commit]: its git mode, "100644" where empty, and
// its bytes.
type File = seam.File

func (s *Pipelines) treeRoutes(m *seam.Mux) {
	m.HandleFunc("GET /projects/{id}/repository/tree", s.f.inProject(s.listTree))
	m.HandleFunc("GET /projects/{id}/repository/blobs/{sha}/raw", s.f.inProject(s.readBlob))
}

// listTree answers the directory path names, the root where it is absent,
// in the commit ref names, the default branch's where it is absent: its
// rows in git's order, in keyset pages under pagination=keyset, each next
// link naming the page's last row's name as its page_token, and in offset
// pages otherwise; 404 "Tree Not Found" where ref names no commit or path
// no directory, as GitLab answers from 17.7 (doc/api/repositories.md).
func (s *Pipelines) listTree(w http.ResponseWriter, r *http.Request, p project) {
	q := r.URL.Query()
	ref := q.Get("ref")
	if ref == "" {
		ref = p.head
	}
	tags := s.f.Releases.tagCommits(p.id)
	s.mu.Lock()
	c, ok := s.revisions(p, tags).Revision(ref)
	s.mu.Unlock()
	if !ok {
		notFound(w, "Tree")
		return
	}
	dir := q.Get("path")
	id, ok := c.tree.Dir(dir)
	if !ok {
		notFound(w, "Tree")
		return
	}
	entries, _ := c.tree.Entries(id)
	rows := make([]map[string]any, len(entries))
	for i, e := range entries {
		rows[i] = map[string]any{keyID: e.ID, keyName: e.Name, keyType: e.Type, keyPath: path.Join(dir, e.Name), "mode": e.Mode}
	}
	if q.Get("pagination") != "keyset" {
		send(w, paged(w, r, rows))
		return
	}
	size, err := strconv.Atoi(q.Get("per_page"))
	if err != nil || size < 1 {
		size = defaultPerPage
	}
	size = min(size, maxPerPage)
	start := 0
	if token := q.Get("page_token"); token != "" {
		i := slices.IndexFunc(entries, func(e seam.Entry) bool { return e.Name == token })
		if i < 0 {
			apiError(w, http.StatusBadRequest, "400 Bad request - could not find starting OID: "+token)
			return
		}
		start = i + 1
	}
	end := min(start+size, len(rows))
	if end < len(rows) {
		q.Set("page_token", entries[end-1].Name)
		w.Header().Set("Link", "<"+s.f.APIURL()+r.URL.EscapedPath()+"?"+q.Encode()+`>; rel="next"`)
	}
	send(w, rows[start:end])
}

// readBlob answers the bytes of the blob a whole id names in the project's
// commits, 404 "Blob Not Found" where none holds it
// (gitlab-src lib/api/repositories.rb, get ':id/repository/blobs/:sha/raw').
func (s *Pipelines) readBlob(w http.ResponseWriter, r *http.Request, p project) {
	var b []byte
	found := false
	s.mu.Lock()
	for i := range s.commits[p.id] {
		if b, found = s.commits[p.id][i].tree.Blob(r.PathValue(keySHA)); found {
			break
		}
	}
	s.mu.Unlock()
	if !found {
		notFound(w, "Blob")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	raw(w, http.StatusOK, string(b))
}
