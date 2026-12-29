package apps_test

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
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/github/apps"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/go/core/masked"
)

// credKind is the credential a function's routes take.
type credKind int

const (
	underJWT credKind = iota
	underInstallation
	underUser
	underNone
)

// call is one function of this package, run on c with inputs every
// function accepts, so only the client decides its answer.
type call struct {
	run  func(ctx context.Context, c *forgeapi.Client) error
	name string
	cred credKind
}

// every is each function of this package, the deletion last.
func every() []call {
	repo := apps.InstallationRepo{Installation: 42, Repo: 1}
	return []call{
		{name: "apps.ReadApp", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := apps.ReadApp(ctx, c)
			return err
		}},
		{name: "apps.ListInstallations", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := apps.ListInstallations(ctx, c)
			return err
		}},
		{name: "apps.ReadInstallation", run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := apps.ReadInstallation(ctx, c, 42)
			return err
		}},
		{name: "apps.ListInstallationRepos", cred: underInstallation, run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := apps.ListInstallationRepos(ctx, c)
			return err
		}},
		{name: "apps.ReadInstallationRepo", cred: underInstallation, run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := apps.ReadInstallationRepo(ctx, c, 3)
			return err
		}},
		{name: "apps.ListUserInstallations", cred: underUser, run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := apps.ListUserInstallations(ctx, c)
			return err
		}},
		{name: "apps.ListUserInstallationRepos", cred: underUser, run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := apps.ListUserInstallationRepos(ctx, c, 42)
			return err
		}},
		{name: "apps.AddUserInstallationRepo", cred: underUser, run: func(ctx context.Context, c *forgeapi.Client) error {
			return apps.AddUserInstallationRepo(ctx, c, repo)
		}},
		{name: "apps.RemoveUserInstallationRepo", cred: underUser, run: func(ctx context.Context, c *forgeapi.Client) error {
			return apps.RemoveUserInstallationRepo(ctx, c, repo)
		}},
		{name: "apps.ConvertManifest", cred: underNone, run: func(ctx context.Context, c *forgeapi.Client) error {
			_, err := apps.ConvertManifest(ctx, c, masked.NewSecret("an-unknown-code"))
			return err
		}},
		{name: "apps.SuspendInstallation", run: func(ctx context.Context, c *forgeapi.Client) error {
			return apps.SuspendInstallation(ctx, c, 42)
		}},
		{name: "apps.UnsuspendInstallation", run: func(ctx context.Context, c *forgeapi.Client) error {
			return apps.UnsuspendInstallation(ctx, c, 42)
		}},
		{name: "apps.DeleteInstallation", run: func(ctx context.Context, c *forgeapi.Client) error {
			return apps.DeleteInstallation(ctx, c, 42)
		}},
	}
}

