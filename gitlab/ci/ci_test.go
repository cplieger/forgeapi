package ci_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/ci"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// Expected values: which jobs hold a pipeline is GitLab's composite status
// rule, a manual job counting only where its allow_failure is false
// (gitlab-src lib/gitlab/ci/status/composite.rb at v19.6.3-ee,
// app/models/concerns/ci/has_status.rb:44-45); the routes are
// lib/api/ci/pipelines.rb:218-257 and lib/api/ci/jobs.rb:285-311.

const (
	projectID = 7
	pipeline  = 61
	token     = "glpat-example"
)

var project = forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: "group/sub/app"}

// held is a fake GitLab holding pipeline 61 of group/sub/app, waiting on its
// manual jobs, with jobs.
func held(t *testing.T, jobs ...gitlabtest.Job) *gitlabtest.Fake {
	t.Helper()
	f := gitlabtest.New(t)
	f.AddProject(&gitlabtest.Project{ID: projectID, Path: project.Selector, Name: "app", Visibility: "private", AccessLevel: 40})
	f.Pipelines.Add(projectID, &gitlabtest.Pipeline{ID: pipeline, IID: 3, Ref: "main", Status: "manual"})
	for i := range jobs {
		jobs[i].Pipeline = pipeline
		f.Pipelines.AddJob(projectID, &jobs[i])
	}
	return f
}

func plays(f *gitlabtest.Fake) []string {
	var out []string
	for _, r := range f.Requests() {
		if strings.HasPrefix(r.Route, "POST ") {
			out = append(out, r.Route)
		}
	}
	return out
}

func TestPlayManualJobsStartsTheJobsThePipelineWaitsOn(t *testing.T) {
	f := held(t,
		gitlabtest.Job{ID: 101, Name: "deploy", Stage: "deploy", Status: "manual"},
		gitlabtest.Job{ID: 102, Name: "optional", Stage: "deploy", Status: "manual", AllowFailure: true},
		gitlabtest.Job{ID: 103, Name: "build", Stage: "build", Status: "success"},
		gitlabtest.Job{ID: 104, Name: "downstream", Stage: "deploy", Status: "manual", Trigger: true},
		gitlabtest.Job{ID: 105, Name: "deploy", Stage: "deploy", Status: "manual", Retried: true},
		gitlabtest.Job{ID: 106, Name: "later", Stage: "cleanup", Status: "created"},
	)
	c := f.Client(t, token, forgeapi.WithMutationInterval(0))
	got, err := ci.PlayManualJobs(t.Context(), c, project, pipeline)
	if err != nil {
		t.Fatalf("PlayManualJobs = %v", err)
	}
	var ids []int64
	for _, j := range got {
		ids = append(ids, j.ID)
	}
	if !slices.Equal(ids, []int64{101, 104}) {
		t.Errorf("started %v, want the blocking manual job and the blocking trigger job", ids)
	}
	if len(got) == 2 && (got[0].Trigger || !got[1].Trigger || got[0].Name != "deploy" || got[0].Stage != "deploy" ||
		got[0].WebURL != f.WebURL()+"/group/sub/app/-/jobs/101") {
		t.Errorf("jobs = %+v, want deploy then the trigger job, each with its page", got)
	}
	want := []string{"POST /projects/group%2Fsub%2Fapp/jobs/101/play", "POST /projects/group%2Fsub%2Fapp/jobs/104/play"}
	if p := plays(f); !slices.Equal(p, want) {
		t.Errorf("writes = %v, want %v", p, want)
	}
	if j, _ := f.Pipelines.Job(projectID, 102); j.Status != "manual" {
		t.Errorf("the job allowed to fail is %q, want it left manual", j.Status)
	}
	for _, route := range []string{"GET /projects/group%2Fsub%2Fapp/pipelines/61/jobs", "GET /projects/group%2Fsub%2Fapp/pipelines/61/bridges"} {
		i := slices.IndexFunc(f.Requests(), func(r gitlabtest.Request) bool { return r.Route == route })
		if i < 0 || !strings.Contains(f.Requests()[i].Query, "scope=manual") || !strings.Contains(f.Requests()[i].Query, "per_page=100") {
			t.Errorf("%s sent as %v, want scope=manual in 100-row pages", route, f.Requests())
		}
	}
}

