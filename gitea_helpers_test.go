package forgeapi

import (
	"bytes"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The canonical subject these tests address. It is the same placeholder the
// conformance fixtures use, so a failure here and a failure there name one
// repository.
const (
	giteaTestOwner    = "example"
	giteaTestRepo     = "example"
	giteaTestSelector = giteaTestOwner + "/" + giteaTestRepo
	giteaTestToken    = "unit-placeholder"
)

// giteaInstance is one test's stand-in for a Gitea-family instance: the requests that
// arrived, the credential each carried, the requests that carried a validator, and
// the bodies of the mutations.
type giteaInstance struct {
	// own is the instance identity every client of it takes, from
	// [FakeInstance].
	own         Option
	server      *httptest.Server
	headers     http.Header
	totals      map[string]string
	bodies      map[string]string
	types       map[string]string
	queries     map[string]url.Values
	routes      map[string]string
	requests    []string
	tokens      []string
	conditional []string
	mu          sync.Mutex
}

// giteaNewInstance is an instance with nothing recorded and no answer header set.
func giteaNewInstance() *giteaInstance {
	return &giteaInstance{
		own:     FakeInstance(),
		headers: http.Header{},
		totals:  map[string]string{},
		bodies:  map[string]string{},
		types:   map[string]string{},
		queries: map[string]url.Values{},
		routes:  map[string]string{},
	}
}

// arrived is every request this instance saw, as method and escaped path, in order.
func (in *giteaInstance) arrived() []string {
	in.mu.Lock()
	defer in.mu.Unlock()
	return append([]string(nil), in.requests...)
}

// query is one query parameter of the last request that arrived at a route, so a
// filter the operation must send is held rather than assumed.
func (in *giteaInstance) query(route, key string) string {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.queries[route].Get(key)
}

// answerHeader sets a response header this instance carries on every later answer,
// which is how a product's budget signal is put on the wire.
func (in *giteaInstance) answerHeader(name, value string) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.headers.Set(name, value)
}

// answerTotal states how many rows the list one route answers a page of has.
func (in *giteaInstance) answerTotal(route string, n int) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.totals[route] = strconv.Itoa(n)
}

// giteaSpy is the counter set a test installs, recording every event by name so an
// assertion names the counter rather than a call site.
type giteaSpy struct {
	fired map[string]int
	mu    sync.Mutex
}

func giteaNewSpy() *giteaSpy { return &giteaSpy{fired: map[string]int{}} }

func (s *giteaSpy) fire(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fired[name]++
}

func (s *giteaSpy) times(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fired[name]
}

// counters is the seam this library publishes, with every field wired to the spy.
func (s *giteaSpy) counters() Counters {
	return Counters{
		UnknownEnumValue:       func(Family, string) { s.fire("UnknownEnumValue") },
		RateLimited:            func(Family) { s.fire("RateLimited") },
		Retried:                func(Family, string) { s.fire("Retried") },
		PartialResult:          func(_ Family, reason PartialReason) { s.fire("PartialResult:" + reason.String()) },
		AddressRefusal:         func(_ Family, kind string) { s.fire("AddressRefusal:" + kind) },
		Deferred:               func(Family, string) { s.fire("Deferred") },
		EnvelopeError:          func(Family, string) { s.fire("EnvelopeError") },
		SunsetSeen:             func(Family) { s.fire("SunsetSeen") },
		RedirectHopCapExceeded: func(Family) { s.fire("RedirectHopCapExceeded") },
		RedirectPortRefused:    func(Family) { s.fire("RedirectPortRefused") },
	}
}

// named holds the product Open would have established: Forgejo, marked in
// its version body, or Gitea.
func (c *giteaClient) named(forgejo bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forgejo, c.product = forgejo, ProductGitea
	if forgejo {
		c.product = ProductForgejo
	}
}

func (h *giteaHarness) named(forgejo bool) { h.driver.named(forgejo) }

// giteaHarness is what every test here drives: a client, the instance behind it, the
// counters it fires and the lines it logs.
type giteaHarness struct {
	client   *Client
	driver   *giteaClient
	instance *giteaInstance
	spy      *giteaSpy
	logs     *bytes.Buffer
}

// giteaNewHarness builds a client over an httptest server answering from routes, which
// map "METHOD /path" onto the body to serve. A route no entry matches answers 500
// with a message naming it, so a client reaching an undocumented route fails the
// test rather than reading a body it was not meant to see.
func giteaNewHarness(t *testing.T, routes map[string]string, opts ...Option) *giteaHarness {
	t.Helper()
	return giteaNewClockedHarness(t, time.Now, routes, opts...)
}

