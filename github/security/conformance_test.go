package security_test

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
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/github/security"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/go/core/masked"
)

// call is one function of this package on one class, with inputs every
// function accepts, so only the client decides its answer.
type call struct {
	run  func(ctx context.Context, c *forgeapi.Client, class security.Class) error
	name string
	// code and secret mark a function of that class alone, which ignores
	// the class it is passed.
	code, secret bool
}

// of reports whether fn serves class.
func (fn call) of(class security.Class) bool {
	return !fn.code && !fn.secret || fn.code && class == security.ClassCode || fn.secret && class == security.ClassSecret
}

func every() []call {
	return []call{
		{name: "security.ListFindings", run: func(ctx context.Context, c *forgeapi.Client, class security.Class) error {
			_, err := security.ListFindings(ctx, c, widgetRef, class, nil)
			return err
		}},
		{name: "security.ConfirmFinding", run: func(ctx context.Context, c *forgeapi.Client, class security.Class) error {
			_, err := security.ConfirmFinding(ctx, c, widgetRef, class, "1")
			return err
		}},
		{name: "security.SetState", run: func(ctx context.Context, c *forgeapi.Client, class security.Class) error {
			_, err := security.SetState(ctx, c, widgetRef, class, "1", security.StateChange{State: security.StateOpen})
			return err
		}},
		{name: "security.Assign", run: func(ctx context.Context, c *forgeapi.Client, class security.Class) error {
			_, err := security.Assign(ctx, c, widgetRef, class, "1", nil)
			return err
		}},
		{name: "security.SetValidity", secret: true, run: func(ctx context.Context, c *forgeapi.Client, _ security.Class) error {
			_, err := security.SetValidity(ctx, c, widgetRef, "1", security.ValidityActive)
			return err
		}},
		{name: "security.ClearValidity", secret: true, run: func(ctx context.Context, c *forgeapi.Client, _ security.Class) error {
			_, err := security.ClearValidity(ctx, c, widgetRef, "1")
			return err
		}},
		{name: "security.ListInstances", code: true, run: func(ctx context.Context, c *forgeapi.Client, _ security.Class) error {
			_, err := security.ListInstances(ctx, c, widgetRef, "1", security.InstanceFilter{})
			return err
		}},
		{name: "security.ListLocations", secret: true, run: func(ctx context.Context, c *forgeapi.Client, _ security.Class) error {
			_, err := security.ListLocations(ctx, c, widgetRef, "1")
			return err
		}},
	}
}

var classes = []security.Class{security.ClassCode, security.ClassDependency, security.ClassSecret}

// features are the features, in classes' order.
var features = []security.Feature{security.FeatureCodeScanning, security.FeatureDependabot, security.FeatureSecretScanning}

func TestTheCasesCallEveryFunctionOfThePackage(t *testing.T) {
	var want, got []string
	for i := range spec.Table {
		if e := &spec.Table[i]; e.Package == "github/security" && e.Product == spec.GitHub {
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

// foreign is a client of product p, a family this package does not serve,
// on a server answering p's witness, and the count of requests that server
// received after Open.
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
				for _, class := range classes {
					if e := asError(t, fn.run(t.Context(), c, class)); e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported {
						t.Errorf("%s(%d) = (%v, %q), want unsupported", fn.name, class, e.Kind, e.Code)
					}
				}
			}
			for _, f := range features {
				if s, _ := security.Offered(c, f); s != forgeapi.SupportNo {
					t.Errorf("Offered(%d) = %v, want no", f, s)
				}
			}
			if n := sent(); n != 0 {
				t.Errorf("sent %d requests, want none", n)
			}
		})
	}
}

