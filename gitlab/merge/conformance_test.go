package merge_test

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
	"github.com/cplieger/forgeapi/v3/gitlab/merge"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/go/core/masked"
)

// call is one function of this package, run on c with inputs every
// function accepts, so only the client decides its answer.
type call struct {
	run  func(ctx context.Context, c *forgeapi.Client) error
	name string
}

func every() []call {
	return []call{
		{name: "merge.ListTargets", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := merge.ListTargets(ctx, c, project, projectID, []int{1})
			return err
		}},
		{name: "merge.ReadTarget", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := merge.ReadTarget(ctx, c, project, 1)
			return err
		}},
		{name: "merge.Merge", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := merge.Merge(ctx, c, project, 1, confirmed())
			return err
		}},
		{name: "merge.Status", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := merge.Status(ctx, c, project, 1, projectID)
			return err
		}},
		{name: "merge.ListCompleted", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := merge.ListCompleted(ctx, c, project, projectID)
			return err
		}},
	}
}

func TestTheCasesCallEveryFunctionOfThePackage(t *testing.T) {
	var want, got []string
	for i := range spec.Table {
		if e := &spec.Table[i]; e.Package == "gitlab/merge" && e.Product == spec.GitLab {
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

// gitea is a client of product p, Gitea or Forgejo, on a server answering
// p's witness, and the count of requests that server received after Open.
func gitea(t *testing.T, p forgeapi.Product) (*forgeapi.Client, func() int32) {
	t.Helper()
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		body, status := `{"message":"404 Not Found"}`, http.StatusNotFound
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
	opts := []forgeapi.Option{
		forgeapi.WithWireTransport(srv.Client().Transport), forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true), forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler)),
	}
	conn := forgeapi.Connection{WebBaseURL: srv.URL, Family: forgeapi.FamilyGitea}
	src, err := forgeapi.NewStaticSource(conn, masked.NewSecret("test-token"), opts...)
	if err != nil {
		t.Fatalf("Setup: NewStaticSource: %v", err)
	}
	conn.Credential = src
	c, err := forgeapi.Open(t.Context(), conn, opts...)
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

func refusedUnsupported(t *testing.T, c *forgeapi.Client) {
	t.Helper()
	for _, fn := range every() {
		e, ok := errors.AsType[*forgeapi.Error](fn.run(t.Context(), c))
		if !ok || e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported {
			t.Errorf("%s = %v, want unsupported", fn.name, e)
		}
	}
	if s, _ := merge.Offered(c, merge.FeatureTrain); s != forgeapi.SupportNo {
		t.Errorf("Offered = %v, want no", s)
	}
}

func TestEveryFunctionRefusesAnotherFamilyBeforeAnyRequest(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitea, forgeapi.ProductForgejo} {
		t.Run(p.String(), func(t *testing.T) {
			c, sent := gitea(t, p)
			refusedUnsupported(t, c)
			if n := sent(); n != 0 {
				t.Errorf("sent %d requests, want none", n)
			}
		})
	}
	t.Run("GitHub", func(t *testing.T) {
		f := githubtest.New(t, forgeapi.ProductGitHubCom)
		c := f.Client(t, token)
		n := len(f.Requests())
		refusedUnsupported(t, c)
		if got := f.Requests()[n:]; len(got) != 0 {
			t.Errorf("sent %v, want nothing", got)
		}
	})
}

func TestEveryFunctionRefusesAnInstanceBelowTheTrainFloor(t *testing.T) {
	f := trained(t, true, opened(1, main))
	f.SetMetadata("15.9.0-ee", "abc123", true)
	c := f.Client(t, token, forgeapi.WithMutationInterval(0))
	if _, err := merge.Status(t.Context(), c, project, 1, projectID); err == nil {
		t.Fatal("Status answered on 15.9, want refused")
	}
	n := len(f.Requests())
	refusedUnsupported(t, c)
	if s, ev := merge.Offered(c, merge.FeatureTrain); s != forgeapi.SupportNo || ev.Floor != "15.10" {
		t.Errorf("Offered = (%v, %+v), want no with the floor 15.10", s, ev)
	}
	if got := f.Requests()[n:]; len(got) != 0 {
		t.Errorf("sent %v, want nothing once the version is held", got)
	}
}

func TestTheFirstReadReadsTheVersionOnce(t *testing.T) {
	f := trained(t, true, opened(1, main))
	c := f.Client(t, token)
	if s, _ := merge.Offered(c, merge.FeatureTrain); s != forgeapi.SupportUnknown {
		t.Errorf("Offered before any read = %v, want unknown", s)
	}
	n := len(f.Requests())
	for range 2 {
		if _, err := merge.Status(t.Context(), c, project, 1, projectID); err != nil {
			t.Fatalf("Status = %v", err)
		}
	}
	var versions int
	for _, r := range f.Requests()[n:] {
		if r.Route == metadata {
			versions++
		}
	}
	if versions != 1 || f.Requests()[n].Route != metadata {
		t.Errorf("sent %v, want one version read, first", f.Requests()[n:])
	}
	if s, ev := merge.Offered(c, merge.FeatureTrain); s != forgeapi.SupportYes || ev.Source != forgeapi.EvidenceVersion {
		t.Errorf("Offered = (%v, %+v), want yes from the version", s, ev)
	}
	for _, f := range []merge.Feature{merge.FeatureUnknown, merge.FeatureTrain + 1} {
		if s, ev := merge.Offered(c, f); s != forgeapi.SupportUnknown || ev.Detail != "no feature named" {
			t.Errorf("Offered(%d) = (%v, %+v), want unknown", f, s, ev)
		}
	}
}
