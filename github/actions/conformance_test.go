package actions_test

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
	"github.com/cplieger/forgeapi/v3/github/actions"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/go/core/masked"
)

// call is one function of this package, run on c with inputs every
// function accepts, so only the client decides its answer.
type call struct {
	run  func(ctx context.Context, c *forgeapi.Client) error
	name string
}

// every is each function of this package, its writes last.
func every() []call {
	group := actions.GroupRunner{Group: 2, Runner: 23}
	labels := []string{"gpu"}
	return []call{
		{name: "actions.ListQueuedRuns", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.ListQueuedRuns(ctx, c, octoRepo)
			return err
		}},
		{name: "actions.ListJobs", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.ListJobs(ctx, c, octoRepo, 29679449, actions.AttemptsLatest)
			return err
		}},
		{name: "actions.ReadRunner", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.ReadRunner(ctx, c, orgScope, 23)
			return err
		}},
		{name: "actions.ListRunners", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.ListRunners(ctx, c, orgScope)
			return err
		}},
		{name: "actions.ListRunnerGroups", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.ListRunnerGroups(ctx, c, "octo-org")
			return err
		}},
		{name: "actions.ReadRunnerGroup", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.ReadRunnerGroup(ctx, c, "octo-org", 2)
			return err
		}},
		{name: "actions.ListRunnerGroupRepos", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.ListRunnerGroupRepos(ctx, c, "octo-org", 2)
			return err
		}},
		{name: "actions.ListRunnerGroupRunners", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.ListRunnerGroupRunners(ctx, c, "octo-org", 2)
			return err
		}},
		{name: "actions.SelfHostedPolicy", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.SelfHostedPolicy(ctx, c, "octo-org")
			return err
		}},
		{name: "actions.ListSelfHostedRepos", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.ListSelfHostedRepos(ctx, c, "octo-org")
			return err
		}},
		{name: "actions.InboundDomains", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.InboundDomains(ctx, c)
			return err
		}},
		{name: "actions.ListVariables", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.ListVariables(ctx, c, repoVars)
			return err
		}},
		{name: "actions.ReadVariable", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, _, err := actions.ReadVariable(ctx, c, repoVars, "USERNAME")
			return err
		}},
		{name: "actions.ListVariableRepos", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.ListVariableRepos(ctx, c, orgVars, "USERNAME")
			return err
		}},
		{name: "actions.ListWorkflows", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.ListWorkflows(ctx, c, octoRepo)
			return err
		}},
		{name: "actions.ReadWorkflow", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.ReadWorkflow(ctx, c, octoRepo, "161335")
			return err
		}},
		{name: "actions.WorkflowUsage", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.WorkflowUsage(ctx, c, octoRepo, "161335")
			return err
		}},
		{name: "actions.ListWorkflowRuns", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.ListWorkflowRuns(ctx, c, octoRepo, "161335")
			return err
		}},
		{name: "actions.AddRunnerLabels", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.AddRunnerLabels(ctx, c, orgScope, 23, labels)
			return err
		}},
		{name: "actions.SetRunnerLabels", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.SetRunnerLabels(ctx, c, orgScope, 23, labels)
			return err
		}},
		{name: "actions.RemoveRunnerLabel", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.RemoveRunnerLabel(ctx, c, orgScope, 23, "gpu")
			return err
		}},
		{name: "actions.RemoveCustomRunnerLabels", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.RemoveCustomRunnerLabels(ctx, c, orgScope, 23)
			return err
		}},
		{name: "actions.CreateRunnerGroup", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.CreateRunnerGroup(ctx, c, "octo-org", &actions.NewRunnerGroup{Name: "expensive-hardware", Visibility: actions.VisibilityAll})
			return err
		}},
		{name: "actions.UpdateRunnerGroup", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.UpdateRunnerGroup(ctx, c, "octo-org", 2, &actions.RunnerGroupChange{Name: "octo-runner-group"})
			return err
		}},
		{name: "actions.SetRunnerGroupRepos", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.SetRunnerGroupRepos(ctx, c, "octo-org", 2, []int64{1296269})
		}},
		{name: "actions.SetRunnerGroupRunners", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.SetRunnerGroupRunners(ctx, c, "octo-org", 2, []int64{23})
		}},
		{name: "actions.AddRunnerGroupRunner", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.AddRunnerGroupRunner(ctx, c, "octo-org", group)
		}},
		{name: "actions.RemoveRunnerGroupRunner", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.RemoveRunnerGroupRunner(ctx, c, "octo-org", group)
		}},
		{name: "actions.SetSelfHostedPolicy", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.SetSelfHostedPolicy(ctx, c, "octo-org", actions.EnabledSelected)
		}},
		{name: "actions.SetSelfHostedRepos", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.SetSelfHostedRepos(ctx, c, "octo-org", []int64{1296269})
		}},
		{name: "actions.AddSelfHostedRepo", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.AddSelfHostedRepo(ctx, c, "octo-org", 1296269)
		}},
		{name: "actions.RemoveSelfHostedRepo", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.RemoveSelfHostedRepo(ctx, c, "octo-org", 1296269)
		}},
		{name: "actions.SetVariable", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.SetVariable(ctx, c, repoVars, &actions.VariableValue{Name: "USERNAME", Value: "octocat"})
		}},
		{name: "actions.SetVariableRepos", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.SetVariableRepos(ctx, c, orgVars, "USERNAME", []int64{1296269})
		}},
		{name: "actions.DeleteVariable", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.DeleteVariable(ctx, c, repoVars, "USERNAME")
		}},
		{name: "actions.EnableWorkflow", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.EnableWorkflow(ctx, c, octoRepo, "161335")
		}},
		{name: "actions.DisableWorkflow", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.DisableWorkflow(ctx, c, octoRepo, "161335")
		}},
		{name: "actions.DispatchWorkflow", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.DispatchWorkflow(ctx, c, octoRepo, "161335", &actions.Dispatch{Ref: "main"})
			return err
		}},
		{name: "actions.PendingDeployments", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.PendingDeployments(ctx, c, octoRepo, 30433642)
			return err
		}},
		{name: "actions.RerunRun", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.RerunRun(ctx, c, octoRepo, 30433642, actions.Rerun{})
		}},
		{name: "actions.ApproveRun", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.ApproveRun(ctx, c, octoRepo, 30433642)
		}},
		{name: "actions.ReviewDeployments", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.ReviewDeployments(ctx, c, octoRepo, 30433642, &actions.DeploymentReview{EnvironmentIDs: []int64{161171787}, Verdict: actions.VerdictApproved})
		}},
		{name: "actions.DeleteRunnerGroup", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.DeleteRunnerGroup(ctx, c, "octo-org", 2)
		}},
		{name: "actions.DeleteRunner", run: func(ctx context.Context, c *forgeapi.Client) error {
			return actions.DeleteRunner(ctx, c, orgScope, 23)
		}},
	}
}

