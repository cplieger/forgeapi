package forgeapi_test

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// Expected values: jsonx's default of 100,000 elements and members, a member
// repeated case-folded, a map's key included, trailing data and text that is
// not Unicode refused; literal figures, never the transport's constant.

// boundedAnswer is one route's answer on a [boundedFake]: a status (200 where
// zero), headers beside the family's witness, and a body.
type boundedAnswer struct {
	header http.Header
	body   string
	status int
}

// boundedArrival is one request a [boundedFake] received.
type boundedArrival struct {
	route, ifNoneMatch, pin string
}

// boundedFake answers each "METHOD /path" from routes and 404 elsewhere,
// every answer carrying witness, and records each request.
type boundedFake struct {
	srv     *httptest.Server
	witness http.Header
	routes  map[string]boundedAnswer
	got     []boundedArrival
	mu      sync.Mutex
}

func newBoundedFake(t *testing.T, witness http.Header, routes map[string]boundedAnswer) *boundedFake {
	t.Helper()
	f := &boundedFake{witness: witness, routes: routes}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route := r.Method + " " + r.URL.EscapedPath()
		f.mu.Lock()
		f.got = append(f.got, boundedArrival{route: route, ifNoneMatch: r.Header.Get("If-None-Match"), pin: r.Header.Get("X-Github-Api-Version")})
		a, ok := f.routes[route]
		f.mu.Unlock()
		if !ok {
			a = boundedAnswer{status: http.StatusNotFound, body: `{"message":"Not Found"}`}
		}
		maps.Copy(w.Header(), f.witness)
		w.Header().Set("Content-Type", "application/json")
		maps.Copy(w.Header(), a.header)
		if a.status != 0 {
			w.WriteHeader(a.status)
		}
		_, _ = io.WriteString(w, a.body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *boundedFake) answer(route string, a boundedAnswer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes[route] = a
}

func (f *boundedFake) arrivals() []boundedArrival {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.got)
}

func (f *boundedFake) arrived() []string {
	var out []string
	for _, a := range f.arrivals() {
		out = append(out, a.route)
	}
	return out
}

func (f *boundedFake) sentTo(route string) []boundedArrival {
	var out []boundedArrival
	for _, a := range f.arrivals() {
		if a.route == route {
			out = append(out, a)
		}
	}
	return out
}

func openBounded(t *testing.T, f *boundedFake, family forgeapi.Family, opts ...forgeapi.Option) (*forgeapi.Client, error) {
	t.Helper()
	base := []forgeapi.Option{
		forgeapi.WithWireTransport(f.srv.Client().Transport), forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true), forgeapi.WithLogger(slog.New(slog.DiscardHandler)),
	}
	opts = append(base, opts...)
	client, err := forgeapi.Open(t.Context(), withStatic(t, forgeapi.Connection{WebBaseURL: f.srv.URL, Family: family}, opts...), opts...)
	if err == nil {
		t.Cleanup(client.Close)
	}
	return client, err
}

// boundedStrings is a JSON array of n strings, n elements.
func boundedStrings(n int) string {
	return `[` + strings.Repeat(`"x",`, n-1) + `"x"]`
}

// elementsIn counts body's array elements and object members at every depth,
// as jsonx's element bound counts them.
func elementsIn(t *testing.T, body string) int {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("Setup: counting %.40q: %v", body, err)
	}
	var count func(any) int
	count = func(v any) int {
		n := 0
		switch v := v.(type) {
		case map[string]any:
			for _, e := range v {
				n += 1 + count(e)
			}
		case []any:
			for _, e := range v {
				n += 1 + count(e)
			}
		}
		return n
	}
	return count(v)
}

// filled is template with its one PAD replaced by strings, so the whole body
// holds total elements.
func filled(t *testing.T, template string, total int) string {
	t.Helper()
	k := total - elementsIn(t, strings.Replace(template, "PAD", "", 1))
	body := strings.Replace(template, "PAD", strings.TrimSuffix(strings.Repeat(`"x",`, k), ","), 1)
	if got := elementsIn(t, body); got != total {
		t.Fatalf("Setup: the body holds %d elements, want %d", got, total)
	}
	return body
}

