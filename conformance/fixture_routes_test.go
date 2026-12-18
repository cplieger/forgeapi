package conformance

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/spec"
)

func TestAFixtureRefusesARouteDeclaringWhatItsAnswerIgnores(t *testing.T) {
	for name, w := range map[string]wire{
		"text beside a body":   {Method: http.MethodGet, Path: "/x", Status: http.StatusOK, Text: "a", Body: json.RawMessage(`{}`)},
		"text on a 204":        {Method: http.MethodDelete, Path: "/x", Status: http.StatusNoContent, Text: "a"},
		"accept on a document": {GraphQL: true, Status: http.StatusOK, Accept: "application/json", Body: json.RawMessage(`{}`)},
		"text on a document":   {GraphQL: true, Status: http.StatusOK, Text: "a"},
	} {
		if err := (fixture{path: "f.json", Routes: []wire{w}}).checkRoutes(); err == nil {
			t.Errorf("checkRoutes(%s) = nil, want the route refused", name)
		}
	}
	ok := fixture{path: "f.json", Routes: []wire{
		{Method: http.MethodGet, Path: "/x", Status: http.StatusOK, Text: "a", Accept: "application/vnd.github.sha"},
		{Method: http.MethodDelete, Path: "/x", Status: http.StatusNoContent, Body: json.RawMessage(`null`)},
	}}
	if err := ok.checkRoutes(); err != nil {
		t.Errorf("checkRoutes(a text route and a 204) = %v, want both taken", err)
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
