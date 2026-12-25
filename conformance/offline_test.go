package conformance

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// maxFixtureBody bounds what the fixture server reads from one request, so a
// runaway body cannot fill the test process.
const maxFixtureBody = 1 << 20

// sent is one request as it arrived: what a price counts, and what a row of the
// table's request facts is asserted against.
type sent struct {
	query  url.Values
	method string
	path   string
	pin    string
	body   []byte
}

func (s sent) String() string { return s.method + " " + s.path }

// recorder is what the fixture server observed: every request that arrived, in
// order, and every request no route answered.
type recorder struct {
	arrived   []sent
	unmatched []string
	spent     []int
	mu        sync.Mutex
}

func (r *recorder) record(s sent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.arrived = append(r.arrived, s)
}

// since is the requests that arrived after the first n, which is the window one
// case's own operation sent: a prelude's requests are the prelude's row, so a
// request fact of this operation cannot be satisfied by one.
func (r *recorder) since(n int) []sent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.arrived[min(n, len(r.arrived)):])
}

func (r *recorder) miss(method, path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.unmatched = append(r.unmatched, method+" "+path)
}

// count is how many requests have arrived, which is what a published price is
// measured against: every request sent, a refused one included.
func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.arrived)
}

func (r *recorder) misses() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.unmatched)
}

func (r *recorder) requests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.arrived))
	for _, s := range r.arrived {
		out = append(out, s.String())
	}
	return out
}

// selection is how a fixture meets one request: a route answered it, a
// route declares its method and path but cannot answer it (its uses spent,
// or a match field such as its accept refusing it), or no route declares it.
type selection int

const (
	answered selection = iota
	declared
	undeclared
)

// take reserves the first route that answers this request and has uses left,
// and otherwise tells a declared request from an undeclared one: only an
// undeclared request may be the witness's.
func (r *recorder) take(f fixture, req *http.Request, body []byte) (wire, selection) {
	r.mu.Lock()
	defer r.mu.Unlock()
	how := undeclared
	for i := range f.Routes {
		w := &f.Routes[i]
		if w.matches(req, body) && r.spent[i] < max(w.Repeat, 1) {
			r.spent[i]++
			return *w, answered
		}
		if w.declares(req, body) {
			how = declared
		}
	}
	return wire{}, how
}

// newFixtureServer serves one case's fixture and records what arrived. A request
// no route answers is recorded and answered with a status the library maps to a
// failure, so a family reaching an undocumented route fails the case and names the
// route it reached rather than passing on a body it was not meant to see.
// originToken is the fixture body text that stands for the test server's
// own origin, which an answer naming an address the client compares with
// its connection carries: the server's port is chosen when it starts.
const originToken = "{origin}"

