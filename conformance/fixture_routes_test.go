package conformance

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/spec"
)

func TestAFixtureRefusesARouteDeclaringWhatItsAnswerIgnores(t *testing.T) {
	text, empty := "a", ""
	for name, w := range map[string]wire{
		"text beside a body":     {Method: http.MethodGet, Path: "/x", Status: http.StatusOK, Text: &text, Body: json.RawMessage(`{}`)},
		"an empty text":          {Method: http.MethodGet, Path: "/x", Status: http.StatusOK, Text: &empty},
		"text on a 204":          {Method: http.MethodDelete, Path: "/x", Status: http.StatusNoContent, Text: &text},
		"body on a 204":          {Method: http.MethodDelete, Path: "/x", Status: http.StatusNoContent, Body: json.RawMessage(`{}`)},
		"a negative repeat":      {Method: http.MethodGet, Path: "/x", Status: http.StatusOK, Body: json.RawMessage(`{}`), Repeat: -1},
		"accept on a document":   {GraphQL: true, Status: http.StatusOK, Accept: "application/json", Body: json.RawMessage(`{}`)},
		"text on a document":     {GraphQL: true, Status: http.StatusOK, Text: &text},
		"paths on a document":    {GraphQL: true, Status: http.StatusOK, Paths: []string{"/x"}, Body: json.RawMessage(`{}`)},
		"a method on a document": {GraphQL: true, Method: http.MethodPost, Status: http.StatusOK, Body: json.RawMessage(`{}`)},
		"a path on a document":   {GraphQL: true, Path: "/graphql", Status: http.StatusOK, Body: json.RawMessage(`{}`)},
		"a route with no method": {Path: "/x", Status: http.StatusOK, Body: json.RawMessage(`{}`)},
		"a route with no path":   {Method: http.MethodGet, Status: http.StatusOK, Body: json.RawMessage(`{}`)},
	} {
		if err := (fixture{path: "f.json", Routes: []wire{w}}).checkRoutes(); err == nil {
			t.Errorf("checkRoutes(%s) = nil, want the route refused", name)
		}
	}
	ok := fixture{path: "f.json", Routes: []wire{
		{Method: http.MethodGet, Path: "/x", Status: http.StatusOK, Text: &text, Accept: "application/vnd.github.sha"},
		{Method: http.MethodDelete, Path: "/x", Status: http.StatusNoContent, Body: json.RawMessage(`null`)},
		{Method: http.MethodDelete, Path: "/y", Status: http.StatusNoContent},
	}}
	if err := ok.checkRoutes(); err != nil {
		t.Errorf("checkRoutes(a text route and two 204s) = %v, want all taken", err)
	}
}

func TestAFixtureNamingAnUnknownKeyIsRefused(t *testing.T) {
	const route = `"method": "GET", "path": "/x", "status": 200, "body": {}`
	if _, err := decodeFixture("f.json", []byte(`{"//": "cut from a capture, read 2026-12-18", "routes": [{`+route+`}]}`)); err != nil {
		t.Errorf("decodeFixture(a known route) = %v, want it taken", err)
	}
	for name, b := range map[string]string{
		"a misspelled route key": `{"//": "cut from a capture, read 2026-12-18", "routes": [{` + route + `, "acept": "a"}]}`,
		"an unknown fixture key": `{"//": "cut from a capture, read 2026-12-18", "note": "x", "routes": [{` + route + `}]}`,
		"a second value":         `{"//": "cut from a capture, read 2026-12-18", "routes": [{` + route + `}]} {}`,
	} {
		if _, err := decodeFixture("f.json", []byte(b)); err == nil {
			t.Errorf("decodeFixture(%s) = nil, want it refused", name)
		}
	}
}

// A declared route whose uses are spent is a miss, never the witness's answer
// for the same path, on the offline server and on the revalidating one.
func TestASpentDeclaredRouteIsAMissNotAWitness(t *testing.T) {
	f := fixture{path: "f.json", Routes: []wire{
		{Method: http.MethodGet, Path: "/api/v1/version", Status: http.StatusOK, Body: json.RawMessage(`{"version":"1.27.0"}`)},
	}}
	offline, _ := newFixtureServer(t, spec.Gitea, f)
	revalidating, _, _ := newRevalidatingServer(t, spec.Gitea, f)
	for name, base := range map[string]string{"offline": offline.URL, "revalidating": revalidating.URL} {
		var got []string
		for range 2 {
			resp, err := http.Get(base + "/api/v1/version")
			if err != nil {
				t.Fatalf("GET /api/v1/version: %v", err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			got = append(got, strconv.Itoa(resp.StatusCode)+" "+string(body))
		}
		if !strings.Contains(got[0], "1.27.0") || !strings.HasPrefix(got[1], "500 ") {
			t.Errorf("the %s server answered %q, want the declared answer once, then the miss's 500, never the witness", name, got)
		}
	}
}

// A document route whose uses are spent declares the next document, as a
// spent REST route declares its path, so neither is the witness's.
func TestASpentDocumentRouteStillDeclaresTheDocument(t *testing.T) {
	f := fixture{path: "f.json", Routes: []wire{{GraphQL: true, Status: http.StatusOK, Body: json.RawMessage(`{"data":{}}`)}}}
	rec := &recorder{spent: make([]int, len(f.Routes))}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/graphql", http.NoBody)
	body := []byte(`{"query":"query Q { viewer { login } }"}`)
	for _, want := range []selection{answered, declared} {
		if _, how := rec.take(f, req, body); how != want {
			t.Errorf("take(a document) = %d, want %d", how, want)
		}
	}
}

// A declared route its accept refuses is a miss, never the witness's answer
// for the same path.
func TestADeclaredRouteItsAcceptRefusesIsAMissNotAWitness(t *testing.T) {
	f := fixture{path: "f.json", Routes: []wire{
		{Method: http.MethodGet, Path: "/api/v1/version", Status: http.StatusOK, Accept: "application/vnd.example", Body: json.RawMessage(`{"version":"1.27.0"}`)},
	}}
	srv, rec := newFixtureServer(t, spec.Gitea, f)
	resp, err := http.Get(srv.URL + "/api/v1/version")
	if err != nil {
		t.Fatalf("GET /api/v1/version: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError || strings.Contains(string(body), "1.22.0") {
		t.Errorf("GET /api/v1/version without the declared accept = %d %s, want the miss's 500, not the witness", resp.StatusCode, body)
	}
	if misses := rec.misses(); len(misses) != 1 {
		t.Errorf("the server recorded misses %v, want the one request", misses)
	}
}
