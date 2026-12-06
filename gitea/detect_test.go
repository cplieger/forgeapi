package gitea

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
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

// TestTheFamilyIsEstablishedFromAMarkerRatherThanFromAVersionKey holds what detection
// has to prove before this package serves a connection at all.
//
// Every route, every enumeration table and every error mapping below detection is one
// family's, so a server identified on nothing but the presence of a version string is
// a server whose answers are then read as this family's. Any service can answer that
// route with that key. So the release FORM both products report is the first witness
// and one of three product marks is the second: the Gitea marker inside the body,
// which names the product that is not Gitea; a version header, which neither sends
// today and either could restore; or the API document's own TITLE, which names the
// product on both.
//
// Each of the three NAMES a product, and that is what makes it a witness. A document
// any service can serve names nobody, so its presence is not the second witness and
// the last case here is what holds that.
func TestTheFamilyIsEstablishedFromAMarkerRatherThanFromAVersionKey(t *testing.T) {
	for _, test := range []struct {
		name     string
		version  string
		header   string
		document string
		detected bool
	}{
		{
			name:     "the_marker_in_the_version_body_names_the_other_product",
			version:  "16.0.0-dev-753-6bcc6da0+gitea-1.22.0",
			detected: true,
		},
		{
			name:     "a_version_header_names_a_product",
			version:  "1.27.0",
			header:   headerGiteaVersion,
			detected: true,
		},
		{
			name:     "the_api_documents_title_is_the_second_witness_where_nothing_else_names_a_product",
			version:  "1.27.0+dev-954-g1f3981a301",
			document: giteaDoc,
			detected: true,
		},
		{
			name:     "the_other_products_document_names_it_just_as_well",
			version:  "16.0.0-dev-753-6bcc6da0",
			document: forgejoDoc,
			detected: true,
		},
		{
			name:     "a_release_with_a_nine_in_every_component",
			version:  "9.19.9",
			document: giteaDoc,
			detected: true,
		},
		{
			name:     "one_number_is_not_the_release_form",
			version:  "1",
			document: giteaDoc,
		},
		{
			name:    "a_release_alone_establishes_nothing",
			version: "1.27.0",
		},
		{
			name:     "a_version_that_is_not_a_release_is_no_witness_at_all",
			version:  "not-a-gitea-family-version",
			document: giteaDoc,
		},
		{
			name:     "an_empty_version_body_is_no_witness_either",
			version:  "",
			document: giteaDoc,
		},
		{
			// The finding this case exists for: a release number and a
			// document are two observations of which neither identifies
			// anybody, and a document is a thing any service can serve.
			name:     "a_document_that_names_no_product_is_no_witness",
			version:  "1.27.0",
			document: anonymousDoc,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newHarnessOver(t, detectServer(t, test.version, test.header, test.document), time.Now)
			caps, err := h.client.ConnectionCaps(t.Context())
			if test.detected {
				if err != nil {
					t.Fatalf("ConnectionCaps = %v, want the capabilities: this instance carries a mark of the family", err)
				}
				if len(caps.Caps) == 0 {
					t.Error("ConnectionCaps answered no capability, want the connection scope's own")
				}
				return
			}
			var fe *forgeapi.Error
			if !asForgeError(err, &fe) {
				t.Fatalf("ConnectionCaps = %+v, %v, want a refusal: nothing here identifies the family", caps, err)
			}
			if fe.Code != forgeapi.CodeFamilyUndetected {
				t.Errorf("ConnectionCaps = code %q, want %q", fe.Code, forgeapi.CodeFamilyUndetected)
			}
			if fe.Status != http.StatusOK {
				t.Errorf("ConnectionCaps = status %d, want %d: this refusal made a request and identified no family, so it carries the real status", fe.Status, http.StatusOK)
			}
			// A refusal that cached capability state would answer the second
			// caller as if the family had been established.
			if _, again := h.client.ConnectionCaps(t.Context()); again == nil {
				t.Error("a second ConnectionCaps = nil, want the same refusal: nothing is cached for a family that was never established")
			}
		})
	}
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

