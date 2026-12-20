package seam

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestAMuxKeepsAndCountsEveryRouteItServes(t *testing.T) {
	m := new(Mux)
	m.HandleFunc("POST /repos/{owner}/{repo}/tags/{$}", func(http.ResponseWriter, *http.Request) {})
	m.HandleFunc("GET /repos/{owner}/{repo}", func(http.ResponseWriter, *http.Request) {})
	m.HandleFunc("GET /user", func(http.ResponseWriter, *http.Request) {})
	m.Miss(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	if method, path := Fill("POST /repos/{owner}/{repo}/tags/{$}", map[string]string{"owner": "example"}); method != http.MethodPost || path != "/repos/example/1/tags/" {
		t.Errorf("Fill = %s %s, want POST /repos/example/1/tags/: each unnamed wildcard 1, the end anchor dropped", method, path)
	}
	// Under reads a map, whose order varies by call, so 20 calls make an
	// unsorted answer very likely to show.
	want := []string{"GET /repos/{owner}/{repo}", "POST /repos/{owner}/{repo}/tags/{$}"}
	for range 20 {
		if got := m.Under("/repos/"); !slices.Equal(got, want) {
			t.Errorf("Under(/repos/) = %q, want %q", got, want)
			break
		}
	}
	for _, pattern := range m.Under("") {
		method, path := Fill(pattern, map[string]string{"owner": "example"})
		m.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), method, path, http.NoBody))
		if n := m.Reached(pattern); n != 1 {
			t.Errorf("%s %s reached %s %d times, want once", method, path, pattern, n)
		}
	}
	if n := m.Served(); n != 3 {
		t.Errorf("Served after one request on each route = %d, want 3", n)
	}
	missed := httptest.NewRecorder()
	m.ServeHTTP(missed, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/gone", http.NoBody))
	if missed.Code != http.StatusTeapot || m.Served() != 4 {
		t.Errorf("a request no route matches = %d, served %d in all, want the miss handler's 418 and 4", missed.Code, m.Served())
	}
	for _, pattern := range m.Under("") {
		if n := m.Reached(pattern); n != 1 {
			t.Errorf("after the miss %s reached %d times, want once", pattern, n)
		}
	}
}

func TestAMuxRefusesARouteWithNoMethodOrNoRootedPath(t *testing.T) {
	for _, pattern := range []string{"/repos/{owner}", "GET repos", "GET example.com/repos", "\t /repos/{owner}", "get /repos/{owner}"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("HandleFunc(%q) registered a route", pattern)
				}
			}()
			new(Mux).HandleFunc(pattern, func(http.ResponseWriter, *http.Request) {})
		}()
	}
}