func TestTheCasesCallEveryFunctionOfThePackage(t *testing.T) {
	var want, got []string
	for i := range spec.Table {
		if e := &spec.Table[i]; e.Package == "github/actions" && e.Product == spec.GitHub {
			want = append(want, e.Method)
		}
	}
	for _, c := range every() {
		got = append(got, c.name)
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("the cases call %v, want every operation %v", got, want)
	}
}

// allFeatures is every Feature this package names.
var allFeatures = []actions.Feature{
	actions.FeatureQueue, actions.FeatureRunners, actions.FeatureRunnerGroups, actions.FeatureSelfHostedPolicy,
	actions.FeatureInboundDomains, actions.FeatureVariables, actions.FeatureWorkflows, actions.FeatureWorkflowUsage,
	actions.FeatureRerunRun, actions.FeatureApproveRun, actions.FeatureDeploymentReviews,
}

// static is conn with a static source of token built for it under opts as
// its credential.
func static(t *testing.T, conn forgeapi.Connection, opts ...forgeapi.Option) forgeapi.Connection {
	t.Helper()
	src, err := forgeapi.NewStaticSource(conn, masked.NewSecret(token), opts...)
	if err != nil {
		t.Fatalf("Setup: NewStaticSource: %v", err)
	}
	conn.Credential = src
	return conn
}

