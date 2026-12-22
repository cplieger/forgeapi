package forgeapi_test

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

	"github.com/cplieger/forgeapi/v3"
)

// arrival is one request a fake recipient received.
type arrival struct {
	method, path, auth string
}

// recipient is a fake instance answering each path from routes (404 elsewhere)
// with header on every answer, recording what arrived.
type recipient struct {
	srv    *httptest.Server
	routes map[string]string
	header http.Header
	got    []arrival
	mu     sync.Mutex
}

func newRecipient(t *testing.T, header http.Header, routes map[string]string) *recipient {
	t.Helper()
	r := &recipient{routes: routes, header: header}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.got = append(r.got, arrival{req.Method, req.URL.EscapedPath(), req.Header.Get("Authorization")})
		r.mu.Unlock()
		maps.Copy(w.Header(), r.header)
		w.Header().Set("Content-Type", "application/json")
		body, ok := r.routes[req.Method+" "+req.URL.EscapedPath()]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			body = `{"message":"404 Not Found"}`
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Errorf("Setup: writing %s: %v", req.URL.Path, err)
		}
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *recipient) arrivals() []arrival {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.got)
}

func (r *recipient) paths() []string {
	var out []string
	for _, a := range r.arrivals() {
		out = append(out, a.method+" "+a.path)
	}
	return out
}

// fakeInstances is each fake server's instance identity, so every client of
// one server shares its accounts and no other server's.
var fakeInstances sync.Map

func fakeOpts(srv *httptest.Server) []forgeapi.Option {
	own, _ := fakeInstances.LoadOrStore(srv, forgeapi.FakeInstance())
	return []forgeapi.Option{
		own.(forgeapi.Option),
		forgeapi.WithWireTransport(srv.Client().Transport),
		forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true),
		forgeapi.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	}
}

// bearerSource counts its Token calls.
type bearerSource struct {
	calls *int
	mu    *sync.Mutex
}

func newBearerSource() bearerSource { return bearerSource{calls: new(int), mu: new(sync.Mutex)} }

func (s bearerSource) Token(context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	*s.calls++
	return "derived-token", nil
}
func (bearerSource) Kind() forgeapi.CredKind   { return forgeapi.CredKindStatic }
func (bearerSource) State() forgeapi.CredState { return forgeapi.CredValid }

func TestADerivedRootUnderAMountIsFrozenAtTheWitnessedFamilysRoot(t *testing.T) {
	cases := []struct {
		name   string
		header http.Header
		routes map[string]string
		walk   []string
		root   string
		family forgeapi.Family
	}{
		{
			name:   "gitlab",
			header: http.Header{"X-Gitlab-Meta": {`{"cid":"x"}`}},
			routes: map[string]string{
				"GET /forge/api/v4/metadata": `{"version":"17.0.0"}`,
				"GET /forge/api/v4/user":     `{"id":7,"username":"someone"}`,
			},
			walk:   []string{"GET /forge/api/v4/metadata"},
			root:   "/forge/api/v4",
			family: forgeapi.FamilyGitLab,
		},
		{
			name:   "ghes",
			header: http.Header{"X-Github-Request-Id": {"ABCD:1234"}},
			routes: map[string]string{
				"GET /forge/api/v3/meta":     `{"installed_version":"3.19.0"}`,
				"GET /forge/api/v3/versions": `["2026-03-10"]`,
				"GET /forge/api/v3/user":     `{"id":7,"login":"someone"}`,
			},
			walk:   []string{"GET /forge/api/v4/metadata", "GET /forge/api/v3/meta", "GET /forge/api/v3/versions"},
			root:   "/forge/api/v3",
			family: forgeapi.FamilyGitHub,
		},
		{
			name: "gitea",
			routes: map[string]string{
				"GET /forge/api/v1/version":      `{"version":"1.22.0"}`,
				"GET /forge/swagger.v1.json":     giteaDocument,
				"GET /forge/api/v1/settings/api": `{"max_response_items":50}`,
				"GET /forge/api/v1/user":         `{"id":7,"login":"someone"}`,
			},
			walk:   []string{"GET /forge/api/v4/metadata", "GET /forge/api/v3/meta", "GET /forge/api/v1/version", "GET /forge/swagger.v1.json", "GET /forge/api/v1/settings/api"},
			root:   "/forge/api/v1",
			family: forgeapi.FamilyGitea,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newRecipient(t, tc.header, tc.routes)
			client, err := forgeapi.Open(t.Context(), forgeapi.Connection{WebBaseURL: fake.srv.URL + "/forge", Credential: newBearerSource()}, fakeOpts(fake.srv)...)
			if err != nil {
				t.Fatalf("Open = %v, want a client", err)
			}
			defer client.Close()
			caps := client.Caps()
			if got := caps.Family; got != tc.family {
				t.Fatalf("Open = family %v, want %v", got, tc.family)
			}
			walked := fake.paths()
			if !slices.Equal(walked, tc.walk) {
				t.Errorf("the walk sent %q, want %q", walked, tc.walk)
			}
			if _, err := client.Whoami(t.Context()); err != nil {
				t.Fatalf("Whoami = %v", err)
			}
			after := fake.paths()[len(walked):]
			if len(after) == 0 || after[len(after)-1] != "GET "+tc.root+"/user" {
				t.Errorf("the first application read sent %q, want it to end at GET %s/user, the frozen root", after, tc.root)
			}
			for _, p := range after {
				if !strings.HasPrefix(strings.Fields(p)[1], tc.root+"/") {
					t.Errorf("after Open the client sent %s, outside the frozen root %s", p, tc.root)
				}
			}
			for _, p := range fake.paths() {
				if !strings.HasPrefix(strings.Fields(p)[1], "/forge/") {
					t.Errorf("the client sent %s, outside the mount /forge", p)
				}
			}
		})
	}
}

