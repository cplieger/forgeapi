package forgeapi

import (
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

// ownerForge is a fake instance serving paged lists: each paged route answers
// its pages by the page query, and its next-page signal in the product's own
// form; every other route answers its fixed body or 500.
type ownerForge struct {
	pages   map[string][]string
	fixed   map[string]string
	status  map[string]int
	headers map[string]http.Header
	// next writes the signal that a page after page of pages exists.
	next    func(h http.Header, page int)
	sent    []string
	queries []url.Values
	mu      sync.Mutex
}

func newOwnerForge(next func(h http.Header, page int)) *ownerForge {
	return &ownerForge{pages: map[string][]string{}, fixed: map[string]string{}, status: map[string]int{}, headers: map[string]http.Header{}, next: next}
}

func (f *ownerForge) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.EscapedPath()
		f.mu.Lock()
		f.sent = append(f.sent, key)
		f.queries = append(f.queries, r.URL.Query())
		pages, paged := f.pages[key]
		body, fixed := f.fixed[key]
		code := f.status[key]
		maps.Copy(w.Header(), f.headers[key])
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if paged {
			page, err := strconv.Atoi(r.URL.Query().Get("page"))
			body = "[]"
			if err == nil && page >= 1 && page <= len(pages) {
				body = pages[page-1]
				if page < len(pages) {
					f.next(w.Header(), page)
				}
			}
		} else if !fixed {
			code, body = http.StatusInternalServerError, `{"message":"no route for `+key+`"}`
		}
		gitlabLastPage(w.Header(), r, body)
		if code != 0 {
			w.WriteHeader(code)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Errorf("Setup: writing %s: %v", key, err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (f *ownerForge) set(route string, pages ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pages[route] = pages
}

// query is the query of the last request to route.
func (f *ownerForge) query(route string) url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, sent := range slices.Backward(f.sent) {
		if sent == route {
			return f.queries[i]
		}
	}
	return nil
}

const (
	githubOrgsRoute     = "GET /api/v3/user/orgs"
	githubInstallsRoute = "GET /api/v3/user/installations"
	gitlabGroupsRoute   = "GET /api/v4/groups"
	giteaUserRoute      = "GET /api/v1/user"
	giteaOrgsRoute      = "GET /api/v1/user/orgs"
	ownerUserBody       = `{"id":42,"login":"example-user","html_url":"https://forge.example/example-user"}`
	gitlabCurrentBody   = `{"data":{"currentUser":{"webUrl":"https://forge.example/example-user","namespace":{"id":"gid://gitlab/Namespaces::UserNamespace/42","fullPath":"example-user"}}}}`
)

func githubOwnerForge() *ownerForge {
	f := newOwnerForge(func(h http.Header, page int) {
		h.Set("Link", `<https://forge.example/next?page=`+strconv.Itoa(page+1)+`>; rel="next"`)
	})
	f.fixed[githubUserRoute] = ownerUserBody
	f.fixed[githubVersionsRoute] = githubServedVersions
	return f
}

// ownerClient opens product's client over f with src and opts.
func ownerClient(t *testing.T, product string, f *ownerForge, src CredentialSource, opts ...Option) *Client {
	t.Helper()
	return ownerClientOn(t, product, f.serve(t), src, opts...)
}

// ownerClientOn opens product's client over srv.
func ownerClientOn(t *testing.T, product string, srv *httptest.Server, src CredentialSource, opts ...Option) *Client {
	t.Helper()
	base := []Option{WithWireTransport(srv.Client().Transport), WithPlaintextHTTP(true), WithPrivateAddresses(true)}
	conn := &Connection{WebBaseURL: srv.URL, Credential: src}
	var d driver
	var err error
	switch product {
	case "github":
		d, err = githubOpen(conn, time.Now, append(base, opts...)...)
	case "gitlab":
		d, err = gitlabOpen(conn, time.Now, append(base, opts...)...)
	default:
		var g *giteaClient
		g, err = giteaOpen(conn, time.Now, append(base, opts...)...)
		if g != nil {
			g.maxItems = giteaTestMaxItems
		}
		d = g
	}
	if err != nil {
		t.Fatalf("Setup: open %s: %v", product, err)
	}
	return &Client{d: d}
}

// asError ends the case on any error but this library's *Error, nil
// included, since every caller's later checks read the Error.
func asError(t *testing.T, err error) *Error {
	t.Helper()
	fe, ok := errors.AsType[*Error](errOf(err))
	if !ok {
		t.Fatalf("error %v (%T), want this library's *Error", err, err)
	}
	return fe
}

const (
	githubVersionsBody = `["2026-03-10"]`
	gitlabLookupRoute  = gitlabDocumentRoute + " OwnerLookup"
)
