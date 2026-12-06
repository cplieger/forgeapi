package conformance

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/forgeapi/v4"
	"github.com/cplieger/forgeapi/v4/internal/spec"
)

// clientAt is one connection to an instance this suite stood up, at the web base
// and the API base given, built with the family's constructor as every offline
// case's client is.
func clientAt(t *testing.T, p spec.Product, srv *httptest.Server, web, api string) *forgeapi.Client {
	t.Helper()
	client, err := guard(func() (*forgeapi.Client, error) {
		return newClient(p, forgeapi.Connection{WebBaseURL: web, APIBaseURL: api}, offlineOptions(srv)...)
	})
	if err != nil {
		t.Fatalf("Setup: %s client at %s: %v", p, api, err)
	}
	return client
}

// A continuation names the connection that minted it, so the same list on another
// instance of the same product, whose listing is another collection although the
// repository, the state, the scope and the bound are spelled the same, refuses it.
func TestAPageNumberedContinuationOnAnotherInstanceOfTheProductIsRefused(t *testing.T) {
	for _, p := range spec.Products {
		for _, e := range pageNumberedLists(t, p) {
			t.Run(caseName(e), func(t *testing.T) {
				s := canonicalSubject(p)
				began := newPagedInstance(t, p, mintedRows, 50)
				next := mintContinuation(t, e, pagedClient(t, p, began.serve(t)), began, s)

				elsewhere := newPagedInstance(t, p, mintedRows, 50)
				_, window, err := callList(t, e, pagedClient(t, p, elsewhere.serve(t)), elsewhere.rec, s,
					forgeapi.WithPageBound(mintBound), forgeapi.WithAfter(next))
				checkCursorRefused(t, e.Method+" on another "+string(p)+" instance", err, elsewhere.listRequests(window))
			})
		}
	}
}

// relativeRoots are two roots one host serves two instances under.
var relativeRoots = [2]string{"/first", "/second"}

// twoRootsOneHost serves one paged instance under each of the two relative roots of
// one host, which share a scheme, a host and a port.
func twoRootsOneHost(t *testing.T, pi *pagedInstance) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	for _, root := range relativeRoots {
		mux.Handle(root+"/", http.StripPrefix(root, pi.handler(t)))
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// A connection is its API base, path included, so two instances one host serves
// under two relative roots are two connections, and a continuation minted under one
// root is refused under the other while it resumes under its own.
func TestAPageNumberedContinuationUnderAnotherRelativeRootOfOneHostIsRefused(t *testing.T) {
	for _, p := range spec.Products {
		for _, e := range pageNumberedLists(t, p) {
			t.Run(caseName(e), func(t *testing.T) {
				s := canonicalSubject(p)
				pi := newPagedInstance(t, p, mintedRows, 50)
				srv := twoRootsOneHost(t, pi)
				at := func(root string) *forgeapi.Client {
					return clientAt(t, p, srv, srv.URL+root, srv.URL+root+apiRoot(p))
				}
				next := mintContinuation(t, e, at(relativeRoots[0]), pi, s)

				_, window, err := callList(t, e, at(relativeRoots[1]), pi.rec, s, forgeapi.WithPageBound(mintBound), forgeapi.WithAfter(next))
				checkCursorRefused(t, e.Method+" on "+string(p)+" under "+relativeRoots[1]+", minted under "+relativeRoots[0], err, pi.listRequests(window))

				_, window, err = callList(t, e, at(relativeRoots[0]), pi.rec, s, forgeapi.WithPageBound(mintBound), forgeapi.WithAfter(next))
				pages := pi.listRequests(window)
				if err != nil || len(pages) == 0 || pages[0].query.Get("page") != "2" {
					t.Errorf("%s on %s under %s, resuming its own continuation = error %v, sent [%s], want the second page", e.Method, p, relativeRoots[0], err, describeRequests(window))
				}
			})
		}
	}
}
