package gitea

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v4"
)

// detectServer answers the two reads detection makes and nothing else: the version
// body, with the header a product would name itself with where the case sets one, and
// the API document the case supplies, which it can withhold entirely as an instance
// with the document switched off does.
func detectServer(t *testing.T, version, header, document string) *instance {
	t.Helper()
	in := newInstance()
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.EscapedPath()
		in.mu.Lock()
		in.requests = append(in.requests, r.Method+" "+path)
		in.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case path == "/api/v1/version":
			if header != "" {
				w.Header().Set(header, "1.27.0")
			}
			if _, err := w.Write([]byte(`{"version":"` + version + `"}`)); err != nil {
				t.Errorf("Setup: writing the version body: %v", err)
			}
		case path == "/swagger.v1.json" && document != "":
			if _, err := w.Write([]byte(document)); err != nil {
				t.Errorf("Setup: writing the document: %v", err)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
			if _, err := w.Write([]byte(`{"message":"not found"}`)); err != nil {
				t.Errorf("Setup: writing the absence of %s: %v", path, err)
			}
		}
	}))
	t.Cleanup(in.server.Close)
	return in
}

// Setup reads the instance's stated maximum only once the family is established, so
// a server setup refuses as undetected is never asked for its settings: every route
// below detection is one family's, the settings route included.
func TestSetupAsksAServerItRefusesAsUndetectedForNoSettings(t *testing.T) {
	h := newHarnessOver(t, detectServer(t, "1.27.0", "", anonymousDoc), time.Now)
	h.client.maxItems = 0

	_, err := h.client.ConnectionCaps(t.Context())
	var fe *forgeapi.Error
	if !asForgeError(err, &fe) || fe.Code != forgeapi.CodeFamilyUndetected {
		t.Fatalf("Setup: ConnectionCaps on a server naming no product = %v, want code %q", err, forgeapi.CodeFamilyUndetected)
	}
	if sent := h.instance.arrived(); slices.Contains(sent, "GET /api/v1"+settingsPath) {
		t.Errorf("ConnectionCaps on a server it refused as undetected sent %v, want no settings read: the family was never established", sent)
	}
}

const settingsRoute = "GET /api/v1" + settingsPath

func TestAConnectionHoldingNoMaximumReadsTheInstancesOwnBeforeItsFirstPage(t *testing.T) {
	h := newHarness(t, map[string]string{
		settingsRoute:  `{"max_response_items":7}`,
		userReposRoute: "[" + repoRow + "]",
	})
	h.client.maxItems = 0
	// A bound on each call, so a resolution owner left held fails the case rather
	// than hanging it.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for call := 1; call <= 2; call++ {
		if _, err := h.client.ListRepos(ctx, forgeapi.WithPageBound(100)); err != nil {
			t.Fatalf("ListRepos call %d = %v, want nil", call, err)
		}
		if got := h.instance.query(userReposRoute, keyLimit); got != "7" {
			t.Fatalf("ListRepos call %d sent limit=%q, want %q: the instance serves at most 7 rows a page", call, got, "7")
		}
	}
	want := []string{settingsRoute, userReposRoute, userReposRoute}
	if got := h.instance.arrived(); !slices.Equal(got, want) {
		t.Errorf("two ListRepos calls sent %v, want %v: the maximum is read once per connection", got, want)
	}
}

func TestRepoAffordancesRefusesWhatItCannotAnswerFor(t *testing.T) {
	t.Run("an_unsafe_reference", func(t *testing.T) {
		h := newHarness(t, nil)
		_, err := h.client.RepoAffordances(t.Context(), forgeapi.RepoRef{Family: forgeapi.FamilyGitea, Selector: "../example"})
		var fe *forgeapi.Error
		if !asForgeError(err, &fe) || fe.Code != forgeapi.CodeRepoRefInvalid {
			t.Errorf("RepoAffordances(%q) = %v, want code %q", "../example", err, forgeapi.CodeRepoRefInvalid)
		}
		if sent := h.instance.arrived(); len(sent) != 0 {
			t.Errorf("RepoAffordances(%q) sent %v, want nothing", "../example", sent)
		}
	})
	t.Run("the_instances_refusal", func(t *testing.T) {
		h := newRefusingHarness(t, http.StatusForbidden)
		_, err := h.client.RepoAffordances(t.Context(), testRef())
		var fe *forgeapi.Error
		if !asForgeError(err, &fe) || fe.Status != http.StatusForbidden {
			t.Errorf("RepoAffordances against a 403 = %v, want that refusal", err)
		}
	})
	t.Run("a_moved_repository", func(t *testing.T) {
		m := newMovedServer(t, map[string]reply{
			"GET /api/v1/repos/" + testSelector:  {location: "/api/v1/repos/" + movedSelector},
			"GET /api/v1/repos/" + movedSelector: {body: repoRow},
		})
		_, err := m.clientAt(t, m.server.URL).RepoAffordances(t.Context(), testRef())
		fe := staleRefusal(t, "RepoAffordances on a moved repository", err)
		if fe.Successor == nil || fe.Successor.Selector != movedSelector {
			t.Errorf("RepoAffordances on a moved repository = successor %v, want %q", fe.Successor, movedSelector)
		}
	})
}

// A read that fails after the product is witnessed answers that product beside the
// failure: the version body marked Forgejo and the document was valid, so the
// caller's context ending during the page-size read leaves the product identified
// rather than reporting this family's absence.
func TestAContextEndingAfterTheProductIsWitnessedKeepsThatProduct(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	in := newInstance()
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.EscapedPath()
		in.mu.Lock()
		in.requests = append(in.requests, r.Method+" "+path)
		in.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		body := `{"message":"not found"}`
		switch path {
		case "/api/v1/version":
			body = `{"version":"16.0.0-dev-753-6bcc6da0+gitea-1.22.0"}`
		case "/swagger.v1.json":
			body = `{"info":{"title":"Forgejo API"},"paths":{}}`
		case "/api/v1/settings/api":
			cancel()
			body = `{"max_response_items":50}`
		default:
			w.WriteHeader(http.StatusNotFound)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Logf("writing the answer for %s: %v", path, err)
		}
	}))
	t.Cleanup(in.server.Close)
	h := newHarnessOver(t, in, time.Now)
	// The harness hands every client a held maximum, which would skip the read
	// this case ends the context in.
	h.client.maxItems = 0
	caps, err := h.client.ConnectionCaps(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ConnectionCaps = %v, want the context's own sentinel", err)
	}
	if caps.Product != forgeapi.ProductForgejo {
		t.Errorf("ConnectionCaps = product %v, want %v: the version body marked it before the read failed", caps.Product, forgeapi.ProductForgejo)
	}
	if caps.Caps != nil || caps.Ev != nil || caps.RerunScope != forgeapi.RerunScopeUnknown {
		t.Errorf("ConnectionCaps = %+v, want no capability state: nothing was settled", caps)
	}
}
