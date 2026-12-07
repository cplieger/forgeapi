package forgeapi

import (
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v4/internal/githubwire"
)

// The expected values in this file are GitHub's API versions page
// (https://docs.github.com/en/rest/about-the-rest-api/api-versions) and v3's
// measured answers: an instance serving the pin echoes it in
// X-GitHub-Api-Version-Selected on every answer, refusals included; an
// unserved version is refused 400 with no echo; a version past its window 410.

const githubDocumentRoute = "POST /api/graphql"

func (in *githubInstance) status(route string, code int) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.statuses[route] = code
}

func (in *githubInstance) pinsSent() []string {
	in.mu.Lock()
	defer in.mu.Unlock()
	return slices.Clone(in.pins)
}

func TestGitHubTheVersionPinIsResolvedAtSetupAndRidesOnlyWhereItIsServed(t *testing.T) {
	for _, test := range []struct {
		name, served, wantPin string
	}{
		{name: "the_instance_serves_the_pinned_version", served: githubServedVersions, wantPin: githubwire.APIVersion},
		{name: "the_instance_serves_only_the_version_it_supersedes", served: githubUnservedVersions, wantPin: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorded := githubReadCaptures(t)
			h := githubNewHarness(t, map[string]string{
				githubMetaRoute:     `{"installed_version":"3.20.0"}`,
				githubVersionsRoute: test.served,
				githubUserRoute:     recorded.raw(t, "rest_user"),
				githubReposRoute:    `[` + recorded.raw(t, "rest_repo_listing_row") + `]`,
			})
			githubWithWitness(h.instance)
			h.instance.answerHeader(githubwire.HeaderVersionSelected, "2022-11-28")
			if _, err := h.client.ConnectionCaps(t.Context()); err != nil {
				t.Fatalf("Setup: ConnectionCaps = %v", err)
			}
			before := h.instance.count()
			if _, err := h.client.Whoami(t.Context()); err != nil {
				t.Fatalf("Setup: Whoami = %v", err)
			}
			if _, err := h.client.ListRepos(t.Context()); err != nil {
				t.Fatalf("Setup: ListRepos = %v", err)
			}
			pins := h.instance.pinsSent()[before:]
			if len(pins) != 2 {
				t.Fatalf("two calls after setup sent %d request(s), want 2: %v", len(pins), h.instance.arrived())
			}
			for i, pin := range pins {
				if pin != test.wantPin {
					t.Errorf("request %d after setup carried the pin %q, want %q: the instance publishes %s", i+1, pin, test.wantPin, test.served)
				}
			}
		})
	}
}

// A connection that skipped setup reads the versions before its first REST
// request, once, and every answer that is not the set holding the pin leaves
// it unpinned with the call answered.
func TestGitHubAConnectionReadsItsVersionsBeforeItsFirstRESTRequest(t *testing.T) {
	for _, test := range []struct {
		name, body, wantPin string
		status              int
	}{
		{name: "a_set_holding_the_pin", body: githubServedVersions, wantPin: githubwire.APIVersion},
		{name: "a_set_lacking_the_pin", body: githubUnservedVersions},
		{name: "a_route_the_instance_does_not_serve", body: `{"message":"Not Found"}`, status: http.StatusNotFound},
		{name: "a_read_the_credential_is_refused", body: `{"message":"Forbidden"}`, status: http.StatusForbidden},
		{name: "a_page_that_is_not_json", body: `<html>gateway</html>`},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorded := githubReadCaptures(t)
			h := githubNewHarness(t, map[string]string{
				githubVersionsRoute: test.body,
				githubUserRoute:     recorded.raw(t, "rest_user"),
			})
			if test.status != 0 {
				h.instance.status(githubVersionsRoute, test.status)
			}
			for range 2 {
				if _, err := h.client.Whoami(t.Context()); err != nil {
					t.Fatalf("Whoami = %v, want the account", err)
				}
			}
			want := []string{githubVersionsRoute, githubUserRoute, githubUserRoute}
			if got := h.instance.arrived(); !slices.Equal(got, want) {
				t.Errorf("two calls reached %v, want %v: the versions read once, before the first REST request", got, want)
			}
			wantPins := []string{"", test.wantPin, test.wantPin}
			if got := h.instance.pinsSent(); !slices.Equal(got, wantPins) {
				t.Errorf("the pins sent = %q, want %q", got, wantPins)
			}
		})
	}
}

