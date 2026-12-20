package owners_test

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/github/owners"
	"github.com/cplieger/go/masked"
)

// Expected values: GitHub's "Get a user using their ID" and "Get an
// organization" (https://docs.github.com/en/rest/users/users#get-a-user-using-their-id,
// https://docs.github.com/en/rest/orgs/orgs#get-an-organization), GHES 3.9 the
// first release serving the former.

const (
	token   = "owners-test-token"
	byID    = "GET /user/42"
	orgRead = "GET /orgs/acme"
	meta    = "GET /meta"
)

var renamed = forgeapi.Owner{ForgeID: 42, Login: "renamed", Kind: forgeapi.OwnerOrg}

// ghes is a GHES fake answering installed_version version, holding the
// renamed organization, and a client on it.
func ghes(t *testing.T, version string) (*forgeapi.Client, *githubtest.Fake) {
	t.Helper()
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.SetInstalledVersion(version)
	f.Owners.Add(renamed)
	return f.Client(t, token), f
}

// dotCom is a github.com fake holding the renamed organization and acme, and
// a client on it, anonymous where tok is empty.
func dotCom(t *testing.T, tok string) (*forgeapi.Client, *githubtest.Fake) {
	t.Helper()
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.Owners.Add(renamed)
	f.Owners.Add(forgeapi.Owner{ForgeID: 9, Login: "acme", Kind: forgeapi.OwnerOrg})
	return f.Client(t, tok), f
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

func TestReadByIDAnswersTheAccountUnderItsCurrentLogin(t *testing.T) {
	t.Run("github.com_anonymously", func(t *testing.T) {
		c, f := dotCom(t, "")
		want := renamed
		want.WebURL = "https://github.com/renamed"
		got, err := owners.ReadByID(t.Context(), c, 42)
		if err != nil || got != want {
			t.Fatalf("ReadByID = (%+v, %v), want %+v", got, err, want)
		}
		if f.Sent(meta) != 0 {
			t.Errorf("sent %d version reads on github.com, want none: it holds no floor", f.Sent(meta))
		}
	})
	t.Run("ghes_at_the_floor", func(t *testing.T) {
		c, f := ghes(t, "3.9.0")
		got, err := owners.ReadByID(t.Context(), c, 42)
		if err != nil || got.ForgeID != 42 || got.Login != "renamed" || got.Kind != forgeapi.OwnerOrg {
			t.Fatalf("ReadByID = (%+v, %v), want the renamed organization", got, err)
		}
		if f.Sent(meta) != 1 || f.Sent(byID) != 1 {
			t.Errorf("sent %d version reads and %d account reads, want one of each", f.Sent(meta), f.Sent(byID))
		}
	})
}

func TestReadByIDRefusesWhatIsNoAccountByThatID(t *testing.T) {
	for _, c := range []struct {
		name, code, body string
		kind             forgeapi.ErrorKind
		status           int
	}{
		{
			name: "no_account", status: http.StatusNotFound, body: `{"message":"Not Found"}`,
			kind: forgeapi.KindNotFound, code: forgeapi.CodeOwnerUnresolved,
		},
		{
			name: "another_id", status: http.StatusOK, body: `{"login":"other","id":43,"type":"User"}`,
			kind: forgeapi.KindUpstream, code: forgeapi.CodeAnswerMismatch,
		},
		{
			name: "no_login", status: http.StatusOK, body: `{"id":42,"type":"User"}`,
			kind: forgeapi.KindUpstream, code: forgeapi.CodeAnswerMismatch,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			client, f := dotCom(t, token)
			f.Answer(byID, c.status, nil, c.body)
			got, err := owners.ReadByID(t.Context(), client, 42)
			e := asError(t, err)
			if e.Kind != c.kind || e.Code != c.code || e.Status != c.status || got != (forgeapi.Owner{}) {
				t.Errorf("ReadByID = (%+v; %v, %q, status %d), want no owner and (%v, %q, status %d)", got, e.Kind, e.Code, e.Status, c.kind, c.code, c.status)
			}
		})
	}
}

