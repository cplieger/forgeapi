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

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/seam"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/go/masked"
)

// Expected values: GitHub's REST answers and its API version pin
// (https://docs.github.com/en/rest/about-the-rest-api/api-versions), GitLab's
// fine-grained refusal (app/services/authz/tokens/authorize_granular_scopes_service.rb).

const (
	seamToken  = "seam-secret-token"
	pinVersion = "2026-03-10"
)

// pkgSeam is the package the test rows name.
const pkgSeam = "internal/seam"

// The test rows, the seam's own extension entries in this binary's table.
var (
	opReadThing   = "seamtest.ReadThing"
	opReadPlan    = "seamtest.ReadPlan"
	opWrite       = "seamtest.WriteThing"
	opGitLab      = "seamtest.ReadGitLabOnly"
	opUnsupported = "seamtest.ReadUnsupported"
	opFloored     = "seamtest.ReadFloored"
	opSet         = "seamtest.SetThing"
	opList        = "seamtest.ListThings"
	opScoped      = "seamtest.ScopedThing"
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
			Method: method, Package: pkgSeam, Product: p, Support: spec.Supported,
			Variants: []spec.Variant{{Name: op, Row: rows[0].Name}}, Rows: rows, Requests: spec.Requests{Min: 1, Max: 2},
		}
	}
	patch := write
	patch.Name = "PATCH /things/{id}"
	list := read("GET /lists/{id}/things", spec.PoolCore, 1)
	list.Query = []string{"page", "per_page"}
	floored := read("GET /floored/{id}", spec.PoolCore, 1)
	floored.Floor = "3.9"
	scoped := entry(opScoped, spec.GitHub, thing, plan, versions)
	scoped.Variants = []spec.Variant{
		{Name: opScoped + ":thing", Selects: "a thing", Row: thing.Name},
		{Name: opScoped + ":plan", Selects: "a plan", Row: plan.Name},
	}
	unsupported := entry(opUnsupported, spec.GitHub, thing, versions)
	unsupported.Support = spec.Unsupported
	spec.Table = append(spec.Table,
		entry(opReadThing, spec.GitHub, thing, versions),
		entry(opReadThing, spec.GitLab, read("GET /things/{id}", spec.PoolGitLabAPI, 0)),
		entry(opReadPlan, spec.GitHub, plan, versions),
		entry(opWrite, spec.GitHub, write, versions),
		entry(opGitLab, spec.GitLab, read("GET /things/{id}", spec.PoolGitLabAPI, 0)),
		unsupported,
		entry(opFloored, spec.GitHub, floored, versions),
		entry(opSet, spec.GitHub, patch, write, versions),
		entry(opList, spec.GitHub, list, versions),
		scoped,
	)
}

type reply struct {
	header http.Header
	body   string
	status int
	// lost closes the connection with no answer once the request is read.
	lost bool
}

type arrival struct {
	route, pin, auth, body, contentType string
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
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.got = append(f.got, arrival{
			route: route, pin: r.Header.Get("X-GitHub-Api-Version"), auth: r.Header.Get("Authorization"),
			body: string(body), contentType: r.Header.Get("Content-Type"),
		})
		a, ok := f.routes[route]
		f.mu.Unlock()
		if a.lost {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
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

// static is conn with a static source of seamToken built for it under opts as
// its credential.
func static(t *testing.T, conn forgeapi.Connection, opts ...forgeapi.Option) forgeapi.Connection {
	t.Helper()
	src, err := forgeapi.NewStaticSource(conn, masked.NewSecret(seamToken), opts...)
	if err != nil {
		t.Fatalf("Setup: NewStaticSource: %v", err)
	}
	conn.Credential = src
	return conn
}

var (
	githubWitness = http.Header{"X-Github-Request-Id": {"ID"}}
	gitlabWitness = http.Header{"X-Gitlab-Meta": {`{"correlation_id":"x"}`}}
)

// open is a pinned client on f with no retry, and the requests Open sent.
func open(t *testing.T, f *fake, family forgeapi.Family) (*seam.Conn, int) {
	t.Helper()
	return openRetrying(t, f, family, 0)
}

// openRetrying is open with retries retries of a read.
func openRetrying(t *testing.T, f *fake, family forgeapi.Family, retries int) (*seam.Conn, int) {
	t.Helper()
	opts := []forgeapi.Option{
		forgeapi.WithWireTransport(f.srv.Client().Transport), forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true), forgeapi.WithRetries(retries), forgeapi.WithLogger(slog.New(slog.DiscardHandler)),
	}
	client, err := forgeapi.Open(t.Context(), static(t, forgeapi.Connection{WebBaseURL: f.srv.URL, Family: family}, opts...), opts...)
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
	opts := []forgeapi.Option{
		seam.FakeInstance(), forgeapi.WithWireTransport(rerouted{f}), forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler)),
	}
	client, err := forgeapi.Open(t.Context(), static(t, forgeapi.Connection{WebBaseURL: "https://github.com"}, opts...), opts...)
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

