package seam_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/link"
	"github.com/cplieger/forgeapi/v4/internal/seam"
	"github.com/cplieger/forgeapi/v4/internal/spec"
)

// Expected values: GitHub's REST answers and its API version pin
// (https://docs.github.com/en/rest/about-the-rest-api/api-versions), GitLab's
// fine-grained refusal (app/services/authz/tokens/authorize_granular_scopes_service.rb).

const (
	seamToken  = "seam-secret-token"
	pinVersion = "2026-03-10"
)

// The test rows, the seam's own extension entries in this binary's table.
var (
	opReadThing = "seamtest.ReadThing"
	opReadPlan  = "seamtest.ReadPlan"
	opWrite     = "seamtest.WriteThing"
	opGitLab    = "seamtest.ReadGitLabOnly"
	opPending   = "seamtest.ReadPending"
	opFloored   = "seamtest.ReadFloored"
)

func init() {
	read := func(name, pool string, points int) spec.Row {
		return spec.Row{
			Name: name, Exchange: spec.ExchangeRead, Replay: spec.ReplayRead, Credential: spec.CredentialRequired,
			Pool: pool, Estimate: 1, Points: points, Redirect: spec.RedirectFollow,
		}
	}
	versions := read("GET /versions", spec.PoolCore, 1)
	versions.Redirect = spec.RedirectNone
	thing := read("GET /things/{id}", spec.PoolCore, 1)
	thing.Query = []string{"detail"}
	plan := read("GET /plans/{org}", spec.PoolCore, 1)
	plan.Needs = []string{"organization_plan"}
	write := spec.Row{
		Name: "POST /things", Exchange: spec.ExchangeWrite, Replay: spec.ReplayNone, Credential: spec.CredentialRequired,
		Pool: spec.PoolCore, Estimate: 1, Points: 5, Redirect: spec.RedirectNone,
	}
	entry := func(method string, p spec.Product, rows ...spec.Row) spec.Entry {
		_, op, _ := strings.Cut(method, ".")
		return spec.Entry{
			Method: method, Package: "internal/seam", Product: p, Support: spec.Supported,
			Variants: []spec.Variant{{Name: op, Row: rows[0].Name}}, Rows: rows, Requests: spec.Requests{Min: 1, Max: 2},
		}
	}
	floored := read("GET /floored/{id}", spec.PoolCore, 1)
	floored.Floor = "3.9"
	pending := entry(opPending, spec.GitHub, thing, versions)
	pending.Support = spec.Pending
	spec.Table = append(spec.Table,
		entry(opReadThing, spec.GitHub, thing, versions),
		entry(opReadThing, spec.GitLab, read("GET /things/{id}", spec.PoolGitLabAPI, 0)),
		entry(opReadPlan, spec.GitHub, plan, versions),
		entry(opWrite, spec.GitHub, write, versions),
		entry(opGitLab, spec.GitLab, read("GET /things/{id}", spec.PoolGitLabAPI, 0)),
		pending,
		entry(opFloored, spec.GitHub, floored, versions),
	)
}

type reply struct {
	header http.Header
	body   string
	status int
}

type arrival struct {
	route, pin, auth string
}

// fake answers each "METHOD /path" from routes, 404 elsewhere, each answer
// carrying witness, and records each request.
type fake struct {
	srv     *httptest.Server
	witness http.Header
	routes  map[string]reply
	got     []arrival
	mu      sync.Mutex
}

func newFake(t *testing.T, witness http.Header, routes map[string]reply) *fake {
	t.Helper()
	f := &fake{witness: witness, routes: routes}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route := r.Method + " " + r.URL.EscapedPath()
		if r.URL.RawQuery != "" {
			route += "?" + r.URL.RawQuery
		}
		f.mu.Lock()
		f.got = append(f.got, arrival{route: route, pin: r.Header.Get("X-GitHub-Api-Version"), auth: r.Header.Get("Authorization")})
		a, ok := f.routes[route]
		f.mu.Unlock()
		if !ok {
			a = reply{status: http.StatusNotFound, body: `{"message":"Not Found"}`}
		}
		maps.Copy(w.Header(), f.witness)
		w.Header().Set("Content-Type", "application/json")
		maps.Copy(w.Header(), a.header)
		if a.status != 0 {
			w.WriteHeader(a.status)
		}
		_, _ = io.WriteString(w, a.body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fake) arrivals() []arrival {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.got)
}

type credential struct{}

func (credential) Token(context.Context) (string, error) { return seamToken, nil }
func (credential) Kind() forgeapi.CredKind               { return forgeapi.CredKindStatic }
func (credential) State() forgeapi.CredState             { return forgeapi.CredValid }

