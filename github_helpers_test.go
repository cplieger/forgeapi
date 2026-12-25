package forgeapi

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/go/core/masked"
)

// The canonical subject these tests address. The selector is the owner-and-name pair
// this product's paths take, which is what a nested reading of a selector silently
// gets wrong here.
const (
	githubTestOwner    = "example"
	githubTestName     = "example"
	githubTestSelector = githubTestOwner + "/" + githubTestName
	githubTestToken    = "unit-placeholder"
)

// staticConn is conn with a static source of token built for it under opts as
// its credential, the source every client here is built with, because
// injection is mandatory and a client without one is refused at construction.
func staticConn(t testing.TB, conn Connection, token string, opts ...Option) *Connection {
	t.Helper()
	src, err := NewStaticSource(conn, masked.NewSecret(token), opts...)
	if err != nil {
		t.Fatalf("Setup: NewStaticSource: %v", err)
	}
	conn.Credential = src
	return &conn
}

// githubInstance is one test's stand-in for a GitHub instance: the requests that arrived,
// the credential and the version pin each carried, the bodies of the mutations and the
// documents that were posted.
type githubInstance struct {
	// own is the instance identity every client of it takes, from
	// [FakeInstance].
	own    Option
	server *httptest.Server
	// mount is the escaped path the client's web base names on server.
	mount    string
	headers  http.Header
	bodies   map[string]string
	types    map[string]string
	queries  map[string]url.Values
	routes   map[string]string
	statuses map[string]int
	answers  map[string]http.Header
	requests []string
	tokens   []string
	pins     []string
	mu       sync.Mutex
}

func githubNewInstance() *githubInstance {
	return &githubInstance{
		own:      FakeInstance(),
		headers:  http.Header{},
		bodies:   map[string]string{},
		types:    map[string]string{},
		queries:  map[string]url.Values{},
		routes:   map[string]string{},
		statuses: map[string]int{},
		answers:  map[string]http.Header{},
	}
}

// answerHeaders sets the response headers one route carries, which is how the
// pagination witness, the version echo and the budget signal are put on the wire per
// route rather than on every answer.
func (in *githubInstance) answerHeaders(route string, header http.Header) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.answers[route] = header
}

// answerHeader sets a response header this instance carries on every later answer.
func (in *githubInstance) answerHeader(name, value string) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.headers.Set(name, value)
}

// arrived is every request this instance saw, as method and escaped path, in order.
func (in *githubInstance) arrived() []string {
	in.mu.Lock()
	defer in.mu.Unlock()
	return append([]string(nil), in.requests...)
}

// count is how many requests arrived, which is what a published price is measured
// against.
func (in *githubInstance) count() int {
	in.mu.Lock()
	defer in.mu.Unlock()
	return len(in.requests)
}

// githubSpy is the counter set a test installs, recording every event by name so an
// assertion names the counter rather than a call site.
type githubSpy struct {
	fired map[string]int
	mu    sync.Mutex
}

func githubNewSpy() *githubSpy { return &githubSpy{fired: map[string]int{}} }

func (s *githubSpy) fire(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fired[name]++
}

func (s *githubSpy) times(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fired[name]
}

// counters is the seam this library publishes, with every field wired to the spy.
func (s *githubSpy) counters() Counters {
	return Counters{
		UnknownEnumValue:       func(_ Family, field string) { s.fire("UnknownEnumValue:" + field) },
		RateLimited:            func(Family) { s.fire("RateLimited") },
		Retried:                func(Family, string) { s.fire("Retried") },
		PartialResult:          func(_ Family, reason PartialReason) { s.fire("PartialResult:" + reason.String()) },
		AddressRefusal:         func(_ Family, kind string) { s.fire("AddressRefusal:" + kind) },
		Deferred:               func(Family, string) { s.fire("Deferred") },
		EnvelopeError:          func(_ Family, kind string) { s.fire("EnvelopeError:" + kind) },
		SunsetSeen:             func(Family) { s.fire("SunsetSeen") },
		RedirectHopCapExceeded: func(Family) { s.fire("RedirectHopCapExceeded") },
		RedirectPortRefused:    func(Family) { s.fire("RedirectPortRefused") },
	}
}

