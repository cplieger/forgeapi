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

// every is each function of this package.
func every() []call {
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
		{name: "actions.ListRunnerGroupRepos", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.ListRunnerGroupRepos(ctx, c, "octo-org", 2)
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
		{name: "actions.InboundDomains", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := actions.InboundDomains(ctx, c)
			return err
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
	actions.FeatureQueue, actions.FeatureRunners, actions.FeatureRunnerGroups,
	actions.FeatureWorkflows,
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
// answers it.
func TestEveryFunctionIsServedOnGitHubComAndGHES320(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitHubCom, forgeapi.ProductGHES} {
		t.Run(p.String(), func(t *testing.T) {
			f := githubtest.New(t, p)
			f.SetInstalledVersion("3.20.0")
			c := f.Client(t, token, forgeapi.WithMutationInterval(0))
			for _, fn := range every() {
				if fn.name == "actions.InboundDomains" { // its route is the metadata read, which the client sends for itself too
					continue
				}
				n := len(f.Requests())
				err := fn.run(t.Context(), c)
				if e, ok := errors.AsType[*forgeapi.Error](err); ok && e.Kind == forgeapi.KindUnsupported {
					t.Errorf("%s = (%v, %q), want it served", fn.name, e.Kind, e.Code)
				}
				if len(own(f, n)) == 0 {
					t.Errorf("%s sent nothing of its own", fn.name)
				}
			}
		})
	}
}

// TestEveryFunctionBelowItsFloorSendsNothingOfItsOwn: every route is
// on the oldest Enterprise Server edition GitHub's
// documentation serves (3.0), so an older instance is refused each one
// after the version read.
func TestEveryFunctionBelowItsFloorSendsNothingOfItsOwn(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.SetInstalledVersion("2.22.0")
	c := f.Client(t, token)
	for _, fn := range every() {
		if fn.name == "actions.InboundDomains" { // every edition has the metadata route
			continue
		}
		n := len(f.Requests())
		e := asError(t, fn.run(t.Context(), c))
		if e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported || e.Evidence.Floor != "3.0" {
			t.Errorf("%s = (%v, %q, floor %q), want unsupported, floor 3.0", fn.name, e.Kind, e.Code, e.Evidence.Floor)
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
		for _, f := range []actions.Feature{actions.FeatureUnknown, actions.FeatureWorkflows + 1} {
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
		want    forgeapi.Support
	}{{"3.20.0", forgeapi.SupportYes}, {"3.0.0", forgeapi.SupportYes}, {"2.22.0", forgeapi.SupportNo}} {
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
				if s, _ := actions.Offered(c, feature); s != v.want {
					t.Errorf("Offered(%d) = %v, want %v", feature, s, v.want)
				}
			}
		})
	}
}