var (
	githubWitness = http.Header{"X-Github-Request-Id": {"ID"}}
	gitlabWitness = http.Header{"X-Gitlab-Meta": {`{"correlation_id":"x"}`}}
)

// open is a pinned client on f with no retry, and the requests Open sent.
func open(t *testing.T, f *fake, family forgeapi.Family) (*seam.Conn, int) {
	t.Helper()
	client, err := forgeapi.Open(t.Context(), forgeapi.Connection{WebBaseURL: f.srv.URL, Family: family, Credential: credential{}},
		forgeapi.WithWireTransport(f.srv.Client().Transport), forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true), forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(client.Close)
	return seam.Of(client), len(f.arrivals())
}

func githubFake(t *testing.T, routes map[string]reply) *fake {
	t.Helper()
	routes["GET /api/v3/versions"] = reply{body: `["2022-11-28","` + pinVersion + `"]`}
	return newFake(t, githubWitness, routes)
}

// openDotCom is a client on github.com, every request answered by f.
func openDotCom(t *testing.T, f *fake) *seam.Conn {
	t.Helper()
	client, err := forgeapi.Open(t.Context(), forgeapi.Connection{WebBaseURL: "https://github.com", Credential: credential{}},
		forgeapi.WithWireTransport(rerouted{f}), forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(client.Close)
	return seam.Of(client)
}

// rerouted sends every request to f's server.
type rerouted struct{ f *fake }

func (r rerouted) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.URL.Scheme, out.URL.Host, out.Host = "http", strings.TrimPrefix(r.f.srv.URL, "http://"), ""
	return r.f.srv.Client().Transport.RoundTrip(out)
}

func asError(t *testing.T, err error) *forgeapi.Error {
	t.Helper()
	var e *forgeapi.Error
	if !errors.As(err, &e) {
		t.Fatalf("error = %v, want a *forgeapi.Error", err)
	}
	return e
}

type thing struct {
	Name    string `json:"name"`
	Message string `json:"message"`
}

func TestReadSendsTheRowsRouteThroughTheClient(t *testing.T) {
	f := githubFake(t, map[string]reply{"GET /api/v3/things/42?detail=1": {body: `{"name":"x"}`}})
	conn, before := open(t, f, forgeapi.FamilyGitHub)
	var got thing
	a, err := conn.Read(t.Context(), seam.Lookup(opReadThing), seam.Call{Segments: []string{"42"}, Query: url.Values{"detail": {"1"}}}, &got)
	if err != nil || a.Status != http.StatusOK || got.Name != "x" {
		t.Fatalf("Read = (%d, %v), decoded %+v, want 200 and the thing", a.Status, err, got)
	}
	sent := f.arrivals()[before:]
	routes := []string{}
	for _, s := range sent {
		routes = append(routes, s.route)
	}
	if want := []string{"GET /api/v3/versions", "GET /api/v3/things/42?detail=1"}; !slices.Equal(routes, want) {
		t.Fatalf("sent %q, want %q", routes, want)
	}
	if last := sent[len(sent)-1]; last.pin != pinVersion || last.auth == "" {
		t.Errorf("the row's request carried pin %q and authorization %q, want the pin and the credential", last.pin, last.auth)
	}
}