// githubHarness is what every test here drives: a client, the instance behind it, the
// counters it fires and the lines it logs.
type githubHarness struct {
	client   *Client
	driver   *githubClient
	instance *githubInstance
	spy      *githubSpy
	logs     *bytes.Buffer
}

// githubNewHarness builds a client over [githubNewServedInstance].
func githubNewHarness(t *testing.T, routes map[string]string, opts ...Option) *githubHarness {
	t.Helper()
	return githubNewHarnessOver(t, githubNewServedInstance(t, routes), opts...)
}

// githubNewServedInstance is an instance on an httptest server answering from routes, which
// map "METHOD /escaped-path" onto the body to serve. A route no entry matches answers 500
// with a message naming it, so a client reaching an undocumented route fails the test
// rather than reading a body it was not meant to see.
func githubNewServedInstance(t *testing.T, routes map[string]string) *githubInstance {
	t.Helper()
	in := githubNewInstance()
	maps.Copy(in.routes, routes)
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.EscapedPath()
		body := githubReadAll(t, r)
		in.mu.Lock()
		in.requests = append(in.requests, key)
		in.tokens = append(in.tokens, r.Header.Get("Authorization"))
		in.pins = append(in.pins, r.Header.Get(githubwire.APIVersionHeader))
		in.queries[key] = r.URL.Query()
		if body != "" {
			in.bodies[key] = body
			in.types[key] = r.Header.Get("Content-Type")
		}
		maps.Copy(w.Header(), in.headers)
		maps.Copy(w.Header(), in.answers[key])
		answer, ok := in.routes[key]
		code := in.statuses[key]
		in.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if !ok {
			w.WriteHeader(http.StatusInternalServerError)
			if _, err := w.Write([]byte(`{"message":"no route for ` + key + `"}`)); err != nil {
				t.Errorf("Setup: writing the miss for %s: %v", key, err)
			}
			return
		}
		if code != 0 {
			w.WriteHeader(code)
		}
		if _, err := w.Write([]byte(answer)); err != nil {
			t.Errorf("Setup: writing the answer for %s: %v", key, err)
		}
	}))
	t.Cleanup(in.server.Close)
	return in
}

// githubNewHarnessOver wires a client onto an instance a caller already built.
func githubNewHarnessOver(t *testing.T, in *githubInstance, opts ...Option) *githubHarness {
	t.Helper()
	h := &githubHarness{instance: in, spy: githubNewSpy(), logs: &bytes.Buffer{}}
	base := []Option{
		in.own,
		WithWireTransport(in.server.Client().Transport),
		WithPlaintextHTTP(true),
		WithPrivateAddresses(true),
		WithCounters(h.spy.counters()),
		WithLogger(slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))),
	}
	opts = append(base, opts...)
	client, err := githubOpen(staticConn(t, Connection{WebBaseURL: in.server.URL + in.mount}, githubTestToken, opts...), time.Now, opts...)
	if err != nil {
		t.Fatalf("Setup: New(%q): %v", in.server.URL, err)
	}
	h.client, h.driver = &Client{d: client}, client
	return h
}

// githubNewRefusingHarness builds a client over an instance that answers one status, and one
// header set, to every request, which is how an error-mapping cell is driven end to
// end rather than only at the mapper.
func githubNewRefusingHarness(t *testing.T, status int, header http.Header) *githubHarness {
	t.Helper()
	return githubNewAnsweringHarness(t, status, header, `{"message":"refused"}`)
}