// refusedForGood fails t unless err is the validation's permanent refusal:
// [forgeapi.CodeValidation], [forgeapi.KindUpstream], not retryable.
func refusedForGood(t *testing.T, what string, err error) *forgeapi.Error {
	t.Helper()
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != forgeapi.CodeValidation || fe.Kind != forgeapi.KindUpstream || fe.Retryable {
		t.Fatalf("%s = %v, want %q, %v, not retryable", what, err, forgeapi.CodeValidation, forgeapi.KindUpstream)
	}
	return fe
}

var (
	githubWitnessHeader = http.Header{githubWitness: {"EXAMPLE:REQUEST:ID"}}
	gitlabWitnessHeader = http.Header{gitlabMeta: {`{"version":"1"}`}}
)

const (
	ghesMeta         = `{"installed_version":"3.9.0"}`
	ghesServedPin    = `["2022-11-28","2026-03-10"]`
	ghesVersionsPath = "GET /api/v3/versions"
	ghesUserPath     = "GET /api/v3/user"
)

// A detection or witness read Open sends, answered 200 with a body the
// validation refuses, ends Open: no pin left off, no next family, no
// document probe after a version body, and no business request.
func TestOpenEndsOnADetectionReadTheValidationRefuses(t *testing.T) {
	const (
		gitlabMetadata = "GET /api/v4/metadata"
		ghesMetaRoute  = "GET /api/v3/meta"
	)
	walk := []string{gitlabMetadata, ghesMetaRoute, versionRoute}
	for _, tc := range []struct {
		witness http.Header
		routes  map[string]string
		name    string
		want    []string
		family  forgeapi.Family
	}{
		{
			name: "gitlabs_metadata_read_over_the_bound", witness: gitlabWitnessHeader,
			routes: map[string]string{gitlabMetadata: boundedStrings(100_001)},
			want:   []string{gitlabMetadata},
		},
		{
			name: "ghes_versions_read_over_the_bound", witness: githubWitnessHeader,
			routes: map[string]string{ghesMetaRoute: ghesMeta, ghesVersionsPath: boundedStrings(100_001)},
			want:   []string{gitlabMetadata, ghesMetaRoute, ghesVersionsPath},
		},
		{
			name: "ghes_versions_read_repeating_a_member", witness: githubWitnessHeader,
			routes: map[string]string{ghesMetaRoute: ghesMeta, ghesVersionsPath: `[{"a":1,"a":2}]`},
			want:   []string{gitlabMetadata, ghesMetaRoute, ghesVersionsPath},
		},
		{
			name: "ghes_versions_read_repeating_a_member_case_folded", witness: githubWitnessHeader,
			routes: map[string]string{ghesMetaRoute: ghesMeta, ghesVersionsPath: `[{"a":1,"A":2}]`},
			want:   []string{gitlabMetadata, ghesMetaRoute, ghesVersionsPath},
		},
		{
			name: "ghes_versions_read_with_trailing_data", witness: githubWitnessHeader,
			routes: map[string]string{ghesMetaRoute: ghesMeta, ghesVersionsPath: ghesServedPin + ` []`},
			want:   []string{gitlabMetadata, ghesMetaRoute, ghesVersionsPath},
		},
		{
			name:   "the_gitea_familys_version_read_repeating_a_member",
			routes: map[string]string{versionRoute: `{"version":"1.22.0","Version":"1.22.0"}`},
			want:   walk,
		},
		{
			name:   "the_gitea_familys_version_read_with_trailing_data",
			routes: map[string]string{versionRoute: giteaVersion + ` {}`},
			want:   walk,
		},
		{
			name:   "the_gitea_familys_version_read_with_a_lone_surrogate",
			routes: map[string]string{versionRoute: `{"version":"1.22.0\ud800"}`},
			want:   walk,
		},
		{
			name: "a_pinned_forgejo_version_read_over_the_bound", family: forgeapi.FamilyGitea,
			routes: map[string]string{versionRoute: boundedStrings(100_001)},
			want:   []string{versionRoute},
		},
		{
			name:   "a_walked_gitea_document_repeating_a_member",
			routes: map[string]string{versionRoute: giteaVersion, documentRoute: `{"info":{"title":"Gitea API","title":"Gitea API"},"paths":{}}`},
			want:   append(slices.Clone(walk), documentRoute),
		},
		{
			name:   "a_walked_gitea_document_repeating_a_path_case_folded",
			routes: map[string]string{versionRoute: giteaVersion, documentRoute: `{"info":{"title":"Gitea API"},"paths":{"/a":{},"/A":{}}}`},
			want:   append(slices.Clone(walk), documentRoute),
		},
		{
			name: "a_pinned_forgejo_route_repeating_a_member", family: forgeapi.FamilyGitea,
			routes: map[string]string{versionRoute: giteaVersion, forgejoVersionRoute: `{"version":"17.0.3","Version":"17.0.3"}`},
			want:   []string{versionRoute, forgejoVersionRoute},
		},
		{
			name: "a_pinned_forgejo_route_with_trailing_data", family: forgeapi.FamilyGitea,
			routes: map[string]string{versionRoute: giteaVersion, forgejoVersionRoute: `{"version":"17.0.3"} {}`},
			want:   []string{versionRoute, forgejoVersionRoute},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routes := map[string]boundedAnswer{}
			for route, body := range tc.routes {
				routes[route] = boundedAnswer{body: body}
			}
			f := newBoundedFake(t, tc.witness, routes)
			_, err := openBounded(t, f, tc.family)
			if fe := refusedForGood(t, "Open", err); fe.Status != http.StatusOK {
				t.Errorf("Open's status = %d, want the refused answer's 200", fe.Status)
			}
			if got := f.arrived(); !slices.Equal(got, tc.want) {
				t.Errorf("requests = %q, want %q and nothing after", got, tc.want)
			}
		})
	}
}

