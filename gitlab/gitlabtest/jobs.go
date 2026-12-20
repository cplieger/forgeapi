package gitlabtest

import (
	"net/http"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Job is one job of a pipeline a [Fake] serves.
type Job struct {
	Name  string
	Stage string
	// Status is one of GitLab's job statuses
	// (gitlab-src app/models/concerns/ci/has_status.rb:9).
	Status string
	ID     int64
	// Pipeline is the id of the pipeline the job belongs to.
	Pipeline int64
	// Trigger says a trigger job, which the bridges route lists and the
	// jobs route does not (gitlab-src app/finders/ci/jobs_finder.rb:121-128).
	Trigger      bool
	AllowFailure bool
	// Retried says an attempt a later one replaced, which neither list
	// answers (gitlab-src app/finders/ci/jobs_finder.rb:71).
	Retried bool
}

// AddJob adds a copy of j to project projectID.
func (s *Pipelines) AddJob(projectID int64, j *Job) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.jobs == nil {
		s.jobs = map[int64][]Job{}
	}
	s.jobs[projectID] = append(s.jobs[projectID], *j)
}

// Job is job id of project projectID as the fake holds it now, false where
// it holds none.
func (s *Pipelines) Job(projectID, id int64) (Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.jobs[projectID], func(j Job) bool { return j.ID == id })
	if i < 0 {
		return Job{}, false
	}
	return s.jobs[projectID][i], true
}

func (s *Pipelines) jobRoutes(m *seam.Mux) {
	const one = "/projects/{id}/pipelines/{pipeline_id}"
	m.HandleFunc("GET "+one+"/jobs", s.f.inProject(s.withPipeline(s.listJobs(false))))
	m.HandleFunc("GET "+one+"/bridges", s.f.inProject(s.withPipeline(s.listJobs(true))))
	m.HandleFunc("POST /projects/{id}/jobs/{job_id}/play", s.f.writing(s.f.inProject(s.play)))
}

// listJobs answers the latest jobs of the route's pipeline, the trigger
// jobs where trigger, of the statuses scope names
// (gitlab-src lib/api/ci/pipelines.rb:218-230 and :254-257,
// app/finders/ci/jobs_finder.rb:66-72 and :82-95).
func (s *Pipelines) listJobs(trigger bool) func(http.ResponseWriter, *http.Request, project, *Pipeline) {
	return func(w http.ResponseWriter, r *http.Request, p project, pl *Pipeline) {
		scope := r.URL.Query()["scope"]
		if len(scope) == 0 {
			scope = r.URL.Query()["scope[]"]
		}
		rows := []map[string]any{}
		for _, j := range s.jobs[p.id] {
			if j.Pipeline == pl.ID && j.Trigger == trigger && !j.Retried && (len(scope) == 0 || slices.Contains(scope, j.Status)) {
				rows = append(rows, s.job(p, &j))
			}
		}
		send(w, paged(w, r, rows))
	}
}

// job is j as Entities::Ci::JobBasic answers it
// (gitlab-src lib/api/entities/ci/job_basic.rb:6-31).
func (s *Pipelines) job(p project, j *Job) map[string]any {
	return map[string]any{
		keyID: j.ID, keyStatus: j.Status, "stage": j.Stage, keyName: j.Name, "allow_failure": j.AllowFailure,
		keyWebURL: s.f.WebURL() + "/" + p.path + "/-/jobs/" + strconv.FormatInt(j.ID, 10),
	}
}

// play starts a manual job, answering it 200 as pending, and answers 400
// "Unplayable Job" for any other
// (gitlab-src lib/api/ci/jobs.rb:285-311, app/models/ci/build.rb:670-672,
// lib/api/helpers.rb:628-630 and :752-756).
func (s *Pipelines) play(w http.ResponseWriter, r *http.Request, p project) {
	id, err := strconv.ParseInt(r.PathValue("job_id"), 10, 64)
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.jobs[p.id], func(j Job) bool { return j.ID == id })
	switch {
	case err != nil || i < 0:
		notFound(w, "")
	case s.jobs[p.id][i].Status != "manual":
		apiError(w, http.StatusBadRequest, "400 Bad request - Unplayable Job")
	default:
		j := &s.jobs[p.id][i]
		j.Status = statusPending
		send(w, s.job(p, j))
	}
}