type thing struct {
	Name    string `json:"name"`
	Message string `json:"message"`
}

func TestReadSendsTheRowsRouteThroughTheClient(t *testing.T) {
	f := githubFake(t, map[string]reply{"GET /api/v3/things/42?detail=1": {body: `{"name":"x"}`}})
	conn, before := open(t, f, forgeapi.FamilyGitHub)
	var got thing
	a, err := conn.Read(t.Context(), seam.Lookup(pkgSeam, opReadThing), &seam.Call{Segments: []string{"42"}, Query: url.Values{"detail": {"1"}}}, &got)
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
			_, err := conn.Read(t.Context(), seam.Lookup(pkgSeam, c.op), &c.call, nil)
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
		{name: "no_entry_for_the_product", op: opGitLab, short: opGitLab},
		{name: "an_unsupported_entry", op: opUnsupported, short: opUnsupported},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := conn.Read(t.Context(), seam.Lookup(pkgSeam, c.op), &seam.Call{Segments: []string{"1"}}, nil)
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
	_, err := conn.Read(t.Context(), seam.Lookup(pkgSeam, opReadThing), &seam.Call{Segments: []string{"7"}}, nil)
	if e := asError(t, err); e.Kind != forgeapi.KindNotFound || e.Status != http.StatusNotFound || e.Op != opReadThing {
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
		a, err := conn.Read(t.Context(), seam.Lookup(pkgSeam, opReadThing), &seam.Call{Segments: []string{"7"}, Answers: []int{http.StatusNotFound}}, &got)
		if err != nil || a.Status != http.StatusNotFound {
			t.Fatalf("Read = (%d, %v), want the listed 404 as the answer", a.Status, err)
		}
		e := a.Refuse(forgeapi.CodeOwnerUnresolved, seam.Say("no thing"))
		if e.Code != forgeapi.CodeOwnerUnresolved || e.Kind != forgeapi.KindNotFound || e.Status != http.StatusNotFound ||
			e.Op != opReadThing || e.Retryable || e.DiagID == "" || e.Needs != nil {
			t.Errorf("Refuse = %+v, want the code at its kind on the 404, with no Needs", e)
		}
		if e := a.Refuse(forgeapi.CodeOutcomeUnknown, seam.Say("unread")); e.Kind != forgeapi.KindTransient || e.Retryable {
			t.Errorf("Refuse(outcome_unknown) = (%v, retryable %v), want transient and never retryable: the write is reconciled by reading", e.Kind, e.Retryable)
		}
		e = a.RefuseQuoting(forgeapi.CodeOwnerUnresolved, seam.Say("the forge said"), "no thing for "+seamToken)
		if !strings.HasPrefix(e.Message, "the forge said: ") || !strings.Contains(e.Message, "no thing for") || strings.Contains(e.Message, seamToken) {
			t.Errorf("RefuseQuoting = %q, want the words, then the forge's text quoted with the credential redacted", e.Message)
		}
	})
	t.Run("a_row_declaring_a_need", func(t *testing.T) {
		a, err := conn.Read(t.Context(), seam.Lookup(pkgSeam, opReadPlan), &seam.Call{Segments: []string{"org"}}, &thing{})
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
	_, err := conn.Read(t.Context(), seam.Lookup(pkgSeam, opReadThing), &seam.Call{Segments: []string{"1"}, Answers: answers}, nil)
	if e := asError(t, err); e.Code != forgeapi.CodeAPIVersionRetired || e.Kind != forgeapi.KindUpstream {
		t.Errorf("Read without the echo = (%v, %q), want the retired version before the row's own 400", e.Kind, e.Code)
	}
	a, err := conn.Read(t.Context(), seam.Lookup(pkgSeam, opReadThing), &seam.Call{Segments: []string{"2"}, Answers: answers}, nil)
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
		_, err := conn.Read(t.Context(), seam.Lookup(pkgSeam, opReadThing), &seam.Call{Segments: []string{"1"}, Answers: []int{http.StatusForbidden}}, nil)
		e := asError(t, err)
		if e.Kind != forgeapi.KindForbidden || e.Code != forgeapi.CodeScopeInsufficient || e.Status != http.StatusForbidden ||
			!slices.Equal(e.Needs, []string{"Project: Read"}) {
			t.Errorf("Read = (%v, %q, status %d, needs %q), want the fine-grained denial before the row's 403", e.Kind, e.Code, e.Status, e.Needs)
		}
	})
}