func newFixtureServer(t *testing.T, p spec.Product, f fixture) (*httptest.Server, *recorder) {
	t.Helper()
	rec := &recorder{spent: make([]int, len(f.Routes))}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, maxFixtureBody))
		if err != nil {
			body = nil
		}
		if f.detection && foreignDetection(r, p) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		rec.record(sent{method: r.Method, path: r.URL.EscapedPath(), query: r.URL.Query(), pin: r.Header.Get("X-GitHub-Api-Version"), body: body})
		witness(w.Header(), p)
		route, how := rec.take(f, r, body)
		if how == undeclared && answerWitness(w, r, p) {
			return
		}
		if how != answered {
			rec.miss(r.Method, r.URL.EscapedPath())
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprintf(w, `{"message":"no fixture route for %s %s in %s"}`, r.Method, r.URL.EscapedPath(), f.path)
			return
		}
		for k, v := range route.Headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(route.Status)
		if _, err := w.Write(bytes.ReplaceAll(route.payload(), []byte(originToken), []byte("http://"+r.Host))); err != nil {
			t.Errorf("Setup: writing the fixture response for %s %s: %v", r.Method, r.URL.EscapedPath(), err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

// newClient builds the family client that serves one product. Gitea and Forgejo
// take the same package, which is the family-versus-product distinction: what
// tells them apart is the instance, and offline that is the fixture. A conn
// with neither Credential nor Anonymous gets the placeholder token's
// StaticSource, built for the pinned connection under opts.
func newClient(p spec.Product, conn forgeapi.Connection, opts ...forgeapi.Option) (*forgeapi.Client, error) {
	f := family(p)
	if f == forgeapi.FamilyUnknown {
		return nil, fmt.Errorf("no family serves product %q", p)
	}
	conn = pin(conn, f)
	if conn.Credential == nil && !conn.Anonymous {
		var err error
		if conn, err = static(conn, placeholderToken, opts...); err != nil {
			return nil, err
		}
	}
	return forgeapi.Open(context.Background(), conn, opts...)
}

// An anonymous connection reaches Open as it is: newClient binds no placeholder
// token to it, because Open refuses a connection that sets both a Credential and
// Anonymous. This is the shape the live lane opens when no token is named.
func TestNewClientOpensAnAnonymousConnection(t *testing.T) {
	for _, p := range []spec.Product{spec.GitHub, spec.GitLab} {
		t.Run(string(p), func(t *testing.T) {
			srv := httptest.NewServer(http.NotFoundHandler())
			t.Cleanup(srv.Close)
			conn := forgeapi.Connection{WebBaseURL: srv.URL, APIBaseURL: srv.URL + apiRoot(p), Anonymous: true}
			if _, err := guard(func() (*forgeapi.Client, error) { return newClient(p, conn, offlineOptions(srv)...) }); err != nil {
				t.Errorf("newClient(%s, anonymous connection) = %v, want a client", p, err)
			}
		})
	}
}

// instances is each fixture server's instance identity, so every client of
// one server shares its accounts and no other server's.
var instances sync.Map

// offlineOptions is the option set every offline case passes. Transport injection
// is mandatory and never falls back to the default client, and the two
// per-connection statements are what let a case address a loopback server over
// plaintext at all.
func offlineOptions(srv *httptest.Server) []forgeapi.Option {
	own, _ := instances.LoadOrStore(srv, seam.FakeInstance())
	return []forgeapi.Option{
		own.(forgeapi.Option),
		forgeapi.WithWireTransport(srv.Client().Transport),
		forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true),
		forgeapi.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	}
}

// operationFor finds the suite's contract for one table method.
func operationFor(method string) (operation, bool) {
	for _, op := range operations {
		if op.method == method {
			return op, true
		}
	}
	return operation{}, false
}

// caseName is one case's subtest name: product and method, with no space and no
// slash, because the runner escapes a space and cannot select a name carrying a
// slash at all.
func caseName(e spec.Entry) string {
	return string(e.Product) + "_" + e.Method
}

// TestOfflineConformance is the suite: one case per operation per product, one per
// table entry, each one asserting the published price, the route or document
// the table names, and the normalized contract with that product's departures
// applied.
//
// Every case FAILS against an implementation whose method bodies panic, and a
// case that passed there would be a case asserting nothing.
func TestOfflineConformance(t *testing.T) {
	for _, e := range baseTable() {
		op, ok := operationFor(e.Method)
		if !ok {
			t.Errorf("spec.Table carries method %q, which the conformance contract declares no case for", e.Method)
			continue
		}
		t.Run(caseName(e), func(t *testing.T) {
			runOffline(t, e, op)
		})
	}
}

// runOffline drives one case.
func runOffline(t *testing.T, e spec.Entry, op operation) {
	t.Helper()
	f, err := loadFixture(e.Product, e.Method)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	e = atVersion(e, fixtureMajor(e.Product, f))
	srv, rec := newFixtureServer(t, e.Product, f)
	conn := forgeapi.Connection{WebBaseURL: srv.URL, APIBaseURL: srv.URL + apiRoot(e.Product)}
	wire := offlineOptions(srv)
	if op.dotcom && e.Product == spec.GitHub {
		conn = forgeapi.Connection{WebBaseURL: "https://github.com"}
		wire = append(wire, forgeapi.WithWireTransport(toFixture(t, srv)))
	}
	attempts := &attemptLog{}
	s := canonicalSubject(e.Product)
	var got any
	var callErr error
	before, first := 0, 0
	if op.open != nil {
		opts := append(wire, attempts.hook())
		if conn, err = static(conn, placeholderToken, opts...); err != nil {
			t.Fatalf("Setup: NewStaticSource: %v", err)
		}
		got, callErr = guard(func() (any, error) { return op.open(t.Context(), conn, opts) })
	} else {
		client, err := guard(func() (*forgeapi.Client, error) {
			return newClient(e.Product, conn, append(wire, attempts.hook())...)
		})
		if err != nil {
			t.Fatalf("Setup: %s client: %v", e.Product, err)
		}
		if prelude := op.prelude; prelude != "" && !refuses(e) {
			sent := rec.count()
			keepPrelude(&s, runPrelude(t, e, prelude, client, s))
			s.preludeSent = rec.count() - sent
		}
		before, first = rec.count(), attempts.len()
		got, callErr = guard(func() (any, error) { return op.call(t.Context(), client, s) })
	}
	spent := rec.count() - before
	checkAttempts(t, e, ownAttempts(e.Product, attempts.since(first)))

	if misses := rec.misses(); len(misses) > 0 {
		t.Errorf("%s on %s reached %d route(s) no fixture answers: %v; the fixture serves %s",
			e.Method, e.Product, len(misses), misses, routeSummary(f))
	}
	if refuses(e) {
		checkCapabilityRefusal(t, e, callErr, spent)
		return
	}
	if callErr != nil {
		t.Errorf("%s on %s = error %v, want nil: the requests that arrived were %v", e.Method, e.Product, callErr, rec.requests())
		return
	}
	checkPrice(t, e, op, got, spent, rec.requests())
	checkPin(t, e, rec.since(0))
	checkRoute(t, e, f, rec.since(before))
	checkSends(t, e, rec.since(before))
	checkFields(t, e, op, got)
}

// checkPin holds GitHub's version pin to the versions read the fixture
// records: none on that read or on a document, 2026-03-10 on every REST
// request after it, since the set holds that version.
func checkPin(t *testing.T, e spec.Entry, sends []sent) {
	t.Helper()
	if e.Product != spec.GitHub {
		return
	}
	read, rest := false, false
	for _, s := range sends {
		rest = rest || s.path != "/graphql"
		want := ""
		if read && s.path != "/graphql" {
			want = "2026-03-10"
		}
		if s.pin != want {
			t.Errorf("%s on GitHub: %s carried the pin %q, want %q", e.Method, s, s.pin, want)
		}
		read = read || strings.HasSuffix(s.path, "/versions")
	}
	if !read && rest {
		t.Errorf("%s on GitHub sent %v with no versions read, want it before the first REST request", e.Method, sends)
	}
}

// attemptLog records every attempt a client's hook sees.
type attemptLog struct {
	seen []forgeapi.Attempt
	mu   sync.Mutex
}

func (l *attemptLog) hook() forgeapi.Option {
	return forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.seen = append(l.seen, a)
		return nil
	}})
}

