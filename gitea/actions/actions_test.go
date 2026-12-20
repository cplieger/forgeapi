package actions_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/actions"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// Expected values: Gitea's routes at v28.4.0 (routers/api/v1/api.go:1425
// and :1429, routers/api/v1/repo/actions_run.go:160-205), its whole-run
// re-run first at v1.26.0 and its approval first at v28.0.0 (absent at
// v1.25.0 and v1.27.3); Forgejo's at v17.0.3 (routers/api/v1/api.go:968-976,
// no approval; routers/api/v1/repo/action.go:1167-1237).

const (
	token   = "gitea-test-token"
	runID   = 42
	runPath = "/repos/example/example/actions/runs/42"
)

var example = forgeapi.RepoRef{Family: forgeapi.FamilyGitea, Selector: "example/example"}

// fake is a fake of product p at version v holding run 42 of
// example/example as run.
func fake(t *testing.T, p forgeapi.Product, v string, run giteatest.Run) (*giteatest.Fake, *forgeapi.Client) {
	t.Helper()
	f := giteatest.New(t, p)
	if v != "" {
		f.SetVersion(v)
	}
	f.AddRepo(&giteatest.Repo{Owner: "example", Name: "example", ID: 9, DefaultBranch: "main"})
	run.ID, run.Number = runID, 3
	f.Checks.AddRun("example/example", &run)
	return f, f.Client(t, token, forgeapi.WithMutationInterval(0))
}

// asError is err as a *forgeapi.Error. Any other error, nil included, is
// reported and answers a zero Error, so the case's later checks still run.
func asError(t *testing.T, err error) *forgeapi.Error {
	t.Helper()
	e, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Errorf("error %v (%T), want a *forgeapi.Error", err, err)
		return &forgeapi.Error{}
	}
	return e
}

func TestRerunRunPostsTheWholeRunRoute(t *testing.T) {
	for _, c := range []struct {
		product forgeapi.Product
		version string
	}{{forgeapi.ProductGitea, "1.26.0"}, {forgeapi.ProductGitea, "28.4.0"}, {forgeapi.ProductForgejo, "17.0.3+gitea-1.22.0"}} {
		t.Run(c.product.String()+"_"+c.version, func(t *testing.T) {
			f, client := fake(t, c.product, c.version, giteatest.Run{Status: "failure"})
			if err := actions.RerunRun(t.Context(), client, example, runID); err != nil {
				t.Fatalf("RerunRun = %v", err)
			}
			if n := f.Sent("POST " + runPath + "/rerun"); n != 1 {
				t.Errorf("sent the re-run %d times, want once", n)
			}
			if run, _ := f.Checks.Run("example/example", runID); run.Status != "waiting" {
				t.Errorf("the run is %q, want it waiting again", run.Status)
			}
		})
	}
}

func TestRerunRunOfARunStillGoingIsGiteasRefusal(t *testing.T) {
	_, client := fake(t, forgeapi.ProductGitea, "", giteatest.Run{Status: "running"})
	if e := asError(t, actions.RerunRun(t.Context(), client, example, runID)); e.Status != http.StatusBadRequest {
		t.Errorf("RerunRun = (%v, %d), want the 400", e.Kind, e.Status)
	}
}

func TestApproveRunLetsAHeldRunStartOnGitea28(t *testing.T) {
	f, client := fake(t, forgeapi.ProductGitea, "28.4.0", giteatest.Run{Status: "blocked", NeedApproval: true})
	if err := actions.ApproveRun(t.Context(), client, example, runID); err != nil {
		t.Fatalf("ApproveRun = %v", err)
	}
	if run, _ := f.Checks.Run("example/example", runID); run.NeedApproval || !run.Approved {
		t.Errorf("the run = %+v, want it approved", run)
	}
	if err := actions.ApproveRun(t.Context(), client, example, runID); err != nil {
		t.Errorf("a second ApproveRun = %v, want nil: approving twice is idempotent", err)
	}
	if n := f.Sent("POST " + runPath + "/approve"); n != 2 {
		t.Errorf("sent the approval %d times, want twice", n)
	}
}

func TestApproveRunOfARunThatNeverAwaitedApprovalIsAConflict(t *testing.T) {
	_, client := fake(t, forgeapi.ProductGitea, "28.4.0", giteatest.Run{Status: "success"})
	if e := asError(t, actions.ApproveRun(t.Context(), client, example, runID)); e.Kind != forgeapi.KindConflict || e.Status != http.StatusConflict {
		t.Errorf("ApproveRun = (%v, %d), want KindConflict on the 409", e.Kind, e.Status)
	}
}

// own is f's requests after the first n.
func own(f *giteatest.Fake, n int) []giteatest.Request { return f.Requests()[n:] }

func TestEachFunctionBelowItsReleaseSendsNothingOfItsOwn(t *testing.T) {
	for _, c := range []struct {
		run     func(context.Context, *forgeapi.Client) error
		name    string
		version string
		floor   string
		product forgeapi.Product
	}{
		{name: "rerun_gitea_1.25", product: forgeapi.ProductGitea, version: "1.25.4", floor: "1.26", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.RerunRun(ctx, c, example, runID)
		}},
		{name: "rerun_forgejo_16", product: forgeapi.ProductForgejo, version: "16.0.2+gitea-1.22.0", floor: "17", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.RerunRun(ctx, c, example, runID)
		}},
		{name: "approve_gitea_1.27", product: forgeapi.ProductGitea, version: "1.27.3", floor: "28", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.ApproveRun(ctx, c, example, runID)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, client := fake(t, c.product, c.version, giteatest.Run{Status: "failure", NeedApproval: true})
			n := len(f.Requests())
			e := asError(t, c.run(t.Context(), client))
			if e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported || e.Evidence.Floor != c.floor {
				t.Errorf("= (%v, %q, floor %q), want unsupported below %s", e.Kind, e.Code, e.Evidence.Floor, c.floor)
			}
			if got := own(f, n); len(got) != 0 {
				t.Errorf("sent %v, want nothing", got)
			}
		})
	}
}