func TestLookupPanicsOnANameNoExtensionEntryHolds(t *testing.T) {
	for _, c := range []struct{ name, pkg, op string }{
		{"no_such_name", pkgSeam, "seamtest.Missing"},
		{"a_root_method", pkgSeam, "Client.Whoami"},
		{"the_root_package", "", "Client.Whoami"},
		{"another_package_of_the_name", "github/actions", opReadThing},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Errorf("Lookup(%q, %q) answered, want a panic", c.pkg, c.op)
				}
			}()
			seam.Lookup(c.pkg, c.op)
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
	call := &seam.Call{Segments: []string{"1"}}
	t.Run("unread", func(t *testing.T) {
		f, conn := ghes(t, reply{body: `{"installed_version":"3.10.0"}`})
		s, ev := conn.Support(seam.Lookup(pkgSeam, opFloored))
		if s != forgeapi.SupportUnknown || ev.Source != forgeapi.EvidenceMetadata || ev.Needs != nil {
			t.Errorf("Support = (%v, %+v), want unknown from the unread version with no Needs", s, ev)
		}
		err := conn.Require(t.Context(), seam.Lookup(pkgSeam, opFloored))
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
		if _, err := conn.Read(t.Context(), seam.Lookup(pkgSeam, opFloored), call, &got); err != nil || got.Name != "x" {
			t.Fatalf("Read = %v, decoded %+v, want the row's answer", err, got)
		}
		if f.sent(meta) != 1 || f.sent(route) != 1 {
			t.Errorf("sent %d version reads and %d row requests, want one of each", f.sent(meta), f.sent(route))
		}
		if s, ev := conn.Support(seam.Lookup(pkgSeam, opFloored)); s != forgeapi.SupportYes || ev.Source != forgeapi.EvidenceVersion {
			t.Errorf("Support = (%v, %+v), want yes from the version", s, ev)
		}
		if err := conn.Require(t.Context(), seam.Lookup(pkgSeam, opFloored)); err != nil {
			t.Errorf("Require = %v, want nil", err)
		}
	})
	t.Run("below_the_floor", func(t *testing.T) {
		f, conn := ghes(t, reply{body: `{"installed_version":"3.8.4"}`})
		for _, err := range []error{
			func() error { _, err := conn.Read(t.Context(), seam.Lookup(pkgSeam, opFloored), call, nil); return err }(),
			conn.Require(t.Context(), seam.Lookup(pkgSeam, opFloored)),
		} {
			if e := asError(t, err); e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported ||
				e.Evidence.Floor != "3.9" || e.Evidence.Source != forgeapi.EvidenceVersion {
				t.Errorf("refusal = (%v, %q, %+v), want unsupported below floor 3.9", e.Kind, e.Code, e.Evidence)
			}
		}
		if s, ev := conn.Support(seam.Lookup(pkgSeam, opFloored)); s != forgeapi.SupportNo || ev.Floor != "3.9" {
			t.Errorf("Support = (%v, %+v), want no with floor 3.9", s, ev)
		}
		if f.sent(route) != 0 {
			t.Errorf("sent %d row requests below the floor, want none", f.sent(route))
		}
	})
	t.Run("a_refused_version_read", func(t *testing.T) {
		f, conn := ghes(t, reply{status: http.StatusUnauthorized, body: `{"message":"Bad credentials"}`})
		_, err := conn.Read(t.Context(), seam.Lookup(pkgSeam, opFloored), call, nil)
		if e := asError(t, err); e.Kind != forgeapi.KindUnauthorized {
			t.Errorf("Read = %v, want the 401's mapping", e.Kind)
		}
		s, ev := conn.Support(seam.Lookup(pkgSeam, opFloored))
		if s != forgeapi.SupportUnknown || ev.Source != forgeapi.EvidenceMetadata || !slices.Equal(ev.Needs, []string{forgeapi.NeedSignIn}) {
			t.Errorf("Support = (%v, %+v), want unknown naming the sign-in the read needs", s, ev)
		}
		err = conn.Require(t.Context(), seam.Lookup(pkgSeam, opFloored))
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
		if s, _ := conn.Support(seam.Lookup(pkgSeam, opFloored)); s != forgeapi.SupportYes {
			t.Errorf("Support = %v, want yes with no version read", s)
		}
		if _, err := conn.Read(t.Context(), seam.Lookup(pkgSeam, opFloored), call, nil); err != nil {
			t.Fatalf("Read = %v, want the row's answer", err)
		}
		if f.sent("GET /meta") != 0 || f.sent("GET /floored/1") != 1 {
			t.Errorf("sent %v, want the row's request and no version read", f.arrivals())
		}
	})
}

