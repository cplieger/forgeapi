package giteatest

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Commit is one commit a [Fake] serves, which the commit and status read
// routes resolve by its id, a tag at it or a branch of Branches.
type Commit struct {
	SHA string
	// Branches are branches at the commit: where several commits list one,
	// it names the last one added, as a push moves it.
	Branches []string
}

// Status is one commit status
// (gitea-src modules/structs/status.go:13-32).
type Status struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	// State is "pending", "success", "error", "failure", "warning" or
	// "skipped" (gitea-src modules/commitstatus/commit_status.go:10-23).
	State       string
	Context     string
	Description string
	TargetURL   string
	ID          int64
}

// Run is one action run a [Fake] serves, its Status the products' model
// status (forgejo-src models/actions/status.go:28-37).
type Run struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	// StartedAt and StoppedAt are the zero time answered as null.
	StartedAt time.Time
	StoppedAt time.Time
	// Status is "waiting", "running", "blocked", "success", "failure",
	// "cancelled" or "skipped".
	Status     string
	Title      string
	WorkflowID string
	Ref        string
	SHA        string
	Event      string
	// TriggerUser is the login that started it.
	TriggerUser string
	ID          int64
	Number      int64
	// Attempt is the run's attempt, from 1.
	Attempt int64
	// NeedApproval marks a fork's run waiting on approval.
	NeedApproval bool
}

// Checks is the commit, status and run state a [Fake] serves, by
// repository "owner/name".
type Checks struct {
	f        *Fake
	commits  map[string][]Commit
	statuses map[string][]Status
	runs     map[string][]Run
	mu       sync.Mutex
}

// AddCommit adds a copy of c to repository repo.
func (s *Checks) AddCommit(repo string, c *Commit) {
	held := *c
	held.Branches = slices.Clone(c.Branches)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.commits == nil {
		s.commits = map[string][]Commit{}
	}
	s.commits[repo] = append(s.commits[repo], held)
}

// AddStatus adds st to commit sha of repo, newest last.
func (s *Checks) AddStatus(repo, sha string, st *Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.statuses == nil {
		s.statuses = map[string][]Status{}
	}
	s.statuses[repo+"@"+sha] = append(s.statuses[repo+"@"+sha], *st)
	s.f.mu.Lock()
	s.f.lastID = max(s.f.lastID, st.ID)
	s.f.mu.Unlock()
}

// AddRun adds a copy of run to repository repo.
func (s *Checks) AddRun(repo string, run *Run) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs == nil {
		s.runs = map[string][]Run{}
	}
	s.runs[repo] = append(s.runs[repo], *run)
}

// Statuses is every status of commit sha of repo, oldest first.
func (s *Checks) Statuses(repo, sha string) []Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.statuses[repo+"@"+sha])
}

// Run is run id of repo as the fake holds it now, false where it holds
// none.
func (s *Checks) Run(repo string, id int64) (Run, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.runs[repo], func(r Run) bool { return r.ID == id })
	if i < 0 {
		return Run{}, false
	}
	return s.runs[repo][i], true
}

func (s *Checks) routes(m *seam.Mux) {
	const one = "/repos/{owner}/{repo}/actions/runs/{run}"
	in := inRepo
	m.HandleFunc("GET /repos/{owner}/{repo}/commits/{ref}/status", in(s.combined))
	m.HandleFunc("GET "+runsPath, s.f.from(giteaRuns, always, in(s.list)))
	m.HandleFunc("GET "+one, in(s.withRun(s.read)))
	m.HandleFunc("POST "+one+"/cancel", s.f.from(gitea28, always, authed(in(s.withRun(s.cancel)))))
	m.HandleFunc("POST "+one+"/force-cancel", s.f.from(gitea28, never, authed(in(s.withRun(s.cancel)))))
	m.HandleFunc("POST "+one+"/rerun", s.f.from(giteaRerun, forgejoRerun, authed(in(s.withRun(s.rerun(false))))))
	m.HandleFunc("POST "+one+"/rerun-failed-jobs", s.f.from(giteaRerun, never, authed(in(s.withRun(s.rerun(true))))))
}

