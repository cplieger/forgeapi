package owners_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/github/owners"
)

// Expected values: GitHub's "Get a user using their ID" and "Get an
// organization" (https://docs.github.com/en/rest/users/users#get-a-user-using-their-id,
// https://docs.github.com/en/rest/orgs/orgs#get-an-organization), GHES 3.9 the
// first release serving the former.

type reply struct {
	body   string
	status int
}

// fake answers each "METHOD /path" from routes, 404 elsewhere, and records
// each route asked.
type fake struct {
	srv    *httptest.Server
	routes map[string]reply
	got    []string
	mu     sync.Mutex
}

func newFake(t *testing.T, witness http.Header, routes map[string]reply) *fake {
	t.Helper()
	f := &fake{routes: routes}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route := r.Method + " " + r.URL.EscapedPath()
		f.mu.Lock()
		f.got = append(f.got, route)
		a, ok := f.routes[route]
		f.mu.Unlock()
		if !ok {
			a = reply{status: http.StatusNotFound, body: `{"message":"Not Found"}`}
		}
		maps.Copy(w.Header(), witness)
		w.Header().Set("Content-Type", "application/json")
		if a.status != 0 {
			w.WriteHeader(a.status)
		}
		_, _ = io.WriteString(w, a.body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fake) sent(route string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(slices.DeleteFunc(slices.Clone(f.got), func(r string) bool { return r != route }))
}

func (f *fake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.got)
}

type credential struct{}

func (credential) Token(context.Context) (string, error) { return "owners-secret-token", nil }
func (credential) Kind() forgeapi.CredKind               { return forgeapi.CredKindStatic }
func (credential) State() forgeapi.CredState             { return forgeapi.CredValid }

var githubWitness = http.Header{"X-Github-Request-Id": {"ID"}}

const (
	meta     = "GET /api/v3/meta"
	versions = `["2022-11-28","2026-03-10"]`
)

// ghes is a client on a GHES fake answering /meta with version, and the
// fake.
func ghes(t *testing.T, version reply, routes map[string]reply) (*forgeapi.Client, *fake) {
	t.Helper()
	routes["GET /api/v3/versions"] = reply{body: versions}
	routes[meta] = version
	f := newFake(t, githubWitness, routes)
	c, err := forgeapi.Open(t.Context(), forgeapi.Connection{WebBaseURL: f.srv.URL, Family: forgeapi.FamilyGitHub, Credential: credential{}},
		forgeapi.WithWireTransport(f.srv.Client().Transport), forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true), forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	return c, f
}

// rerouted sends every request to f's server.
type rerouted struct{ f *fake }

func (r rerouted) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.URL.Scheme, out.URL.Host, out.Host = "http", strings.TrimPrefix(r.f.srv.URL, "http://"), ""
	return r.f.srv.Client().Transport.RoundTrip(out)
}

// dotCom is a github.com client, anonymous where asked, every request
// answered by a fake on routes.
func dotCom(t *testing.T, anonymous bool, routes map[string]reply) (*forgeapi.Client, *fake) {
	t.Helper()
	routes["GET /versions"] = reply{body: versions}
	f := newFake(t, githubWitness, routes)
	conn := forgeapi.Connection{WebBaseURL: "https://github.com", Anonymous: anonymous}
	if !anonymous {
		conn.Credential = credential{}
	}
	c, err := forgeapi.Open(t.Context(), conn,
		forgeapi.WithWireTransport(rerouted{f}), forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	return c, f
}

func asError(t *testing.T, err error) *forgeapi.Error {
	t.Helper()
	e, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Fatalf("error = %v, want a *forgeapi.Error", err)
	}
	return e
}

func TestReadByIDAnswersTheAccountUnderItsCurrentLogin(t *testing.T) {
	const record = `{"login":"renamed","id":42,"type":"Organization","html_url":"https://github.com/renamed"}`
	want := forgeapi.Owner{ForgeID: 42, Login: "renamed", Kind: forgeapi.OwnerOrg, WebURL: "https://github.com/renamed"}
	t.Run("github.com_anonymously", func(t *testing.T) {
		c, f := dotCom(t, true, map[string]reply{"GET /user/42": {body: record}})
		got, err := owners.ReadByID(t.Context(), c, 42)
		if err != nil || got != want {
			t.Fatalf("ReadByID = (%+v, %v), want %+v", got, err, want)
		}
		if f.sent("GET /meta") != 0 {
			t.Errorf("sent %d version reads on github.com, want none: it holds no floor", f.sent("GET /meta"))
		}
	})
	t.Run("ghes_at_the_floor", func(t *testing.T) {
		c, f := ghes(t, reply{body: `{"installed_version":"3.9.0"}`}, map[string]reply{"GET /api/v3/user/42": {body: record}})
		got, err := owners.ReadByID(t.Context(), c, 42)
		if err != nil || got != want {
			t.Fatalf("ReadByID = (%+v, %v), want %+v", got, err, want)
		}
		if f.sent(meta) != 1 || f.sent("GET /api/v3/user/42") != 1 {
			t.Errorf("sent %d version reads and %d account reads, want one of each", f.sent(meta), f.sent("GET /api/v3/user/42"))
		}
	})
}