func TestWriteSendsItsBodyOnTheWriteRow(t *testing.T) {
	f := githubFake(t, map[string]reply{"POST /api/v3/things": {status: http.StatusCreated, body: `{"name":"x"}`}})
	conn, before := open(t, f, forgeapi.FamilyGitHub)
	var got thing
	a, err := conn.Write(t.Context(), seam.Lookup(pkgSeam, opWrite), &seam.Call{Body: map[string]string{"name": "x"}}, &got)
	if err != nil || a.Status != http.StatusCreated || got.Name != "x" {
		t.Fatalf("Write = (%d, %v), decoded %+v, want 201 and the thing", a.Status, err, got)
	}
	sent := f.arrivals()[before:]
	last := sent[len(sent)-1]
	if last.route != "POST /api/v3/things" || last.body != `{"name":"x"}` || last.contentType != "application/json" || last.pin != pinVersion || last.auth == "" {
		t.Errorf("sent %+v, want the JSON body on the write row with the pin and the credential", last)
	}
}

func TestWriteRefusesARowThatIsNotAWrite(t *testing.T) {
	f := githubFake(t, map[string]reply{})
	conn, before := open(t, f, forgeapi.FamilyGitHub)
	_, err := conn.Write(t.Context(), seam.Lookup(pkgSeam, opReadThing), &seam.Call{Segments: []string{"1"}}, nil)
	if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid || e.Status != 0 {
		t.Errorf("Write = (%q, status %d), want %q with nothing sent", e.Code, e.Status, forgeapi.CodeRequestInvalid)
	}
	if sent := f.arrivals()[before:]; len(sent) != 0 {
		t.Errorf("sent %v, want nothing", sent)
	}
}

func TestAWriteWhoseAnswerIsLostIsSentOnceWithItsOutcomeUnknown(t *testing.T) {
	f := githubFake(t, map[string]reply{"POST /api/v3/things": {lost: true}})
	conn, _ := openRetrying(t, f, forgeapi.FamilyGitHub, 3)
	_, err := conn.Write(t.Context(), seam.Lookup(pkgSeam, opWrite), &seam.Call{Body: map[string]string{"name": "x"}}, nil)
	if e := asError(t, err); e.Code != forgeapi.CodeOutcomeUnknown || e.Retryable {
		t.Errorf("Write = (%q, retryable %v), want %q, not retryable", e.Code, e.Retryable, forgeapi.CodeOutcomeUnknown)
	}
	if n := f.sent("POST /api/v3/things"); n != 1 {
		t.Errorf("the write was sent %d times, want once", n)
	}
}