// revisions resolves a ref as git's object lookup does
// (modules/git/repo_commit_nogogit.go ConvertToGitID) and shares each
// commit's slices and tree, which nothing edits once the commit is added.
func (s *Checks) revisions(repo string, refs heads) seam.Revisions[Commit] {
	s.mu.Lock()
	defer s.mu.Unlock()
	return seam.Revisions[Commit]{
		Commits: slices.Clone(s.commits[repo]), ID: func(c *Commit) string { return c.SHA }, Branches: func(c *Commit) []string { return c.Branches },
		Tags: refs.tags, Head: refs.head,
	}
}

// heads is a repository's names a revision reads beside its commits: its
// default branch, which HEAD names, and its tags.
type heads struct {
	tags map[string]string
	head string
}

// headsOf is repo's [heads], read before Checks.mu is taken.
func (f *Fake) headsOf(repo string) heads {
	owner, name, _ := strings.Cut(repo, "/")
	x, _ := f.Repo(owner, name)
	return heads{tags: f.Releases.tagCommits(repo), head: x.DefaultBranch}
}

// giteaStatusCommit is the first Gitea release whose combined status names
// the commit and the count on a page holding no status, where earlier Gitea
// and every Forgejo answer every field zero with no X-Total-Count, and
// giteaStatusLink the first that links the next page
// (routers/api/v1/repo/status.go GetCombinedCommitStatusByRef at Gitea
// v1.24.0, v1.25.0 and v1.26.0, Forgejo v15.0.9 to v17.0.1).
var (
	giteaStatusCommit = release{1, 25}
	giteaStatusLink   = release{1, 26}
)

func (s *Checks) statusRecord(repo, sha string, st *Status) map[string]any {
	return map[string]any{
		keyID: st.ID, keyStatus: st.State, "target_url": st.TargetURL, keyDescription: st.Description,
		keyURL: s.f.APIURL() + "/repos/" + repo + "/statuses/" + sha, "context": st.Context,
		"creator": s.f.person(s.f.login()), keyCreatedAt: stamp(st.CreatedAt), keyUpdatedAt: stamp(st.UpdatedAt),
	}
}

// combined answers the newest status of each context of the commit a ref
// names, a page of them, and their combined state: failure where any
// errored, failed or warned, success where every one succeeded or was
// skipped, pending otherwise (gitea-src routers/api/v1/api.go:1475,
// modules/commitstatus/commit_status.go:61-81), linked and counted from the
// releases [giteaStatusLink] and [giteaStatusCommit] name.
func (s *Checks) combined(w http.ResponseWriter, r *http.Request, repo string) {
	c, ok := s.revisions(repo, s.f.headsOf(repo)).Revision(r.PathValue("ref"))
	s.mu.Lock()
	held := slices.Clone(s.statuses[repo+"@"+c.SHA])
	s.mu.Unlock()
	if !ok {
		notFound(w)
		return
	}
	var newest []Status
	for _, st := range slices.Backward(held) {
		if !slices.ContainsFunc(newest, func(have Status) bool { return have.Context == st.Context }) {
			newest = append(newest, st)
		}
	}
	slices.Reverse(newest)
	rows := make([]map[string]any, 0, len(newest))
	for i := range newest {
		rows = append(rows, s.statusRecord(repo, c.SHA, &newest[i]))
	}
	page := paged(w, r, rows)
	if !s.f.serves(giteaStatusLink, never) {
		w.Header().Del("Link")
	}
	if len(page) == 0 && !s.f.serves(giteaStatusCommit, never) {
		w.Header().Del("X-Total-Count")
		send(w, map[string]any{keyState: "", keySHA: "", keyTotalCount: 0, "statuses": nil, "repository": nil, "commit_url": "", keyURL: ""})
		return
	}
	send(w, map[string]any{
		keyState: combine(newest), keySHA: c.SHA, keyTotalCount: len(newest), "statuses": page,
		"commit_url": s.f.APIURL() + "/repos/" + repo + "/commits/" + c.SHA, keyURL: s.f.APIURL() + "/repos/" + repo + "/commits/" + c.SHA + "/status",
	})
}