func TestReadByIDBelowGHES39SendsNothingOfItsOwn(t *testing.T) {
	c, f := ghes(t, "3.8.4")
	_, err := owners.ReadByID(t.Context(), c, 42)
	e := asError(t, err)
	if e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported || e.Evidence.Floor != "3.9" {
		t.Errorf("ReadByID = (%v, %q, %+v), want unsupported below floor 3.9", e.Kind, e.Code, e.Evidence)
	}
	if f.Sent(byID) != 0 {
		t.Errorf("sent %d account reads below the floor, want none", f.Sent(byID))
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
		c, f := dotCom(t, token)
		f.Owners.SetPlan("acme", "team")
		if got, err := owners.ReadPlan(t.Context(), c, "acme"); err != nil || got != (owners.Plan{Name: "team"}) {
			t.Errorf("ReadPlan = (%+v, %v), want the team plan", got, err)
		}
	})
	for _, c := range []struct{ name, body string }{
		{name: "no_plan_member"},
		{name: "a_null_plan", body: `{"login":"acme","id":9,"plan":null}`},
		{name: "a_plan_with_no_name", body: `{"login":"acme","id":9,"plan":{}}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			client, f := dotCom(t, token)
			if c.body != "" {
				f.Answer(orgRead, http.StatusOK, nil, c.body)
			}
			got, err := owners.ReadPlan(t.Context(), client, "acme")
			e := asError(t, err)
			if e.Kind != forgeapi.KindForbidden || e.Code != forgeapi.CodeScopeInsufficient || e.Status != http.StatusOK ||
				!slices.Equal(e.Needs, []string{"organization_plan"}) || got != (owners.Plan{}) {
				t.Errorf("ReadPlan = (%+v; %v, %q, status %d, needs %q), want forbidden needing organization_plan", got, e.Kind, e.Code, e.Status, e.Needs)
			}
		})
	}
	t.Run("an_org_name_with_a_separator", func(t *testing.T) {
		c, f := dotCom(t, token)
		before := len(f.Requests())
		_, err := owners.ReadPlan(t.Context(), c, "acme/../x")
		if e := asError(t, err); e.Code != forgeapi.CodeRepoRefInvalid {
			t.Errorf("ReadPlan = %q, want %q", e.Code, forgeapi.CodeRepoRefInvalid)
		}
		if n := len(f.Requests()) - before; n != 0 {
			t.Errorf("sent %d requests, want none", n)
		}
	})
}

func TestOfferedAnswersFromWhatTheClientHolds(t *testing.T) {
	t.Run("no_feature_named", func(t *testing.T) {
		c, _ := dotCom(t, token)
		if s, ev := owners.Offered(c, owners.FeatureUnknown); s != forgeapi.SupportUnknown || ev.Detail != "no feature named" {
			t.Errorf("Offered(FeatureUnknown) = (%v, %+v), want unknown, no feature named", s, ev)
		}
	})
	t.Run("github.com", func(t *testing.T) {
		c, f := dotCom(t, token)
		for _, feature := range []owners.Feature{owners.FeatureByID, owners.FeaturePlan} {
			if s, _ := owners.Offered(c, feature); s != forgeapi.SupportYes {
				t.Errorf("Offered(%d) = %v, want yes", feature, s)
			}
		}
		if n := len(f.Requests()); n != 0 {
			t.Errorf("Offered sent %d requests, want none", n)
		}
	})
	t.Run("ghes_unread_then_read", func(t *testing.T) {
		c, _ := ghes(t, "3.10.0")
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
		c, f := ghes(t, "3.10.0")
		f.SetMetaStatus(http.StatusUnauthorized)
		if e := asError(t, func() error { _, err := owners.ReadByID(t.Context(), c, 42); return err }()); e.Kind != forgeapi.KindUnauthorized {
			t.Errorf("ReadByID = %v, want the version read's refusal", e.Kind)
		}
		if s, ev := owners.Offered(c, owners.FeatureByID); s != forgeapi.SupportUnknown || !slices.Equal(ev.Needs, []string{"sign-in"}) {
			t.Errorf("Offered = (%v, %+v), want unknown needing a sign-in", s, ev)
		}
		if f.Sent(byID) != 0 {
			t.Errorf("sent %d account reads, want none", f.Sent(byID))
		}
	})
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

func TestEveryFunctionRefusesAnotherFamilyBeforeAnyRequest(t *testing.T) {
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		w.Header().Set("X-Gitlab-Meta", `{"correlation_id":"x"}`)
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"message":"404 Not Found"}`)
	}))
	t.Cleanup(srv.Close)
	opts := []forgeapi.Option{
		forgeapi.WithWireTransport(srv.Client().Transport), forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true), forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler)),
	}
	c, err := forgeapi.Open(t.Context(), static(t, forgeapi.Connection{WebBaseURL: srv.URL, Family: forgeapi.FamilyGitLab}, opts...), opts...)
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	before := sent.Load()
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
	if n := sent.Load() - before; n != 0 {
		t.Errorf("sent %d requests, want none", n)
	}
}