// A versions set the validation accepts but that lacks the pin, and a page
// answered 200 that is not JSON at all, open the connection unpinned.
func TestAVersionsReadTheValidationAcceptsOpensWithThePinOff(t *testing.T) {
	for _, tc := range []struct {
		name, body, wantPin string
	}{
		{name: "a_set_holding_the_pin", body: ghesServedPin, wantPin: "2026-03-10"},
		{name: "one_hundred_thousand_strings_without_the_pin", body: boundedStrings(100_000)},
		{name: "an_html_page_answered_200", body: `<html><body>gateway</body></html>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBoundedFake(t, githubWitnessHeader, map[string]boundedAnswer{
				"GET /api/v3/meta": {body: ghesMeta},
				ghesVersionsPath:   {body: tc.body},
				ghesUserPath:       {body: `{"id":7,"login":"someone"}`},
			})
			client, err := openBounded(t, f, forgeapi.FamilyUnknown)
			if err != nil {
				t.Fatalf("Open = %v, want a client", err)
			}
			if _, err := client.Whoami(t.Context()); err != nil {
				t.Fatalf("Whoami = %v, want the account", err)
			}
			sent := f.sentTo(ghesUserPath)
			if len(sent) != 1 || sent[0].pin != tc.wantPin {
				t.Errorf("Whoami sent %+v, want one request pinned %q", sent, tc.wantPin)
			}
		})
	}
}

// On github.com, whose versions read is its first request, the operation
// that sent it answers the refusal and sends nothing of its own.
func TestGitHubDotComAnswersARefusedVersionsReadWithNothingOfItsOwn(t *testing.T) {
	wire := forgeFake(t, githubWitnessHeader, map[string]string{
		"GET /versions":        boundedStrings(100_001),
		"GET /repos/example/a": `{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example","type":"Organization"}}`,
	})
	client, err := openOnWire(t, forgeapi.Connection{WebBaseURL: "https://github.com"}, wire)
	if err != nil {
		t.Fatalf("Open = %v, want a client", err)
	}
	repo, err := client.ReadRepo(t.Context(), forgeapi.ByRef(boundedRef(forgeapi.FamilyGitHub)))
	refusedForGood(t, "ReadRepo", err)
	if repo.ForgeID != 0 {
		t.Errorf("ReadRepo answered repository %d beside its refusal, want none", repo.ForgeID)
	}
	if got := wire.requests(); !slices.Equal(got, []string{"GET api.github.com/versions"}) {
		t.Errorf("requests = %q, want the versions read alone", got)
	}
}

func boundedRef(family forgeapi.Family) forgeapi.RepoRef {
	r := forgeapi.RepoRef{Family: family, Selector: "example/a", DisplayPath: "example/a"}
	r.ID = r.Encode()
	return r
}

// boundedProduct is one family's fake for a business read: its pin, its
// witness, the routes Open's witness exchange reads, and its ReadRepo route
// with a repository template whose PAD sits in a member the projection does
// not name.
type boundedProduct struct {
	witness  http.Header
	setup    map[string]boundedAnswer
	name     string
	route    string
	template string
	family   forgeapi.Family
}

func boundedProducts() []boundedProduct {
	return []boundedProduct{
		{
			name: "github", family: forgeapi.FamilyGitHub, witness: githubWitnessHeader,
			setup: map[string]boundedAnswer{ghesVersionsPath: {body: ghesServedPin}},
			route: "GET /api/v3/repos/example/a",
			template: `{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example","type":"Organization"},` +
				`"padding":[PAD]}`,
		},
		{
			name: "gitlab", family: forgeapi.FamilyGitLab, witness: gitlabWitnessHeader,
			route: "GET /api/v4/projects/example%2Fa",
			template: `{"id":3,"path_with_namespace":"example/a","namespace":{"id":7,"kind":"group","full_path":"example"},` +
				`"padding":[PAD]}`,
		},
		{
			name: "gitea", family: forgeapi.FamilyGitea,
			setup: map[string]boundedAnswer{versionRoute: {body: `{"version":"28.0.0"}`}, documentRoute: {body: giteaDocument}},
			route: "GET /api/v1/repos/example/a",
			template: `{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example","type":"Organization"},` +
				`"padding":[PAD]}`,
		},
	}
}

// openProduct opens p's client over a fake answering p's setup routes and its
// ReadRepo route with route.
func openProduct(t *testing.T, p boundedProduct, route boundedAnswer, opts ...forgeapi.Option) (*forgeapi.Client, *boundedFake) {
	t.Helper()
	routes := maps.Clone(p.setup)
	if routes == nil {
		routes = map[string]boundedAnswer{}
	}
	routes[p.route] = route
	f := newBoundedFake(t, p.witness, routes)
	client, err := openBounded(t, f, p.family, opts...)
	if err != nil {
		t.Fatalf("Setup: Open = %v", err)
	}
	return client, f
}

// A REST read's body at the bound decodes and is cached; one over it, one
// repeating a member and one with trailing data are attempted once under
// retries, answer no repository and leave no cache entry, so the next read
// sends no validator.
func TestReadRepoRefusesABodyTheValidationRefusesOnEveryFamily(t *testing.T) {
	tag := http.Header{"Etag": {`"v1"`}}
	for _, p := range boundedProducts() {
		plain := strings.Replace(p.template, `,"padding":[PAD]`, "", 1)
		for _, tc := range []struct {
			name    string
			body    string
			refused bool
		}{
			{name: "one_hundred_thousand_elements", body: filled(t, p.template, 100_000)},
			{name: "one_hundred_thousand_and_one_elements", body: filled(t, p.template, 100_001), refused: true},
			{name: "a_repeated_member", body: strings.Replace(plain, `{"id":3,`, `{"id":3,"id":3,`, 1), refused: true},
			{name: "a_member_repeated_case_folded", body: strings.Replace(plain, `{"id":3,`, `{"id":3,"ID":3,`, 1), refused: true},
			{name: "trailing_data", body: plain + ` {}`, refused: true},
			{name: "invalid_utf8", body: strings.Replace(plain, `{"id":3,`, "{\"id\":3,\"x\":\"\xff\",", 1), refused: true},
			{name: "a_lone_surrogate", body: strings.Replace(plain, `{"id":3,`, `{"id":3,"x":"\udc00",`, 1), refused: true},
		} {
			t.Run(p.name+"/"+tc.name, func(t *testing.T) {
				client, f := openProduct(t, p, boundedAnswer{body: tc.body, header: tag}, forgeapi.WithRetries(3))
				sel := forgeapi.ByRef(boundedRef(p.family))
				repo, err := client.ReadRepo(t.Context(), sel)
				wantValidator := `"v1"`
				if tc.refused {
					refusedForGood(t, "ReadRepo", err)
					if repo.ForgeID != 0 {
						t.Errorf("ReadRepo answered repository %d beside its refusal, want none", repo.ForgeID)
					}
					wantValidator = ""
				} else if err != nil || repo.ForgeID != 3 {
					t.Fatalf("ReadRepo = %d, %v, want repository 3", repo.ForgeID, err)
				}
				if n := len(f.sentTo(p.route)); n != 1 {
					t.Errorf("ReadRepo sent %d requests to %s, want one", n, p.route)
				}
				f.answer(p.route, boundedAnswer{body: plain, header: tag})
				if _, err := client.ReadRepo(t.Context(), sel); err != nil {
					t.Fatalf("the next ReadRepo = %v, want the repository", err)
				}
				sent := f.sentTo(p.route)
				if got := sent[len(sent)-1].ifNoneMatch; got != wantValidator {
					t.Errorf("the next ReadRepo sent If-None-Match %q, want %q", got, wantValidator)
				}
			})
		}
	}
}

// GitHub's owner-scoped ListRepos is a document: excess in the envelope's
// extensions or in its data is refused like any other body, once, no rows.
func TestGitHubOwnerListRefusesADocumentTheValidationRefuses(t *testing.T) {
	const document = "POST /api/graphql"
	const owner = `"repositoryOwner":{"repositories":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}}`
	for _, tc := range []struct {
		name, template string
		total          int
		refused        bool
	}{
		{name: "at_the_bound_in_extensions", template: `{"data":{` + owner + `},"extensions":{"cost":[PAD]}}`, total: 100_000},
		{name: "over_the_bound_in_extensions", template: `{"data":{` + owner + `},"extensions":{"cost":[PAD]}}`, total: 100_001, refused: true},
		{name: "over_the_bound_in_data", template: `{"data":{` + owner + `,"padding":[PAD]}}`, total: 100_001, refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBoundedFake(t, githubWitnessHeader, map[string]boundedAnswer{
				ghesVersionsPath: {body: ghesServedPin},
				document:         {body: filled(t, tc.template, tc.total)},
			})
			client, err := openBounded(t, f, forgeapi.FamilyGitHub, forgeapi.WithRetries(3))
			if err != nil {
				t.Fatalf("Setup: Open = %v", err)
			}
			page, err := client.ListRepos(t.Context(), forgeapi.WithOwner("example"))
			if !tc.refused {
				if err != nil {
					t.Fatalf("ListRepos = %v, want the empty page", err)
				}
			} else {
				refusedForGood(t, "ListRepos", err)
			}
			if len(page.Items) != 0 {
				t.Errorf("ListRepos answered %d rows, want none", len(page.Items))
			}
			if n := len(f.sentTo(document)); n != 1 {
				t.Errorf("ListRepos sent %d documents, want one", n)
			}
		})
	}
}