// A versions read whose answer is the call's leaves the pin unread: the next
// call reads it again.
func TestGitHubAVersionsReadAnsweringTheCallIsReadAgain(t *testing.T) {
	recorded := githubReadCaptures(t)
	h := githubNewHarness(t, map[string]string{
		githubVersionsRoute: `{"message":"Bad credentials"}`,
		githubUserRoute:     recorded.raw(t, "rest_user"),
	})
	h.instance.status(githubVersionsRoute, http.StatusUnauthorized)
	var fe *Error
	if _, err := h.client.Whoami(t.Context()); !githubAsError(err, &fe) || fe.Kind != KindUnauthorized || fe.Status != http.StatusUnauthorized {
		t.Fatalf("Whoami over a refused credential = %v, want the 401", err)
	}
	if got := h.instance.arrived(); !slices.Equal(got, []string{githubVersionsRoute}) {
		t.Fatalf("the refused call reached %v, want the versions read alone", got)
	}
	h.instance.status(githubVersionsRoute, http.StatusOK)
	h.instance.mu.Lock()
	h.instance.routes[githubVersionsRoute] = githubServedVersions
	h.instance.mu.Unlock()
	if _, err := h.client.Whoami(t.Context()); err != nil {
		t.Fatalf("Whoami after the refusal = %v, want the account", err)
	}
	if got := h.instance.pinsSent(); !slices.Equal(got, []string{"", "", githubwire.APIVersion}) {
		t.Errorf("the pins sent = %q, want the versions read twice, then the pinned identity read", got)
	}
}

// The 100,000-element bound is jsonx's default, which the transport passes
// (forgeapi design §4.4): a set one entry over it, or one repeating a member,
// is refused for good and no business request is sent.
func TestGitHubAVersionsReadTheValidationRefusesSendsNoBusinessRequest(t *testing.T) {
	strs := func(n int) string { return `[` + strings.Repeat(`"x",`, n-1) + `"x"]` }
	for _, test := range []struct {
		name, body string
		refused    bool
	}{
		{name: "one_hundred_thousand_and_one_strings", body: strs(100_001), refused: true},
		{name: "an_object_repeating_a_member", body: `[{"a":1,"a":2}]`, refused: true},
		{name: "one_hundred_thousand_strings_without_the_pin", body: strs(100_000)},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorded := githubReadCaptures(t)
			h := githubNewHarness(t, map[string]string{
				githubVersionsRoute: test.body,
				githubUserRoute:     recorded.raw(t, "rest_user"),
			})
			_, err := h.client.Whoami(t.Context())
			if !test.refused {
				if err != nil {
					t.Fatalf("Whoami = %v, want the account", err)
				}
				if got := h.instance.pinsSent(); !slices.Equal(got, []string{"", ""}) {
					t.Errorf("the pins sent = %q, want none: the set lacks the pin", got)
				}
				return
			}
			var fe *Error
			if !githubAsError(err, &fe) || fe.Code != CodeValidation || fe.Retryable {
				t.Fatalf("Whoami = %v, want %q, not retryable", err, CodeValidation)
			}
			if got := h.instance.arrived(); !slices.Equal(got, []string{githubVersionsRoute}) {
				t.Errorf("the call reached %v, want the versions read alone", got)
			}
		})
	}
}

func TestGitHubTheVersionPinRidesRESTAndNeverADocument(t *testing.T) {
	recorded := githubReadCaptures(t)
	h := githubNewHarness(t, map[string]string{
		githubVersionsRoute: githubServedVersions,
		githubUserRoute:     recorded.raw(t, "rest_user"),
		githubReposRoute:    `[` + recorded.raw(t, "rest_repo_listing_row") + `]`,
		githubDocumentRoute: `{"data":{"repositoryOwner":{"repositories":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}}}}`,
	})
	if _, err := h.client.Whoami(t.Context()); err != nil {
		t.Fatalf("Setup: Whoami = %v", err)
	}
	if _, err := h.client.ListRepos(t.Context(), WithOwner("example")); err != nil {
		t.Fatalf("Setup: ListRepos under an owner = %v", err)
	}
	if _, err := h.client.ListRepos(t.Context()); err != nil {
		t.Fatalf("Setup: ListRepos = %v", err)
	}
	wantRoutes := []string{githubVersionsRoute, githubUserRoute, githubDocumentRoute, githubReposRoute}
	if got := h.instance.arrived(); !slices.Equal(got, wantRoutes) {
		t.Fatalf("the calls reached %v, want %v", got, wantRoutes)
	}
	want := []string{"", githubwire.APIVersion, "", githubwire.APIVersion}
	if got := h.instance.pinsSent(); !slices.Equal(got, want) {
		t.Errorf("the pins sent = %q, want %q: every REST request after the read, no document", got, want)
	}
}