// githubNewAnsweringHarness is [githubNewRefusingHarness] answering body.
func githubNewAnsweringHarness(t *testing.T, status int, header http.Header, body string) *githubHarness {
	t.Helper()
	in := githubNewInstance()
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		in.mu.Lock()
		in.requests = append(in.requests, r.Method+" "+r.URL.EscapedPath())
		in.tokens = append(in.tokens, r.Header.Get("Authorization"))
		in.pins = append(in.pins, r.Header.Get(githubwire.APIVersionHeader))
		in.mu.Unlock()
		maps.Copy(w.Header(), header)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if _, err := w.Write([]byte(body)); err != nil {
			t.Errorf("Setup: writing the refusal: %v", err)
		}
	}))
	t.Cleanup(in.server.Close)
	return githubNewHarnessOver(t, in)
}

// githubTestRef is the canonical repository reference, derived rather than allocated.
func githubTestRef() RepoRef { return githubRepoRef(githubTestSelector) }

func githubReadAll(t *testing.T, r *http.Request) string {
	t.Helper()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(http.MaxBytesReader(nil, r.Body, 1<<20)); err != nil {
		t.Errorf("Setup: reading the request body of %s %s: %v", r.Method, r.URL.Path, err)
	}
	return buf.String()
}

// githubCaptures is the recorded bodies under testdata, which are the SPECIFICATION side of
// every wire-shape assertion here: a shape written out in this file would hold the
// wire types against a copy of themselves, so a tag that disagrees with what the
// product actually sends would move nothing and fail nothing.
type githubCaptures struct {
	Provenance string `json:"//"`
	Rows       map[string]json.RawMessage
}

// githubReadCaptures loads that fixture and holds it to naming the recording it was cut
// from and the date that recording was read.
func githubReadCaptures(t *testing.T) githubCaptures {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "github_captures.json"))
	if err != nil {
		t.Fatalf("Setup: reading the recorded bodies: %v", err)
	}
	var rows map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("Setup: decoding the recorded bodies: %v", err)
	}
	var provenance string
	if err := json.Unmarshal(rows["//"], &provenance); err != nil {
		t.Fatalf("Setup: the recorded bodies carry no provenance line: %v", err)
	}
	if !strings.Contains(provenance, "read 20") {
		t.Fatalf("Setup: the recorded bodies' provenance %q names no read date", provenance)
	}
	delete(rows, "//")
	if len(rows) == 0 {
		t.Fatal("Setup: the recorded bodies carry no row, which is what every wire assertion here reads")
	}
	return githubCaptures{Provenance: provenance, Rows: rows}
}

// row is one recorded body, decoded into the wire type that reads it on the instance.
func (c githubCaptures) row(t *testing.T, name string, out any) {
	t.Helper()
	raw, ok := c.Rows[name]
	if !ok {
		t.Fatalf("Setup: the recorded bodies carry no %q row", name)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("decoding the recorded %s into %T = %v, want nil: this family's wire type disagrees with the bytes the product sent", name, out, err)
	}
}

// raw is one recorded body as the bytes an instance would answer with, which is what a
// route in the harness above is given.
func (c githubCaptures) raw(t *testing.T, name string) string {
	t.Helper()
	body, ok := c.Rows[name]
	if !ok {
		t.Fatalf("Setup: the recorded bodies carry no %q row", name)
	}
	return string(body)
}

// githubAsError reports whether err is the root's error, as an exported method answers it.
func githubAsError(err error, out **Error) bool {
	fe, ok := err.(*Error)
	if ok {
		*out = fe
	}
	return ok
}

// githubPinHeld reports whether h's next REST request carries the version pin,
// sending one identity read to see.
func githubPinHeld(t *testing.T, h *githubHarness) bool {
	t.Helper()
	_, _ = h.client.Whoami(t.Context())
	h.instance.mu.Lock()
	defer h.instance.mu.Unlock()
	return len(h.instance.pins) > 0 && h.instance.pins[len(h.instance.pins)-1] == githubwire.APIVersion
}