func (l *attemptLog) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.seen)
}

func (l *attemptLog) since(n int) []forgeapi.Attempt {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.seen[n:])
}

// checkAttempts is the wire half of the pool mapping: every attempt of the
// call carries one of its entry's variants, the first after any versions read
// ([startsAt]) the pool and price of the row that variant starts on, and every
// one the pool, price and write mark of a row its operation declares on the
// product; an entry mapping no variant sends no attempt.
func checkAttempts(t *testing.T, e spec.Entry, attempts []forgeapi.Attempt) {
	t.Helper()
	if len(e.Variants) == 0 && len(attempts) > 0 {
		t.Errorf("%s on %s maps no variant and sent %d attempt(s): %+v", e.Method, e.Product, len(attempts), attempts)
	}
	lead := startsAt(e, attempts)
	for i, a := range attempts {
		_, start, ok := spec.Start(e.Product, a.Variant)
		if !ok || !slices.ContainsFunc(e.Variants, func(v spec.Variant) bool { return v.Name == a.Variant }) {
			t.Errorf("%s on %s: attempt %d (%s) carries variant %q, none of the entry's %+v", e.Method, e.Product, a.Seq, a.Op, a.Variant, e.Variants)
			continue
		}
		if a.Pool == "" {
			t.Errorf("%s on %s: attempt %d (%s, %s) carries no pool", e.Method, e.Product, a.Seq, a.Op, a.Variant)
		}
		if i == lead && !charged(&start, a) {
			t.Errorf("%s on %s: first attempt %+v, want its variant's row %+v", e.Method, e.Product, a, start)
		}
		if !slices.ContainsFunc(rowsOf(e.Product, a.Op), func(r spec.Row) bool { return charged(&r, a) }) {
			t.Errorf("%s on %s: attempt %+v matches no row %s declares", e.Method, e.Product, a, a.Op)
		}
	}
}

// startsAt is the index of the attempt a call's own first row sends: GitHub's
// versions read goes before it on a connection that holds no pin, and the
// Gitea family's API document read on one that holds no document, each
// charged as itself where that row is a write.
func startsAt(e spec.Entry, attempts []forgeapi.Attempt) int {
	if len(attempts) == 0 {
		return 0
	}
	_, start, ok := spec.Start(e.Product, attempts[0].Variant)
	lead := slices.IndexFunc(e.Rows, func(r spec.Row) bool { return r.Name == "GET /versions" || r.Name == "GET /swagger.v1.json" })
	n := 0
	for ok && lead >= 0 && n < len(attempts) && !charged(&start, attempts[n]) && charged(&e.Rows[lead], attempts[n]) {
		n++
	}
	return n
}

// charged reports whether attempt a carries row's pool and price, and the
// write mark exactly where row is a write.
func charged(row *spec.Row, a forgeapi.Attempt) bool {
	return a.Pool == row.Pool && a.Estimate == row.Estimate && a.Points == row.Points && a.Write == (row.Exchange == spec.ExchangeWrite)
}

// rowsOf is every row operation op declares on product p.
func rowsOf(p spec.Product, op string) []spec.Row {
	for i := range spec.Table {
		if e := &spec.Table[i]; e.Product == p && e.Op() == op {
			return e.Rows
		}
	}
	return nil
}