func TestReadByIDRefusesWhatIsNoAccountByThatID(t *testing.T) {
	for _, c := range []struct {
		name, code string
		answer     reply
		kind       forgeapi.ErrorKind
		status     int
	}{
		{
			name: "no_account", answer: reply{status: http.StatusNotFound, body: `{"message":"Not Found"}`},
			kind: forgeapi.KindNotFound, code: forgeapi.CodeOwnerUnresolved, status: http.StatusNotFound,
		},
		{
			name: "another_id", answer: reply{body: `{"login":"other","id":43,"type":"User"}`},
			kind: forgeapi.KindUpstream, code: forgeapi.CodeAnswerMismatch, status: http.StatusOK,
		},
		{
			name: "no_login", answer: reply{body: `{"id":42,"type":"User"}`},
			kind: forgeapi.KindUpstream, code: forgeapi.CodeAnswerMismatch, status: http.StatusOK,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			client, _ := dotCom(t, false, map[string]reply{"GET /user/42": c.answer})
			got, err := owners.ReadByID(t.Context(), client, 42)
			e := asError(t, err)
			if e.Kind != c.kind || e.Code != c.code || e.Status != c.status || got != (forgeapi.Owner{}) {
				t.Errorf("ReadByID = (%+v; %v, %q, status %d), want no owner and (%v, %q, status %d)", got, e.Kind, e.Code, e.Status, c.kind, c.code, c.status)
			}
		})
	}
}

func TestReadByIDBelowGHES39SendsNothingOfItsOwn(t *testing.T) {
	c, f := ghes(t, reply{body: `{"installed_version":"3.8.4"}`}, map[string]reply{"GET /api/v3/user/42": {body: `{}`}})
	_, err := owners.ReadByID(t.Context(), c, 42)
	e := asError(t, err)
	if e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported || e.Evidence.Floor != "3.9" {
		t.Errorf("ReadByID = (%v, %q, %+v), want unsupported below floor 3.9", e.Kind, e.Code, e.Evidence)
	}
	if f.sent("GET /api/v3/user/42") != 0 {
		t.Errorf("sent %d account reads below the floor, want none", f.sent("GET /api/v3/user/42"))
	}
	if s, ev := owners.Offered(c, owners.FeatureByID); s != forgeapi.SupportNo || ev.Floor != "3.9" {
		t.Errorf("Offered = (%v, %+v), want no with floor 3.9", s, ev)
	}
	if s, _ := owners.Offered(c, owners.FeaturePlan); s != forgeapi.SupportYes {
		t.Errorf("Offered(FeaturePlan) = %v on 3.8.4, want yes: the plan read is served from 3.0", s)
	}
}

