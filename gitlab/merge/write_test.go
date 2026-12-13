package merge_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	"github.com/cplieger/forgeapi/v3/gitlab/merge"
)

const addRoute = "POST /projects/7/merge_trains/merge_requests/1"

// confirmed is the request a person confirms for merge request 1 into main.
func confirmed() merge.Request {
	return merge.Request{RepoForgeID: projectID, HeadSHA: head, BaseRef: main}
}

// addBody is the body of the last train add f received.
func addBody(t *testing.T, f *gitlabtest.Fake) map[string]any {
	t.Helper()
	var body map[string]any
	for _, r := range f.Requests() {
		if r.Route == addRoute {
			if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
				t.Fatalf("the add's body %q: %v", r.Body, err)
			}
		}
	}
	return body
}

func TestMergeAddsTheMergeRequestToTheTrain(t *testing.T) {
	f := trained(t, true, opened(1, main), opened(2, main))
	f.Merge.AddCar(projectID, &gitlabtest.Car{IID: 2, Status: "idle"})
	c := f.Client(t, token, forgeapi.WithMutationInterval(0))
	n := len(f.Requests())
	out, err := merge.Merge(t.Context(), c, project, 1, confirmed())
	if err != nil {
		t.Fatalf("Merge = %v", err)
	}
	if out.State != merge.OutcomeEnqueued || !out.Attributed || out.Entry.State != merge.EntryWaiting || out.Entry.Position != 2 || out.Entry.Branch != main {
		t.Errorf("Merge = %+v, want enqueued by this call, waiting at 2 behind the car already on", out)
	}
	if got := sent(f, n); !slices.Equal(got, []string{"GET /projects/7", "GET /projects/7/merge_requests/1", addRoute}) {
		t.Errorf("sent %v, want the project, the merge request and the add", got)
	}
	body := addBody(t, f)
	if len(body) != 1 || body["sha"] != head {
		t.Errorf("the add's body = %v, want the confirmed head alone, never squash", body)
	}
}

func TestMergeArmsWithTheParameterTheVersionTakes(t *testing.T) {
	for _, tc := range []struct {
		version, sends, never string
	}{
		{"19.6.3-ee", "auto_merge", "when_pipeline_succeeds"},
		{"17.11.0-ee", "auto_merge", "when_pipeline_succeeds"},
		{"17.10.5-ee", "when_pipeline_succeeds", "auto_merge"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			mr := opened(1, main)
			mr.PipelineStatus = "RUNNING"
			f := trained(t, true, mr)
			f.SetMetadata(tc.version, "abc123", true)
			c := f.Client(t, token, forgeapi.WithMutationInterval(0))
			n := len(f.Requests())
			req := confirmed()
			req.AutoMerge = true
			out, err := merge.Merge(t.Context(), c, project, 1, req)
			if err != nil || out.State != merge.OutcomeArmed || !out.Attributed {
				t.Fatalf("Merge = (%+v, %v), want armed by this call", out, err)
			}
			if r := f.Requests()[n]; r.Route != metadata {
				t.Errorf("the first request is %s, want the version read fresh", r.Route)
			}
			body := addBody(t, f)
			if body[tc.sends] != true || body[tc.never] != nil {
				t.Errorf("the add's body = %v, want %s alone", body, tc.sends)
			}
		})
	}
}