func combine(statuses []Status) string {
	succeeded := 0
	for i := range statuses {
		switch statuses[i].State {
		case "error", runFailure, "warning":
			return runFailure
		case runSuccess, runSkipped:
			succeeded++
		}
	}
	if succeeded > 0 && succeeded == len(statuses) {
		return runSuccess
	}
	return statePending
}

// done reports whether a model status has stopped.
func done(status string) bool {
	return slices.Contains([]string{runSuccess, runFailure, runCancelled, runSkipped}, status)
}

// giteaState is a model status as Gitea's run record answers it: its
// status and conclusion (gitea-src services/convert/convert.go:427-451).
func giteaState(status string) (state, conclusion string) {
	switch status {
	case runWaiting:
		return "queued", ""
	case "blocked":
		return runWaiting, ""
	case "running":
		return "in_progress", ""
	}
	return "completed", status
}

// holdsFilter reports whether a run of model status holds Gitea's status
// filter value v (gitea-src routers/api/v1/shared/action.go:120-145), or
// on Forgejo names it (forgejo-src routers/api/v1/repo/action.go:941-950).
func (s *Checks) holdsFilter(v, status string) bool {
	if s.f.forgejo() {
		return v == status
	}
	switch v {
	case statePending, runWaiting, "requested", "action_required":
		return status == "blocked"
	case "queued":
		return status == runWaiting
	case "in_progress":
		return status == "running"
	case "completed":
		return done(status)
	case "neutral":
		return status == runSkipped
	case "timed_out":
		return status == runCancelled
	}
	return v == status
}

// list answers the repository's runs newest first, of any status the
// query names.
func (s *Checks) list(w http.ResponseWriter, r *http.Request, repo string) {
	filters := r.URL.Query()[keyStatus]
	s.mu.Lock()
	held := slices.Clone(s.runs[repo])
	s.mu.Unlock()
	slices.SortFunc(held, func(a, b Run) int { return int(b.ID - a.ID) })
	var rows []map[string]any
	for i := range held {
		if len(filters) == 0 || slices.ContainsFunc(filters, func(v string) bool { return s.holdsFilter(v, held[i].Status) }) {
			rows = append(rows, s.record(repo, &held[i]))
		}
	}
	page := paged(w, r, rows)
	send(w, map[string]any{keyTotalCount: len(rows), "workflow_runs": page})
}

// withRun answers the route's run to next with s.mu held, 404 where the
// repository holds none.
func (s *Checks) withRun(next func(http.ResponseWriter, *http.Request, string, *Run)) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, r *http.Request, repo string) {
		id, err := strconv.ParseInt(r.PathValue("run"), 10, 64)
		s.mu.Lock()
		defer s.mu.Unlock()
		i := slices.IndexFunc(s.runs[repo], func(run Run) bool { return run.ID == id })
		if err != nil || i < 0 {
			notFound(w)
			return
		}
		next(w, r, repo, &s.runs[repo][i])
	}
}

func (s *Checks) read(w http.ResponseWriter, _ *http.Request, repo string, run *Run) {
	send(w, s.record(repo, run))
}