// giteaNewClockedHarness is newHarness with the governor's clock supplied, for a case
// that spans more than one of its rolling intervals: the interval is a bound only
// time moves, so a case waiting out a real one is a race against however loaded the
// machine is, and a stepped clock makes the same statement deterministically.
func giteaNewClockedHarness(t *testing.T, clock func() time.Time, routes map[string]string, opts ...Option) *giteaHarness {
	t.Helper()
	in := giteaNewInstance()
	maps.Copy(in.routes, routes)
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.EscapedPath()
		body := giteaReadAll(t, r)
		in.mu.Lock()
		in.requests = append(in.requests, key)
		in.tokens = append(in.tokens, r.Header.Get("Authorization"))
		if r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "" {
			in.conditional = append(in.conditional, key)
		}
		in.queries[key] = r.URL.Query()
		if body != "" {
			in.bodies[key] = body
			in.types[key] = r.Header.Get("Content-Type")
		}
		maps.Copy(w.Header(), in.headers)
		if total, ok := in.totals[key]; ok {
			w.Header().Set("X-Total-Count", total)
		}
		answer, ok := in.routes[key]
		in.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(http.StatusInternalServerError)
			if _, err := w.Write([]byte(`{"message":"no route for ` + key + `"}`)); err != nil {
				t.Errorf("Setup: writing the miss for %s: %v", key, err)
			}
			return
		}
		if _, err := w.Write([]byte(answer)); err != nil {
			t.Errorf("Setup: writing the answer for %s: %v", key, err)
		}
	}))
	t.Cleanup(in.server.Close)
	return giteaNewHarnessOver(t, in, clock, opts...)
}

// giteaNewHarnessOver wires a client onto an instance a caller already built, which is the
// half the two constructors share.
func giteaNewHarnessOver(t *testing.T, in *giteaInstance, clock func() time.Time, opts ...Option) *giteaHarness {
	t.Helper()
	h := &giteaHarness{instance: in, spy: giteaNewSpy(), logs: &bytes.Buffer{}}
	base := []Option{
		in.own,
		WithWireTransport(in.server.Client().Transport),
		WithPlaintextHTTP(true),
		WithPrivateAddresses(true),
		WithCounters(h.spy.counters()),
		WithLogger(slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))),
	}
	opts = append(base, opts...)
	client, err := giteaOpen(staticConn(t, Connection{WebBaseURL: in.server.URL}, giteaTestToken, opts...), clock, opts...)
	if err != nil {
		t.Fatalf("Setup: New(%q): %v", in.server.URL, err)
	}
	client.maxItems, client.settingsAt = giteaTestMaxItems, clock()
	h.client, h.driver = &Client{d: client}, client
	return h
}

// giteaTestMaxItems is the maximum page size every connection here holds, as one whose
// setup read an instance stating the products' shipped max_response_items: what the
// cases here price and route is an operation on a connection already set up, and
// the settings read itself is the connection row's, held by the conformance suite.
const giteaTestMaxItems = 50

// giteaNewRefusingHarness builds a client over an instance that answers one status to
// every request, which is how an error-mapping cell is driven end to end rather than
// only at the mapper.
func giteaNewRefusingHarness(t *testing.T, status int) *giteaHarness {
	t.Helper()
	return giteaNewAnsweringHarness(t, status, nil, `{"message":"refused"}`)
}

// giteaNewAnsweringHarness is [giteaNewRefusingHarness] answering header and body.
func giteaNewAnsweringHarness(t *testing.T, status int, header http.Header, body string) *giteaHarness {
	t.Helper()
	in := giteaNewInstance()
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		in.mu.Lock()
		in.requests = append(in.requests, r.Method+" "+r.URL.EscapedPath())
		in.tokens = append(in.tokens, r.Header.Get("Authorization"))
		in.mu.Unlock()
		maps.Copy(w.Header(), header)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if _, err := w.Write([]byte(body)); err != nil {
			t.Errorf("Setup: writing the refusal: %v", err)
		}
	}))
	t.Cleanup(in.server.Close)
	return giteaNewHarnessOver(t, in, time.Now)
}

// logged reports whether any line this client emitted carries a substring, which is
// how a totality table's log arm is held: the unknown value has to be NAMED
// somewhere a maintainer reads.
func (h *giteaHarness) logged(want string) bool {
	return strings.Contains(h.logs.String(), want)
}

// giteaTestRef is the canonical repository reference, derived rather than allocated.
func giteaTestRef() RepoRef {
	ref := RepoRef{Family: FamilyGitea, Selector: giteaTestSelector, DisplayPath: giteaTestSelector}
	ref.ID = ref.Encode()
	return ref
}

func giteaReadAll(t *testing.T, r *http.Request) string {
	t.Helper()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(http.MaxBytesReader(nil, r.Body, 1<<20)); err != nil {
		t.Errorf("Setup: reading the request body of %s %s: %v", r.Method, r.URL.Path, err)
	}
	return buf.String()
}

// giteaAsError reports whether err is the root's error, as an exported method answers it.
func giteaAsError(err error, out **Error) bool {
	fe, ok := err.(*Error)
	if ok {
		*out = fe
	}
	return ok
}