func TestMergeRefusesBeforeAnyWrite(t *testing.T) {
	for _, tc := range []struct {
		edit   func(*gitlabtest.Project, *gitlabtest.MergeRequest, *merge.Request)
		name   string
		code   string
		merged bool
	}{
		{name: "no_train", code: forgeapi.CodeCapabilityUnsupported, edit: func(p *gitlabtest.Project, _ *gitlabtest.MergeRequest, _ *merge.Request) { p.MergeTrains = false }},
		{name: "a_new_head", code: forgeapi.CodeStaleHead, edit: func(_ *gitlabtest.Project, mr *gitlabtest.MergeRequest, _ *merge.Request) {
			mr.HeadSHA = strings.Repeat("f", 40)
		}},
		{name: "another_target", code: forgeapi.CodeMergeTargetChanged, edit: func(_ *gitlabtest.Project, _ *gitlabtest.MergeRequest, r *merge.Request) { r.BaseRef = "release" }},
		{name: "closed", code: forgeapi.CodeNotMergeable, edit: func(_ *gitlabtest.Project, mr *gitlabtest.MergeRequest, _ *merge.Request) { mr.State = "closed" }},
		{name: "squash_required", code: forgeapi.CodeStrategyNotAllowed, edit: func(p *gitlabtest.Project, _ *gitlabtest.MergeRequest, _ *merge.Request) { p.SquashOption = "always" }},
		{name: "squash_asked", code: forgeapi.CodeStrategyNotAllowed, edit: func(_ *gitlabtest.Project, _ *gitlabtest.MergeRequest, r *merge.Request) {
			r.Intent = forgeapi.IntentSquash
		}},
		{name: "squash_refused", code: forgeapi.CodeStrategyNotAllowed, edit: func(_ *gitlabtest.Project, mr *gitlabtest.MergeRequest, r *merge.Request) {
			mr.SquashOnMerge, r.Intent = true, forgeapi.IntentNoSquash
		}},
		{name: "merged", merged: true, edit: func(_ *gitlabtest.Project, mr *gitlabtest.MergeRequest, _ *merge.Request) { mr.State = "merged" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := gitlabtest.New(t)
			p := gitlabtest.Project{ID: projectID, Path: project.Selector, Name: "app", Visibility: "private", AccessLevel: 40, MergeTrains: true}
			mr, req := opened(1, main), confirmed()
			tc.edit(&p, &mr, &req)
			f.AddProject(&p)
			f.MergeRequests.Add(projectID, &mr)
			c := f.Client(t, token, forgeapi.WithMutationInterval(0))
			n := len(f.Requests())
			out, err := merge.Merge(t.Context(), c, project, 1, req)
			switch {
			case err != nil:
				t.Fatalf("Merge = %v", err)
			case tc.merged && (out.State != merge.OutcomeMerged || out.Attributed):
				t.Errorf("Merge = %+v, want merged and not by this call", out)
			case !tc.merged && (out.State != merge.OutcomeRefused || out.Refusal == nil || out.Refusal.Code != tc.code):
				t.Errorf("Merge = %+v, want refused %s", out, tc.code)
			}
			if w := posts(f, n); w != 0 {
				t.Errorf("sent %d writes, want none", w)
			}
		})
	}
}

func TestMergeMapsTheAddsRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		code       string
		status     int
		state      merge.OutcomeState
	}{
		{"a_moved_head", `{"message":"SHA does not match HEAD of source branch: ffff"}`, forgeapi.CodeStaleHead, http.StatusConflict, merge.OutcomeRefused},
		{"already_set", `{"message":"Merge request is already set to Auto-Merge"}`, forgeapi.CodeNotMergeable, http.StatusConflict, merge.OutcomeRefused},
		{"no_strategy", `{"message":"No available merge train strategy"}`, forgeapi.CodeNotMergeable, http.StatusBadRequest, merge.OutcomeRefused},
		{"a_server_error", `{"message":"500 Internal Server Error"}`, forgeapi.CodeOutcomeUnknown, http.StatusInternalServerError, merge.OutcomeUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := trained(t, true, opened(1, main))
			f.Answer(addRoute, tc.status, http.Header{"Content-Type": {"application/json"}}, tc.body)
			c := f.Client(t, token, forgeapi.WithMutationInterval(0))
			n := len(f.Requests())
			out, err := merge.Merge(t.Context(), c, project, 1, confirmed())
			if err != nil || out.State != tc.state || out.Refusal == nil || out.Refusal.Code != tc.code || out.Refusal.Retryable || out.Attributed {
				t.Fatalf("Merge = (%+v, %v), want %v with %s", out, err, tc.state, tc.code)
			}
			if tc.state == merge.OutcomeRefused {
				var said struct {
					Message string `json:"message"`
				}
				_ = json.Unmarshal([]byte(tc.body), &said)
				if !strings.Contains(out.Refusal.Message, said.Message) {
					t.Errorf("Refusal.Message = %q, want GitLab's message quoted", out.Refusal.Message)
				}
			}
			if w := posts(f, n); w != 1 {
				t.Errorf("sent %d writes, want one attempt", w)
			}
		})
	}
	t.Run("the_fake_refusing_an_armed_merge_request", func(t *testing.T) {
		mr := opened(1, main)
		mr.AutoMerge = true
		f := trained(t, true, mr)
		out, err := merge.Merge(t.Context(), f.Client(t, token, forgeapi.WithMutationInterval(0)), project, 1, confirmed())
		if err != nil || out.State != merge.OutcomeRefused || out.Refusal.Code != forgeapi.CodeNotMergeable {
			t.Errorf("Merge = (%+v, %v), want not_mergeable", out, err)
		}
	})
}