// A list on a connection holding no stated maximum waits for the connection's one
// resolution owner before its first page, and it waits no longer than its own
// context allows: while setup holds the owner across a version read that has not
// answered, a list with a short deadline ends at that deadline with the context's
// own error rather than when setup's read finishes.
func TestListWaitingOnTheResolutionOwner_ends_at_its_own_deadline(t *testing.T) {
	versionAsked := make(chan struct{})
	release := make(chan struct{})
	var asked sync.Once
	in := newInstance()
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() == "/api/v1/version" {
			asked.Do(func() { close(versionAsked) })
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		if _, err := w.Write([]byte(`{"message":"not found"}`)); err != nil {
			t.Errorf("Setup: writing the absence of %s: %v", r.URL.EscapedPath(), err)
		}
	}))
	t.Cleanup(in.server.Close)
	t.Cleanup(func() { close(release) })
	h := newHarnessOver(t, in, time.Now)
	h.client.maxItems = 0

	go func() { _, _ = h.client.ConnectionCaps(context.WithoutCancel(t.Context())) }()
	select {
	case <-versionAsked:
	case <-time.After(5 * time.Second):
		t.Fatal("Setup: ConnectionCaps sent no version read within 5s, so no setup holds the resolution owner")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	listed := make(chan error, 1)
	go func() {
		_, err := h.client.ListReleases(ctx, testRef())
		listed <- err
	}()
	select {
	case err := <-listed:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("ListReleases with a 50ms deadline behind a setup read that has not answered = error %v, want %v", err, context.DeadlineExceeded)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ListReleases with a 50ms deadline behind a setup read that has not answered has not returned after 5s, want it to end at its own deadline")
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

func TestAListRefusesWhereTheInstanceStatesNoMaximumItCanPageBy(t *testing.T) {
	for _, test := range []struct {
		name     string
		settings string
		status   int
		code     string
	}{
		{name: "a_maximum_of_zero", settings: `{"max_response_items":0}`, status: http.StatusOK, code: forgeapi.CodeValidation},
		{name: "a_body_that_does_not_decode", settings: `{"max_response_items":`, status: http.StatusOK, code: forgeapi.CodeValidation},
		{name: "a_refused_read", status: http.StatusInternalServerError},
	} {
		t.Run(test.name, func(t *testing.T) {
			routes := map[string]string{userReposRoute: "[" + repoRow + "]"}
			if test.settings != "" {
				routes[settingsRoute] = test.settings
			}
			h := newHarness(t, routes)
			h.client.maxItems = 0
			_, err := h.client.ListRepos(t.Context())
			var fe *forgeapi.Error
			if !asForgeError(err, &fe) {
				t.Fatalf("ListRepos over settings %q = %v, want a *forgeapi.Error", test.settings, err)
			}
			if fe.Status != test.status {
				t.Errorf("ListRepos over settings %q = status %d, want %d", test.settings, fe.Status, test.status)
			}
			if test.code != "" && fe.Code != test.code {
				t.Errorf("ListRepos over settings %q = code %q, want %q", test.settings, fe.Code, test.code)
			}
			if sent := h.instance.arrived(); slices.Contains(sent, userReposRoute) {
				t.Errorf("ListRepos over settings %q sent %v, want no list read", test.settings, sent)
			}
		})
	}
}

const repoRoute = "GET /api/v1/repos/example/example"

func TestRepoAffordancesReadsTheRepositorysOwnRecord(t *testing.T) {
	h := newHarness(t, map[string]string{
		"GET /api/v1/version":  `{"version":"1.27.0"}`,
		"GET /swagger.v1.json": giteaDoc,
		repoRoute: `{"full_name":"example/example","default_branch":"trunk","has_issues":true,` +
			`"permissions":{"push":false},"allow_squash_merge":true,"allow_rebase":true}`,
	})
	if _, err := h.client.ConnectionCaps(t.Context()); err != nil {
		t.Fatalf("Setup: ConnectionCaps = %v, want nil", err)
	}
	got, err := h.client.RepoAffordances(t.Context(), testRef())
	if err != nil {
		t.Fatalf("RepoAffordances = %v, want nil", err)
	}
	if want := []string{styleSquash, "rebase"}; !slices.Equal(got.MergeStrategies, want) {
		t.Errorf("RepoAffordances = strategies %v, want %v", got.MergeStrategies, want)
	}
	if got.HasIssues != forgeapi.SupportYes || got.CanPush != forgeapi.SupportNo || got.DefaultBranch != "trunk" {
		t.Errorf("RepoAffordances = issues %v, push %v, branch %q, want %v, %v, %q",
			got.HasIssues, got.CanPush, got.DefaultBranch, forgeapi.SupportYes, forgeapi.SupportNo, "trunk")
	}
	if detail := got.Ev[forgeapi.CapMergeTrain].Detail; !strings.Contains(detail, "1.27.0") {
		t.Errorf("RepoAffordances = merge-train evidence %q, want it to name the version the instance reported", detail)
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

// TestTheCapabilityEvidenceCarriesNoPartOfTheCredential holds the instance's text
// that evidence names, the version body's release and an API document's path, to
// the quoting the rest of its answer gets: an instance echoing the credential in
// either reaches no detail with it.
func TestTheCapabilityEvidenceCarriesNoPartOfTheCredential(t *testing.T) {
	const route = "/repos/{owner}/{repo}/actions/runs/{run}/jobs/" + testToken + "/" + rerunFailedJobs
	h := newHarness(t, map[string]string{
		"GET /api/v1/version":  `{"version":"1.27.0+` + testToken + `"}`,
		"GET /swagger.v1.json": `{"info":{"title":"Gitea API"},"paths":{"` + route + `":{"post":{}}}}`,
		repoRoute:              `{"full_name":"example/example","default_branch":"trunk","permissions":{"push":true}}`,
	})
	caps, err := h.client.ConnectionCaps(t.Context())
	if err != nil {
		t.Fatalf("ConnectionCaps = %v, want the capabilities", err)
	}
	affordances, err := h.client.RepoAffordances(t.Context(), testRef())
	if err != nil {
		t.Fatalf("RepoAffordances = %v, want the affordances", err)
	}
	for name, test := range map[string]struct{ detail, kept string }{
		"ConnectionCaps rerun_checks": {caps.Ev[forgeapi.CapRerunChecks].Detail, "swagger declares /repos/"},
		"RepoAffordances merge_train": {affordances.Ev[forgeapi.CapMergeTrain].Detail, "version 1.27.0+"},
	} {
		if strings.Contains(test.detail, testToken) {
			t.Errorf("%s = detail %q, want no %q: the text is the instance's", name, test.detail, testToken)
		}
		if !strings.Contains(test.detail, test.kept) {
			t.Errorf("%s = detail %q, want %q", name, test.detail, test.kept)
		}
	}
}

// A fetched API document the decode refuses, for two paths that fold together
// or for data after the document, is not an absent one: setup surfaces the
// refusal rather than reporting no document or no product, and answers whatever
// product the version body or a version header already witnessed, with no
// capability state behind it.
func TestAFetchedAPIDocumentTheDecodeRefusesIsNotAbsent(t *testing.T) {
	const folded = `{"info":{"title":"Gitea API"},"paths":{"/Widget":{},"/widget":{}}}`
	for _, test := range []struct {
		name        string
		version     string
		header      string
		document    string
		wantProduct forgeapi.Product
	}{
		{"where_the_document_is_the_only_product_mark", "1.27.0", "", folded, forgeapi.ProductUnknown},
		{
			"where_the_version_body_names_the_product", "16.0.0-dev-753-6bcc6da0+gitea-1.22.0", "",
			folded, forgeapi.ProductForgejo,
		},
		{"where_a_version_header_names_the_product", "1.27.0", headerGiteaVersion, folded, forgeapi.ProductGitea},
		{"where_data_follows_the_document", "1.27.0", "", `{"info":{"title":"Gitea API"},"paths":{}} x`, forgeapi.ProductUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newHarnessOver(t, detectServer(t, test.version, test.header, test.document), time.Now)
			caps, err := h.client.ConnectionCaps(t.Context())
			var fe *forgeapi.Error
			if !asForgeError(err, &fe) {
				t.Fatalf("ConnectionCaps = %+v, %v, want the decode refusal", caps, err)
			}
			if fe.Code != forgeapi.CodeValidation || fe.Kind != forgeapi.KindUpstream || fe.Status != http.StatusOK {
				t.Errorf("ConnectionCaps = code %q, kind %v, status %d, want validation, upstream, 200", fe.Code, fe.Kind, fe.Status)
			}
			if caps.Product != test.wantProduct {
				t.Errorf("ConnectionCaps = product %v, want %v: the refusal is that product's", caps.Product, test.wantProduct)
			}
			if caps.Caps != nil || caps.Ev != nil || caps.RerunScope != forgeapi.RerunScopeUnknown {
				t.Errorf("ConnectionCaps = %+v, want no capability state: nothing was settled", caps)
			}
		})
	}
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
