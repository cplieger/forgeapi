package forgeapi_test

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// Expected values come from each forge's own contract: GitHub's workflow run
// routes, whose branch filter "Returns workflow runs associated with a branch"
// and whose pending deployments name each environment's wait_timer and
// reviewers (https://docs.github.com/en/rest/actions/workflow-runs); GitLab
// v19.6.3-ee lib/api/ci/pipelines.rb (ref); Gitea v1.27.3
// routers/api/v1/shared/action.go:175 (branch); Forgejo v17.0.3
// routers/api/v1/repo/action.go:960 (ref, workflow_id).

// runsForge is a forge whose repository example/one holds run 1 of ci.yaml on
// main, 2 of ci.yaml on dev, 3 of release.yaml on main; flows is whether its
// runs belong to a workflow.
type runsForge struct {
	open  func(t *testing.T) *forgeapi.Client
	name  string
	flows bool
}

var threeRuns = []struct {
	flow, branch string
}{{"ci.yaml", "main"}, {"ci.yaml", "dev"}, {"release.yaml", "main"}}

func runsForges() []runsForge {
	at := func(i int) time.Time { return time.Date(2026, 1, 2, 3, 4, i, 0, time.UTC) }
	gitea := func(p forgeapi.Product) func(*testing.T) *forgeapi.Client {
		return func(t *testing.T) *forgeapi.Client {
			f := giteatest.New(t, p)
			f.SetUser(&giteatest.User{Login: "me", ID: 5})
			f.AddRepo(&giteatest.Repo{ID: 3, Name: "one", Owner: "example"})
			for i, r := range threeRuns {
				f.Checks.AddRun("example/one", &giteatest.Run{ID: int64(i + 1), Number: int64(i + 1), WorkflowID: r.flow, Ref: r.branch, SHA: headNow, Status: "success", Event: "push", CreatedAt: at(i), UpdatedAt: at(i)})
			}
			return f.Client(t, "token")
		}
	}
	return []runsForge{
		{name: "GitHub", flows: true, open: func(t *testing.T) *forgeapi.Client {
			f := githubtest.New(t, forgeapi.ProductGitHubCom)
			f.SetUser(&githubtest.User{Login: "me", ID: 5})
			f.AddRepo(&githubtest.Repo{ID: 3, Name: "one", Owner: forgeapi.Owner{Login: "example", ForgeID: 9, Kind: forgeapi.OwnerOrg}})
			for i, r := range slices.Backward(threeRuns) { // GitHub serves the newest first
				id := int64(len(r.flow))
				if i != 1 {
					f.Actions.AddWorkflow("example/one", &githubtest.Workflow{ID: id, Path: ".github/workflows/" + r.flow})
				}
				f.Actions.AddRun(&githubtest.WorkflowRun{ID: int64(i + 1), RunNumber: int64(i + 1), Repo: "example/one", RepoID: 3, WorkflowID: id, Path: ".github/workflows/" + r.flow, HeadBranch: r.branch, HeadSHA: headNow, Status: "completed", Conclusion: "success", Event: "push", CreatedAt: at(i), UpdatedAt: at(i)})
			}
			return f.Client(t, "ghp_token")
		}},
		{name: "GitLab", open: func(t *testing.T) *forgeapi.Client {
			f := gitlabtest.New(t)
			f.SetUser(&gitlabtest.User{Username: "me", ID: 5, NamespaceID: 5})
			f.AddProject(&gitlabtest.Project{ID: 3, Path: "example/one", Name: "one", AccessLevel: 50})
			for i, r := range threeRuns {
				f.Pipelines.Add(3, &gitlabtest.Pipeline{ID: int64(i + 1), IID: int64(i + 1), Ref: r.branch, SHA: headNow, Status: "success", Source: "push", CreatedAt: at(i), UpdatedAt: at(i)})
			}
			return f.Client(t, "glpat-token")
		}},
		{name: "Gitea", flows: true, open: gitea(forgeapi.ProductGitea)},
		{name: "Forgejo", flows: true, open: gitea(forgeapi.ProductForgejo)},
	}
}

