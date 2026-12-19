package gitlabtest

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Pipeline is one pipeline a [Fake] serves
// (gitlab-src lib/api/entities/ci/pipeline_basic.rb:7-22,
// ci/pipeline.rb:7-27).
type Pipeline struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	// StartedAt, FinishedAt and CommittedAt are the zero time answered as
	// null.
	StartedAt   time.Time
	FinishedAt  time.Time
	CommittedAt time.Time
	Ref         string
	SHA         string
	// Status is one of GitLab's pipeline statuses
	// (gitlab-src app/models/concerns/ci/has_status.rb:9).
	Status string
	Source string
	Name   string
	// User is the username that started it.
	User string
	ID   int64
	IID  int64
	// Duration and QueuedDuration are seconds, zero answered as null.
	Duration       int
	QueuedDuration int
	Tag            bool
}

// Commit is one commit a [Fake] serves, which the commit route resolves by
// its id, a tag at it or a branch of Branches
// (gitlab-src lib/api/entities/commit.rb:6-49).
type Commit struct {
	// AuthoredAt and CommittedAt are the git author's and committer's times.
	AuthoredAt  time.Time
	CommittedAt time.Time
	SHA         string
	// Title is the message's first line, Message the whole message.
	Title   string
	Message string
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

// Status is one commit status
// (gitlab-src lib/api/entities/commit_status.rb:6-36).
type Status struct {
	CreatedAt time.Time
	// StartedAt and FinishedAt are the zero time answered as null.
	StartedAt  time.Time
	FinishedAt time.Time
	// Status is "pending", "running", "success", "failed", "canceled" or
	// "skipped".
	Status       string
	Name         string
	Ref          string
	Description  string
	TargetURL    string
	ID           int64
	PipelineID   int64
	AllowFailure bool
}

// Pipelines is the pipeline, commit and status state a [Fake] serves, by
// project id.
type Pipelines struct {
	f         *Fake
	pipelines map[int64][]Pipeline
	commits   map[int64][]Commit
	statuses  map[string][]Status
	jobs      map[int64][]Job
	mu        sync.Mutex
}

// Add adds a copy of p to project projectID.
func (s *Pipelines) Add(projectID int64, p *Pipeline) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pipelines == nil {
		s.pipelines = map[int64][]Pipeline{}
	}
	s.pipelines[projectID] = append(s.pipelines[projectID], *p)
}

// AddCommit adds a copy of c to project projectID. It panics on files no
// repository holds (a path that is not slash-separated names, a path
// naming both a file and a directory, a [File] its doc does not admit)
// and, since git names them by SHA-1, on files under Go's FIPS 140-only
// mode. A commit list that walks to a parent the project holds no commit
// of answers 500 naming it.
func (s *Pipelines) AddCommit(projectID int64, c *Commit) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.commits == nil {
		s.commits = map[int64][]Commit{}
	}
	held := *c
	held.Branches, held.Parents, held.Files = slices.Clone(c.Branches), slices.Clone(c.Parents), nil
	held.tree = seam.NewTree(c.Files)
	s.commits[projectID] = append(s.commits[projectID], held)
}

// AddStatus adds st to commit sha of project projectID, newest last.
func (s *Pipelines) AddStatus(projectID int64, sha string, st *Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.statuses == nil {
		s.statuses = map[string][]Status{}
	}
	key := statusKey(projectID, sha)
	s.statuses[key] = append(s.statuses[key], *st)
}

// Pipeline is pipeline id of project projectID as the fake holds it now,
// false where it holds none.
func (s *Pipelines) Pipeline(projectID, id int64) (Pipeline, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.pipelines[projectID], func(p Pipeline) bool { return p.ID == id })
	if i < 0 {
		return Pipeline{}, false
	}
	return s.pipelines[projectID][i], true
}

// Statuses is every status of commit sha of project projectID, oldest
// first.
func (s *Pipelines) Statuses(projectID int64, sha string) []Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.statuses[statusKey(projectID, sha)])
}

func statusKey(projectID int64, sha string) string {
	return strconv.FormatInt(projectID, 10) + "@" + sha
}