// A refusal whose mapping reads its body answers the validation's refusal
// when the body is refused; one its headers settle keeps that answer.
func TestADenialBodyTheValidationRefusesIsNeverAnEmptyMessage(t *testing.T) {
	for _, tc := range []struct {
		header http.Header
		name   string
		code   string
	}{
		{name: "no_scope_headers", code: forgeapi.CodeValidation},
		{
			name:   "a_scope_the_token_lacks",
			header: http.Header{"X-Accepted-Oauth-Scopes": {"repo"}, "X-Oauth-Scopes": {"read:user"}},
			code:   forgeapi.CodeScopeInsufficient,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := boundedProducts()[0]
			client, f := openProduct(t, p, boundedAnswer{status: http.StatusForbidden, header: tc.header, body: boundedStrings(100_001)}, forgeapi.WithRetries(3))
			_, err := client.ReadRepo(t.Context(), forgeapi.ByRef(boundedRef(p.family)))
			fe, ok := errors.AsType[*forgeapi.Error](err)
			if !ok || fe.Code != tc.code || fe.Status != http.StatusForbidden || fe.Retryable {
				t.Fatalf("ReadRepo = %v, want %q at 403, not retryable", err, tc.code)
			}
			if n := len(f.sentTo(p.route)); n != 1 {
				t.Errorf("ReadRepo sent %d requests, want one", n)
			}
		})
	}
}