func TestReadPlanAnswersThePlanOrTheMissingGrant(t *testing.T) {
	t.Run("a_plan", func(t *testing.T) {
		c, _ := dotCom(t, false, map[string]reply{"GET /orgs/acme": {body: `{"login":"acme","plan":{"name":"team"}}`}})
		if got, err := owners.ReadPlan(t.Context(), c, "acme"); err != nil || got != (owners.Plan{Name: "team"}) {
			t.Errorf("ReadPlan = (%+v, %v), want the team plan", got, err)
		}
	})
	for _, c := range []struct{ name, body string }{
		{name: "no_plan_member", body: `{"login":"acme"}`},
		{name: "a_null_plan", body: `{"login":"acme","plan":null}`},
		{name: "a_plan_with_no_name", body: `{"login":"acme","plan":{}}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			c, _ := dotCom(t, false, map[string]reply{"GET /orgs/acme": {body: c.body}})
			got, err := owners.ReadPlan(t.Context(), c, "acme")
			e := asError(t, err)
			if e.Kind != forgeapi.KindForbidden || e.Code != forgeapi.CodeScopeInsufficient || e.Status != http.StatusOK ||
				!slices.Equal(e.Needs, []string{"organization_plan"}) || got != (owners.Plan{}) {
				t.Errorf("ReadPlan = (%+v; %v, %q, status %d, needs %q), want forbidden needing organization_plan", got, e.Kind, e.Code, e.Status, e.Needs)
			}
		})
	}
	t.Run("an_org_name_with_a_separator", func(t *testing.T) {
		c, f := dotCom(t, false, map[string]reply{})
		before := f.count()
		_, err := owners.ReadPlan(t.Context(), c, "acme/../x")
		if e := asError(t, err); e.Code != forgeapi.CodeRepoRefInvalid {
			t.Errorf("ReadPlan = %q, want %q", e.Code, forgeapi.CodeRepoRefInvalid)
		}
		if f.count() != before {
			t.Errorf("sent %d requests, want none", f.count()-before)
		}
	})
}

func TestOfferedAnswersFromWhatTheClientHolds(t *testing.T) {
	t.Run("no_feature_named", func(t *testing.T) {
		c, _ := dotCom(t, false, map[string]reply{})
		if s, ev := owners.Offered(c, owners.FeatureUnknown); s != forgeapi.SupportUnknown || ev.Detail != "no feature named" {
			t.Errorf("Offered(FeatureUnknown) = (%v, %+v), want unknown, no feature named", s, ev)
		}
	})
	t.Run("github.com", func(t *testing.T) {
		c, f := dotCom(t, false, map[string]reply{})
		before := f.count()
		for _, feature := range []owners.Feature{owners.FeatureByID, owners.FeaturePlan} {
			if s, _ := owners.Offered(c, feature); s != forgeapi.SupportYes {
				t.Errorf("Offered(%d) = %v, want yes", feature, s)
			}
		}
		if f.count() != before {
			t.Errorf("Offered sent %d requests, want none", f.count()-before)
		}
	})
	t.Run("ghes_unread_then_read", func(t *testing.T) {
		c, _ := ghes(t, reply{body: `{"installed_version":"3.10.0"}`}, map[string]reply{"GET /api/v3/user/42": {body: `{"login":"a","id":42,"type":"User"}`}})
		if s, ev := owners.Offered(c, owners.FeatureByID); s != forgeapi.SupportUnknown || ev.Source != forgeapi.EvidenceMetadata {
			t.Errorf("Offered before the version read = (%v, %+v), want unknown", s, ev)
		}
		if _, err := owners.ReadByID(t.Context(), c, 42); err != nil {
			t.Fatalf("ReadByID = %v", err)
		}
		if s, ev := owners.Offered(c, owners.FeatureByID); s != forgeapi.SupportYes || ev.Source != forgeapi.EvidenceVersion {
			t.Errorf("Offered after the version read = (%v, %+v), want yes from the version", s, ev)
		}
	})
	t.Run("ghes_a_refused_version_read", func(t *testing.T) {
		c, f := ghes(t, reply{status: http.StatusUnauthorized, body: `{"message":"Bad credentials"}`}, map[string]reply{})
		if e := asError(t, func() error { _, err := owners.ReadByID(t.Context(), c, 42); return err }()); e.Kind != forgeapi.KindUnauthorized {
			t.Errorf("ReadByID = %v, want the version read's refusal", e.Kind)
		}
		if s, ev := owners.Offered(c, owners.FeatureByID); s != forgeapi.SupportUnknown || !slices.Equal(ev.Needs, []string{"sign-in"}) {
			t.Errorf("Offered = (%v, %+v), want unknown needing a sign-in", s, ev)
		}
		if f.sent("GET /api/v3/user/42") != 0 {
			t.Errorf("sent %d account reads, want none", f.sent("GET /api/v3/user/42"))
		}
	})
}

func TestEveryFunctionRefusesAnotherFamilyBeforeAnyRequest(t *testing.T) {
	f := newFake(t, http.Header{"X-Gitlab-Meta": {`{"correlation_id":"x"}`}}, map[string]reply{})
	c, err := forgeapi.Open(t.Context(), forgeapi.Connection{WebBaseURL: f.srv.URL, Family: forgeapi.FamilyGitLab, Credential: credential{}},
		forgeapi.WithWireTransport(f.srv.Client().Transport), forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true), forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	before := f.count()
	_, errByID := owners.ReadByID(t.Context(), c, 42)
	_, errPlan := owners.ReadPlan(t.Context(), c, "acme")
	for name, err := range map[string]error{"ReadByID": errByID, "ReadPlan": errPlan} {
		if e := asError(t, err); e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported {
			t.Errorf("%s on GitLab = (%v, %q), want unsupported", name, e.Kind, e.Code)
		}
	}
	for _, feature := range []owners.Feature{owners.FeatureByID, owners.FeaturePlan} {
		if s, _ := owners.Offered(c, feature); s != forgeapi.SupportNo {
			t.Errorf("Offered(%d) on GitLab = %v, want no", feature, s)
		}
	}
	if f.count() != before {
		t.Errorf("sent %d requests, want none", f.count()-before)
	}
}