func TestASplitHostGitLabPostsItsDocumentToTheAPIHost(t *testing.T) {
	web := newRecipient(t, nil, nil)
	api := newRecipient(t, http.Header{"X-Gitlab-Meta": {`{"cid":"x"}`}, "X-Next-Page": {""}}, map[string]string{
		"POST /api/graphql":              `{"data":{"group":null,"user":{"id":"gid://gitlab/User/456"},"queryComplexity":{"score":1,"limit":250}}}`,
		"GET /api/v4/users/456/projects": `[]`,
	})
	conn := pin(forgeapi.Connection{WebBaseURL: web.srv.URL, APIBaseURL: api.srv.URL + "/api/v4", Credential: newBearerSource()}, forgeapi.FamilyGitLab)
	client, err := forgeapi.Open(t.Context(), conn, fakeOpts(api.srv)...)
	if err != nil {
		t.Fatalf("Open = %v", err)
	}
	defer client.Close()
	if _, err := client.ListRepos(t.Context(), forgeapi.WithOwner("123")); err != nil {
		t.Fatalf("ListRepos(WithOwner(123)) = %v", err)
	}
	got := api.arrivals()
	want := []arrival{{"POST", "/api/graphql", "Bearer derived-token"}, {"GET", "/api/v4/users/456/projects", "Bearer derived-token"}}
	if !slices.Equal(got, want) {
		t.Errorf("the API host received %+v, want %+v", got, want)
	}
	if n := len(web.arrivals()); n != 0 {
		t.Errorf("the web host received %d requests, want none: %+v", n, web.arrivals())
	}
}

func TestAGitLabAPIBaseNotEndingInAPIv4IsRefused(t *testing.T) {
	web := newRecipient(t, nil, nil)
	api := newRecipient(t, http.Header{"X-Gitlab-Meta": {`{"cid":"x"}`}}, map[string]string{
		"GET /gitlab/metadata": `{"version":"17.0.0"}`,
	})
	unpinned := forgeapi.Connection{WebBaseURL: web.srv.URL, APIBaseURL: api.srv.URL + "/gitlab", Credential: newBearerSource()}
	pinned := pin(unpinned, forgeapi.FamilyGitLab)
	opts := fakeOpts(api.srv)

	if _, err := forgeapi.DestinationOf(pinned, opts...); !isCode(err, forgeapi.CodeConnectionInvalid) {
		t.Errorf("DestinationOf(pinned) = %v, want %s", err, forgeapi.CodeConnectionInvalid)
	}
	if _, err := forgeapi.Open(t.Context(), pinned, opts...); !isCode(err, forgeapi.CodeConnectionInvalid) {
		t.Errorf("Open(pinned) = %v, want %s", err, forgeapi.CodeConnectionInvalid)
	}
	if n := len(api.arrivals()) + len(web.arrivals()); n != 0 {
		t.Fatalf("the pinned refusals sent %d requests, want none", n)
	}

	if _, err := forgeapi.DestinationOf(unpinned, opts...); err != nil {
		t.Errorf("DestinationOf(unpinned) = %v, want a destination: the family is not known before the witness", err)
	}
	if _, err := forgeapi.Open(t.Context(), unpinned, opts...); !isCode(err, forgeapi.CodeConnectionInvalid) {
		t.Errorf("Open(unpinned) = %v, want %s on the GitLab witness", err, forgeapi.CodeConnectionInvalid)
	}
	if got, want := api.paths(), []string{"GET /gitlab/metadata"}; !slices.Equal(got, want) {
		t.Errorf("the API host received %q, want %q and nothing after it", got, want)
	}
	if n := len(web.arrivals()); n != 0 {
		t.Errorf("the web host received %d requests, want none", n)
	}
}

func TestAnUnpinnedAPIBaseOffAPIv4OpensAsGitea(t *testing.T) {
	fake := newRecipient(t, nil, map[string]string{
		"GET /gitea/version":   `{"version":"1.22.0"}`,
		"GET /swagger.v1.json": giteaDocument,
	})
	client, err := forgeapi.Open(t.Context(), forgeapi.Connection{WebBaseURL: fake.srv.URL, APIBaseURL: fake.srv.URL + "/gitea", Credential: newBearerSource()}, fakeOpts(fake.srv)...)
	if err != nil {
		t.Fatalf("Open = %v, want a Gitea client", err)
	}
	defer client.Close()
	caps := client.Caps()
	if got := caps.Product; got != forgeapi.ProductGitea {
		t.Errorf("Open = product %v, want %v", got, forgeapi.ProductGitea)
	}
}

func isCode(err error, code string) bool {
	var fe *forgeapi.Error
	return errors.As(err, &fe) && fe.Code == code
}
