package forgeapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

// giteaDetectServer answers the two reads detection makes and nothing else: the version
// body, with the header a product would name itself with where the case sets one, and
// the API document the case supplies, which it can withhold entirely as an instance
// with the document switched off does.
func giteaDetectServer(t *testing.T, version, header, document string) *giteaInstance {
	t.Helper()
	in := giteaNewInstance()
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
func TestGiteaSetupAsksAServerItRefusesAsUndetectedForNoSettings(t *testing.T) {
	h := giteaNewHarnessOver(t, giteaDetectServer(t, "1.27.0", "", giteaAnonymousDoc), time.Now)
	h.driver.maxItems = 0

	_, err := detect(t.Context(), h.client)
	var fe *Error
	if !giteaAsError(err, &fe) || fe.Code != CodeFamilyUndetected {
		t.Fatalf("Setup: ConnectionCaps on a server naming no product = %v, want code %q", err, CodeFamilyUndetected)
	}
	if sent := h.instance.arrived(); slices.Contains(sent, "GET /api/v1"+giteaSettingsPath) {
		t.Errorf("ConnectionCaps on a server it refused as undetected sent %v, want no settings read: the family was never established", sent)
	}
}

const giteaSettingsRoute = "GET /api/v1" + giteaSettingsPath

func TestGiteaAConnectionHoldingNoMaximumReadsTheInstancesOwnBeforeItsFirstPage(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{
		giteaSettingsRoute:  `{"max_response_items":7}`,
		giteaUserReposRoute: "[" + giteaRepoRow + "]",
		giteaOrgRoute:       giteaOrgBody,
	})
	h.driver.maxItems = 0
	// A bound on each call, so a resolution owner left held fails the case rather
	// than hanging it.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for call := 1; call <= 2; call++ {
		if _, err := h.client.ListRepos(ctx, WithPageBound(100)); err != nil {
			t.Fatalf("ListRepos call %d = %v, want nil", call, err)
		}
		if got := h.instance.query(giteaUserReposRoute, giteaKeyLimit); got != "7" {
			t.Fatalf("ListRepos call %d sent limit=%q, want %q: the instance serves at most 7 rows a page", call, got, "7")
		}
	}
	want := []string{giteaSettingsRoute, giteaUserReposRoute, giteaOrgRoute, giteaUserReposRoute, giteaOrgRoute}
	if got := h.instance.arrived(); !slices.Equal(got, want) {
		t.Errorf("two ListRepos calls sent %v, want %v: the maximum is read once per connection", got, want)
	}
}

func TestGiteaRepoAffordancesRefusesWhatItCannotAnswerFor(t *testing.T) {
	t.Run("an_unsafe_reference", func(t *testing.T) {
		h := giteaNewHarness(t, nil)
		_, err := h.client.RepoAffordances(t.Context(), RepoRef{Family: FamilyGitea, Selector: "../example"})
		var fe *Error
		if !giteaAsError(err, &fe) || fe.Code != CodeRepoRefInvalid {
			t.Errorf("RepoAffordances(%q) = %v, want code %q", "../example", err, CodeRepoRefInvalid)
		}
		if sent := h.instance.arrived(); len(sent) != 0 {
			t.Errorf("RepoAffordances(%q) sent %v, want nothing", "../example", sent)
		}
	})
	t.Run("the_instances_refusal", func(t *testing.T) {
		h := giteaNewRefusingHarness(t, http.StatusForbidden)
		_, err := h.client.RepoAffordances(t.Context(), giteaTestRef())
		var fe *Error
		if !giteaAsError(err, &fe) || fe.Status != http.StatusForbidden {
			t.Errorf("RepoAffordances against a 403 = %v, want that refusal", err)
		}
	})
	t.Run("a_moved_repository", func(t *testing.T) {
		m := giteaNewMovedServer(t, map[string]giteaReply{
			"GET /api/v1/repos/" + giteaTestSelector:  {location: "/api/v1/repos/" + giteaMovedSelector},
			"GET /api/v1/repos/" + giteaMovedSelector: {body: giteaMovedRow},
		})
		_, err := m.clientAt(t, m.server.URL).RepoAffordances(t.Context(), giteaTestRef())
		fe := giteaStaleRefusal(t, "RepoAffordances on a moved repository", err)
		if fe.Moved == nil || fe.Moved.ForgeID != 7 || fe.Moved.To == nil || fe.Moved.To.Ref.Selector != giteaMovedSelector {
			t.Errorf("RepoAffordances on a moved repository = move %+v, want forge id 7 and new home %q", fe.Moved, giteaMovedSelector)
		}
	})
	t.Run("a_moved_repository_whose_new_home_refuses_the_read", func(t *testing.T) {
		m := giteaNewMovedServer(t, map[string]giteaReply{
			"GET /api/v1/repos/" + giteaTestSelector:  {location: "/api/v1/repos/" + giteaMovedSelector},
			"GET /api/v1/repos/" + giteaMovedSelector: {status: http.StatusForbidden, body: `{"message":"denied"}`},
		})
		_, err := m.clientAt(t, m.server.URL).RepoAffordances(t.Context(), giteaTestRef())
		fe := giteaStaleRefusal(t, "RepoAffordances on a moved repository whose new home refuses", err)
		if fe.Moved == nil || fe.Moved.ForgeID != 0 || fe.Moved.To != nil {
			t.Errorf("RepoAffordances on a moved repository whose new home refuses = move %+v, want one naming nothing", fe.Moved)
		}
	})
}

// A read that fails after the family is established answers its product
// beside the failure, rather than this family's absence: the caller's context
// ending during the page-size read keeps a Forgejo its version body marked and
// a Gitea its API document's title named.
func TestGiteaAContextEndingAfterTheFamilyIsEstablishedKeepsItsProduct(t *testing.T) {
	for _, tc := range []struct {
		name, version, document string
		want                    Product
	}{
		{name: "marked_forgejo", version: "16.0.0-dev-753-6bcc6da0+gitea-1.22.0", want: ProductForgejo},
		{name: "titled_gitea", version: "1.27.3", document: `{"info":{"title":"Gitea API"},"paths":{}}`, want: ProductGitea},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			in := giteaNewInstance()
			in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path := r.URL.EscapedPath()
				in.mu.Lock()
				in.requests = append(in.requests, r.Method+" "+path)
				in.mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				body := `{"message":"not found"}`
				switch {
				case path == "/api/v1/version":
					body = `{"version":"` + tc.version + `"}`
				case path == "/swagger.v1.json" && tc.document != "":
					body = tc.document
				case path == "/api/v1/settings/api":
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
			h := giteaNewHarnessOver(t, in, time.Now)
			// The harness hands every client a held maximum, which would skip the read
			// this case ends the context in.
			h.driver.maxItems = 0
			caps, err := detect(ctx, h.client)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("ConnectionCaps = %v, want the context's own sentinel", err)
			}
			if caps.Product != tc.want {
				t.Errorf("ConnectionCaps = product %v, want %v: setup named it before the read failed", caps.Product, tc.want)
			}
			if caps.caps != nil || verdictOf(caps.RerunScope()) != RerunScopeUnknown {
				t.Errorf("ConnectionCaps = %+v, want no capability state: nothing was settled", caps)
			}
		})
	}
}
