package forgeapi

import (
	"bytes"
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
)

// The canonical subject these tests address. The selector is NESTED, which is this
// family's own shape and the one an owner-and-name reading of a path silently gets
// wrong: two separators have to survive as one encoded path segment.
const (
	gitlabTestSelector = "example/group/example"
	gitlabTestEncoded  = "example%2Fgroup%2Fexample"
	gitlabTestToken    = "unit-placeholder"
)

// gitlabInstance is one test's stand-in for a GitLab instance: the requests that arrived,
// the credential each carried, the bodies of the mutations and the documents that
// were posted.
type gitlabInstance struct {
	// own is the instance identity every client of it takes, from
	// [FakeInstance].
	own       Option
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

// gitlabNewInstance is an instance with nothing recorded and no answer header set.
func gitlabNewInstance() *gitlabInstance {
	return &gitlabInstance{
		own:      FakeInstance(),
		headers:  http.Header{},
		bodies:   map[string]string{},
		queries:  map[string]url.Values{},
		routes:   map[string]string{},
		statuses: map[string]int{},
	}
}

// status sets the status one route answers, so an error-mapping cell is driven end to
// end rather than only at the mapper.
func (in *gitlabInstance) status(route string, code int) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.statuses[route] = code
}

// answerHeader sets a response header this instance carries on every later answer,
// which is how the budget signal, the continuation and the family witness are put on
// the wire.
func (in *gitlabInstance) answerHeader(name, value string) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.headers.Set(name, value)
}

// count is how many requests arrived, which is what a published price is measured
// against.
func (in *gitlabInstance) count() int {
	in.mu.Lock()
	defer in.mu.Unlock()
	return len(in.requests)
}

// gitlabSpy is the counter set a test installs, recording every event by name so an
// assertion names the counter rather than a call site.
type gitlabSpy struct {
	fired map[string]int
	mu    sync.Mutex
}

func gitlabNewSpy() *gitlabSpy { return &gitlabSpy{fired: map[string]int{}} }

func (s *gitlabSpy) fire(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fired[name]++
}

// counters is the seam this library publishes, with every field wired to the spy.
func (s *gitlabSpy) counters() Counters {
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

// gitlabHarness is what every test here drives: a client, the instance behind it, the
// counters it fires and the lines it logs.
type gitlabHarness struct {
	client   *Client
	driver   *gitlabClient
	instance *gitlabInstance
	spy      *gitlabSpy
	logs     *bytes.Buffer
}

// gitlabDocumentRoute is the key a posted document is recorded under, since this product's
// GraphQL endpoint sits beside the versioned REST root rather than under it.
const gitlabDocumentRoute = "POST /api/graphql"

// gitlabDocumentAt is the route key of one named document, the document route followed by
// the operation name, which a test registers to answer that document apart from the
// others; it is recorded under that key where registered, and empty for any other
// request.
func gitlabDocumentAt(key, body string) string {
	var request struct {
		Name string `json:"operationName"`
	}
	if key != gitlabDocumentRoute || json.Unmarshal([]byte(body), &request) != nil || request.Name == "" {
		return ""
	}
	return gitlabDocumentRoute + " " + request.Name
}

// gitlabNewHarness builds a client over an httptest server answering from routes, which map
// "METHOD /escaped-path" onto the body to serve. A route no entry matches answers 500
// with a message naming it, so a client reaching an undocumented route fails the test
// rather than reading a body it was not meant to see.
func gitlabNewHarness(t *testing.T, routes map[string]string, opts ...Option) *gitlabHarness {
	t.Helper()
	in := gitlabNewInstance()
	maps.Copy(in.routes, routes)
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.EscapedPath()
		body := gitlabReadAll(t, r)
		in.mu.Lock()
		if named := gitlabDocumentAt(key, body); named != "" {
			if _, ok := in.routes[named]; ok {
				key = named
			}
		}
		in.requests = append(in.requests, key)
		in.tokens = append(in.tokens, r.Header.Get("Authorization"))
		in.queries[key] = r.URL.Query()
		if body != "" {
			in.bodies[key] = body
			if strings.HasPrefix(key, gitlabDocumentRoute) {
				in.documents = append(in.documents, body)
			}
		}
		maps.Copy(w.Header(), in.headers)
		answer, ok := in.routes[key]
		code := in.statuses[key]
		in.mu.Unlock()
		gitlabLastPage(w.Header(), r, answer)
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
	return gitlabNewHarnessOver(t, in, opts...)
}

// gitlabLastPage gives a GitLab list answer the last-page signal GitLab's
// offset writer sends, a blank X-Next-Page
// (lib/gitlab/pagination/offset_header_builder.rb), where the test set
// neither paging field itself.
func gitlabLastPage(h http.Header, r *http.Request, answer string) {
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v4/") && strings.HasPrefix(answer, "[") &&
		h.Values("X-Next-Page") == nil && h.Values("Link") == nil {
		h.Set("X-Next-Page", "")
	}
}

// gitlabNewHarnessOver wires a client onto an instance a caller already built.
func gitlabNewHarnessOver(t *testing.T, in *gitlabInstance, opts ...Option) *gitlabHarness {
	t.Helper()
	h := &gitlabHarness{instance: in, spy: gitlabNewSpy(), logs: &bytes.Buffer{}}
	base := []Option{
		in.own,
		WithWireTransport(in.server.Client().Transport),
		WithPlaintextHTTP(true),
		WithPrivateAddresses(true),
		WithCounters(h.spy.counters()),
		WithLogger(slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))),
	}
	opts = append(base, opts...)
	client, err := gitlabOpen(staticConn(t, Connection{WebBaseURL: in.server.URL}, gitlabTestToken, opts...), time.Now, opts...)
	if err != nil {
		t.Fatalf("Setup: New(%q): %v", in.server.URL, err)
	}
	h.client, h.driver = &Client{d: client}, client
	return h
}

// gitlabNewAnsweringHarness is [newRefusingHarness] answering header and body.
func gitlabNewAnsweringHarness(t *testing.T, status int, header http.Header, body string) *gitlabHarness {
	t.Helper()
	in := gitlabNewInstance()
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
	return gitlabNewHarnessOver(t, in)
}

func gitlabReadAll(t *testing.T, r *http.Request) string {
	t.Helper()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(http.MaxBytesReader(nil, r.Body, 1<<20)); err != nil {
		t.Errorf("Setup: reading the request body of %s %s: %v", r.Method, r.URL.Path, err)
	}
	return buf.String()
}

// gitlabAsError reports whether err is the root's error, as an exported method answers it.
func gitlabAsError(err error, out **Error) bool {
	fe, ok := err.(*Error)
	if ok {
		*out = fe
	}
	return ok
}