func TestTheCasesCallEveryFunctionOfThePackage(t *testing.T) {
	var want, got []string
	for i := range spec.Table {
		if e := &spec.Table[i]; e.Package == "github/apps" && e.Product == spec.GitHub {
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
var allFeatures = []apps.Feature{apps.FeatureApp, apps.FeatureInstallations, apps.FeatureUserInstallations, apps.FeatureManifestConversion}

// static is conn with a static source of appJWT built for it under opts as
// its credential.
func static(t *testing.T, conn forgeapi.Connection, opts ...forgeapi.Option) forgeapi.Connection {
	t.Helper()
	src, err := forgeapi.NewStaticSource(conn, masked.NewSecret(appJWT), opts...)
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

func TestEveryFunctionRefusesAnotherFamilyBeforeAnyRequest(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitLab, forgeapi.ProductGitea, forgeapi.ProductForgejo} {
		t.Run(p.String(), func(t *testing.T) {
			c, sent := foreign(t, p)
			for _, fn := range every() {
				if e := asError(t, fn.run(t.Context(), c)); e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported {
					t.Errorf("%s = (%v, %q), want unsupported", fn.name, e.Kind, e.Code)
				}
			}
			for _, f := range allFeatures {
				if s, _ := apps.Offered(c, f); s != forgeapi.SupportNo {
					t.Errorf("Offered(%d) = %v, want no", f, s)
				}
			}
			if n := sent(); n != 0 {
				t.Errorf("sent %d requests, want none", n)
			}
		})
	}
}

// own is the requests of f after the first n that are neither the version
// reads every client may send first nor an App source's token mint.
func own(f *githubtest.Fake, n int) []string {
	var out []string
	for _, r := range f.Requests()[n:] {
		if r.Route != "GET /meta" && r.Route != "GET /versions" && !strings.HasSuffix(r.Route, "/access_tokens") {
			out = append(out, r.Route)
		}
	}
	return out
}

// TestEveryFunctionIsServedOnGitHubComAndGHES320 sends each function under
// the credential its routes take: each sends a request of its own, whatever
// GitHub answers it.
func TestEveryFunctionIsServedOnGitHubComAndGHES320(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitHubCom, forgeapi.ProductGHES} {
		t.Run(p.String(), func(t *testing.T) {
			f := estate(t, p)
			f.SetInstalledVersion("3.20.0")
			clients := map[credKind]*forgeapi.Client{
				underJWT:          f.Client(t, appJWT),
				underInstallation: installationClient(t, f, creds.FullGrant()),
				underUser:         f.Client(t, "ghu_example"),
				underNone:         f.Client(t, ""),
			}
			for _, fn := range every() {
				n := len(f.Requests())
				err := fn.run(t.Context(), clients[fn.cred])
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

// TestEveryFunctionBelowItsFloorSendsNothingOfItsOwn: every route is on the
// oldest Enterprise Server edition GitHub's documentation serves (3.0), so
// an older instance is refused each one after the version read, except the
// manifest conversion, which holds no floor: it never sends the credential
// a version read would.
func TestEveryFunctionBelowItsFloorSendsNothingOfItsOwn(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.SetInstalledVersion("2.22.0")
	c := f.Client(t, appJWT)
	for _, fn := range every() {
		if fn.cred == underNone {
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
		c, _ := appClient(t)
		for _, f := range []apps.Feature{apps.FeatureUnknown, apps.FeatureManifestConversion + 1} {
			if s, ev := apps.Offered(c, f); s != forgeapi.SupportUnknown || ev.Detail != "no feature named" {
				t.Errorf("Offered(%d) = (%v, %+v), want unknown, no feature named", f, s, ev)
			}
		}
	})
	t.Run("github.com", func(t *testing.T) {
		c, f := appClient(t)
		for _, feature := range allFeatures {
			if s, _ := apps.Offered(c, feature); s != forgeapi.SupportYes {
				t.Errorf("Offered(%d) = %v, want yes", feature, s)
			}
		}
		if n := len(f.Requests()); n != 0 {
			t.Errorf("Offered sent %d requests, want none", n)
		}
	})
	for _, v := range []struct {
		version string
		yes     []apps.Feature
	}{
		{"3.20.0", allFeatures},
		{"2.22.0", []apps.Feature{apps.FeatureManifestConversion}},
	} {
		t.Run("ghes_"+v.version, func(t *testing.T) {
			f := githubtest.New(t, forgeapi.ProductGHES)
			f.SetInstalledVersion(v.version)
			c := f.Client(t, appJWT)
			if s, ev := apps.Offered(c, apps.FeatureApp); s != forgeapi.SupportUnknown || ev.Source != forgeapi.EvidenceMetadata {
				t.Errorf("Offered before the version read = (%v, %+v), want unknown", s, ev)
			}
			if s, _ := apps.Offered(c, apps.FeatureManifestConversion); s != forgeapi.SupportYes {
				t.Errorf("Offered(conversion) before the version read = %v, want yes: it holds no floor", s)
			}
			_, _ = apps.ReadApp(t.Context(), c)
			if caps := c.Caps(); caps.VersionState != forgeapi.VersionRead || caps.Version != v.version {
				t.Fatalf("Caps = (%v, %q), want the version read", caps.VersionState, caps.Version)
			}
			for _, feature := range allFeatures {
				want := forgeapi.SupportNo
				if slices.Contains(v.yes, feature) {
					want = forgeapi.SupportYes
				}
				if s, _ := apps.Offered(c, feature); s != want {
					t.Errorf("Offered(%d) = %v, want %v", feature, s, want)
				}
			}
		})
	}
}