func TestMergeAnswersACarTheAddsListLacksAsUnknown(t *testing.T) {
	f := trained(t, true, opened(1, main))
	f.Answer(addRoute, http.StatusCreated, http.Header{"Content-Type": {"application/json"}}, "[]")
	out, err := merge.Merge(t.Context(), f.Client(t, token, forgeapi.WithMutationInterval(0)), project, 1, confirmed())
	if err != nil || out.State != merge.OutcomeEnqueued || out.Entry.State != merge.EntryUnknown || out.Entry.Position != merge.PositionUnknown {
		t.Errorf("Merge = (%+v, %v), want enqueued with an unknown entry", out, err)
	}
}

func TestMergeAnswersAnAddWhoseAnswerCannotBeReadWithAFollowup(t *testing.T) {
	for _, tc := range []struct {
		state  merge.OutcomeState
		body   string
		status int
	}{
		{merge.OutcomeEnqueued, "not json", http.StatusCreated},
		{merge.OutcomeEnqueued, `{"id":1}`, http.StatusCreated},
		{merge.OutcomeArmed, "not json", http.StatusAccepted},
	} {
		f := trained(t, true, opened(1, main))
		f.Answer(addRoute, tc.status, http.Header{"Content-Type": {"application/json"}}, tc.body)
		out, err := merge.Merge(t.Context(), f.Client(t, token, forgeapi.WithMutationInterval(0)), project, 1, confirmed())
		if err != nil || out.State != tc.state || !out.Attributed || out.Followup == nil || out.Refusal != nil {
			t.Errorf("Merge on %d %q = (%+v, %v), want %v by this call with a Followup", tc.status, tc.body, out, err, tc.state)
		}
	}
}

func TestMergeNeverWritesToAProjectCreatedAtThePathLater(t *testing.T) {
	f := gitlabtest.New(t)
	f.AddProject(&gitlabtest.Project{ID: 8, Path: project.Selector, Name: "app", Visibility: "private", AccessLevel: 40, MergeTrains: true})
	mr := opened(1, main)
	f.MergeRequests.Add(8, &mr)
	c := f.Client(t, token, forgeapi.WithMutationInterval(0))
	n := len(f.Requests())
	_, err := merge.Merge(t.Context(), c, project, 1, confirmed())
	if e := asError(t, err); e.Kind != forgeapi.KindNotFound {
		t.Errorf("Merge = (%v, %q), want the stored project's 404", e.Kind, e.Code)
	}
	if got := sent(f, n); !slices.Equal(got, []string{"GET /projects/7"}) {
		t.Errorf("sent %v, want the stored project's read alone", got)
	}
}

func TestMergeRefusesAProjectNowAtAnotherPath(t *testing.T) {
	f := trained(t, true, opened(1, main))
	old := forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: "group/old"}
	c := f.Client(t, token, forgeapi.WithMutationInterval(0))
	n := len(f.Requests())
	_, err := merge.Merge(t.Context(), c, old, 1, confirmed())
	if e := asError(t, err); e.Kind != forgeapi.KindMoved || e.Moved == nil || e.Moved.To == nil || e.Moved.To.Ref.Selector != project.Selector {
		t.Errorf("Merge = (%v, %+v), want moved to its new home", e.Kind, e.Moved)
	}
	if w := posts(f, n); w != 0 {
		t.Errorf("sent %d writes, want none", w)
	}
}