func (s *Pipelines) routes(m *seam.Mux) {
	const one = "/projects/{id}/pipelines/{pipeline_id}"
	m.HandleFunc("GET /projects/{id}/pipelines", s.f.inProject(s.list))
	m.HandleFunc("GET "+one, s.f.inProject(s.withPipeline(s.read)))
	m.HandleFunc("POST "+one+"/cancel", s.f.writing(s.f.inProject(s.withPipeline(s.cancel))))
	m.HandleFunc("POST "+one+"/retry", s.f.writing(s.f.inProject(s.withPipeline(s.retry))))
	m.HandleFunc("GET /projects/{id}/repository/commits", s.f.inProject(s.listCommits))
	m.HandleFunc("GET /projects/{id}/repository/commits/{sha}", s.f.inProject(s.readCommit))
	m.HandleFunc("GET /projects/{id}/repository/commits/{sha}/statuses", s.f.inProject(s.listStatuses))
	m.HandleFunc("POST /projects/{id}/statuses/{sha}", s.f.writing(s.f.inProject(s.setStatus)))
	s.jobRoutes(m)
	s.treeRoutes(m)
}

// list answers the project's pipelines in id order, newest first unless
// sort=asc, of the status the query names, created strictly after
// created_after (gitlab-src lib/api/ci/pipelines.rb:92,
// app/finders/concerns/created_at_filter.rb:6).
func (s *Pipelines) list(w http.ResponseWriter, r *http.Request, p project) {
	q := r.URL.Query()
	after, afterErr := time.Parse(time.RFC3339, q.Get("created_after"))
	s.mu.Lock()
	held := slices.Clone(s.pipelines[p.id])
	s.mu.Unlock()
	slices.SortFunc(held, func(a, b Pipeline) int {
		if q.Get("sort") == "asc" {
			return int(a.ID - b.ID)
		}
		return int(b.ID - a.ID)
	})
	var rows []map[string]any
	for i := range held {
		pl := &held[i]
		if status := q.Get(keyStatus); status != "" && pl.Status != status || afterErr == nil && !pl.CreatedAt.After(after) {
			continue
		}
		rows = append(rows, s.basic(p, pl))
	}
	send(w, paged(w, r, rows))
}

// withPipeline answers the route's pipeline to next with s.mu held, 404
// "Not found" where the project holds none.
func (s *Pipelines) withPipeline(next func(http.ResponseWriter, *http.Request, project, *Pipeline)) func(http.ResponseWriter, *http.Request, project) {
	return func(w http.ResponseWriter, r *http.Request, p project) {
		id, err := strconv.ParseInt(r.PathValue("pipeline_id"), 10, 64)
		s.mu.Lock()
		defer s.mu.Unlock()
		i := slices.IndexFunc(s.pipelines[p.id], func(pl Pipeline) bool { return pl.ID == id })
		if err != nil || i < 0 {
			notFound(w, "")
			return
		}
		next(w, r, p, &s.pipelines[p.id][i])
	}
}

func (s *Pipelines) basic(p project, pl *Pipeline) map[string]any {
	return map[string]any{
		keyID: pl.ID, keyIID: pl.IID, keyProjectID: p.id, keySHA: pl.SHA, keyRef: pl.Ref, keyStatus: pl.Status, "source": pl.Source,
		keyCreatedAt: stamp(pl.CreatedAt), keyUpdatedAt: stamp(pl.UpdatedAt), keyName: pl.Name,
		keyWebURL: s.f.WebURL() + "/" + p.path + "/-/pipelines/" + strconv.FormatInt(pl.ID, 10),
	}
}

// record is pl as Entities::Ci::Pipeline answers it.
func (s *Pipelines) record(p project, pl *Pipeline) map[string]any {
	rec := s.basic(p, pl)
	var duration, queued any
	if pl.Duration != 0 {
		duration = pl.Duration
	}
	if pl.QueuedDuration != 0 {
		queued = pl.QueuedDuration
	}
	rec["before_sha"], rec["tag"], rec["yaml_errors"], rec["user"] = "0000000000000000000000000000000000000000", pl.Tag, nil, s.f.person(pl.User)
	rec["started_at"], rec["finished_at"], rec["committed_at"] = stamp(pl.StartedAt), stamp(pl.FinishedAt), stamp(pl.CommittedAt)
	rec["duration"], rec["queued_duration"], rec["coverage"], rec["archived"] = duration, queued, nil, false
	return rec
}

func (s *Pipelines) read(w http.ResponseWriter, _ *http.Request, p project, pl *Pipeline) {
	send(w, s.record(p, pl))
}

// cancelable is the statuses a cancel stops
// (gitlab-src app/models/concerns/ci/has_status.rb:50).
var cancelable = []string{"created", "waiting_for_resource", "preparing", "waiting_for_callback", statusPending, statusRunning, "manual", "scheduled"}