// checkSends holds the requests this call put on the wire to what the table says
// it sends, once per product, since an output assertion cannot see a request-shape
// defect. A row naming an absence is asserted over every request of the call, and
// a literal wherever the call reached a row whose query takes its field.
func checkSends(t *testing.T, e spec.Entry, requests []sent) {
	t.Helper()
	for _, row := range e.Sends {
		if row.Holds == spec.HoldsNothing {
			if req, found := carrier(requests, &row); found {
				t.Errorf("%s on %s sent %s in the %s of %s, want it absent: %s",
					e.Method, e.Product, row.Field, row.Where, req, row.Says)
			}
			continue
		}
		if !reachesTaker(&e, row.Field, requests) {
			continue
		}
		req, found := carrier(requests, &row)
		if !found {
			t.Errorf("%s on %s sent no %s in any request's %s, want it: %s; the requests were %v",
				e.Method, e.Product, row.Field, row.Where, row.Says, requests)
			continue
		}
		got := carried(req, &row)
		want, ok := wanted(&row)
		if !ok {
			t.Errorf("%s on %s names %s holding %q, which this suite resolves to no value",
				e.Method, e.Product, row.Field, row.Holds)
			continue
		}
		if got != want {
			t.Errorf("%s on %s sent %s = %s in the %s of %s, want %s: %s",
				e.Method, e.Product, row.Field, got, row.Where, req, want, row.Says)
		}
	}
}

// reachesTaker reports whether one of requests went to a row of e whose query
// takes field, the requests a literal of e rides.
func reachesTaker(e *spec.Entry, field string, requests []sent) bool {
	for i := range e.Rows {
		row := &e.Rows[i]
		method, template, _ := strings.Cut(row.Name, " ")
		if row.Document || !slices.Contains(row.Query, field) {
			continue
		}
		segments := strings.Split(template, "/")
		for j, seg := range segments {
			if strings.HasPrefix(seg, "{") {
				segments[j] = "{}"
			}
		}
		route := apiRoot(e.Product) + strings.Join(segments, "/")
		if slices.ContainsFunc(requests, func(req sent) bool { return req.method == method && pathMatches(route, req.path) }) {
			return true
		}
	}
	return false
}

// carrier is the request one row's field arrived on, and whether it arrived at all.
func carrier(requests []sent, row *spec.Sent) (sent, bool) {
	for _, req := range requests {
		if req.query.Has(row.Field) {
			return req, true
		}
	}
	return sent{}, false
}

// carried is the literal one row's field arrived with in the query.
func carried(req sent, row *spec.Sent) string {
	return req.query.Get(row.Field)
}

// decides are the operations whose REQUEST carries a decision: the merge, the two
// creations, the label addition, the re-run, the run listing (the re-run's route,
// without the head filter the re-run sends), the owner list (GitLab's membership
// switch), the repository list (no visibility filter unasked) and the grant probe
// (no secret-scanning alert's secret). It gates the table's own completeness: a
// Sends row deleted from the table would leave every case green while the property
// it held went unchecked.
var decides = map[string]bool{
	"Merges.MergePR":                 true,
	"PullRequests.CreatePR":          true,
	"Issues.CreateIssue":             true,
	"PullRequests.RerunFailedChecks": true,
	"Checks.ListRuns":                true,
	"Labels.AddLabels":               true,
	"Client.ListOwners":              true,
	"Client.ListRepos":               true,
	"Client.GrantCaps":               true,
}

// decidesNowhere are the cells of an operation above whose request carries no
// decision on that product: GitLab's re-run takes the pipeline GitLab matches to the
// merge request's head rather than filtering a listing by the head, a pick
// TestAGitLabReRunRetriesThePipelineGitLabMatchesToTheHead holds; the owner list on
// every product but GitLab, the repository list on the Gitea family, whose
// routes take a page alone, and the grant on every product but GitHub, whose
// reads carry no secret a parameter withholds.
var decidesNowhere = map[spec.Product]map[string]bool{
	spec.GitLab:  {"PullRequests.RerunFailedChecks": true, "Client.GrantCaps": true},
	spec.GitHub:  {"Client.ListOwners": true},
	spec.Gitea:   {"Client.ListOwners": true, "Client.ListRepos": true, "Client.GrantCaps": true},
	spec.Forgejo: {"Client.ListOwners": true, "Client.ListRepos": true, "Client.GrantCaps": true},
}

// TestEveryRequestDecisionTheDesignNamesIsStated holds the table to the operations
// above in both directions: each one states what it sends on every product whose
// family serves it, and no other operation states one, because a request carrying no
// decision has nothing here to state.
func TestEveryRequestDecisionTheDesignNamesIsStated(t *testing.T) {
	for _, e := range baseTable() {
		switch {
		case !decides[e.Method] || decidesNowhere[e.Product][e.Method]:
			if len(e.Sends) > 0 {
				t.Errorf("%s on %s states %d request fact(s), want none: this operation's request carries no decision a caller makes",
					e.Method, e.Product, len(e.Sends))
			}
		case e.Support != spec.Supported:
			// An unsupported column is refused before any request, so it owes no
			// row: what it owes is the support status it already carries.
			continue
		case len(e.Sends) == 0:
			t.Errorf("%s on %s is supported and states no request fact, want the fields a wrong default would change silently",
				e.Method, e.Product)
		}
	}
}