// foreign is a client of product p, one of the families this package does
// not serve, on a server answering p's witness, and the count of requests
// that server received after Open.
func foreign(t *testing.T, p forgeapi.Product) (*forgeapi.Client, func() int32) {
	t.Helper()
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		body := `{"message":"404 Not Found"}`
		status := http.StatusNotFound
		switch {
		case p == forgeapi.ProductGitLab:
			w.Header().Set("X-Gitlab-Meta", `{"correlation_id":"x"}`)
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
	family := forgeapi.FamilyGitea
	if p == forgeapi.ProductGitLab {
		family = forgeapi.FamilyGitLab
	}
	opts := []forgeapi.Option{
		forgeapi.WithWireTransport(srv.Client().Transport), forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true), forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler)),
	}
	c, err := forgeapi.Open(t.Context(), static(t, forgeapi.Connection{WebBaseURL: srv.URL, Family: family}, opts...), opts...)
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

var foreignProducts = []forgeapi.Product{forgeapi.ProductGitLab, forgeapi.ProductGitea, forgeapi.ProductForgejo}

func TestEveryFunctionRefusesAnotherFamilyBeforeAnyRequest(t *testing.T) {
	for _, p := range foreignProducts {
		t.Run(p.String(), func(t *testing.T) {
			c, sent := foreign(t, p)
			for _, fn := range every() {
				if e := asError(t, fn.run(t.Context(), c)); e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported {
					t.Errorf("%s = (%v, %q), want unsupported", fn.name, e.Kind, e.Code)
				}
			}
			for _, f := range allFeatures {
				if s, _ := actions.Offered(c, f); s != forgeapi.SupportNo {
					t.Errorf("Offered(%d) = %v, want no", f, s)
				}
			}
			if n := sent(); n != 0 {
				t.Errorf("sent %d requests, want none", n)
			}
		})
	}
}

// own is the requests of f after the first n that are not the version
// reads every client may send first.
func own(f *githubtest.Fake, n int) []string {
	var out []string
	for _, r := range f.Requests()[n:] {
		if r.Route != "GET /meta" && r.Route != "GET /versions" {
			out = append(out, r.Route)
		}
	}
	return out
}

// TestEveryFunctionIsServedOnGitHubComAndGHES320 sends each function on a
// fake holding nothing: each sends a request of its own, whatever GitHub
// answers it, except [actions.WorkflowUsage] and [actions.ApproveRun] on
// GHES, where no description lists their routes (3.14 to 3.23), and
// [actions.InboundDomains], whose own route is the metadata read.
func TestEveryFunctionIsServedOnGitHubComAndGHES320(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitHubCom, forgeapi.ProductGHES} {
		t.Run(p.String(), func(t *testing.T) {
			f := githubtest.New(t, p)
			f.SetInstalledVersion("3.20.0")
			f.Actions.SetInboundDomains([]string{"github.com"}, nil)
			c := f.Client(t, token, forgeapi.WithMutationInterval(0))
			for _, fn := range every() {
				n := len(f.Requests())
				err := fn.run(t.Context(), c)
				switch {
				case (fn.name == "actions.WorkflowUsage" || fn.name == "actions.ApproveRun") && p == forgeapi.ProductGHES:
					if e := asError(t, err); e.Kind != forgeapi.KindUnsupported || len(f.Requests()) != n {
						t.Errorf("%s on GHES = %v after %v, want unsupported with nothing sent", fn.name, err, f.Requests()[n:])
					}
				case fn.name == "actions.InboundDomains":
					if err != nil || f.Sent("GET /meta") == 0 {
						t.Errorf("%s = %v, want the metadata read answered", fn.name, err)
					}
				default:
					if e, ok := errors.AsType[*forgeapi.Error](err); ok && e.Kind == forgeapi.KindUnsupported {
						t.Errorf("%s = (%v, %q), want it served", fn.name, e.Kind, e.Code)
					}
					if len(own(f, n)) == 0 {
						t.Errorf("%s sent nothing of its own", fn.name)
					}
				}
			}
		})
	}
}