func TestACallsRowNamesTheEntrysRowItSends(t *testing.T) {
	f := githubFake(t, map[string]reply{
		"PATCH /api/v3/things/1": {status: http.StatusNotFound, body: `{"message":"Not Found"}`},
		"POST /api/v3/things":    {status: http.StatusCreated, body: `{"name":"x"}`},
	})
	conn, before := open(t, f, forgeapi.FamilyGitHub)
	a, err := conn.Write(t.Context(), seam.Lookup(pkgSeam, opSet), &seam.Call{Segments: []string{"1"}, Answers: []int{http.StatusNotFound}}, nil)
	if err != nil || a.Status != http.StatusNotFound {
		t.Fatalf("Write on the first row = (%d, %v), want the listed 404", a.Status, err)
	}
	if a, err = conn.Write(t.Context(), seam.Lookup(pkgSeam, opSet), &seam.Call{Row: "POST /things"}, nil); err != nil || a.Status != http.StatusCreated {
		t.Fatalf("Write on the named row = (%d, %v), want 201", a.Status, err)
	}
	_, err = conn.Write(t.Context(), seam.Lookup(pkgSeam, opSet), &seam.Call{Row: "DELETE /things/{id}", Segments: []string{"1"}}, nil)
	if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid || e.Status != 0 {
		t.Errorf("Write on a row the entry lacks = (%q, status %d), want %q with nothing sent", e.Code, e.Status, forgeapi.CodeRequestInvalid)
	}
	routes := []string{}
	for _, s := range f.arrivals()[before:] {
		routes = append(routes, s.route)
	}
	if want := []string{"GET /api/v3/versions", "PATCH /api/v3/things/1", "POST /api/v3/things"}; !slices.Equal(routes, want) {
		t.Errorf("sent %q, want %q", routes, want)
	}
}

func TestACallsVariantNamesTheRowItStartsOn(t *testing.T) {
	f := githubFake(t, map[string]reply{
		"GET /api/v3/things/1":   {status: http.StatusOK, body: `{"name":"x"}`},
		"GET /api/v3/plans/acme": {status: http.StatusOK, body: `{"name":"x"}`},
	})
	conn, before := open(t, f, forgeapi.FamilyGitHub)
	for _, c := range []struct{ variant, segment string }{{"", "1"}, {"plan", "acme"}} {
		if _, err := conn.Read(t.Context(), seam.Lookup(pkgSeam, opScoped), &seam.Call{Variant: c.variant, Segments: []string{c.segment}}, &thing{}); err != nil {
			t.Fatalf("Read(variant %q) = %v", c.variant, err)
		}
	}
	_, err := conn.Read(t.Context(), seam.Lookup(pkgSeam, opScoped), &seam.Call{Variant: "other", Segments: []string{"1"}}, &thing{})
	if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid || e.Status != 0 {
		t.Errorf("Read on a variant the entry lacks = (%q, status %d), want %q with nothing sent", e.Code, e.Status, forgeapi.CodeRequestInvalid)
	}
	routes := []string{}
	for _, s := range f.arrivals()[before:] {
		routes = append(routes, s.route)
	}
	if want := []string{"GET /api/v3/versions", "GET /api/v3/things/1", "GET /api/v3/plans/acme"}; !slices.Equal(routes, want) {
		t.Errorf("sent %q, want %q", routes, want)
	}
}

func TestInvalidRefusesBeforeAnyRequest(t *testing.T) {
	e := asError(t, seam.Invalid(seam.Say("no such input")))
	if e.Code != forgeapi.CodeRequestInvalid || e.Message != "no such input" || e.Op != "" || e.Status != 0 {
		t.Errorf("Invalid = (%q, %q, op %q, status %d), want a local refusal in its own words, naming no operation", e.Code, e.Message, e.Op, e.Status)
	}
}

// listed is one test list page's wire shape.
type listed struct {
	Things     []thing `json:"things"`
	TotalCount int     `json:"total_count"`
}

func listThings(ctx context.Context, conn *seam.Conn, id string, opts ...forgeapi.ListOption) (forgeapi.Page[string], error) {
	return seam.List(ctx, conn, seam.Lookup(pkgSeam, opList), &seam.Call{Segments: []string{id}}, opts,
		func(_ seam.Answer, w *listed) (seam.Rows[string], error) {
			rows := seam.Rows[string]{Answered: len(w.Things), Total: &w.TotalCount}
			for _, x := range w.Things {
				rows.Items = append(rows.Items, x.Name)
			}
			return rows, nil
		})
}