// runPrelude runs the preceding operation whose answer the case's own operation
// needs: a resolved capability, or a response carrying the budget signal the
// governor reports. Its failure is reported as a setup failure, because a case
// whose prelude did not run is asserting nothing about its own operation.
func runPrelude(t *testing.T, e spec.Entry, method string, client *forgeapi.Client, s subject) any {
	t.Helper()
	pre, ok := operationFor(method)
	if !ok {
		t.Fatalf("Setup: %s on %s names prelude %q, which the contract declares no case for", e.Method, e.Product, method)
	}
	got, err := guard(func() (any, error) { return pre.call(t.Context(), client, s) })
	if err != nil {
		t.Fatalf("Setup: %s on %s needs %s first, which failed: %v", e.Method, e.Product, method, err)
	}
	return got
}

// toFixture sends every request to srv whatever host it names, which is how
// a github.com connection reaches the fixture server.
func toFixture(t *testing.T, srv *httptest.Server) http.RoundTripper {
	t.Helper()
	base, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("Setup: the fixture server's address %q: %v", srv.URL, err)
	}
	next := srv.Client().Transport
	return roundTrip(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host = base.Scheme, base.Host
		return next.RoundTrip(r)
	})
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// ownAttempts are the attempts of product p's family, which drop the reads
// Open's walk sent to the families asked before it.
func ownAttempts(p spec.Product, attempts []forgeapi.Attempt) []forgeapi.Attempt {
	return slices.DeleteFunc(attempts, func(a forgeapi.Attempt) bool { return a.Family != family(p) })
}

// connectionRead is the operation every connection's setup is: Open's walk.
const connectionRead = "Open"

// setupRoutes are the routes of Open's fixture a case's own instance serves
// beside the case's routes on the Gitea family: the witness exchange a pinned
// client sends in Open, and the API settings its first page-numbered list reads.
func setupRoutes(t *testing.T, e spec.Entry) []wire {
	t.Helper()
	if family(e.Product) != forgeapi.FamilyGitea {
		return nil
	}
	f, err := loadFixture(e.Product, connectionRead)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	return f.Routes
}

// refuses reports whether detection refuses this operation on this product, which
// the table states as an UNSUPPORTED cell: the product carries no such verb, so the
// capability answers no and the call is refused before any request. That
// is a fact about the product, so no implementation changes it, and the entry's own
// departure row says what is absent.
func refuses(e spec.Entry) bool {
	return e.Support == spec.Unsupported
}

// checkCapabilityRefusal holds the refusal to its ruled code, payload and price: one
// dedicated code carrying the operation, the capability and the evidence, with no
// request on the wire.
func checkCapabilityRefusal(t *testing.T, e spec.Entry, err error, spent int) {
	t.Helper()
	if spent != 0 {
		t.Errorf("%s on %s sent %d request(s), want 0: detection refuses the call before any request", e.Method, e.Product, spent)
	}
	var fe *forgeapi.Error
	if !asForgeError(err, &fe) {
		t.Errorf("%s on %s = error %v, want a *forgeapi.Error with code %q", e.Method, e.Product, err, forgeapi.CodeCapabilityUnsupported)
		return
	}
	if fe.Code != forgeapi.CodeCapabilityUnsupported {
		t.Errorf("%s on %s = code %q, want %q", e.Method, e.Product, fe.Code, forgeapi.CodeCapabilityUnsupported)
	}
	if want := forgeapi.ConnectionCap(e.Needs); fe.Capability != want {
		t.Errorf("%s on %s = capability %q, want %q", e.Method, e.Product, fe.Capability, want)
	}
	if want := family(e.Product); fe.Family != want {
		t.Errorf("%s on %s = family %v, want %v", e.Method, e.Product, fe.Family, want)
	}
	if fe.Status != 0 {
		t.Errorf("%s on %s = status %d, want 0: no request was sent", e.Method, e.Product, fe.Status)
	}
	if fe.Op == "" {
		t.Errorf("%s on %s = empty Op, want the Client method's own spelling: this refusal names its operation", e.Method, e.Product)
	}
	if fe.DiagID == "" {
		t.Errorf("%s on %s = empty DiagID, want one: this refusal names an operation, so it carries a diagnostic id", e.Method, e.Product)
	}
	if fe.Evidence.Source == forgeapi.EvidenceUnknown {
		t.Errorf("%s on %s = unknown evidence source, want the source detection held for the verdict", e.Method, e.Product)
	}
}

// asForgeError reports whether err is this library's own error type, which is one
// of the three answers every operation can give.
func asForgeError(err error, out **forgeapi.Error) bool {
	fe, ok := err.(*forgeapi.Error)
	if !ok {
		return false
	}
	*out = fe
	return true
}

// checkPrice holds the call to the published request count, which is what makes an
// accidental extra read a build failure rather than a slow poller.
func checkPrice(t *testing.T, e spec.Entry, op operation, got any, spent int, arrived []string) {
	t.Helper()
	items := 1
	if op.items != nil {
		items = op.items(got)
	}
	low, high := price(&e, items, op.pricedNames(canonicalSubject(e.Product)))
	if spent < low || spent > high {
		t.Errorf("%s on %s sent %d request(s), want %d to %d for %d item(s): %v",
			e.Method, e.Product, spent, low, high, items, arrived)
	}
	if op.items != nil && items != 1 {
		t.Errorf("%s on %s returned %d item(s), want 1: the fixture carries one", e.Method, e.Product, items)
	}
}