func TestReadRefusesACallItsRowDoesNotAdmit(t *testing.T) {
	f := githubFake(t, map[string]reply{})
	conn, before := open(t, f, forgeapi.FamilyGitHub)
	for _, c := range []struct {
		name, op, code string
		call           seam.Call
	}{
		{name: "no_segment", op: opReadThing, code: forgeapi.CodeRequestInvalid},
		{name: "one_segment_too_many", op: opReadThing, code: forgeapi.CodeRequestInvalid, call: seam.Call{Segments: []string{"1", "2"}}},
		{name: "a_query_key_the_row_lacks", op: opReadThing, code: forgeapi.CodeRequestInvalid, call: seam.Call{Segments: []string{"1"}, Query: url.Values{"other": {"x"}}}},
		{name: "a_write_row", op: opWrite, code: forgeapi.CodeRequestInvalid},
		{name: "a_segment_with_a_separator", op: opReadThing, code: forgeapi.CodeRepoRefInvalid, call: seam.Call{Segments: []string{"a/b"}}},
		{name: "a_dot_dot_segment", op: opReadThing, code: forgeapi.CodeRepoRefInvalid, call: seam.Call{Segments: []string{".."}}},
		{name: "an_empty_segment", op: opReadThing, code: forgeapi.CodeRepoRefInvalid, call: seam.Call{Segments: []string{""}}},
		{name: "an_encoded_separator", op: opReadThing, code: forgeapi.CodeRepoRefInvalid, call: seam.Call{Segments: []string{"a%2Fb"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := conn.Read(t.Context(), seam.Lookup(c.op), c.call, nil)
			if e := asError(t, err); e.Code != c.code || e.Status != 0 {
				t.Errorf("Read = (%q, status %d), want %q with nothing sent", e.Code, e.Status, c.code)
			}
		})
	}
	if sent := f.arrivals()[before:]; len(sent) != 0 {
		t.Errorf("sent %v, want nothing", sent)
	}
}

func TestReadOfAnOperationTheProductLacksIsUnsupported(t *testing.T) {
	f := githubFake(t, map[string]reply{"GET /api/v3/things/1": {body: `{}`}})
	conn, before := open(t, f, forgeapi.FamilyGitHub)
	for _, c := range []struct{ name, op, short string }{
		{name: "no_entry_for_the_product", op: opGitLab, short: "ReadGitLabOnly"},
		{name: "a_pending_entry", op: opPending, short: "ReadPending"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := conn.Read(t.Context(), seam.Lookup(c.op), seam.Call{Segments: []string{"1"}}, nil)
			if e := asError(t, err); e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported || e.Retryable || e.Op != c.short {
				t.Errorf("Read = (%v, %q, retryable %v, op %q), want unsupported on %s", e.Kind, e.Code, e.Retryable, e.Op, c.short)
			}
		})
	}
	if sent := f.arrivals()[before:]; len(sent) != 0 {
		t.Errorf("sent %v, want nothing", sent)
	}
}

func TestAStatusTheCallDoesNotListIsTheBasesRefusal(t *testing.T) {
	f := githubFake(t, map[string]reply{})
	conn, _ := open(t, f, forgeapi.FamilyGitHub)
	_, err := conn.Read(t.Context(), seam.Lookup(opReadThing), seam.Call{Segments: []string{"7"}}, nil)
	if e := asError(t, err); e.Kind != forgeapi.KindNotFound || e.Status != http.StatusNotFound || e.Op != "ReadThing" {
		t.Errorf("Read = (%v, status %d, op %q), want the base's 404 mapping on ReadThing", e.Kind, e.Status, e.Op)
	}
}

func TestRefuseCarriesTheRowsNeeds(t *testing.T) {
	f := githubFake(t, map[string]reply{
		"GET /api/v3/things/7":  {status: http.StatusNotFound, body: `{"message":"no thing for ` + seamToken + `"}`},
		"GET /api/v3/plans/org": {body: `{"name":"org"}`},
	})
	conn, _ := open(t, f, forgeapi.FamilyGitHub)
	t.Run("a_row_declaring_none", func(t *testing.T) {
		var got thing
		a, err := conn.Read(t.Context(), seam.Lookup(opReadThing), seam.Call{Segments: []string{"7"}, Answers: []int{http.StatusNotFound}}, &got)
		if err != nil || a.Status != http.StatusNotFound {
			t.Fatalf("Read = (%d, %v), want the listed 404 as the answer", a.Status, err)
		}
		e := a.Refuse(forgeapi.CodeOwnerUnresolved, a.Quote(got.Message))
		if e.Code != forgeapi.CodeOwnerUnresolved || e.Kind != forgeapi.KindNotFound || e.Status != http.StatusNotFound ||
			e.Op != "ReadThing" || e.Retryable || e.DiagID == "" || e.Needs != nil {
			t.Errorf("Refuse = %+v, want the code at its kind on the 404, with no Needs", e)
		}
		if strings.Contains(e.Message, seamToken) || !strings.Contains(e.Message, "no thing for") {
			t.Errorf("Refuse Message = %q, want the forge's text with the credential redacted", e.Message)
		}
	})
	t.Run("a_row_declaring_a_need", func(t *testing.T) {
		a, err := conn.Read(t.Context(), seam.Lookup(opReadPlan), seam.Call{Segments: []string{"org"}}, &thing{})
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		e := a.Refuse(forgeapi.CodeScopeInsufficient, seam.Say("the organisation answered no plan"))
		if e.Kind != forgeapi.KindForbidden || e.Status != http.StatusOK || !slices.Equal(e.Needs, []string{"organization_plan"}) ||
			e.Message != "the organisation answered no plan" {
			t.Errorf("Refuse = (%v, status %d, needs %q, %q), want forbidden on the 200 with the row's need", e.Kind, e.Status, e.Needs, e.Message)
		}
	})
}

