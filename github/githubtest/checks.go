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

// Commit is one commit of a repository a [Fake] serves, which the commit
// route and the CommitRollup document resolve by its id, by a branch of
// Branches, or by a tag naming it.
type Commit struct {
	// AuthoredAt and CommittedAt are the git author's and committer's times.
	AuthoredAt  time.Time
	CommittedAt time.Time
	SHA         string
	Message     string
	// Author is the git author's name.
	Author string
	// Files is the commit's files by path from the root, whose trees and blobs
	// the fake answers under git's ids.
	Files map[string]File
	tree  seam.Tree
	// Branches are branches at the commit: where several commits list one,
	// it names the last one added, as a push moves it.
	Branches []string
	// Parents are the parents' ids, in the order the commit records them.
	Parents []string
}

// File is one file of a [Commit]: Mode "100644" or empty is a regular
// file, "100755" an executable, "120000" a symlink whose Content is its
// target, and "160000" a submodule whose Content is the 40 hexadecimal
// digits of the commit it pins.
type File = seam.File

// Status is one commit status
// (https://docs.github.com/en/rest/commits/statuses).
type Status struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	// State is "error", "failure", "pending" or "success".
	State       string
	Context     string
	Description string
	TargetURL   string
	ID          int64
}

// CheckRun is one check run on a commit, as the CommitRollup document's
// CheckRun answers it.
type CheckRun struct {
	StartedAt time.Time
	// CompletedAt is the zero time answered as null.
	CompletedAt time.Time
	Name        string
	// Status is the REST status, "queued", "in_progress", "completed" or
	// the others GitHub names.
	Status string
	// Conclusion is the REST conclusion of a completed run, "" answered as
	// null.
	Conclusion string
	DetailsURL string
}

// Commits is the commits, statuses and check runs a [Fake] serves.
type Commits struct {
	f        *Fake
	commits  map[string][]Commit
	statuses map[string][]Status
	checks   map[string][]CheckRun
	mu       sync.Mutex
	lastID   int64
}

// Add adds a copy of c to repository repo, "owner/name". It panics on
// files no repository holds (a path that is not slash-separated names, a
// path naming both a file and a directory, a [File] its doc does not
// admit) and, since git names them by SHA-1, on files under Go's FIPS
// 140-only mode. A commit list that walks to a parent repo holds no commit
// of answers 500 naming it.
func (s *Commits) Add(repo string, c *Commit) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.commits == nil {
		s.commits = map[string][]Commit{}
	}
	held := *c
	held.Branches, held.Parents, held.Files = slices.Clone(c.Branches), slices.Clone(c.Parents), nil
	held.tree = seam.NewTree(c.Files)
	s.commits[repo] = append(s.commits[repo], held)
}

// AddStatus adds st to commit sha of repo, newest last.
func (s *Commits) AddStatus(repo, sha string, st *Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.statuses == nil {
		s.statuses = map[string][]Status{}
	}
	s.statuses[repo+"@"+sha] = append(s.statuses[repo+"@"+sha], *st)
	s.lastID = max(s.lastID, st.ID)
}

// AddCheckRun adds run to commit sha of repo.
func (s *Commits) AddCheckRun(repo, sha string, run *CheckRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checks == nil {
		s.checks = map[string][]CheckRun{}
	}
	s.checks[repo+"@"+sha] = append(s.checks[repo+"@"+sha], *run)
}

// Statuses is every status of commit sha of repo, oldest first.
func (s *Commits) Statuses(repo, sha string) []Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.statuses[repo+"@"+sha])
}

func (s *Commits) routes(m *seam.Mux) {
	m.HandleFunc("GET /repos/{owner}/{repo}/commits", withRepo(s.list))
	m.HandleFunc("GET /repos/{owner}/{repo}/commits/{ref...}", withRepo(s.read))
	m.HandleFunc("GET /repos/{owner}/{repo}/git/commits/{sha}", withRepo(s.object))
	m.HandleFunc("POST /repos/{owner}/{repo}/statuses/{sha}", writing(s.setStatus))
	s.treeRoutes(m)
}