// TestEveryFunctionBelowItsFloorSendsNothingOfItsOwn: every route but the
// metadata read is on the oldest Enterprise Server edition GitHub's
// documentation serves (3.0), so an older instance is refused each one
// after the version read.
func TestEveryFunctionBelowItsFloorSendsNothingOfItsOwn(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.SetInstalledVersion("2.22.0")
	c := f.Client(t, token)
	for _, fn := range every() {
		if fn.name == "actions.InboundDomains" {
			continue
		}
		n := len(f.Requests())
		e := asError(t, fn.run(t.Context(), c))
		floor := "3.0"
		switch fn.name {
		case "actions.WorkflowUsage", "actions.ApproveRun":
			floor = ""
		case "actions.PendingDeployments", "actions.ReviewDeployments":
			floor = "3.2"
		case "actions.SelfHostedPolicy", "actions.SetSelfHostedPolicy", "actions.ListSelfHostedRepos",
			"actions.SetSelfHostedRepos", "actions.AddSelfHostedRepo", "actions.RemoveSelfHostedRepo":
			floor = "3.19"
		}
		if e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported || e.Evidence.Floor != floor {
			t.Errorf("%s = (%v, %q, floor %q), want unsupported, floor %q", fn.name, e.Kind, e.Code, e.Evidence.Floor, floor)
		}
		if got := own(f, n); len(got) != 0 {
			t.Errorf("%s sent %v, want nothing of its own", fn.name, got)
		}
	}
	if f.Sent("GET /meta") != 1 {
		t.Errorf("read the version %d times, want once", f.Sent("GET /meta"))
	}
}

func TestOfferedAnswersEachFeatureOnEachProduct(t *testing.T) {
	t.Run("no_feature_named", func(t *testing.T) {
		c, _ := dotCom(t)
		for _, f := range []actions.Feature{actions.FeatureUnknown, actions.FeatureDeploymentReviews + 1} {
			if s, ev := actions.Offered(c, f); s != forgeapi.SupportUnknown || ev.Detail != "no feature named" {
				t.Errorf("Offered(%d) = (%v, %+v), want unknown, no feature named", f, s, ev)
			}
		}
	})
	t.Run("github.com", func(t *testing.T) {
		c, f := dotCom(t)
		for _, feature := range allFeatures {
			if s, _ := actions.Offered(c, feature); s != forgeapi.SupportYes {
				t.Errorf("Offered(%d) = %v, want yes", feature, s)
			}
		}
		if n := len(f.Requests()); n != 0 {
			t.Errorf("Offered sent %d requests, want none", n)
		}
	})
	for _, v := range []struct {
		version string
		yes     []actions.Feature
	}{
		{"3.20.0", []actions.Feature{
			actions.FeatureQueue, actions.FeatureRunners, actions.FeatureRunnerGroups, actions.FeatureSelfHostedPolicy,
			actions.FeatureInboundDomains, actions.FeatureVariables, actions.FeatureWorkflows,
			actions.FeatureRerunRun, actions.FeatureDeploymentReviews,
		}},
		{"3.18.0", []actions.Feature{
			actions.FeatureQueue, actions.FeatureRunners, actions.FeatureRunnerGroups,
			actions.FeatureInboundDomains, actions.FeatureVariables, actions.FeatureWorkflows,
			actions.FeatureRerunRun, actions.FeatureDeploymentReviews,
		}},
		{"3.1.0", []actions.Feature{
			actions.FeatureQueue, actions.FeatureRunners, actions.FeatureRunnerGroups,
			actions.FeatureInboundDomains, actions.FeatureVariables, actions.FeatureWorkflows,
			actions.FeatureRerunRun,
		}},
		{"2.22.0", []actions.Feature{actions.FeatureInboundDomains}},
	} {
		t.Run("ghes_"+v.version, func(t *testing.T) {
			f := githubtest.New(t, forgeapi.ProductGHES)
			f.SetInstalledVersion(v.version)
			c := f.Client(t, token)
			if s, ev := actions.Offered(c, actions.FeatureQueue); s != forgeapi.SupportUnknown || ev.Source != forgeapi.EvidenceMetadata {
				t.Errorf("Offered before the version read = (%v, %+v), want unknown", s, ev)
			}
			_, _ = actions.ListRunnerGroups(t.Context(), c, "octo-org")
			if caps := c.Caps(); caps.VersionState != forgeapi.VersionRead || caps.Version != v.version {
				t.Fatalf("Caps = (%v, %q), want the version read", caps.VersionState, caps.Version)
			}
			for _, feature := range allFeatures {
				want := forgeapi.SupportNo
				if slices.Contains(v.yes, feature) {
					want = forgeapi.SupportYes
				}
				if s, _ := actions.Offered(c, feature); s != want {
					t.Errorf("Offered(%d) = %v, want %v", feature, s, want)
				}
			}
		})
	}
}