func TestListRunsOfABranchAndAWorkflow(t *testing.T) {
	since := forgeapi.WithSince(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	for _, forge := range runsForges() {
		t.Run(forge.name, func(t *testing.T) {
			c := forge.open(t)
			for name, test := range map[string]struct {
				opts []forgeapi.ListOption
				want []int64
				flow bool
			}{
				"a branch":                     {[]forgeapi.ListOption{forgeapi.WithBranch("main")}, []int64{3, 1}, false},
				"a branch under a since":       {[]forgeapi.ListOption{forgeapi.WithBranch("main"), since}, []int64{3, 1}, false},
				"a branch in a state":          {[]forgeapi.ListOption{forgeapi.WithBranch("dev"), forgeapi.WithRunState(forgeapi.RunCompleted)}, []int64{2}, false},
				"a branch that waits":          {[]forgeapi.ListOption{forgeapi.WithBranch("dev"), forgeapi.WithRunState(forgeapi.RunQueued)}, nil, false},
				"no such branch":               {[]forgeapi.ListOption{forgeapi.WithBranch("gone")}, nil, false},
				"a workflow by its path":       {[]forgeapi.ListOption{forgeapi.WithWorkflow(".github/workflows/ci.yaml")}, []int64{2, 1}, true},
				"a workflow by its file":       {[]forgeapi.ListOption{forgeapi.WithWorkflow("ci.yaml")}, []int64{2, 1}, true},
				"a workflow on a branch":       {[]forgeapi.ListOption{forgeapi.WithWorkflow("ci.yaml"), forgeapi.WithBranch("dev")}, []int64{2}, true},
				"a workflow under a since":     {[]forgeapi.ListOption{forgeapi.WithWorkflow("ci.yaml"), since}, []int64{2, 1}, true},
				"a workflow that has not come": {[]forgeapi.ListOption{forgeapi.WithWorkflow("release.yaml"), forgeapi.WithRunState(forgeapi.RunQueued)}, nil, true},
			} {
				page, err := c.ListRuns(t.Context(), repoOne(t, forge.name), test.opts...)
				if test.flow && !forge.flows {
					if e, ok := errors.AsType[*forgeapi.Error](err); !ok || e.Code != forgeapi.CodeRequestInvalid {
						t.Errorf("%s: ListRuns = %v, want %s", name, err, forgeapi.CodeRequestInvalid)
					}
					continue
				}
				var got []int64
				for i := range page.Items {
					got = append(got, page.Items[i].Ref.ID)
				}
				if err != nil || !slices.Equal(got, test.want) || page.Partial != nil {
					t.Errorf("%s: ListRuns = runs %v, partial %+v, %v, want %v, whole", name, got, page.Partial, err, test.want)
				}
			}
		})
	}
}

func TestABranchOrWorkflowNoRequestCarriesIsRefused(t *testing.T) {
	for _, forge := range runsForges() {
		t.Run(forge.name, func(t *testing.T) {
			c, repo := forge.open(t), repoOne(t, forge.name)
			runs := func(o forgeapi.ListOption) error { _, err := c.ListRuns(t.Context(), repo, o); return err }
			for name, test := range map[string]struct {
				call func() error
				code string
			}{
				"no branch":                         {func() error { return runs(forgeapi.WithBranch("")) }, forgeapi.CodeRefInvalid},
				"a branch that climbs":              {func() error { return runs(forgeapi.WithBranch("a/../b")) }, forgeapi.CodeRefInvalid},
				"a workflow by name":                {func() error { return runs(forgeapi.WithWorkflow("CI")) }, forgeapi.CodeRequestInvalid},
				"one outside a folder of workflows": {func() error { return runs(forgeapi.WithWorkflow("archive/ci.yaml")) }, forgeapi.CodeRequestInvalid},
				"one GitHub made itself":            {func() error { return runs(forgeapi.WithWorkflow("dynamic/pages")) }, forgeapi.CodeRequestInvalid},
				"a branch of issues": {func() error {
					_, err := c.ListIssues(t.Context(), repo, forgeapi.WithBranch("main"))
					return err
				}, forgeapi.CodeRequestInvalid},
				"a workflow of tags": {func() error {
					_, err := c.ListTags(t.Context(), repo, forgeapi.WithWorkflow("ci.yaml"))
					return err
				}, forgeapi.CodeRequestInvalid},
				"wait reasons of repos": {func() error {
					_, err := c.ListRepos(t.Context(), forgeapi.WithWaitReasons(true))
					return err
				}, forgeapi.CodeRequestInvalid},
				"wait reasons of my own": {func() error {
					_, err := c.ListMyPRs(t.Context(), forgeapi.WithWaitReasons(false))
					return err
				}, forgeapi.CodeRequestInvalid},
			} {
				if e, ok := errors.AsType[*forgeapi.Error](test.call()); !ok || e.Code != test.code {
					t.Errorf("%s = %v, want %s", name, e, test.code)
				}
			}
		})
	}
}

func TestARunListContinuesUnderItsBranchAlone(t *testing.T) {
	for _, forge := range runsForges() {
		t.Run(forge.name, func(t *testing.T) {
			c, repo := forge.open(t), repoOne(t, forge.name)
			bound := forgeapi.WithPageBound(1)
			first, err := c.ListRuns(t.Context(), repo, bound, forgeapi.WithBranch("main"))
			if err != nil || first.Next == "" || first.Total != nil && *first.Total != 2 {
				t.Fatalf("ListRuns = %+v, %v, want the first page of two", first, err)
			}
			var got []int64
			for page := first; ; {
				for i := range page.Items {
					got = append(got, page.Items[i].Ref.ID)
				}
				if page.Next == "" {
					break
				}
				if page, err = c.ListRuns(t.Context(), repo, bound, forgeapi.WithBranch("main"), forgeapi.WithAfter(page.Next)); err != nil {
					t.Fatalf("the next page = %v", err)
				}
			}
			if !slices.Equal(got, []int64{3, 1}) {
				t.Errorf("the walk answered runs %v, want 3 and 1", got)
			}
			_, err = c.ListRuns(t.Context(), repo, bound, forgeapi.WithBranch("dev"), forgeapi.WithAfter(first.Next))
			if e, ok := errors.AsType[*forgeapi.Error](err); !ok || e.Code != forgeapi.CodeCursorInvalid {
				t.Errorf("main's continuation under dev = %v, want %s", err, forgeapi.CodeCursorInvalid)
			}
		})
	}
}

func TestATimerIsToldFromAPerson(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.SetUser(&githubtest.User{Login: "me", ID: 5})
	f.AddRepo(&githubtest.Repo{ID: 3, Name: "one", Owner: forgeapi.Owner{Login: "example", ForgeID: 9, Kind: forgeapi.OwnerOrg}})
	timer := githubtest.PendingDeployment{Environment: "later", EnvironmentID: 1, WaitTimer: 30}
	person := githubtest.PendingDeployment{Environment: "prod", EnvironmentID: 2, Users: []string{"me"}}
	both := githubtest.PendingDeployment{Environment: "both", EnvironmentID: 3, WaitTimer: 30, Teams: []string{"ops"}}
	rule := githubtest.PendingDeployment{Environment: "rule", EnvironmentID: 4}
	add := func(id int64, status, conclusion string) {
		f.Actions.AddRun(&githubtest.WorkflowRun{ID: id, RunNumber: id, Repo: "example/one", RepoID: 3, HeadSHA: headNow, Status: status, Conclusion: conclusion, Event: "push", CreatedAt: time.Date(2026, 1, 2, 3, 4, int(id), 0, time.UTC)})
	}
	for id, waits := range map[int64][]githubtest.PendingDeployment{1: {timer}, 2: {person}, 3: {both}, 4: {timer, person}, 5: {rule}, 6: {}} {
		add(id, "waiting", "")
		for i := range waits {
			f.Actions.AddPendingDeployment("example/one", id, &waits[i])
		}
	}
	add(7, "completed", "action_required")
	c, repo := f.Client(t, "ghp_token"), repoOne(t, "GitHub")
	want := map[int64]forgeapi.WaitReason{1: forgeapi.WaitTimer, 7: forgeapi.WaitForkApproval}
	for name, opts := range map[string][]forgeapi.ListOption{
		"every run":    {forgeapi.WithWaitReasons(true)},
		"waiting runs": {forgeapi.WithWaitReasons(true), forgeapi.WithRunState(forgeapi.RunWaiting)},
	} {
		page, err := c.ListRuns(t.Context(), repo, opts...)
		if err != nil || len(page.Items) != 7 {
			t.Fatalf("%s: ListRuns = %+v, %v, want seven runs", name, page.Items, err)
		}
		for i := range page.Items {
			run := &page.Items[i]
			reason, ok := want[run.Ref.ID]
			if !ok {
				reason = forgeapi.WaitApproval
			}
			if run.WaitingOn != reason {
				t.Errorf("%s: run %d waits on %v, want %v", name, run.Ref.ID, run.WaitingOn, reason)
			}
		}
	}
	// One run's refusal, and an answer that names no reviewers at all, leave
	// the approval the run itself states.
	pending := func(id int64) string {
		return "GET /repos/example/one/actions/runs/" + strconv.FormatInt(id, 10) + "/pending_deployments"
	}
	f.Answer(pending(1), http.StatusNotFound, nil, `{"message":"Not Found"}`)
	f.Answer(pending(3), http.StatusOK, nil, `[{"environment":{"id":3,"name":"both"},"wait_timer":30}]`)
	refused, err := c.ListRuns(t.Context(), repo, forgeapi.WithWaitReasons(true))
	if err != nil || len(refused.Items) != 7 || slices.ContainsFunc(refused.Items, func(r forgeapi.Run) bool { return r.WaitingOn == forgeapi.WaitTimer }) {
		t.Errorf("ListRuns with one run refused = %+v, %v, want seven runs and no timer", refused.Items, err)
	}
	sent := len(f.Requests())
	page, err := c.ListRuns(t.Context(), repo)
	if err != nil || slices.ContainsFunc(page.Items, func(r forgeapi.Run) bool { return r.WaitingOn == forgeapi.WaitTimer }) || len(f.Requests()) != sent+1 {
		t.Errorf("ListRuns without the option = %v after %d requests, want one request and no timer", err, len(f.Requests())-sent)
	}
}