func TestAPinnedRefusalOnASeamRowIsTheRetiredVersion(t *testing.T) {
	refused := `{"message":"Bad Request"}`
	f := githubFake(t, map[string]reply{
		"GET /api/v3/things/1": {status: http.StatusBadRequest, body: refused},
		"GET /api/v3/things/2": {status: http.StatusBadRequest, body: refused, header: http.Header{"X-Github-Api-Version-Selected": {pinVersion}}},
	})
	conn, _ := open(t, f, forgeapi.FamilyGitHub)
	answers := []int{http.StatusBadRequest}
	_, err := conn.Read(t.Context(), seam.Lookup(opReadThing), seam.Call{Segments: []string{"1"}, Answers: answers}, nil)
	if e := asError(t, err); e.Code != forgeapi.CodeAPIVersionRetired || e.Kind != forgeapi.KindUpstream {
		t.Errorf("Read without the echo = (%v, %q), want the retired version before the row's own 400", e.Kind, e.Code)
	}
	a, err := conn.Read(t.Context(), seam.Lookup(opReadThing), seam.Call{Segments: []string{"2"}, Answers: answers}, nil)
	if err != nil || a.Status != http.StatusBadRequest {
		t.Errorf("Read echoing the pin = (%d, %v), want the row's 400 as its answer", a.Status, err)
	}
}

func TestGitLabFineGrainedDenialOnEveryArm(t *testing.T) {
	t.Run("a_seam_row_listing_403", func(t *testing.T) {
		denial := "Access denied: This operation requires a fine-grained personal access token with the following project permissions: [Project: Read]."
		f := newFake(t, gitlabWitness, map[string]reply{
			"GET /api/v4/things/1": {status: http.StatusForbidden, body: `{"error":"insufficient_granular_scope","error_description":"` + denial + `"}`},
		})
		conn, _ := open(t, f, forgeapi.FamilyGitLab)
		_, err := conn.Read(t.Context(), seam.Lookup(opReadThing), seam.Call{Segments: []string{"1"}, Answers: []int{http.StatusForbidden}}, nil)
		e := asError(t, err)
		if e.Kind != forgeapi.KindForbidden || e.Code != forgeapi.CodeScopeInsufficient || e.Status != http.StatusForbidden ||
			!slices.Equal(e.Needs, []string{"Project: Read"}) {
			t.Errorf("Read = (%v, %q, status %d, needs %q), want the fine-grained denial before the row's 403", e.Kind, e.Code, e.Status, e.Needs)
		}
	})
}

func TestLookupPanicsOnANameNoExtensionEntryHolds(t *testing.T) {
	for _, name := range []string{"seamtest.Missing", "Client.Whoami"} {
		t.Run(strings.ReplaceAll(name, ".", "_"), func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Errorf("Lookup(%q) answered, want a panic", name)
				}
			}()
			seam.Lookup(name)
		})
	}
}

func TestTheRootSetsTheLinkAtInit(t *testing.T) {
	if link.ConnOf == nil || link.ErrorOf == nil {
		t.Errorf("link.ConnOf set %v, link.ErrorOf set %v, want both set once the root is imported", link.ConnOf != nil, link.ErrorOf != nil)
	}
}

func (f *fake) sent(route string) int {
	n := 0
	for _, a := range f.arrivals() {
		if a.route == route {
			n++
		}
	}
	return n
}