func TestPlayManualJobsReadsEveryPageOfManualJobs(t *testing.T) {
	jobs := make([]gitlabtest.Job, 0, 101)
	for i := range 101 {
		jobs = append(jobs, gitlabtest.Job{ID: int64(1000 + i), Name: "deploy", Stage: "deploy", Status: "manual"})
	}
	f := held(t, jobs...)
	got, err := ci.PlayManualJobs(t.Context(), f.Client(t, token, forgeapi.WithMutationInterval(0)), project, pipeline)
	if err != nil || len(got) != 101 {
		t.Fatalf("PlayManualJobs = (%d jobs, %v), want all 101", len(got), err)
	}
	if n := f.Sent("GET /projects/group%2Fsub%2Fapp/pipelines/61/jobs"); n != 2 {
		t.Errorf("read the job list %d times, want two pages", n)
	}
}

func TestPlayManualJobsOnAPipelineHoldingNoneSendsNoWrite(t *testing.T) {
	f := held(t, gitlabtest.Job{ID: 101, Name: "optional", Status: "manual", AllowFailure: true})
	got, err := ci.PlayManualJobs(t.Context(), f.Client(t, token), project, pipeline)
	if err != nil || len(got) != 0 {
		t.Errorf("PlayManualJobs = (%+v, %v), want no job", got, err)
	}
	if p := plays(f); len(p) != 0 {
		t.Errorf("writes = %v, want none", p)
	}
}

func TestPlayManualJobsAnswersTheJobsStartedBeforeARefusal(t *testing.T) {
	f := held(t,
		gitlabtest.Job{ID: 101, Name: "first", Status: "manual"},
		gitlabtest.Job{ID: 102, Name: "second", Status: "manual"},
	)
	f.Answer("POST /projects/group%2Fsub%2Fapp/jobs/102/play", http.StatusBadRequest, nil, `{"message":"400 Bad request - Unplayable Job"}`)
	got, err := ci.PlayManualJobs(t.Context(), f.Client(t, token, forgeapi.WithMutationInterval(0)), project, pipeline)
	if e, ok := errors.AsType[*forgeapi.Error](err); !ok || e.Status != http.StatusBadRequest {
		t.Errorf("error = %v, want the 400", err)
	}
	if len(got) != 1 || got[0].ID != 101 {
		t.Errorf("jobs = %+v, want the first, started before the refusal", got)
	}
}

func TestPlayManualJobsRefusesWhatItCannotSendBeforeAnyRequest(t *testing.T) {
	f := held(t)
	c := f.Client(t, token)
	n := len(f.Requests())
	for _, x := range []struct {
		name string
		repo forgeapi.RepoRef
		code string
		id   int64
	}{
		{"pipeline_id_zero", project, forgeapi.CodeRequestInvalid, 0},
		{"another_familys_reference", forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "octo/repo"}, forgeapi.CodeRepoRefInvalid, pipeline},
		{"a_dot_dot_path", forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: "group/../app"}, forgeapi.CodeRepoRefInvalid, pipeline},
	} {
		t.Run(x.name, func(t *testing.T) {
			_, err := ci.PlayManualJobs(t.Context(), c, x.repo, x.id)
			if e, ok := errors.AsType[*forgeapi.Error](err); !ok || e.Code != x.code {
				t.Errorf("error = %v, want %s", err, x.code)
			}
		})
	}
	if got := f.Requests()[n:]; len(got) != 0 {
		t.Errorf("sent %v, want nothing", got)
	}
}

func TestPlayManualJobsRefusesAPipelinePastItsPageCeiling(t *testing.T) {
	f := held(t)
	rows := make([]string, 100)
	for i := range rows {
		rows[i] = `{"id":1,"status":"manual","allow_failure":false}`
	}
	f.Answer("GET /projects/group%2Fsub%2Fapp/pipelines/61/jobs", http.StatusOK, nil, "["+strings.Join(rows, ",")+"]")
	_, err := ci.PlayManualJobs(t.Context(), f.Client(t, token), project, pipeline)
	if e, ok := errors.AsType[*forgeapi.Error](err); !ok || e.Code != forgeapi.CodeRequestInvalid {
		t.Errorf("error = %v, want request_invalid", err)
	}
	if n := f.Sent("GET /projects/group%2Fsub%2Fapp/pipelines/61/jobs"); n != 20 {
		t.Errorf("read %d pages, want the ceiling's 20", n)
	}
	if p := plays(f); len(p) != 0 {
		t.Errorf("writes = %v, want none", p)
	}
}