// cancel stops a cancelable pipeline and answers it 200, an uncancelable
// one answered unchanged, as the route does
// (gitlab-src lib/api/ci/pipelines.rb:475-490).
func (s *Pipelines) cancel(w http.ResponseWriter, _ *http.Request, p project, pl *Pipeline) {
	if slices.Contains(cancelable, pl.Status) {
		now := s.f.now()
		pl.Status, pl.FinishedAt, pl.UpdatedAt = statusCanceled, now, now
	}
	send(w, s.record(p, pl))
}

// retry queues a failed or canceled pipeline again and answers it 201
// (gitlab-src lib/api/ci/pipelines.rb:446-456,
// app/models/concerns/ci/has_status.rb:44).
func (s *Pipelines) retry(w http.ResponseWriter, _ *http.Request, p project, pl *Pipeline) {
	if pl.Status == "failed" || pl.Status == statusCanceled {
		pl.Status, pl.FinishedAt, pl.UpdatedAt = statusPending, time.Time{}, s.f.now()
	}
	sendAt(w, http.StatusCreated, s.record(p, pl))
}

// revisions is the project's commits, with tags, as its routes resolve a
// ref. It copies the commit slice alone: each commit's branch and parent
// slices and its tree are shared, since a commit is never edited once
// added. It takes s.mu for the copy alone, so no walk of it holds the lock.
func (s *Pipelines) revisions(p project, tags map[string]string) seam.Revisions[Commit] {
	s.mu.Lock()
	defer s.mu.Unlock()
	return seam.Revisions[Commit]{
		Commits: slices.Clone(s.commits[p.id]), ID: func(c *Commit) string { return c.SHA }, Branches: func(c *Commit) []string { return c.Branches },
		Tags: tags, Head: p.head,
	}
}

// readCommit answers the commit a revision names, 404 "Commit Not Found"
// where none (gitlab-src lib/api/commits.rb:454,
// lib/api/entities/commit.rb:6-49).
func (s *Pipelines) readCommit(w http.ResponseWriter, r *http.Request, p project) {
	c, ok := s.revisions(p, s.f.Releases.tagCommits(p.id)).Revision(r.PathValue(keySHA))
	if !ok {
		notFound(w, "Commit")
		return
	}
	send(w, s.f.commitRecord(p, &c))
}

// listCommits answers the commit list: the history of the commit ref_name
// names, the default branch where none, under path where one is named, in
// offset pages without x-total and x-total-pages, which the route withholds;
// 404 "Commit Not Found" for a revision naming no commit (gitlab-src
// lib/api/commits.rb:31-110) and 500 for a history missing a parent. The
// history is git log's default walk ([seam.Revisions.History]); Gitaly's
// walk of a merge is unverified.
func (s *Pipelines) listCommits(w http.ResponseWriter, r *http.Request, p project) {
	q := r.URL.Query()
	revs := s.revisions(p, s.f.Releases.tagCommits(p.id))
	from, ok := revs.Revision(cmp.Or(q.Get("ref_name"), p.head))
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
	case !ok:
		notFound(w, "Commit")
		return
	case err != nil:
		apiError(w, http.StatusInternalServerError, "gitlabtest: "+err.Error())
		return
	}
	served := paged(w, r, history)
	w.Header().Del("X-Total")
	w.Header().Del("X-Total-Pages")
	rows := make([]map[string]any, len(served))
	for i := range served {
		rows[i] = s.f.commitRecord(p, &served[i])
	}
	send(w, rows)
}

func (f *Fake) commitRecord(p project, c *Commit) map[string]any {
	return map[string]any{
		keyID: c.SHA, "short_id": c.SHA[:min(8, len(c.SHA))], keyCreatedAt: stamp(c.CommittedAt), "parent_ids": append([]string{}, c.Parents...),
		"author_name": c.Author, keyTitle: c.Title, keyMessage: c.Message, "committed_date": stamp(c.CommittedAt), "authored_date": stamp(c.AuthoredAt),
		keyWebURL: f.WebURL() + "/" + p.path + "/-/commit/" + c.SHA,
	}
}

