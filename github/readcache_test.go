package github

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v4"
)

func openCached(t *testing.T, srv *httptest.Server, opts ...forgeapi.Option) *Client {
	t.Helper()
	c, err := New(forgeapi.Connection{WebBaseURL: srv.URL, APIBaseURL: srv.URL}, append([]forgeapi.Option{
		forgeapi.WithWireTransport(srv.Client().Transport), forgeapi.WithCredentialSource(testCredential{}),
		forgeapi.WithPlaintextHTTP(true), forgeapi.WithPrivateAddresses(true),
	}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// githubLike answers as GitHub was measured to: an ETag over the body alone (two
// answers with one body and different Link headers carried one ETag), and a 304
// carrying neither Link nor X-OAuth-Scopes (spec.Revalidations).
type githubLike struct {
	pages  map[string]string
	link   map[string]string
	scopes string
	sent   []http.Header
	mu     sync.Mutex
}

func (g *githubLike) set(f func(*githubLike)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	f(g)
}

func (g *githubLike) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sent = append(g.sent, r.Header.Clone())
	w.Header().Set(headerRequestID, "C0DE:1")
	w.Header().Set("X-RateLimit-Remaining", "4000")
	w.Header().Set("X-RateLimit-Reset", "4102444800")
	body := `{"login":"octo"}`
	page := r.URL.Query().Get(keyPage)
	if strings.HasSuffix(r.URL.Path, "/labels") {
		body = g.pages[page]
	}
	sum := sha256.Sum256([]byte(body))
	tag := `W/"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("ETag", tag)
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if l := g.link[page]; l != "" && strings.HasSuffix(r.URL.Path, "/labels") {
		w.Header().Set(headerLink, l)
	}
	w.Header().Set("X-OAuth-Scopes", g.scopes)
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}

// GitHub's 304 to GET /user carries no X-OAuth-Scopes, and the scopes of a classic
// token can change while its /user body does not. Whoami therefore reads them fresh
// on every call, sent with no validator.
func TestWhoamiReportsTheScopesTheTokenHoldsNow(t *testing.T) {
	g := &githubLike{scopes: "repo"}
	srv := httptest.NewServer(g)
	defer srv.Close()
	cached := openCached(t, srv)
	if _, err := cached.Whoami(t.Context()); err != nil {
		t.Fatal(err)
	}
	g.set(func(g *githubLike) { g.scopes = "repo, workflow" })
	got, err := cached.Whoami(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Scopes) != 2 || got.Scopes[1] != "workflow" {
		t.Errorf("Whoami after the token's scopes changed = %v, want [repo workflow]", got.Scopes)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, h := range g.sent {
		if v := h.Get("If-None-Match"); v != "" {
			t.Errorf("identity read %d carried If-None-Match %q, want none", i+1, v)
		}
	}
}