// record is run as each product's run record answers it: Gitea's
// ActionWorkflowRun (gitea-src modules/structs/repo_actions.go:107-136,
// services/convert/convert.go:260-330) or Forgejo's ActionRun
// (forgejo-src modules/structs/action.go:74-125).
func (s *Checks) record(repo string, run *Run) map[string]any {
	page := s.f.WebURL() + "/" + repo + "/actions/runs/" + strconv.FormatInt(run.Number, 10)
	s.f.mu.Lock()
	repoID := int64(0)
	if i := slices.IndexFunc(s.f.repos, func(x Repo) bool { return x.Owner+"/"+x.Name == repo }); i >= 0 {
		repoID = s.f.repos[i].ID
	}
	s.f.mu.Unlock()
	if s.f.forgejo() {
		var duration time.Duration
		if !run.StartedAt.IsZero() && !run.StoppedAt.IsZero() {
			duration = run.StoppedAt.Sub(run.StartedAt)
		}
		return map[string]any{
			keyID: run.ID, keyTitle: run.Title, "workflow_id": run.WorkflowID, "index_in_repo": run.Number,
			"trigger_user": s.f.person(run.TriggerUser), "prettyref": run.Ref, "is_ref_deleted": false, "commit_sha": run.SHA,
			"is_fork_pull_request": run.NeedApproval, "need_approval": run.NeedApproval, "approved_by": 0, "event": run.Event,
			"event_payload": "", "trigger_event": run.Event, keyStatus: run.Status, "started": stamp(run.StartedAt),
			"stopped": stamp(run.StoppedAt), keyCreated: stamp(run.CreatedAt), "updated": stamp(run.UpdatedAt),
			"duration": duration, keyWebURL: page, "ScheduleID": 0,
		}
	}
	state, conclusion := giteaState(run.Status)
	attempt := max(run.Attempt, 1)
	var previous any
	if attempt > 1 {
		previous = s.f.APIURL() + "/repos/" + repo + "/actions/runs/" + strconv.FormatInt(run.ID, 10) + "/attempts/" + strconv.FormatInt(attempt-1, 10)
	}
	return map[string]any{
		keyID: run.ID, keyURL: s.f.APIURL() + "/repos/" + repo + "/actions/runs/" + strconv.FormatInt(run.ID, 10),
		"previous_attempt_url": previous, keyWebURL: page, "display_title": run.Title, "path": run.WorkflowID + "@refs/heads/" + run.Ref,
		"event": run.Event, "run_attempt": attempt, "run_number": run.Number, "repository_id": repoID, "head_sha": run.SHA,
		"head_branch": run.Ref, keyStatus: state, keyConclusion: conclusion, "pull_requests": []any{},
		"started_at": stamp(run.StartedAt), "completed_at": stamp(run.StoppedAt),
		keyCreatedAt: stamp(run.CreatedAt), keyUpdatedAt: stamp(run.UpdatedAt),
		"actor": s.f.person(run.TriggerUser), "trigger_actor": s.f.person(run.TriggerUser),
	}
}

// cancel stops a run that has not stopped. Gitea, from 28, answers the run
// and 409 for a stopped one (gitea-src v28.4.0
// routers/api/v1/repo/actions_run.go:135-157); Forgejo answers 204, a
// stopped run left as it is, and has no forced cancel
// (forgejo-src routers/api/v1/repo/action.go:1106-1162, api.go:943).
func (s *Checks) cancel(w http.ResponseWriter, _ *http.Request, repo string, run *Run) {
	if done(run.Status) && !s.f.forgejo() {
		apiError(w, http.StatusConflict, "run is already completed")
		return
	}
	if !done(run.Status) {
		now := s.f.now()
		run.Status, run.StoppedAt, run.UpdatedAt = runCancelled, now, now
	}
	if s.f.forgejo() {
		noContent(w)
		return
	}
	send(w, s.record(repo, run))
}

// rerun starts a stopped run again. Gitea's failed-job re-run answers 201 and 400 for a
// run with no failed job, its whole-run re-run 201 with the run (gitea-src
// routers/api/v1/repo/action.go:1412-1506); Forgejo's whole-run re-run
// answers 204 (forgejo-src routers/api/v1/repo/action.go:1167-1231), and it
// has no failed-job route. A run still going answers 400 (gitea-src
// services/actions/rerun.go:71-74).
func (s *Checks) rerun(failedJobs bool) func(http.ResponseWriter, *http.Request, string, *Run) {
	return func(w http.ResponseWriter, _ *http.Request, repo string, run *Run) {
		switch {
		case failedJobs && run.Status != runFailure && run.Status != runCancelled:
			apiError(w, http.StatusBadRequest, "this workflow run has no failed jobs to re-run")
			return
		case !done(run.Status):
			apiError(w, http.StatusBadRequest, "this workflow run is not done")
			return
		}
		run.Status, run.StartedAt, run.StoppedAt, run.UpdatedAt = runWaiting, time.Time{}, time.Time{}, s.f.now()
		run.Attempt = max(run.Attempt, 1) + 1
		switch {
		case s.f.forgejo():
			noContent(w)
		case failedJobs:
			w.WriteHeader(http.StatusCreated)
		default:
			sendAt(w, http.StatusCreated, s.record(repo, run))
		}
	}
}
