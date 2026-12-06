package gitlab

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v4"
)

// The canonical subject these tests address. The selector is NESTED, which is this
// family's own shape and the one an owner-and-name reading of a path silently gets
// wrong: two separators have to survive as one encoded path segment.
const (
	testSelector = "example/group/example"
	testEncoded  = "example%2Fgroup%2Fexample"
	testToken    = "unit-placeholder"
	testHeadSHA  = "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d"
)

// testCredential is the source every client here is built with, because injection
// is mandatory and a client without one is refused at construction.
type testCredential struct{}

func (testCredential) Token(context.Context) (string, error) { return testToken, nil }
func (testCredential) Kind() forgeapi.CredKind               { return forgeapi.CredKindStaticPAT }
func (testCredential) State() forgeapi.CredState             { return forgeapi.CredValid }

// instance is one test's stand-in for a GitLab instance: the requests that arrived,
// the credential each carried, the bodies of the mutations and the documents that
// were posted.
type instance struct {
	server    *httptest.Server
	headers   http.Header
	bodies    map[string]string
	queries   map[string]url.Values
	routes    map[string]string
	statuses  map[string]int
	requests  []string
	tokens    []string
	documents []string
	mu        sync.Mutex
}

// newInstance is an instance with nothing recorded and no answer header set.
func newInstance() *instance {
	return &instance{
		headers:  http.Header{},
		bodies:   map[string]string{},
		queries:  map[string]url.Values{},
		routes:   map[string]string{},
		statuses: map[string]int{},
	}
}

// status sets the status one route answers, so an error-mapping cell is driven end to
// end rather than only at the mapper.
func (in *instance) status(route string, code int) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.statuses[route] = code
}

// answerHeader sets a response header this instance carries on every later answer,
// which is how the budget signal, the continuation and the family witness are put on
// the wire.
func (in *instance) answerHeader(name, value string) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.headers.Set(name, value)
}

// count is how many requests arrived, which is what a published price is measured
// against.
func (in *instance) count() int {
	in.mu.Lock()
	defer in.mu.Unlock()
	return len(in.requests)
}

// spy is the counter set a test installs, recording every event by name so an
// assertion names the counter rather than a call site.
type spy struct {
	fired map[string]int
	mu    sync.Mutex
}

func newSpy() *spy { return &spy{fired: map[string]int{}} }

func (s *spy) fire(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fired[name]++
}

// counters is the seam this library publishes, with every field wired to the spy.
func (s *spy) counters() forgeapi.Counters {
	return forgeapi.Counters{
		UnknownEnumValue: func(_ forgeapi.Family, field string) { s.fire("UnknownEnumValue:" + field) },
		RateLimited:      func(forgeapi.Family) { s.fire("RateLimited") },
		Retried:          func(forgeapi.Family, string) { s.fire("Retried") },
		PartialResult:    func(_ forgeapi.Family, reason forgeapi.PartialReason) { s.fire("PartialResult:" + reason.String()) },
		AddressRefusal:   func(_ forgeapi.Family, kind string) { s.fire("AddressRefusal:" + kind) },
		ReadDeferred:     func(forgeapi.Family, string) { s.fire("ReadDeferred") },
		EnvelopeError:    func(_ forgeapi.Family, kind string) { s.fire("EnvelopeError:" + kind) },
		SunsetSeen:       func(forgeapi.Family) { s.fire("SunsetSeen") },
		RefreshOutcome:   func(forgeapi.Family, forgeapi.CredState) { s.fire("RefreshOutcome") },
		HelperDecline:    func(string) { s.fire("HelperDecline") },
		CapabilityContradicted: func(forgeapi.Family, forgeapi.Capability) {
			s.fire("CapabilityContradicted")
		},
		RedirectHopCapExceeded:    func(forgeapi.Family) { s.fire("RedirectHopCapExceeded") },
		RedirectPortRefused:       func(forgeapi.Family) { s.fire("RedirectPortRefused") },
		NonDurableCredentialWrite: func(forgeapi.Family) { s.fire("NonDurableCredentialWrite") },
	}
}

// harness is what every test here drives: a client, the instance behind it, the
// counters it fires and the lines it logs.
type harness struct {
	client   *Client
	instance *instance
	spy      *spy
	logs     *bytes.Buffer
}

// documentRoute is the key a posted document is recorded under, since this product's
// GraphQL endpoint sits beside the versioned REST root rather than under it.
const documentRoute = "POST /api/graphql"

// documentAt is the route key of one named document, the document route followed by
// the operation name, which a test registers to answer that document apart from the
// others; it is recorded under that key where registered, and empty for any other
// request.
func documentAt(key, body string) string {
	var request struct {
		Name string `json:"operationName"`
	}
	if key != documentRoute || json.Unmarshal([]byte(body), &request) != nil || request.Name == "" {
		return ""
	}
	return documentRoute + " " + request.Name
}

// newHarness builds a client over an httptest server answering from routes, which map
// "METHOD /escaped-path" onto the body to serve. A route no entry matches answers 500
// with a message naming it, so a client reaching an undocumented route fails the test
// rather than reading a body it was not meant to see.
func newHarness(t *testing.T, routes map[string]string, opts ...forgeapi.Option) *harness {
	t.Helper()
	in := newInstance()
	maps.Copy(in.routes, routes)
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.EscapedPath()
		body := readAll(t, r)
		in.mu.Lock()
		if named := documentAt(key, body); named != "" {
			if _, ok := in.routes[named]; ok {
				key = named
			}
		}
		in.requests = append(in.requests, key)
		in.tokens = append(in.tokens, r.Header.Get("Authorization"))
		in.queries[key] = r.URL.Query()
		if body != "" {
			in.bodies[key] = body
			if strings.HasPrefix(key, documentRoute) {
				in.documents = append(in.documents, body)
			}
		}
		maps.Copy(w.Header(), in.headers)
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
	return newHarnessOver(t, in, opts...)
}

// newHarnessOver wires a client onto an instance a caller already built.
func newHarnessOver(t *testing.T, in *instance, opts ...forgeapi.Option) *harness {
	t.Helper()
	h := &harness{instance: in, spy: newSpy(), logs: &bytes.Buffer{}}
	base := []forgeapi.Option{
		forgeapi.WithWireTransport(in.server.Client().Transport),
		forgeapi.WithCredentialSource(testCredential{}),
		forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true),
		forgeapi.WithCounters(h.spy.counters()),
		forgeapi.WithLogger(slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))),
	}
	client, err := open(&forgeapi.Connection{WebBaseURL: in.server.URL}, time.Now, append(base, opts...)...)
	if err != nil {
		t.Fatalf("Setup: New(%q): %v", in.server.URL, err)
	}
	h.client = client
	return h
}

// newAnsweringHarness is [newRefusingHarness] answering header and body.
func newAnsweringHarness(t *testing.T, status int, header http.Header, body string) *harness {
	t.Helper()
	in := newInstance()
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
	return newHarnessOver(t, in)
}

func readAll(t *testing.T, r *http.Request) string {
	t.Helper()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(http.MaxBytesReader(nil, r.Body, 1<<20)); err != nil {
		t.Errorf("Setup: reading the request body of %s %s: %v", r.Method, r.URL.Path, err)
	}
	return buf.String()
}