// checkRoute holds the first request the operation sent, a prelude's excluded, to
// the route the table names, path included, since a fixture can serve a route the
// row does not name. A document row names its document, which the request's
// operationName must carry, so an operation wired to another document fails here.
func checkRoute(t *testing.T, e spec.Entry, f fixture, arrived []sent) {
	t.Helper()
	if len(arrived) == 0 {
		if e.Requests.Min > 0 {
			t.Errorf("%s on %s sent no request, want the route the table names: %q", e.Method, e.Product, e.Exercises)
		}
		return
	}
	first := arrived[0]
	if first.method == http.MethodPost && isGraphQL(first.body) {
		checkDocument(t, e, first)
		return
	}
	named, reached := routeVerdict(&e, f, first)
	if len(named) == 0 {
		// A row that names no route at all: a capability read answered from a
		// header that rode traffic already sent, or a governor read answered from
		// a signal that did.
		return
	}
	if !reached {
		t.Errorf("%s on %s reached %q first, want one of the routes the table names in %q: %v",
			e.Method, e.Product, first, e.Exercises, named)
	}
}

func routeVerdict(e *spec.Entry, f fixture, first sent) (named []string, reached bool) {
	named = tablePaths(e)
	for _, w := range f.Routes {
		if first.method == w.Method && slices.ContainsFunc(named, func(p string) bool { return pathMatches(p, first.path) }) {
			return named, true
		}
	}
	return named, false
}

// checkDocument holds one document request to the document the table names.
func checkDocument(t *testing.T, e spec.Entry, first sent) {
	t.Helper()
	want, ok := tableDocument(&e)
	if !ok {
		return
	}
	var probe struct {
		OperationName string `json:"operationName"`
	}
	if err := json.Unmarshal(first.body, &probe); err != nil {
		t.Errorf("%s on %s sent a body no document could be read from: %v", e.Method, e.Product, err)
		return
	}
	// The fixtures are served from a self-hosted address, which reads as
	// GHES, so a document whose GHES twin the table names is sent as it.
	if strings.Contains(e.Exercises, want+"Enterprise on GHES") {
		want += "Enterprise"
	}
	if probe.OperationName != want {
		t.Errorf("%s on %s sent the %q document, want %q: that is the document the table names in %q",
			e.Method, e.Product, probe.OperationName, want, e.Exercises)
	}
}

// checkFields holds the answer to the normalized contract, with the table's
// departures applied per field.
func checkFields(t *testing.T, e spec.Entry, op operation, got any) {
	t.Helper()
	if op.zero != nil && reflect.DeepEqual(got, op.zero) {
		t.Errorf("%s on %s answered no error and a wholly zero %T, want a populated answer", e.Method, e.Product, got)
	}
	failures, unmeasured, _ := fieldFailures(e, op, got)
	for _, f := range failures {
		t.Error(f)
	}
	if len(unmeasured) > 0 {
		t.Logf("%s on %s leaves %d field(s) unasserted, each one a table row marking the cell unmeasured: %v",
			e.Method, e.Product, len(unmeasured), unmeasured)
	}
}

// fieldFailures is the field comparison itself, returning what it would report
// rather than reporting it, so the same machinery serves the suite and the red
// check that holds the suite to rejecting a wrong answer.
func fieldFailures(e spec.Entry, op operation, got any) (failures, unmeasured []string, positive int) {
	if op.expect == nil || got == nil {
		return nil, nil, 0
	}
	return cellFailures(e, op.expect(e.Product, got))
}

// cellFailures compares each check against its cell, one comparison for both
// lanes. An unmeasured cell is returned unasserted; a field the product cannot
// supply is compared against the value that product answers instead; a field
// differing in spelling or shape is compared against the check's own value.
func cellFailures(e spec.Entry, checks []check) (failures, unmeasured []string, positive int) {
	for _, c := range checks {
		d, departs := departureFor(&e, c.path)
		if statesAPresence(c, d, departs) {
			positive++
		}
		switch {
		case departs && d.Kind == spec.NotMeasured:
			unmeasured = append(unmeasured, c.path)
			continue
		case departs && d.Kind == spec.CannotSupply:
			if !reflect.DeepEqual(c.got, c.none) {
				failures = append(failures, fmt.Sprintf("%s on %s: %s = %v, want %v: the table says this product cannot supply it, %q",
					e.Method, e.Product, c.path, c.got, c.none, d.Says))
			}
		case c.nonZero:
			if isZero(c.got) {
				failures = append(failures, fmt.Sprintf("%s on %s: %s = %v, want a populated value: the normalized contract fixes that it arrives and not how it is spelled",
					e.Method, e.Product, c.path, c.got))
			}
		default:
			if !reflect.DeepEqual(c.got, c.want) {
				failures = append(failures, fmt.Sprintf("%s on %s: %s = %v, want %v", e.Method, e.Product, c.path, c.got, c.want))
			}
		}
	}
	return failures, unmeasured, positive
}