// A 429 whose body the validation refuses keeps the limit its headers state,
// and the hold it installs defers the next read with nothing sent.
func TestALimitAnswerTheValidationRefusesKeepsItsHold(t *testing.T) {
	for _, p := range boundedProducts() {
		t.Run(p.name, func(t *testing.T) {
			client, f := openProduct(t, p, boundedAnswer{
				status: http.StatusTooManyRequests, header: http.Header{"Retry-After": {"60"}}, body: boundedStrings(100_001),
			}, forgeapi.WithRetries(0))
			sel := forgeapi.ByRef(boundedRef(p.family))
			_, err := client.ReadRepo(t.Context(), sel)
			fe, ok := errors.AsType[*forgeapi.Error](err)
			if !ok || fe.Kind != forgeapi.KindRateLimited || fe.RetryAfter != 60*time.Second {
				t.Fatalf("ReadRepo = %v, want %v with a 60s wait", err, forgeapi.KindRateLimited)
			}
			_, err = client.ReadRepo(t.Context(), sel)
			fe, ok = errors.AsType[*forgeapi.Error](err)
			if !ok || fe.Kind != forgeapi.KindDeferred || fe.Code != forgeapi.CodeReserveHeld || fe.RetryAfter <= 0 {
				t.Errorf("the next ReadRepo = %v, want %v, %q with its wait", err, forgeapi.KindDeferred, forgeapi.CodeReserveHeld)
			}
			if n := len(f.sentTo(p.route)); n != 1 {
				t.Errorf("the two reads sent %d requests, want the first alone", n)
			}
		})
	}
}