// listStatuses answers the commit's statuses, the newest of each name
// unless all=true (gitlab-src lib/api/commit_statuses.rb:59, :41).
func (s *Pipelines) listStatuses(w http.ResponseWriter, r *http.Request, p project) {
	all := r.URL.Query().Get("all") == valueTrue
	s.mu.Lock()
	held := slices.Clone(s.statuses[statusKey(p.id, r.PathValue(keySHA))])
	s.mu.Unlock()
	author := s.f.author()
	var rows []map[string]any
	seen := map[string]bool{}
	for i := len(held) - 1; i >= 0; i-- {
		st := &held[i]
		if !all && seen[st.Name] {
			continue
		}
		seen[st.Name] = true
		rows = append(rows, statusRecord(r.PathValue(keySHA), st, author))
	}
	slices.Reverse(rows)
	send(w, paged(w, r, rows))
}

func statusRecord(sha string, st *Status, author map[string]any) map[string]any {
	return map[string]any{
		keyID: st.ID, keySHA: sha, keyRef: st.Ref, keyStatus: st.Status, keyName: st.Name, "target_url": nullable(st.TargetURL),
		keyDescription: nullable(st.Description), keyCreatedAt: stamp(st.CreatedAt), "started_at": stamp(st.StartedAt),
		"finished_at": stamp(st.FinishedAt), "allow_failure": st.AllowFailure, "coverage": nil, "pipeline_id": st.PipelineID,
		keyAuthor: author,
	}
}

// statusStates is the states a status write takes
// (gitlab-src lib/api/commit_statuses.rb:98-99).
var statusStates = []string{statusPending, statusRunning, "success", "failed", statusCanceled, "skipped"}

// setStatus adds a status to the commit a revision names, under its id,
// named "default" where neither name nor context is sent, its ref the
// default branch where none is; running stamps its start and a finished
// state its end; 400 for another state, 404 where no commit is named
// (gitlab-src lib/api/commit_statuses.rb:96-115, the commit read through
// user_project.commit).
func (s *Pipelines) setStatus(w http.ResponseWriter, r *http.Request, p project) {
	var body struct {
		State       string `json:"state"`
		Ref         string `json:"ref"`
		Name        string `json:"name"`
		Context     string `json:"context"`
		TargetURL   string `json:"target_url"`
		Description string `json:"description"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || !slices.Contains(statusStates, body.State) {
		sendAt(w, http.StatusBadRequest, map[string]any{keyError: "state does not have a valid value"})
		return
	}
	name := body.Name
	if name == "" {
		name = body.Context
	}
	if name == "" {
		name = "default"
	}
	now, id, author := s.f.now(), s.f.nextID(), s.f.author()
	branch := s.f.defaultBranch(p.id)
	c, ok := s.revisions(p, s.f.Releases.tagCommits(p.id)).Revision(r.PathValue(keySHA))
	if !ok {
		notFound(w, "Commit")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sha := c.SHA
	ref := body.Ref
	if ref == "" {
		ref = branch
	}
	st := Status{ID: id, Status: body.State, Name: name, Ref: ref, TargetURL: body.TargetURL, Description: body.Description, CreatedAt: now}
	if body.State != statusPending {
		st.StartedAt = now
	}
	if body.State != statusPending && body.State != statusRunning {
		st.FinishedAt = now
	}
	if s.statuses == nil {
		s.statuses = map[string][]Status{}
	}
	key := statusKey(p.id, sha)
	s.statuses[key] = append(s.statuses[key], st)
	sendAt(w, http.StatusCreated, statusRecord(sha, &st, author))
}

// defaultBranch is the default branch of project projectID.
func (f *Fake) defaultBranch(projectID int64) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i := slices.IndexFunc(f.projects, func(p Project) bool { return p.ID == projectID }); i >= 0 {
		return f.projects[i].DefaultBranch
	}
	return ""
}

// headOf is project projectID's latest pipeline on sha as the PipelineType
// document node answers it, nil where none ran there.
func (s *Pipelines) headOf(projectID int64, sha string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	var latest *Pipeline
	for i := range s.pipelines[projectID] {
		if pl := &s.pipelines[projectID][i]; pl.SHA == sha && (latest == nil || pl.ID > latest.ID) {
			latest = pl
		}
	}
	if latest == nil {
		return nil
	}
	gid := "gid://gitlab/Project/" + strconv.FormatInt(projectID, 10)
	return map[string]any{
		keyID: "gid://gitlab/Ci::Pipeline/" + strconv.FormatInt(latest.ID, 10), keyStatus: strings.ToUpper(latest.Status),
		keyProject: map[string]any{keyID: gid},
	}
}