// The paging witness is GitHub's Link header
// (https://docs.github.com/en/rest/using-the-rest-api/using-pagination-in-the-rest-api).
func TestListWalksThePagesUnderTheBasesContinuation(t *testing.T) {
	f := githubFake(t, map[string]reply{
		"GET /api/v3/lists/a/things?page=1&per_page=2": {
			body:   `{"total_count":3,"things":[{"name":"one"},{"name":"two"}]}`,
			header: http.Header{"Link": {`<https://example.test/lists/a/things?page=2>; rel="next"`}},
		},
		"GET /api/v3/lists/a/things?page=2&per_page=2": {body: `{"total_count":3,"things":[{"name":"three"}]}`},
	})
	conn, before := open(t, f, forgeapi.FamilyGitHub)
	first, err := listThings(t.Context(), conn, "a", forgeapi.WithPageBound(2))
	if err != nil || !slices.Equal(first.Items, []string{"one", "two"}) || first.Next == "" || first.Total == nil || *first.Total != 3 || first.Partial != nil {
		t.Fatalf("first page = (%+v, %v), want two rows, a continuation and the total", first, err)
	}
	second, err := listThings(t.Context(), conn, "a", forgeapi.WithPageBound(2), forgeapi.WithAfter(first.Next))
	if err != nil || !slices.Equal(second.Items, []string{"three"}) || second.Next != "" {
		t.Fatalf("second page = (%+v, %v), want the last row and no continuation", second, err)
	}
	all, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[string], error) {
		return listThings(ctx, conn, "a", opts...)
	}, func(s string) string { return s }, forgeapi.WithPageBound(2))
	if err != nil || !slices.Equal(all, []string{"one", "two", "three"}) {
		t.Errorf("ListAll = (%q, %v), want every row", all, err)
	}
	sent := len(f.arrivals())
	_, err = listThings(t.Context(), conn, "b", forgeapi.WithPageBound(2), forgeapi.WithAfter(first.Next))
	if e := asError(t, err); e.Code != forgeapi.CodeCursorInvalid {
		t.Errorf("another scope's continuation = %q, want %q", e.Code, forgeapi.CodeCursorInvalid)
	}
	if got := f.arrivals()[sent:]; len(got) != 0 {
		t.Errorf("sent %v on another scope's continuation, want nothing", got)
	}
	if got := f.arrivals()[before:]; got[0].route != "GET /api/v3/versions" {
		t.Errorf("first request %q, want the versions read", got[0].route)
	}
}

// A stated count below zero is no count, so the page is refused rather than its
// count published or its window computed from it.
func TestListRefusesAPageStatingACountBelowZero(t *testing.T) {
	f := githubFake(t, map[string]reply{
		"GET /api/v3/lists/a/things?page=1&per_page=2": {body: `{"total_count":-1,"things":[{"name":"one"}]}`},
	})
	conn, _ := open(t, f, forgeapi.FamilyGitHub)
	for name, count := range map[string]func(w *listed) seam.Rows[string]{
		"total": func(w *listed) seam.Rows[string] {
			return seam.Rows[string]{Items: []string{"one"}, Answered: 1, Total: &w.TotalCount}
		},
		"window": func(w *listed) seam.Rows[string] {
			return seam.Rows[string]{Items: []string{"one"}, Answered: 1, Window: &w.TotalCount}
		},
	} {
		t.Run(name, func(t *testing.T) {
			page, err := seam.List(t.Context(), conn, seam.Lookup(pkgSeam, opList), &seam.Call{Segments: []string{"a"}}, []forgeapi.ListOption{forgeapi.WithPageBound(2)},
				func(_ seam.Answer, w *listed) (seam.Rows[string], error) { return count(w), nil })
			if e := asError(t, err); e.Code != forgeapi.CodeValidation || e.Kind != forgeapi.KindUpstream || e.Status != http.StatusOK || page.Items != nil {
				t.Errorf("List stating a %s of -1 = (%+v, %q of kind %v at %d), want %q of kind %v at 200 and no page", name, page, e.Code, e.Kind, e.Status, forgeapi.CodeValidation, forgeapi.KindUpstream)
			}
		})
	}
}