func TestApproveRunOnForgejoAnswersNoBeforeAnyRequest(t *testing.T) {
	f, client := fake(t, forgeapi.ProductForgejo, "", giteatest.Run{Status: "blocked", NeedApproval: true})
	n := len(f.Requests())
	if e := asError(t, actions.ApproveRun(t.Context(), client, example, runID)); e.Kind != forgeapi.KindUnsupported ||
		e.Code != forgeapi.CodeCapabilityUnsupported || e.Evidence.Floor != "" {
		t.Errorf("ApproveRun on Forgejo = (%v, %q, floor %q), want unsupported with no release that serves it", e.Kind, e.Code, e.Evidence.Floor)
	}
	if s, _ := actions.Offered(client, actions.FeatureApproveRun); s != forgeapi.SupportNo {
		t.Errorf("Offered(FeatureApproveRun) on Forgejo = %v, want no", s)
	}
	if got := own(f, n); len(got) != 0 {
		t.Errorf("sent %v, want nothing", got)
	}
}

func TestOfferedAnswersEachFeatureOnEachProduct(t *testing.T) {
	for _, c := range []struct {
		name            string
		version         string
		product         forgeapi.Product
		rerun, approval forgeapi.Support
	}{
		{"gitea_1.25", "1.25.4", forgeapi.ProductGitea, forgeapi.SupportNo, forgeapi.SupportNo},
		{"gitea_1.27", "1.27.3", forgeapi.ProductGitea, forgeapi.SupportYes, forgeapi.SupportNo},
		{"gitea_28", "28.4.0", forgeapi.ProductGitea, forgeapi.SupportYes, forgeapi.SupportYes},
		{"forgejo_17", "17.0.3+gitea-1.22.0", forgeapi.ProductForgejo, forgeapi.SupportYes, forgeapi.SupportNo},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, client := fake(t, c.product, c.version, giteatest.Run{})
			n := len(f.Requests())
			if s, _ := actions.Offered(client, actions.FeatureRerunRun); s != c.rerun {
				t.Errorf("Offered(FeatureRerunRun) = %v, want %v", s, c.rerun)
			}
			if s, _ := actions.Offered(client, actions.FeatureApproveRun); s != c.approval {
				t.Errorf("Offered(FeatureApproveRun) = %v, want %v", s, c.approval)
			}
			for _, feature := range []actions.Feature{actions.FeatureUnknown, actions.FeatureApproveRun + 1} {
				if s, ev := actions.Offered(client, feature); s != forgeapi.SupportUnknown || ev.Detail != "no feature named" {
					t.Errorf("Offered(%d) = (%v, %+v), want unknown", feature, s, ev)
				}
			}
			if got := own(f, n); len(got) != 0 {
				t.Errorf("Offered sent %v, want nothing", got)
			}
		})
	}
}

func TestEveryFunctionRefusesAnotherFamilyBeforeAnyRequest(t *testing.T) {
	gh := githubtest.New(t, forgeapi.ProductGitHubCom)
	gl := gitlabtest.New(t)
	for _, c := range []struct {
		client *forgeapi.Client
		sent   func() int
		name   string
	}{
		{name: "GitHub", client: gh.Client(t, token), sent: func() int { return len(gh.Requests()) }},
		{name: "GitLab", client: gl.Client(t, token), sent: func() int { return len(gl.Requests()) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := c.sent()
			for _, err := range []error{
				actions.RerunRun(t.Context(), c.client, example, runID),
				actions.ApproveRun(t.Context(), c.client, example, runID),
			} {
				if e := asError(t, err); e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported {
					t.Errorf("= (%v, %q), want unsupported", e.Kind, e.Code)
				}
			}
			for _, f := range []actions.Feature{actions.FeatureRerunRun, actions.FeatureApproveRun} {
				if s, _ := actions.Offered(c.client, f); s != forgeapi.SupportNo {
					t.Errorf("Offered(%d) = %v, want no", f, s)
				}
			}
			if got := c.sent() - n; got != 0 {
				t.Errorf("sent %d requests, want none", got)
			}
		})
	}
}

func TestEveryFunctionRefusesWhatItCannotSendBeforeAnyRequest(t *testing.T) {
	f, client := fake(t, forgeapi.ProductGitea, "28.4.0", giteatest.Run{})
	n := len(f.Requests())
	for _, c := range []struct {
		name string
		code string
		err  error
	}{
		{"rerun_run_id_zero", forgeapi.CodeRequestInvalid, actions.RerunRun(t.Context(), client, example, 0)},
		{"approve_run_id_negative", forgeapi.CodeRequestInvalid, actions.ApproveRun(t.Context(), client, example, -1)},
		{"another_familys_reference", forgeapi.CodeRepoRefInvalid, actions.RerunRun(t.Context(), client, forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "a/b"}, runID)},
		{"a_nested_path", forgeapi.CodeRepoRefInvalid, actions.ApproveRun(t.Context(), client, forgeapi.RepoRef{Selector: "a/b/c"}, runID)},
	} {
		t.Run(c.name, func(t *testing.T) {
			if e := asError(t, c.err); e.Code != c.code {
				t.Errorf("code = %q, want %q", e.Code, c.code)
			}
		})
	}
	if got := own(f, n); len(got) != 0 {
		t.Errorf("sent %v, want nothing", got)
	}
}
