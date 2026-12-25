package giteatest

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// File is one file of a [Commit]: Mode "100644" or empty is a regular
// file, "100755" an executable, "120000" a symlink whose Content is its
// target, and "160000" a submodule whose Content is the 40 hexadecimal
// digits of the commit it pins.
type File = seam.File

func (s *Checks) treeRoutes(m *seam.Mux) {
	m.HandleFunc("GET /repos/{owner}/{repo}/git/trees/{sha}", inRepo(s.readTree))
	m.HandleFunc("GET /repos/{owner}/{repo}/raw/{filepath...}", inRepo(s.readRaw))
}

// inTrees takes s.mu, so a caller holding it deadlocks.
func inTrees[T any](s *Checks, repo string, found func(*Commit) (T, bool)) (T, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.commits[repo] {
		if v, ok := found(&s.commits[repo][i]); ok {
			return v, true
		}
	}
	var zero T
	return zero, false
}

// readTree answers a page of the tree a whole id names, a commit's id read
// as its root tree and answered under the id [rootNamed] gives, any other
// under the id in lower case, as GetTreeBySHA pages it: total_count in
// X-Total-Count too, truncated by the product's rule (Gitea: the page ends
// before the tree; Forgejo: the tree outgrows a page), no entry list past the
// end, a submodule's url empty, and 400 where the repository holds no tree of
// that id (gitea-src 1.27.3 and forgejo-src 17.0.3
// services/repository/files/tree.go, routers/api/v1/repo/tree.go).
func (s *Checks) readTree(w http.ResponseWriter, r *http.Request, repo string) {
	sha := r.PathValue(keySHA)
	type held struct {
		id      string
		entries []seam.Entry
	}
	gitea28 := s.f.gitea28()
	tree, found := inTrees(s, repo, func(c *Commit) (held, bool) {
		if strings.EqualFold(c.SHA, sha) {
			entries, ok := c.tree.Entries(c.tree.Root)
			return held{rootNamed(gitea28, c), entries}, ok
		}
		entries, ok := c.tree.Entries(sha)
		return held{seam.GitID(sha), entries}, ok
	})
	if !found {
		apiError(w, http.StatusBadRequest, "sha not found ["+sha+"]")
		return
	}
	entries := tree.entries
	q := r.URL.Query()
	page, err := strconv.Atoi(q.Get("page"))
	if err != nil || page < 1 {
		page = 1
	}
	size, err := strconv.Atoi(q.Get("per_page"))
	if err != nil || size < 1 || size > gitTreesPerPage {
		size = gitTreesPerPage
	}
	id, at := tree.id, s.f.APIURL()+"/repos/"+repo+"/git/"
	answer := map[string]any{keySHA: id, keyURL: at + "trees/" + id, "tree": nil, "truncated": false, "page": page, keyTotalCount: len(entries)}
	if start, end := (seam.Page{Number: page, Size: size}).In(len(entries)); start < end {
		answer["tree"], answer["truncated"] = treeRows(entries[start:end], at), end < len(entries)
		if s.f.forgejo() {
			answer["truncated"] = len(entries) > size
		}
	}
	w.Header().Set("X-Total-Count", strconv.Itoa(len(entries)))
	send(w, answer)
}

func treeRows(entries []seam.Entry, at string) []map[string]any {
	rows := make([]map[string]any, len(entries))
	for i, e := range entries {
		url := at + e.Type + "s/" + e.ID
		if e.Type == "commit" {
			url = ""
		}
		rows[i] = map[string]any{"path": e.Name, "mode": e.Mode, "type": e.Type, "size": e.Size, keySHA: e.ID, keyURL: url}
	}
	return rows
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
	c, ok := s.revisions(repo, refs).Revision(ref)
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