func TestListRefusesTheOptionsNoExtensionListTakes(t *testing.T) {
	f := githubFake(t, map[string]reply{})
	conn, before := open(t, f, forgeapi.FamilyGitHub)
	for _, c := range []struct {
		name string
		opt  forgeapi.ListOption
	}{
		{name: "owner", opt: forgeapi.WithOwner("octocat")},
		{name: "visibility", opt: forgeapi.WithVisibility(forgeapi.VisibilityPublic)},
		{name: "run_state", opt: forgeapi.WithRunState(forgeapi.RunQueued)},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := listThings(t.Context(), conn, "a", c.opt)
			if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid || e.Status != 0 {
				t.Errorf("List = (%q, status %d), want %q with nothing sent", e.Code, e.Status, forgeapi.CodeRequestInvalid)
			}
		})
	}
	if sent := f.arrivals()[before:]; len(sent) != 0 {
		t.Errorf("sent %v, want nothing", sent)
	}
}

func TestRefuseAnswersAnExtensionsNotFoundCodes(t *testing.T) {
	f := githubFake(t, map[string]reply{})
	conn, _ := open(t, f, forgeapi.FamilyGitHub)
	a, err := conn.Read(t.Context(), seam.Lookup(pkgSeam, opReadThing), &seam.Call{Segments: []string{"7"}, Answers: []int{http.StatusNotFound}}, nil)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	for _, code := range []string{forgeapi.CodeGone, forgeapi.CodeScopeNotVisible} {
		if e := a.Refuse(code, seam.Say("absent")); e.Code != code || e.Kind != forgeapi.KindNotFound || e.Retryable || e.Status != http.StatusNotFound {
			t.Errorf("Refuse(%q) = (%q, %v, retryable %v, status %d), want not found on the 404", code, e.Code, e.Kind, e.Retryable, e.Status)
		}
	}
}

// The run and repository records are the examples of GitHub's "Get a
// workflow run" (https://docs.github.com/en/rest/actions/workflow-runs#get-a-workflow-run)
// and "Get a repository" (https://docs.github.com/en/rest/repos/repos#get-a-repository).
func TestTheBaseDecodesGitHubRunsAndRepositoriesForAnExtension(t *testing.T) {
	f := githubFake(t, map[string]reply{})
	conn, _ := open(t, f, forgeapi.FamilyGitHub)
	run := conn.DecodeGitHubRun(&githubwire.WorkflowRun{
		ID: 30433642, Name: "Build", HeadBranch: "master", HeadSHA: "acb5820ced9479c074f688cc328bf03f341a511d",
		Path: ".github/workflows/build.yml@main", DisplayTitle: "Update README.md", RunNumber: 562, Event: "push",
		Status: "queued", Repository: githubwire.RunRepository{FullName: "octocat/Hello-World", ID: 1296269},
	})
	if run.Ref.ID != 30433642 || run.Ref.Number != 562 || run.Repo.Selector != "octocat/Hello-World" || run.State != forgeapi.RunQueued ||
		run.Conclusion != forgeapi.CheckUnknown || run.Trigger != forgeapi.TriggerPush || run.WorkflowPath != ".github/workflows/build.yml" {
		t.Errorf("GitHubRun = %+v, want the documented run", run)
	}
	record := githubwire.RestRepo{ID: 1296269, FullName: "octocat/Hello-World", Owner: githubwire.RestUser{Login: "octocat", ID: 1, Type: "User"}}
	if repo, ok := conn.DecodeGitHubRepo(&record); !ok || repo.ForgeID != 1296269 || repo.Ref.Selector != "octocat/Hello-World" || repo.Owner.Login != "octocat" {
		t.Errorf("GitHubRepo = (%+v, %v), want the documented repository", repo, ok)
	}
	for name, bad := range map[string]githubwire.RestRepo{
		"no_full_name": {ID: 1296269, Owner: record.Owner},
		"no_id":        {FullName: "octocat/Hello-World", Owner: record.Owner},
		"no_owner":     {ID: 1296269, FullName: "octocat/Hello-World"},
	} {
		if _, ok := conn.DecodeGitHubRepo(&bad); ok {
			t.Errorf("DecodeGitHubRepo(%s) answered a repository, want none", name)
		}
	}
}