// revisions shares each commit's slices and tree, which nothing edits once
// the commit is added. It takes Releases.mu and s.mu one after the other,
// never both at once.
func (s *Commits) revisions(repo *Repo) seam.Revisions[Commit] {
	name := repo.Owner.Login + "/" + repo.Name
	tags := map[string]string{}
	for _, t := range s.f.Releases.Tags(name) {
		tags[t.Name] = t.Commit
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return seam.Revisions[Commit]{
		Commits: slices.Clone(s.commits[name]), ID: func(c *Commit) string { return c.SHA }, Branches: func(c *Commit) []string { return c.Branches },
		Tags: tags, Head: repo.DefaultBranch,
	}
}

// holds is the id, lower case, of the commit of the repository r was
// admitted on whose whole id sha is, in either case, as the git data
// routes take one; false for none.
func (s *Commits) holds(r *http.Request, sha string) (string, bool) {
	repo := admitted(r)
	c, ok := s.revisions(&repo).Object(sha)
	return c.SHA, ok
}

type docPage string

// noCommit answers GitHub's refusal of a ref naming no commit, at the
// documentation page of the route that read it.
func noCommit(w http.ResponseWriter, ref string, page docPage) {
	sendAt(w, http.StatusUnprocessableEntity, map[string]any{keyMessage: "No commit found for SHA: " + ref, "documentation_url": string(page), "status": "422"})
}

// read answers the commit a revision names, its id alone under [shaMedia],
// 422 where none (https://docs.github.com/en/rest/commits/commits#get-a-commit).
func (s *Commits) read(w http.ResponseWriter, r *http.Request, repo *Repo) {
	c, ok := s.revisions(repo).Revision(r.PathValue("ref"))
	switch {
	case !ok:
		noCommit(w, r.PathValue("ref"), "https://docs.github.com/rest/commits/commits#get-a-commit")
		return
	case r.Header.Get("Accept") == shaMedia:
		w.Header().Set("Content-Type", shaMedia)
		raw(w, http.StatusOK, c.SHA)
		return
	}
	send(w, map[string]any{
		keySHA: c.SHA, keyWebURL: s.f.web + "/" + repoOf(r) + "/commit/" + c.SHA,
		keyCommit: map[string]any{keyMessage: c.Message},
	})
}

// list answers the commit list: the history of the commit sha names, a
// revision or the default branch where none, under path where one is named,
// in pages with a next link when another page follows; 404 for a revision
// naming no commit, 409 for a repository holding none and 500 for a history
// missing a parent (https://docs.github.com/en/rest/commits/commits#list-commits).
// The history is git log's default walk ([seam.Revisions.History]); GitHub's
// own, read past one merge, leaves out the merge as this walk does.
func (s *Commits) list(w http.ResponseWriter, r *http.Request, repo *Repo) {
	q := r.URL.Query()
	ref := q.Get(keySHA)
	if ref == "" {
		ref = repo.DefaultBranch
	}
	revs := s.revisions(repo)
	empty := len(revs.Commits) == 0
	from, ok := revs.Revision(ref)
	var history []Commit
	var err error
	if ok {
		var at func(*Commit) string
		if path := q.Get("path"); path != "" {
			at = func(c *Commit) string { return c.tree.At(path) }
		}
		history, err = revs.History(from, func(c *Commit) []string { return c.Parents }, func(c *Commit) time.Time { return c.CommittedAt }, at)
	}
	switch {
	case empty:
		raw(w, http.StatusConflict, `{"message":"Git Repository is empty.","documentation_url":"https://docs.github.com/rest/commits/commits#list-commits","status":"409"}`)
		return
	case !ok:
		raw(w, http.StatusNotFound, notFoundBody)
		return
	case err != nil:
		sendAt(w, http.StatusInternalServerError, map[string]any{keyMessage: "githubtest: " + err.Error()})
		return
	}
	served := paged(w, r, history)
	rows := make([]map[string]any, len(served))
	for i := range served {
		c := &served[i]
		parents := make([]map[string]any, len(c.Parents))
		for j, p := range c.Parents {
			parents[j] = map[string]any{keySHA: p}
		}
		rows[i] = map[string]any{
			keySHA: c.SHA, keyWebURL: s.f.web + "/" + repoOf(r) + "/commit/" + c.SHA, "parents": parents,
			keyCommit: map[string]any{
				keyMessage: c.Message, keyAuthor: map[string]any{keyName: c.Author, keyDate: stamp(c.AuthoredAt)},
				"committer": map[string]any{keyDate: stamp(c.CommittedAt)},
			},
		}
	}
	send(w, rows)
}

// object answers the git commit object a commit id names, 404 where the
// fake holds none (https://docs.github.com/en/rest/git/commits#get-a-commit-object).
func (s *Commits) object(w http.ResponseWriter, r *http.Request, repo *Repo) {
	c, ok := s.revisions(repo).Commit(r.PathValue(keySHA))
	if !ok {
		raw(w, http.StatusNotFound, errorBody(http.StatusNotFound))
		return
	}
	parents := make([]map[string]any, len(c.Parents))
	for j, p := range c.Parents {
		parents[j] = map[string]any{keySHA: p}
	}
	send(w, map[string]any{
		keySHA: c.SHA, keyWebURL: s.f.web + "/" + repoOf(r) + "/commit/" + c.SHA, keyMessage: c.Message,
		keyAuthor: map[string]any{keyName: c.Author, keyDate: stamp(c.AuthoredAt)}, "committer": map[string]any{keyDate: stamp(c.CommittedAt)},
		"parents": parents, keyTree: map[string]any{keySHA: c.tree.Root, keyURL: s.f.APIURL() + "/repos/" + repoOf(r) + "/git/trees/" + c.tree.Root},
	})
}

// shaMedia is the media type under which the commit route answers the
// commit's id alone, as text.
const shaMedia = "application/vnd.github.sha"

// statusStates is the states a status write takes
// (https://docs.github.com/en/rest/commits/statuses#create-a-commit-status).
var statusStates = []string{"error", "failure", "pending", "success"}

// setStatus adds a status to a commit the fake holds, its context
// "default" where the body names none, 422 for another state or an
// unknown commit.
func (s *Commits) setStatus(w http.ResponseWriter, r *http.Request) {
	var body struct {
		State       string `json:"state"`
		TargetURL   string `json:"target_url"`
		Description string `json:"description"`
		Context     string `json:"context"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || !slices.Contains(statusStates, body.State) {
		raw(w, http.StatusUnprocessableEntity, errorBody(http.StatusUnprocessableEntity))
		return
	}
	if body.Context == "" {
		body.Context = keyDefault
	}
	now, login, userID := s.f.now(), s.f.login(), s.f.userID()
	repo, held := repoOf(r), admitted(r)
	c, ok := s.revisions(&held).Commit(r.PathValue(keySHA))
	if !ok {
		noCommit(w, r.PathValue(keySHA), "https://docs.github.com/rest/commits/statuses#create-a-commit-status")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sha := c.SHA
	s.lastID++
	st := Status{ID: s.lastID, State: body.State, Context: body.Context, Description: body.Description, TargetURL: body.TargetURL, CreatedAt: now, UpdatedAt: now}
	if s.statuses == nil {
		s.statuses = map[string][]Status{}
	}
	s.statuses[repo+"@"+sha] = append(s.statuses[repo+"@"+sha], st)
	sendAt(w, http.StatusCreated, map[string]any{
		keyID: st.ID, keyURL: s.f.APIURL() + "/repos/" + repo + "/statuses/" + sha, keyState: st.State,
		keyDescription: st.Description, "target_url": st.TargetURL, "context": st.Context,
		keyCreatedAt: stamp(now), keyUpdatedAt: stamp(now), "creator": map[string]any{keyLogin: login, keyID: userID, keyType: typeUser},
	})
}

// rollup answers the CommitRollup document: the newest status of each
// context and every check run of the commit the expression names, a page
// of them under first and after, with the whole set's counts by state.
func (f *Fake) rollup(w http.ResponseWriter, v *docVariables) {
	r, repo, ok := f.docRepo(v, v.Owner+"/"+v.Name)
	if !ok {
		f.unresolved(w, v.First, v)
		return
	}
	s := f.Commits
	c, found := s.revisions(&r).Revision(v.Ref)
	data := map[string]any{keyDatabaseID: r.ID, keyNameWithOwner: repo, keyObject: nil}
	if found {
		data[keyObject] = map[string]any{typename: "Commit", keyID: commitID(r.ID, c.SHA), keyOID: c.SHA, "statusCheckRollup": s.rollupOf(repo, c.SHA, v)}
	}
	f.sendDocument(w, v.First, map[string]any{keyRepository: data})
}

// commitID is the node id of commit sha in the repository of id repoID.
// GitHub names a pull request's commits by the repository the pull request
// belongs to, a fork's included, so its last commit and the repository's
// object at that sha answer one id and one rollup.
func commitID(repoID int64, sha string) string {
	return "C_" + strconv.FormatInt(repoID, 10) + "_" + sha
}

// rollupOf is the status rollup of commit sha in repo, a page of its
// contexts under v's first and after, nil where it carries none.
func (s *Commits) rollupOf(repo, sha string, v *docVariables) any {
	s.mu.Lock()
	nodes, statusCounts := newestContexts(s.statuses[repo+"@"+sha])
	checkCounts := map[string]int{}
	for _, run := range s.checks[repo+"@"+sha] {
		state := run.Status
		if state == "completed" {
			state = run.Conclusion
		}
		checkCounts[upper(state)]++
		nodes = append(nodes, map[string]any{
			typename: "CheckRun", keyName: run.Name, "status": upper(run.Status), keyConclusion: nullable(upper(run.Conclusion)),
			"detailsUrl": run.DetailsURL, "startedAt": stamp(run.StartedAt), "completedAt": stamp(run.CompletedAt),
		})
	}
	s.mu.Unlock()
	if len(nodes) == 0 {
		return nil
	}
	start, end := window(v, len(nodes))
	return map[string]any{"contexts": map[string]any{
		keyTotalCount: len(nodes), "checkRunCountsByState": counts(checkCounts), "statusContextCountsByState": counts(statusCounts),
		keyPageInfo: map[string]any{keyHasNextPage: end < len(nodes), keyEndCursor: strconv.Itoa(end)},
		keyNodes:    nodes[start:end],
	}}
}

// newestContexts is the newest status of each context, as a StatusContext
// node, and the count of each GraphQL state among them.
func newestContexts(held []Status) (nodes []map[string]any, counted map[string]int) {
	counted = map[string]int{}
	seen := map[string]bool{}
	for i := len(held) - 1; i >= 0; i-- {
		st := &held[i]
		if seen[st.Context] {
			continue
		}
		seen[st.Context] = true
		counted[upper(st.State)]++
		nodes = append(nodes, map[string]any{
			typename: "StatusContext", "context": st.Context, keyDescription: st.Description, "targetUrl": st.TargetURL,
			keyState: upper(st.State), keyCreatedDoc: stamp(st.CreatedAt),
		})
	}
	return nodes, counted
}

// counts is a count map as a count array, in a fixed order.
func counts(by map[string]int) []map[string]any {
	keys := make([]string, 0, len(by))
	for k := range by {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, map[string]any{keyState: k, "count": by[k]})
	}
	return out
}