// A body that is not JSON at all keeps its status mapping: an HTML 404 is
// not found, and an HTML page answered 200 on a business read is refused.
func TestAnHTMLBodyKeepsItsStatusMapping(t *testing.T) {
	html := http.Header{"Content-Type": {"text/html"}}
	for _, p := range boundedProducts() {
		t.Run(p.name+"/a_404", func(t *testing.T) {
			client, _ := openProduct(t, p, boundedAnswer{status: http.StatusNotFound, header: html, body: `<html><body>Not Found</body></html>`})
			_, err := client.ReadRepo(t.Context(), forgeapi.ByRef(boundedRef(p.family)))
			if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Kind != forgeapi.KindNotFound || fe.Status != http.StatusNotFound {
				t.Errorf("ReadRepo = %v, want %v at 404", err, forgeapi.KindNotFound)
			}
		})
		t.Run(p.name+"/a_200", func(t *testing.T) {
			client, _ := openProduct(t, p, boundedAnswer{header: html, body: `<html><body>gateway</body></html>`})
			_, err := client.ReadRepo(t.Context(), forgeapi.ByRef(boundedRef(p.family)))
			if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeValidation || fe.Status != http.StatusOK {
				t.Errorf("ReadRepo = %v, want %q at 200", err, forgeapi.CodeValidation)
			}
		})
	}
}