func TestMergeRefusesWhatItCannotSendBeforeAnyRequest(t *testing.T) {
	f := trained(t, true, opened(1, main))
	c := f.Client(t, token, forgeapi.WithMutationInterval(0))
	n := len(f.Requests())
	for name, req := range map[string]merge.Request{
		"no_id":     {HeadSHA: head, BaseRef: main},
		"no_head":   {RepoForgeID: projectID, BaseRef: main},
		"no_base":   {RepoForgeID: projectID, HeadSHA: head},
		"an_intent": {RepoForgeID: projectID, HeadSHA: head, BaseRef: main, Intent: forgeapi.MergeIntent(99)},
	} {
		_, err := merge.Merge(t.Context(), c, project, 1, req)
		if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid {
			t.Errorf("%s: Merge = %q, want request_invalid", name, e.Code)
		}
	}
	if _, err := merge.Merge(t.Context(), c, project, 0, confirmed()); asError(t, err).Code != forgeapi.CodeRequestInvalid {
		t.Errorf("Merge(0) = %v, want request_invalid", err)
	}
	if got := f.Requests()[n:]; len(got) != 0 {
		t.Errorf("sent %v, want nothing", got)
	}
}

func TestStatusReadsTheCarOrTheMergeRequest(t *testing.T) {
	armed := opened(5, main)
	armed.AutoMerge = true
	merged := opened(6, main)
	merged.State = "merged"
	f := trained(t, true, opened(1, main), opened(2, main), opened(3, main), opened(4, main), armed, merged, opened(7, main))
	for _, car := range []gitlabtest.Car{
		{IID: 1, Status: "idle"},
		{IID: 2, Status: "fresh", PipelineStatus: "running"},
		{IID: 3, Status: "merging"},
		{IID: 4, Status: "merged"},
	} {
		f.Merge.AddCar(projectID, &car)
	}
	c := f.Client(t, token)
	for _, tc := range []struct {
		state    merge.OutcomeState
		entry    merge.EntryState
		pr       int
		position int
	}{
		{merge.OutcomeEnqueued, merge.EntryChecking, 2, 2},
		{merge.OutcomeEnqueued, merge.EntryMerging, 3, merge.PositionUnknown},
		{merge.OutcomeMerged, merge.EntryNone, 4, merge.PositionUnknown},
		{merge.OutcomeArmed, merge.EntryNone, 5, merge.PositionUnknown},
		{merge.OutcomeMerged, merge.EntryNone, 6, merge.PositionUnknown},
		{merge.OutcomeNotQueued, merge.EntryNone, 7, merge.PositionUnknown},
	} {
		out, err := merge.Status(t.Context(), c, project, tc.pr, projectID)
		if err != nil || out.State != tc.state || out.Entry.State != tc.entry || out.Entry.Position != tc.position || out.Attributed {
			t.Errorf("Status(%d) = (%+v, %v), want %v with %v at %d, observed", tc.pr, out, err, tc.state, tc.entry, tc.position)
		}
	}
	_, err := merge.Status(t.Context(), c, project, 9, projectID)
	if e := asError(t, err); e.Kind != forgeapi.KindNotFound || e.Code != forgeapi.CodeRepoOrPRNotVisible {
		t.Errorf("Status(9) = (%v, %q), want repo_or_pr_not_visible", e.Kind, e.Code)
	}
}

func TestStatusNeverReadsAProjectCreatedAtThePathLater(t *testing.T) {
	f := gitlabtest.New(t)
	f.AddProject(&gitlabtest.Project{ID: 8, Path: project.Selector, Name: "app", Visibility: "private", AccessLevel: 40, MergeTrains: true})
	mr := opened(1, main)
	f.MergeRequests.Add(8, &mr)
	f.Merge.AddCar(8, &gitlabtest.Car{IID: 1, Status: "idle"})
	c := f.Client(t, token)
	n := len(f.Requests())
	if _, err := merge.Status(t.Context(), c, project, 1, projectID); err == nil {
		t.Error("Status answered the replacement's car, want an error")
	}
	for _, r := range sent(f, n) {
		if !strings.HasPrefix(r, "GET /projects/7/") {
			t.Errorf("sent %s, want every read by the stored id", r)
		}
	}
}
