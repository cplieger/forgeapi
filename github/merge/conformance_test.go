package merge_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/merge"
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
			_, err := merge.ListTargets(ctx, c, widgetRef, repoID, []int{1})
			return err
		}},
		{name: "merge.ReadTarget", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := merge.ReadTarget(ctx, c, widgetRef, 1)
			return err
		}},
		{name: "merge.ReadQueue", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, _, err := merge.ReadQueue(ctx, c, widgetRef, "main")
			return err
		}},
		{name: "merge.Merge", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := merge.Merge(ctx, c, widgetRef, 1, merge.Request{RepoForgeID: repoID, HeadSHA: queueHead, BaseRef: "main", Queue: true})
			return err
		}},
		{name: "merge.Status", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := merge.Status(ctx, c, widgetRef, 1, repoID, "")
			return err
		}},
		{name: "merge.CancelAutoMerge", run: func(ctx context.Context, c *forgeapi.Client) error {
			return merge.CancelAutoMerge(ctx, c, widgetRef, 1, merge.CancelRequest{RepoForgeID: repoID, HeadSHA: queueHead, BaseRef: "main"})
		}},
		{name: "merge.Dequeue", run: func(ctx context.Context, c *forgeapi.Client) error {
			return merge.Dequeue(ctx, c, widgetRef, 1, merge.CancelRequest{RepoForgeID: repoID, HeadSHA: queueHead, BaseRef: "main"})
		}},
	}
}

func TestTheCasesCallEveryFunctionOfThePackage(t *testing.T) {
	var want, got []string
	for i := range spec.Table {
		if e := &spec.Table[i]; e.Package == "github/merge" && e.Product == spec.GitHub {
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

// foreign is a client of product p, one of the families this package does
// not serve, on a server answering p's witness, and the count of requests
// that server received after Open.
func foreign(t *testing.T, p forgeapi.Product) (*forgeapi.Client, func() int32) {
	t.Helper()
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		body, status := `{"message":"404 Not Found"}`, http.StatusNotFound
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
	conn := forgeapi.Connection{WebBaseURL: srv.URL, Family: family}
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

func TestEveryFunctionRefusesAnotherFamilyBeforeAnyRequest(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitLab, forgeapi.ProductGitea, forgeapi.ProductForgejo} {
		t.Run(p.String(), func(t *testing.T) {
			c, sent := foreign(t, p)
			for _, fn := range every() {
				if e := asError(t, fn.run(t.Context(), c)); e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported {
					t.Errorf("%s = (%v, %q), want unsupported", fn.name, e.Kind, e.Code)
				}
			}
			for _, f := range []merge.Feature{merge.FeatureQueue, merge.FeatureStack} {
				if s, _ := merge.Offered(c, f); s != forgeapi.SupportNo {
					t.Errorf("Offered(%d) = %v, want no", f, s)
				}
			}
			if n := sent(); n != 0 {
				t.Errorf("sent %d requests, want none", n)
			}
		})
	}
}