func TestGitHubAnOrdinaryRefusalUnderThePinnedVersionIsNotTheVersionsFault(t *testing.T) {
	for _, test := range []struct {
		name, served, echo, wantCode string
		status                       int
		wantKind                     ErrorKind
	}{
		{name: "a_400_under_the_pinned_version", served: githubServedVersions, echo: githubwire.APIVersion, status: 400, wantKind: KindUpstream},
		{name: "a_400_refusing_the_version_the_request_named", served: githubServedVersions, status: 400, wantKind: KindUpstream, wantCode: CodeAPIVersionRetired},
		{name: "a_400_with_no_pin_on_the_request", served: githubUnservedVersions, echo: "2022-11-28", status: 400, wantKind: KindUpstream},
		{name: "a_410_under_the_pinned_version", served: githubServedVersions, echo: githubwire.APIVersion, status: 410, wantKind: KindNotFound},
		{name: "a_410_past_the_versions_window", served: githubServedVersions, status: 410, wantKind: KindUpstream, wantCode: CodeAPIVersionRetired},
		{name: "a_410_with_no_pin_on_the_request", served: githubUnservedVersions, status: 410, wantKind: KindNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{
				githubMetaRoute:     `{"installed_version":"3.20.0"}`,
				githubVersionsRoute: test.served,
				githubUserRoute:     `{"message":"refused"}`,
			})
			githubWithWitness(h.instance)
			if _, err := h.client.ConnectionCaps(t.Context()); err != nil {
				t.Fatalf("Setup: ConnectionCaps = %v", err)
			}
			if test.echo != "" {
				h.instance.answerHeader(githubwire.HeaderVersionSelected, test.echo)
			}
			h.instance.status(githubUserRoute, test.status)
			_, err := h.client.Whoami(t.Context())
			var fe *Error
			if !githubAsError(err, &fe) {
				t.Fatalf("Whoami = %v, want this library's own error", err)
			}
			if fe.Code != test.wantCode || fe.Kind != test.wantKind {
				t.Errorf("a %d with the echo %q on an instance publishing %s = code %q, kind %v; want %q, %v",
					test.status, test.echo, test.served, fe.Code, fe.Kind, test.wantCode, test.wantKind)
			}
		})
	}
}

func TestGitHubConcurrentFirstCallsReadTheVersionsOnce(t *testing.T) {
	recorded := githubReadCaptures(t)
	h := githubNewHarness(t, map[string]string{
		githubVersionsRoute: githubServedVersions,
		githubUserRoute:     recorded.raw(t, "rest_user"),
	})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := h.client.Whoami(t.Context()); err != nil {
				t.Errorf("Whoami = %v, want the account", err)
			}
		})
	}
	wg.Wait()
	versions := 0
	for _, route := range h.instance.arrived() {
		if route == githubVersionsRoute {
			versions++
		}
	}
	if versions != 1 {
		t.Errorf("four first calls read the versions %d time(s), want once", versions)
	}
	for i, pin := range h.instance.pinsSent() {
		if h.instance.arrived()[i] == githubUserRoute && pin != githubwire.APIVersion {
			t.Errorf("identity read %d carried the pin %q, want %q: none is sent before the read settles", i, pin, githubwire.APIVersion)
		}
	}
}

func TestGitHubEveryRESTOperationReadsTheVersionsFirst(t *testing.T) {
	recorded := githubReadCaptures(t)
	repoRoute := "GET /api/v3/repos/" + githubTestSelector
	for _, test := range []struct {
		call  func(*Client) error
		name  string
		route string
	}{
		{name: "ListRepos", route: githubReposRoute, call: func(c *Client) error { _, err := c.ListRepos(t.Context()); return err }},
		{name: "RepoAffordances", route: repoRoute, call: func(c *Client) error { _, err := c.RepoAffordances(t.Context(), githubTestRef()); return err }},
		{name: "GrantCaps", route: githubUserRoute, call: func(c *Client) error { _, err := c.GrantCaps(t.Context()); return err }},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{
				githubVersionsRoute: githubServedVersions,
				githubUserRoute:     recorded.raw(t, "rest_user"),
				githubReposRoute:    `[` + recorded.raw(t, "rest_repo_listing_row") + `]`,
				repoRoute:           recorded.raw(t, "rest_repo"),
			})
			if err := test.call(h.client); err != nil {
				t.Fatalf("%s = %v, want its answer", test.name, err)
			}
			if got := h.instance.arrived(); !slices.Equal(got, []string{githubVersionsRoute, test.route}) {
				t.Errorf("%s reached %v, want the versions read, then %s", test.name, got, test.route)
			}
			if got := h.instance.pinsSent(); !slices.Equal(got, []string{"", githubwire.APIVersion}) {
				t.Errorf("%s sent the pins %q, want none on the versions read and the pin on its own request", test.name, got)
			}
		})
	}
}