func TestOfferedAnswersEachClassOnEachProduct(t *testing.T) {
	t.Run("no_feature_named", func(t *testing.T) {
		c := estate(t, forgeapi.ProductGitHubCom, roleWrite).Client(t, "tok")
		for _, f := range []security.Feature{security.FeatureUnknown, security.FeatureSecretScanning + 1} {
			if s, ev := security.Offered(c, f); s != forgeapi.SupportUnknown || ev.Detail != "no feature named" {
				t.Errorf("Offered(%d) = (%v, %+v), want unknown, no feature named", f, s, ev)
			}
		}
	})
	t.Run("github.com", func(t *testing.T) {
		f := estate(t, forgeapi.ProductGitHubCom, roleWrite)
		c := f.Client(t, "tok")
		for _, feature := range features {
			if s, _ := security.Offered(c, feature); s != forgeapi.SupportYes {
				t.Errorf("Offered(%d) = %v, want yes", feature, s)
			}
		}
		if n := len(f.Requests()); n != 0 {
			t.Errorf("Offered sent %d requests, want none", n)
		}
	})
	// The floors: code scanning on every documented edition, Dependabot
	// alerts from 3.8, secret scanning from 3.18, the first edition whose
	// list takes hide_secret.
	for _, v := range []struct {
		version string
		yes     []bool
	}{
		{"3.20.0", []bool{true, true, true}},
		{"3.18.0", []bool{true, true, true}},
		{"3.17.0", []bool{true, true, false}},
		{"3.8.0", []bool{true, true, false}},
		{"3.7.0", []bool{true, false, false}},
	} {
		t.Run("ghes_"+v.version, func(t *testing.T) {
			f := estate(t, forgeapi.ProductGHES, roleAdmin)
			f.SetInstalledVersion(v.version)
			c := f.Client(t, "tok")
			if s, ev := security.Offered(c, security.FeatureCodeScanning); s != forgeapi.SupportUnknown || ev.Source != forgeapi.EvidenceMetadata {
				t.Errorf("Offered before the version read = (%v, %+v), want unknown", s, ev)
			}
			if _, err := security.ListFindings(t.Context(), c, widgetRef, security.ClassCode, nil); err != nil {
				t.Fatalf("ListFindings(ClassCode): %v", err)
			}
			for i, feature := range features {
				want := forgeapi.SupportNo
				if v.yes[i] {
					want = forgeapi.SupportYes
				}
				if s, _ := security.Offered(c, feature); s != want {
					t.Errorf("Offered(%d) = %v, want %v", feature, s, want)
				}
				if v.yes[i] {
					continue
				}
				n := len(f.Requests())
				for _, fn := range every() {
					if !fn.of(classes[i]) {
						continue
					}
					if e := asError(t, fn.run(t.Context(), c, classes[i])); e.Code != forgeapi.CodeCapabilityUnsupported {
						t.Errorf("%s(%d) = %q, want capability_unsupported", fn.name, classes[i], e.Code)
					}
				}
				if got := routes(f, n); len(got) != 0 {
					t.Errorf("a class below its floor sent %v, want nothing", got)
				}
			}
			if got := f.Sent("GET /meta"); got != 1 {
				t.Errorf("read the version %d times, want once", got)
			}
		})
	}
}

func TestPubliclyLeakedIsUnknownWhereGitHubSendsNone(t *testing.T) {
	cases := []struct {
		name    string
		product forgeapi.Product
		absent  bool
	}{
		{name: "ghes_sends_no_field", product: forgeapi.ProductGHES, absent: true},
		{name: "github.com_sends_null", product: forgeapi.ProductGitHubCom},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := estate(t, tc.product, roleAdmin)
			r := records(t, "secret-scanning-alert-open.json")[0]
			r["publicly_leaked"] = nil
			if tc.absent {
				delete(r, "publicly_leaked")
			}
			f.Security.Add(repoName, githubtest.AlertSecret, r)
			page, err := security.ListFindings(t.Context(), f.Client(t, "tok"), widgetRef, security.ClassSecret, nil)
			if err != nil || len(page.Items) != 1 {
				t.Fatalf("ListFindings = %d items, %v; want the alert", len(page.Items), err)
			}
			if got := page.Items[0].Secret.PubliclyLeaked; got != security.FlagUnknown {
				t.Errorf("PubliclyLeaked = %v, want unknown", got)
			}
			if got := page.Items[0].Secret.Validity; got != security.ValidityUnknown {
				t.Errorf("Validity = %v, want GitHub's unknown", got)
			}
		})
	}
}