type credential struct{}

func (credential) Token(context.Context) (string, error) { return token, nil }
func (credential) Kind() forgeapi.CredKind               { return forgeapi.CredKindStatic }
func (credential) State() forgeapi.CredState             { return forgeapi.CredValid }

// foreign is a client of product p on a server answering p's witness, and
// the count of requests that server received after Open.
func foreign(t *testing.T, p forgeapi.Product) (*forgeapi.Client, func() int32) {
	t.Helper()
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		body, status := `{"message":"Not Found"}`, http.StatusNotFound
		switch {
		case strings.HasSuffix(r.URL.Path, "/api/v1/version") && p == forgeapi.ProductForgejo:
			body, status = `{"version":"11.0.0+gitea-1.22.0"}`, http.StatusOK
		case strings.HasSuffix(r.URL.Path, "/api/v1/version"):
			body, status = `{"version":"1.22.0"}`, http.StatusOK
		case strings.HasSuffix(r.URL.Path, "/swagger.v1.json"):
			body, status = `{"info":{"title":"Gitea API"},"paths":{}}`, http.StatusOK
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	c, err := forgeapi.Open(t.Context(), forgeapi.Connection{WebBaseURL: srv.URL, Family: forgeapi.FamilyGitea, Credential: credential{}},
		forgeapi.WithWireTransport(srv.Client().Transport), forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true), forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	if got := c.Caps().Product; got != p {
		t.Fatalf("Setup: the client serves %v, want %v", got, p)
	}
	before := sent.Load()
	return c, func() int32 { return sent.Load() - before }
}

func TestPlayManualJobsRefusesAnotherFamilyBeforeAnyRequest(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitea, forgeapi.ProductForgejo} {
		t.Run(p.String(), func(t *testing.T) {
			c, sent := foreign(t, p)
			_, err := ci.PlayManualJobs(t.Context(), c, project, pipeline)
			if e, ok := errors.AsType[*forgeapi.Error](err); !ok || e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported {
				t.Errorf("PlayManualJobs = %v, want unsupported", err)
			}
			if s, _ := ci.Offered(c, ci.FeatureManualJobs); s != forgeapi.SupportNo {
				t.Errorf("Offered = %v, want no", s)
			}
			if n := sent(); n != 0 {
				t.Errorf("sent %d requests, want none", n)
			}
		})
	}
	t.Run("GitHub", func(t *testing.T) {
		f := githubtest.New(t, forgeapi.ProductGitHubCom)
		c := f.Client(t, token)
		n := len(f.Requests())
		_, err := ci.PlayManualJobs(t.Context(), c, project, pipeline)
		if e, ok := errors.AsType[*forgeapi.Error](err); !ok || e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported {
			t.Errorf("PlayManualJobs = %v, want unsupported", err)
		}
		if got := f.Requests()[n:]; len(got) != 0 {
			t.Errorf("sent %v, want nothing", got)
		}
	})
}

func TestOfferedAnswersTheFeatureOnGitLab(t *testing.T) {
	f := held(t)
	c := f.Client(t, token)
	n := len(f.Requests())
	if s, _ := ci.Offered(c, ci.FeatureManualJobs); s != forgeapi.SupportYes {
		t.Errorf("Offered(FeatureManualJobs) = %v, want yes", s)
	}
	for _, f := range []ci.Feature{ci.FeatureUnknown, ci.FeatureManualJobs + 1} {
		if s, ev := ci.Offered(c, f); s != forgeapi.SupportUnknown || ev.Detail != "no feature named" {
			t.Errorf("Offered(%d) = (%v, %+v), want unknown", f, s, ev)
		}
	}
	if got := f.Requests()[n:]; len(got) != 0 {
		t.Errorf("Offered sent %v, want nothing", got)
	}
}