// statesAPresence reports whether one check expects a value that is not its type's
// zero, which is what decides whether a zero answer can refute it. A check that
// expects an ABSENCE is satisfied by a zero answer however wrong the answer is, so
// counting those as assertions would let a case read as red-checked when nothing
// about it can go red.
func statesAPresence(c check, d spec.Departure, departs bool) bool {
	switch {
	case departs && d.Kind == spec.NotMeasured:
		return false
	case departs && d.Kind == spec.CannotSupply:
		return !isZero(c.none)
	case c.nonZero:
		return true
	}
	return !isZero(c.want)
}

// TestEveryCaseRejectsAZeroAnswer is the suite's own red check: every case is
// handed the zero value of its answer type and must report at least one failure.
//
// A case that reports nothing there asserts nothing anywhere, which is the one
// defect a suite written before the implementation cannot otherwise see: against an
// implementation whose constructor panics, every case fails for the same reason, and a
// case whose field checks were vacuous would look exactly like one whose checks
// were real.
func TestEveryCaseRejectsAZeroAnswer(t *testing.T) {
	for _, e := range baseTable() {
		op, ok := operationFor(e.Method)
		if !ok || op.zero == nil {
			continue
		}
		t.Run(caseName(e), func(t *testing.T) {
			failures, unmeasured, positive := fieldFailures(e, op, op.zero)
			if positive == 0 {
				t.Logf("%s on %s states no field PRESENCE, so a zero answer cannot refute it: %d cell(s) are unmeasured in the table and the rest state an absence; what this case holds is the price, the route and the arrival of an answer: %v",
					e.Method, e.Product, len(unmeasured), unmeasured)
				return
			}
			if len(failures) == 0 {
				t.Errorf("%s on %s states %d field presence(s) and reports nothing against a zero answer, so those checks cannot fail",
					e.Method, e.Product, positive)
			}
		})
	}
}

// answerChecks is the checks op's contract declares on product p's answer,
// none for an operation that answers an error alone.
func answerChecks(op operation, p spec.Product) []check {
	if op.expect == nil {
		return nil
	}
	return op.expect(p, op.zero)
}

// TestEveryAssertableDepartureIsAsserted holds the suite to the claim that it
// asserts each product's departures: every table row that is not an unmeasured
// cell names a field, and some case's contract has to declare that field, or the
// row is a statement about this product nothing checks.
//
// It runs against the contract alone rather than against a client, so it reports
// the gap even on a tree whose operations panic.
func TestEveryAssertableDepartureIsAsserted(t *testing.T) {
	for _, e := range baseTable() {
		op, ok := operationFor(e.Method)
		if !ok {
			continue
		}
		if refuses(e) {
			// A refused operation answers an error and nothing else, so its
			// departure is asserted by checkCapabilityRefusal rather than by a
			// field comparison: that is where the code, the capability, the
			// family and the zero price are held.
			continue
		}
		declared := map[string]bool{}
		for _, c := range answerChecks(op, e.Product) {
			declared[c.path] = true
		}
		for _, path := range op.errorArms {
			declared[path] = true
		}
		for _, path := range op.rowArms {
			declared[path] = true
		}
		for _, d := range e.Departures {
			if d.Kind == spec.NotMeasured {
				continue
			}
			covered := func(p string) bool { return declared[p] }
			if !declared[d.Field] && !slices.ContainsFunc(coveredPaths(bareField(d.Field)), covered) {
				t.Errorf("%s on %s departs at %q (%s, %q) and no case asserts that field; the contract declares %v",
					e.Method, e.Product, d.Field, d.Kind, d.Says, slices.Sorted(maps.Keys(declared)))
			}
		}
	}
}

// TestEveryTableEntryHasOneCase holds the suite's shape to the table's: one case
// per operation per product, with no operation the table carries and the contract
// does not, and none the contract carries and the table does not.
func TestEveryTableEntryHasOneCase(t *testing.T) {
	seen := map[string]int{}
	for _, e := range baseTable() {
		seen[e.Method]++
	}
	for _, op := range operations {
		if n := seen[op.method]; n != len(spec.Products) {
			t.Errorf("the contract declares %s, which spec.Table carries %d times, want %d, one per product",
				op.method, n, len(spec.Products))
		}
	}
	for method := range seen {
		if _, ok := operationFor(method); !ok {
			t.Errorf("spec.Table carries %s, which the conformance contract declares no case for", method)
		}
	}
	if n := len(baseTable()); n != len(operations)*len(spec.Products) {
		t.Errorf("spec.Table holds %d root entries, want %d, one per operation per product",
			n, len(operations)*len(spec.Products))
	}
}

