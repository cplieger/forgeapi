package gitlabtest

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// File is one file of a [Commit]: its git mode, "100644" where empty, and
// its bytes.
type File = seam.File

func (s *Pipelines) treeRoutes(m *seam.Mux) {
	m.HandleFunc("GET /projects/{id}/repository/tree", s.f.inProject(s.listTree))
	m.HandleFunc("GET /projects/{id}/repository/blobs/{sha}/raw", s.f.inProject(s.readBlob))
}

// listTree answers the directory path names, the root where it is blank,
// "/" or ".", in the commit ref names, the default branch's where it is
// absent: its rows trees first, then blobs, then submodules, each by name,
// in Gitaly's keyset pages under pagination=keyset and offset pages
// otherwise; 404 naming the ref, a path that names no directory, or a
// token's tree the project lacks, as GitLab words each, and 500 where a
// token names no row (gitlab-src 19.6.3 lib/api/repositories.rb,
// commit_service.rb; gitaly-src 19.6.3 service/commit/get_tree_entries.go).
func (s *Pipelines) listTree(w http.ResponseWriter, r *http.Request, p project) {
	q := r.URL.Query()
	tags := s.f.Releases.tagCommits(p.id)
	s.mu.Lock()
	c, ok := s.revisions(p, tags).Revision(cmp.Or(q.Get("ref"), p.head))
	s.mu.Unlock()
	if !ok {
		notFound(w, "Tree")
		return
	}
	dir, keyset, token := q.Get("path"), q.Get("pagination") == "keyset", q.Get("page_token")
	if strings.TrimSpace(dir) == "" || dir == "/" || dir == "." {
		dir = ""
	}
	resume, named := pageToken{}, false
	if keyset && token != "" {
		resume, named = readPageToken(token)
	}
	id, entries, refusal := s.listed(p, c.tree, dir, resume.TreeOID)
	if refusal != "" {
		notFound(w, refusal)
		return
	}
	slices.SortStableFunc(entries, gitalyOrder)
	rows := make([]map[string]any, len(entries))
	for i, e := range entries {
		rows[i] = map[string]any{keyID: e.ID, keyName: e.Name, keyType: e.Type, keyPath: path.Join(dir, e.Name), "mode": e.Mode}
	}
	if !keyset {
		send(w, paged(w, r, rows))
		return
	}
	start, ok := resumeAt(rows, token, resume, named)
	if !ok {
		apiError(w, http.StatusInternalServerError, "500 Internal Server Error")
		return
	}
	size, err := strconv.Atoi(q.Get("per_page"))
	if err != nil || size < 1 {
		size = defaultPerPage
	}
	end := min(start+min(size, maxPerPage), len(rows))
	if end < len(rows) {
		q.Set("page_token", mintPageToken(path.Join(dir, entries[end-1].Name), id))
		w.Header().Set("Link", seam.NextLink(r, q))
	}
	send(w, rows[start:end])
}

// listed is the id and entries of the tree a listing reads: the tree a
// page token names, whatever the ref, else the directory at dir; else the
// words of Gitaly's refusal.
func (s *Pipelines) listed(p project, t seam.Tree, dir, tree string) (id string, entries []seam.Entry, refusal string) {
	id, ok := tree, tree != ""
	if !ok {
		if id, ok = t.Dir(dir); !ok {
			return "", nil, s.treeRefusal(p, t, dir)
		}
	}
	if entries, ok = inTrees(s, p, func(t *seam.Tree) ([]seam.Entry, bool) { return t.Entries(id) }); !ok {
		return "", nil, "invalid revision or path"
	}
	return id, entries, ""
}

// resumeAt is the row a keyset page starts at, as Gitaly finds it
// (paginateTreeEntries): after the row a position's path names, or the
// first row whose id the token is; a position naming no path starts at the
// first row; false where the token names no row.
func resumeAt(rows []map[string]any, token string, resume pageToken, named bool) (int, bool) {
	if token == "" || named && resume.FileName == "" {
		return 0, true
	}
	i := slices.IndexFunc(rows, func(row map[string]any) bool {
		if named {
			return row[keyPath] == resume.FileName
		}
		return row[keyID] == token
	})
	return i + 1, i >= 0
}

// gitalyOrder is Gitaly's TREES_FIRST_FILESYSTEM sort: by kind, then by
// name's bytes.
func gitalyOrder(a, b seam.Entry) int {
	return cmp.Or(cmp.Compare(gitalyRank[a.Type], gitalyRank[b.Type]), strings.Compare(a.Name, b.Name))
}

// treeRefusal is Gitaly's reason a tree read of dir refuses, which GitLab
// answers 404 (get_tree_entries.go; localrepo/tree.go ReadTree): a file, or
// a submodule pinning a commit the project holds, is not a tree; a
// submodule pinning any other id names a revision that does not exist; any
// other path resolves to nothing.
func (s *Pipelines) treeRefusal(p project, t seam.Tree, dir string) string {
	f, ok := t.File(dir)
	switch {
	case !ok:
		return "invalid revision or path"
	case f.Mode != "160000":
		return "path not treeish"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.commits[p.id] {
		if strings.EqualFold(s.commits[p.id][i].SHA, string(f.Content)) {
			return "path not treeish"
		}
	}
	return "revision doesn't exist"
}

// gitalyRank is the order of kinds in [gitalyOrder]
// (gitaly-src 19.6.3 internal/git/localrepo/objects.go).
var gitalyRank = map[string]int{"tree": 0, "blob": 1, "commit": 2}

// pageToken is Gitaly's keyset position: the path of the row a page ends
// on and the id of the tree listed, which a later page lists whatever the
// ref has moved to.
type pageToken struct {
	FileName string `json:"file_name"`
	TreeOID  string `json:"tree_oid"`
}

// mintPageToken is the token Gitaly mints, standard base64 of pageToken's
// JSON (get_tree_entries.go, encodePageToken).
func mintPageToken(file, tree string) string {
	b, err := json.Marshal(pageToken{FileName: file, TreeOID: tree})
	if err != nil {
		panic("gitlabtest: " + err.Error())
	}
	return base64.StdEncoding.EncodeToString(b)
}

// readPageToken is token as Gitaly reads it (decodePageToken): a minted
// position, or false where it is an object id instead.
func readPageToken(token string) (pageToken, bool) {
	var t pageToken
	b, err := base64.StdEncoding.DecodeString(token)
	if err != nil || json.Unmarshal(b, &t) != nil {
		return pageToken{}, false
	}
	return t, true
}

// inTrees takes s.mu, so a caller holding it deadlocks.
func inTrees[T any](s *Pipelines, p project, found func(*seam.Tree) (T, bool)) (T, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.commits[p.id] {
		if v, ok := found(&s.commits[p.id][i].tree); ok {
			return v, true
		}
	}
	var zero T
	return zero, false
}

// readBlob answers the bytes of the blob a whole id names in the project's
// commits, 404 "Blob Not Found" where none holds it
// (gitlab-src lib/api/repositories.rb, get ':id/repository/blobs/:sha/raw').
func (s *Pipelines) readBlob(w http.ResponseWriter, r *http.Request, p project) {
	b, found := inTrees(s, p, func(t *seam.Tree) ([]byte, bool) { return t.Blob(r.PathValue(keySHA)) })
	if !found {
		notFound(w, "Blob")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	raw(w, http.StatusOK, string(b))
}
