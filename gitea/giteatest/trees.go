package giteatest

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// File is one file of a [Commit]: its git mode, "100644" where empty, and
// its bytes.
type File = seam.File

func (s *Checks) treeRoutes(m *seam.Mux) {
	m.HandleFunc("GET /repos/{owner}/{repo}/git/trees/{sha}", s.f.inRepo(s.readTree))
	m.HandleFunc("GET /repos/{owner}/{repo}/raw/{filepath...}", s.f.inRepo(s.readRaw))
}

// readTree answers the tree a whole id names, a commit's id read as its
// root tree, under the id asked: one page of its entries in git's order,
// page from 1 and per_page at most default_git_trees_per_page, truncated
// where the tree holds more entries than a page, with total_count every
// entry; 404 where the repository holds none
// (gitea-src services/repository/files/tree.go, GetTreeBySHA).
func (s *Checks) readTree(w http.ResponseWriter, r *http.Request, repo string) {
	sha := r.PathValue(keySHA)
	var entries []seam.Entry
	found := false
	s.mu.Lock()
	for i := range s.commits[repo] {
		t := &s.commits[repo][i].tree
		id := sha
		if strings.EqualFold(s.commits[repo][i].SHA, sha) {
			id = t.Root
		}
		if entries, found = t.Entries(id); found {
			break
		}
	}
	s.mu.Unlock()
	if !found {
		notFound(w)
		return
	}
	q := r.URL.Query()
	page, err := strconv.Atoi(q.Get("page"))
	if err != nil || page < 1 {
		page = 1
	}
	size, err := strconv.Atoi(q.Get("per_page"))
	if err != nil || size < 1 || size > gitTreesPerPage {
		size = gitTreesPerPage
	}
	start := seam.PageStart(page, size, len(entries))
	end := min(start+size, len(entries))
	at := s.f.APIURL() + "/repos/" + repo + "/git/"
	rows := make([]map[string]any, 0, end-start)
	for _, e := range entries[start:end] {
		rows = append(rows, map[string]any{"path": e.Name, "mode": e.Mode, "type": e.Type, "size": e.Size, keySHA: e.ID, keyURL: at + e.Type + "s/" + e.ID})
	}
	send(w, map[string]any{keySHA: sha, keyURL: at + "trees/" + sha, "tree": rows, "truncated": len(entries) > size, "page": page, keyTotalCount: len(entries)})
}

// readRaw answers the bytes of the file at filepath in the commit ref
// names, the default branch's where ref is absent; 404 where the commit,
// or a file other than a submodule at that path, is none
// (gitea-src routers/api/v1/repo/file.go, GetRawFile).
func (s *Checks) readRaw(w http.ResponseWriter, r *http.Request, repo string) {
	refs := s.f.headsOf(repo)
	ref := r.URL.Query().Get("ref")
	if ref == "" {
		ref = refs.head
	}
	s.mu.Lock()
	c, ok := s.revisions(repo, refs).Revision(ref)
	s.mu.Unlock()
	var f File
	if ok {
		f, ok = c.tree.File(r.PathValue("filepath"))
	}
	if !ok || f.Mode == "160000" {
		notFound(w)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	raw(w, http.StatusOK, string(f.Content))
}