// TestGiteaFamilyListsTheMergeStrategiesItsRecordSwitchesOn holds
// [forgeapi.RepoAffordances.MergeStrategies] to what the repository allows on the
// family whose record carries one flag per merge style: a style is listed when its
// flag is true and never when it is false or absent, the manually-merged style
// among them, whose flag only Gitea's record carries.
// The flag-to-style pairs are Gitea's swagger's (`Repository` and
// `MergePullRequestOption`).
func TestGiteaFamilyListsTheMergeStrategiesItsRecordSwitchesOn(t *testing.T) {
	op, ok := operationFor("Client.RepoAffordances")
	if !ok {
		t.Fatal("Setup: the contract declares no case for Client.RepoAffordances")
	}
	allOn := map[string]bool{
		"allow_merge_commits": true, "allow_squash_merge": true, "allow_rebase": true,
		"allow_rebase_explicit": true, "allow_fast_forward_only_merge": true, "allow_manual_merge": true,
	}
	for _, test := range []struct {
		name  string
		flags map[string]bool
		want  []string
		only  spec.Product
	}{
		{name: "captured_record", want: []string{"merge", "squash"}},
		{name: "every_style_on", flags: allOn, only: spec.Gitea, want: []string{"fast-forward-only", "manually-merged", "merge", "rebase", "rebase-merge", "squash"}},
		{name: "every_style_on", flags: allOn, only: spec.Forgejo, want: []string{"fast-forward-only", "merge", "rebase", "rebase-merge", "squash"}},
		{
			name:  "merge_commits_off_rebase_on",
			flags: map[string]bool{"allow_merge_commits": false, "allow_rebase": true},
			want:  []string{"rebase", "squash"},
		},
	} {
		for _, p := range []spec.Product{spec.Gitea, spec.Forgejo} {
			if test.only != "" && test.only != p {
				continue
			}
			t.Run(string(p)+"_"+test.name, func(t *testing.T) {
				f, err := loadFixture(p, op.method)
				if err != nil {
					t.Fatalf("Setup: %v", err)
				}
				setRecordFlags(t, &f, test.flags)
				srv, _ := newFixtureServer(t, p, f)
				conn := forgeapi.Connection{WebBaseURL: srv.URL, APIBaseURL: srv.URL + apiRoot(p)}
				client, err := guard(func() (*forgeapi.Client, error) { return newClient(p, conn, offlineOptions(srv)...) })
				if err != nil {
					t.Fatalf("Setup: %s client: %v", p, err)
				}
				answer, err := guard(func() (any, error) { return op.call(t.Context(), client, canonicalSubject(p)) })
				if err != nil {
					t.Fatalf("%s on %s = error %v, want the repository record's affordances", op.method, p, err)
				}
				affordances, isRecord := answer.(forgeapi.RepoAffordances)
				if !isRecord {
					t.Fatalf("%s on %s answered %T, want a forgeapi.RepoAffordances", op.method, p, answer)
				}
				got := slices.Sorted(slices.Values(affordances.MergeStrategies))
				if !slices.Equal(got, test.want) {
					t.Errorf("%s on %s with flags %v = MergeStrategies %v, want %v", op.method, p, test.flags, got, test.want)
				}
			})
		}
	}
}

// setRecordFlags sets each named flag on the repository record a fixture serves, only
// where the record carries the key: a product whose record has no such flag stays
// without it.
func setRecordFlags(t *testing.T, f *fixture, flags map[string]bool) {
	t.Helper()
	for i := range f.Routes {
		var record map[string]any
		if json.Unmarshal(f.Routes[i].Body, &record) != nil {
			continue
		}
		if _, isRecord := record["allow_squash_merge"]; !isRecord {
			continue
		}
		for key, on := range flags {
			if _, carried := record[key]; carried {
				record[key] = on
			}
		}
		body, err := json.Marshal(record)
		if err != nil {
			t.Fatalf("Setup: re-encode the record: %v", err)
		}
		f.Routes[i].Body = body
	}
}

// zeroLike is the zero value of whatever type its argument carries, which is the
// default answer for a field a product cannot supply: the unknown member is the
// zero of every enum in this library.
func zeroLike(v any) any {
	if v == nil {
		return nil
	}
	return reflect.Zero(reflect.TypeOf(v)).Interface()
}

// isZero reports whether a value is its type's zero.
func isZero(v any) bool {
	if v == nil {
		return true
	}
	return reflect.ValueOf(v).IsZero()
}

// routeSummary names the routes one fixture serves, for a failure message about a
// request none of them answered.
func routeSummary(f fixture) string {
	var out []string
	for _, w := range f.Routes {
		if w.GraphQL {
			out = append(out, "POST <a GraphQL document>")
			continue
		}
		paths := w.Path
		if len(w.Paths) > 0 {
			paths = strings.Join(append([]string{w.Path}, w.Paths...), " or ")
		}
		out = append(out, w.Method+" "+paths)
	}
	return strings.Join(out, ", ")
}

// pin is conn naming family, which [forgeapi.Open] builds with no I/O.
func pin(conn forgeapi.Connection, family forgeapi.Family) forgeapi.Connection {
	conn.Family = family
	return conn
}