// The floor cases: GHES serves the floored row from 3.9 (GHES REST
// reference), github.com holds no floor.
func TestAFlooredRowAnswersFromTheInstancesVersion(t *testing.T) {
	const meta, route = "GET /api/v3/meta", "GET /api/v3/floored/1"
	ghes := func(t *testing.T, version reply) (*fake, *seam.Conn) {
		t.Helper()
		f := githubFake(t, map[string]reply{meta: version, route: {body: `{"name":"x"}`}})
		conn, _ := open(t, f, forgeapi.FamilyGitHub)
		return f, conn
	}
	call := seam.Call{Segments: []string{"1"}}
	t.Run("unread", func(t *testing.T) {
		f, conn := ghes(t, reply{body: `{"installed_version":"3.10.0"}`})
		s, ev := conn.Support(seam.Lookup(opFloored))
		if s != forgeapi.SupportUnknown || ev.Source != forgeapi.EvidenceMetadata || ev.Needs != nil {
			t.Errorf("Support = (%v, %+v), want unknown from the unread version with no Needs", s, ev)
		}
		err := conn.Require(t.Context(), seam.Lookup(opFloored))
		if e := asError(t, err); e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported {
			t.Errorf("Require = (%v, %q), want unsupported", e.Kind, e.Code)
		}
		if f.sent(meta) != 0 {
			t.Errorf("Support and Require sent %d version reads, want none", f.sent(meta))
		}
	})
	t.Run("at_or_above_the_floor", func(t *testing.T) {
		f, conn := ghes(t, reply{body: `{"installed_version":"3.10.0"}`})
		var got thing
		if _, err := conn.Read(t.Context(), seam.Lookup(opFloored), call, &got); err != nil || got.Name != "x" {
			t.Fatalf("Read = %v, decoded %+v, want the row's answer", err, got)
		}
		if f.sent(meta) != 1 || f.sent(route) != 1 {
			t.Errorf("sent %d version reads and %d row requests, want one of each", f.sent(meta), f.sent(route))
		}
		if s, ev := conn.Support(seam.Lookup(opFloored)); s != forgeapi.SupportYes || ev.Source != forgeapi.EvidenceVersion {
			t.Errorf("Support = (%v, %+v), want yes from the version", s, ev)
		}
		if err := conn.Require(t.Context(), seam.Lookup(opFloored)); err != nil {
			t.Errorf("Require = %v, want nil", err)
		}
	})
	t.Run("below_the_floor", func(t *testing.T) {
		f, conn := ghes(t, reply{body: `{"installed_version":"3.8.4"}`})
		for _, err := range []error{
			func() error { _, err := conn.Read(t.Context(), seam.Lookup(opFloored), call, nil); return err }(),
			conn.Require(t.Context(), seam.Lookup(opFloored)),
		} {
			if e := asError(t, err); e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported ||
				e.Evidence.Floor != "3.9" || e.Evidence.Source != forgeapi.EvidenceVersion {
				t.Errorf("refusal = (%v, %q, %+v), want unsupported below floor 3.9", e.Kind, e.Code, e.Evidence)
			}
		}
		if s, ev := conn.Support(seam.Lookup(opFloored)); s != forgeapi.SupportNo || ev.Floor != "3.9" {
			t.Errorf("Support = (%v, %+v), want no with floor 3.9", s, ev)
		}
		if f.sent(route) != 0 {
			t.Errorf("sent %d row requests below the floor, want none", f.sent(route))
		}
	})
	t.Run("a_refused_version_read", func(t *testing.T) {
		f, conn := ghes(t, reply{status: http.StatusUnauthorized, body: `{"message":"Bad credentials"}`})
		_, err := conn.Read(t.Context(), seam.Lookup(opFloored), call, nil)
		if e := asError(t, err); e.Kind != forgeapi.KindUnauthorized {
			t.Errorf("Read = %v, want the 401's mapping", e.Kind)
		}
		s, ev := conn.Support(seam.Lookup(opFloored))
		if s != forgeapi.SupportUnknown || ev.Source != forgeapi.EvidenceMetadata || !slices.Equal(ev.Needs, []string{forgeapi.NeedSignIn}) {
			t.Errorf("Support = (%v, %+v), want unknown naming the sign-in the read needs", s, ev)
		}
		err = conn.Require(t.Context(), seam.Lookup(opFloored))
		if e := asError(t, err); e.Kind != forgeapi.KindUnauthorized || !slices.Equal(e.Evidence.Needs, []string{forgeapi.NeedSignIn}) {
			t.Errorf("Require = (%v, %+v), want the held refusal", e.Kind, e.Evidence)
		}
		if f.sent(meta) != 1 || f.sent(route) != 0 {
			t.Errorf("sent %d version reads and %d row requests, want one read and no row request", f.sent(meta), f.sent(route))
		}
	})
	t.Run("github_com_holds_no_floor", func(t *testing.T) {
		f := newFake(t, githubWitness, map[string]reply{
			"GET /versions": {body: `["` + pinVersion + `"]`}, "GET /floored/1": {body: `{"name":"x"}`},
		})
		conn := openDotCom(t, f)
		if s, _ := conn.Support(seam.Lookup(opFloored)); s != forgeapi.SupportYes {
			t.Errorf("Support = %v, want yes with no version read", s)
		}
		if _, err := conn.Read(t.Context(), seam.Lookup(opFloored), call, nil); err != nil {
			t.Fatalf("Read = %v, want the row's answer", err)
		}
		if f.sent("GET /meta") != 0 || f.sent("GET /floored/1") != 1 {
			t.Errorf("sent %v, want the row's request and no version read", f.arrivals())
		}
	})
}
