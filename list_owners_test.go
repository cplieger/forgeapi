package forgeapi

import (
	"context"
	"errors"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/transport"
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

func (f *ownerForge) arrived() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sent)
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

func (f *ownerForge) count(route string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, s := range f.sent {
		if s == route {
			n++
		}
	}
	return n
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

func githubOrgs(ids ...int) string {
	rows := make([]string, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, `{"id":`+strconv.Itoa(id)+`,"login":"org`+strconv.Itoa(id)+`"}`)
	}
	return "[" + strings.Join(rows, ",") + "]"
}

func gitlabGroups(ids ...int) string {
	rows := make([]string, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, `{"id":`+strconv.Itoa(id)+`,"full_path":"group`+strconv.Itoa(id)+`","web_url":"https://forge.example/groups/group`+strconv.Itoa(id)+`"}`)
	}
	return "[" + strings.Join(rows, ",") + "]"
}

func giteaOrgs(ids ...int) string {
	rows := make([]string, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, `{"id":`+strconv.Itoa(id)+`,"name":"org`+strconv.Itoa(id)+`"}`)
	}
	return "[" + strings.Join(rows, ",") + "]"
}

func githubOwnerForge() *ownerForge {
	f := newOwnerForge(func(h http.Header, page int) {
		h.Set("Link", `<https://forge.example/next?page=`+strconv.Itoa(page+1)+`>; rel="next"`)
	})
	f.fixed[githubUserRoute] = ownerUserBody
	f.fixed[githubVersionsRoute] = githubServedVersions
	return f
}

func gitlabOwnerForge() *ownerForge {
	f := newOwnerForge(func(h http.Header, page int) { h.Set("X-Next-Page", strconv.Itoa(page+1)) })
	f.fixed[gitlabDocumentRoute] = gitlabCurrentBody
	f.fixed["GET /api/v4/metadata"] = `{"version":"18.0.0"}`
	return f
}

func giteaOwnerForge() *ownerForge {
	f := newOwnerForge(func(http.Header, int) {})
	f.fixed[giteaUserRoute] = ownerUserBody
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
			g.maxItems, g.settingsAt = giteaTestMaxItems, g.clock()
		}
		d = g
	}
	if err != nil {
		t.Fatalf("Setup: open %s: %v", product, err)
	}
	return &Client{d: d}
}

// ownerProducts is each product's fake, its list route and how a page of it
// spells owners by id.
var ownerProducts = []struct {
	name, route string
	forge       func() *ownerForge
	rows        func(ids ...int) string
}{
	{"github", githubOrgsRoute, githubOwnerForge, githubOrgs},
	{"gitlab", gitlabGroupsRoute, gitlabOwnerForge, gitlabGroups},
	{"gitea", giteaOrgsRoute, giteaOwnerForge, giteaOrgs},
}

func ownerIDs(page Page[Owner]) []int64 {
	ids := make([]int64, 0, len(page.Items))
	for _, o := range page.Items {
		ids = append(ids, o.ForgeID)
	}
	return ids
}

func TestListOwnersAtBoundOneAnswersTheOwnNamespaceAlone(t *testing.T) {
	for _, p := range ownerProducts {
		t.Run(p.name, func(t *testing.T) {
			f := p.forge()
			f.set(p.route, p.rows(7), p.rows(8))
			c := ownerClient(t, p.name, f, tokens("unit-placeholder"))
			first, err := c.ListOwners(t.Context(), WithPageBound(1))
			if err != nil {
				t.Fatalf("ListOwners at bound 1 = %v", err)
			}
			if got := ownerIDs(first); !slices.Equal(got, []int64{42}) || first.Items[0].Kind != OwnerUser || first.Next == "" || first.Partial != nil {
				t.Fatalf("first page = %+v, want the own namespace alone with a Next and no Partial", first)
			}
			if n := f.count(p.route); n != 0 {
				t.Errorf("the first page sent %d list requests, want none", n)
			}
			second, err := c.ListOwners(t.Context(), WithPageBound(1), WithAfter(first.Next))
			if err != nil || !slices.Equal(ownerIDs(second), []int64{7}) || second.Next == "" {
				t.Fatalf("second page = %+v, %v, want owner 7 and a Next", second, err)
			}
			if got := f.query(p.route); got.Get("page") != "1" || got.Get("per_page")+got.Get("limit") != "1" {
				t.Errorf("the second page asked %v, want the forge's first page of one row", got)
			}
			third, err := c.ListOwners(t.Context(), WithPageBound(1), WithAfter(second.Next))
			if err != nil || !slices.Equal(ownerIDs(third), []int64{8}) {
				t.Errorf("third page = %+v, %v, want owner 8", third, err)
			}
		})
	}
}

func TestListOwnersAtBoundTwoAnswersTheOwnNamespaceAndOneOwner(t *testing.T) {
	for _, p := range ownerProducts {
		t.Run(p.name, func(t *testing.T) {
			f := p.forge()
			f.set(p.route, p.rows(7), p.rows(8))
			c := ownerClient(t, p.name, f, tokens("unit-placeholder"))
			first, err := c.ListOwners(t.Context(), WithPageBound(2))
			if err != nil || !slices.Equal(ownerIDs(first), []int64{42, 7}) || first.Next == "" {
				t.Fatalf("first page = %+v, %v, want the own namespace and owner 7 with a Next", first, err)
			}
			if got := f.query(p.route); got.Get("per_page")+got.Get("limit") != "1" {
				t.Errorf("the first page asked %v, want one row fewer than the bound", got)
			}
			second, err := c.ListOwners(t.Context(), WithPageBound(2), WithAfter(first.Next))
			if err != nil || !slices.Equal(ownerIDs(second), []int64{8}) {
				t.Errorf("second page = %+v, %v, want owner 8 alone: the own namespace is on the first page only", second, err)
			}
		})
	}
}

func TestListAllWalksListOwners(t *testing.T) {
	for _, p := range ownerProducts {
		t.Run(p.name, func(t *testing.T) {
			f := p.forge()
			f.set(p.route, p.rows(7, 8), p.rows(9))
			c := ownerClient(t, p.name, f, tokens("unit-placeholder"))
			rows, err := ListAll(t.Context(), c.ListOwners, func(o Owner) int64 { return o.ForgeID }, WithPageBound(3))
			if err != nil {
				t.Fatalf("ListAll(ListOwners) = %v", err)
			}
			got := make([]int64, 0, len(rows))
			for _, o := range rows {
				got = append(got, o.ForgeID)
			}
			if !slices.Equal(got, []int64{42, 7, 8, 9}) {
				t.Errorf("ListAll(ListOwners) = %v, want the own namespace then 7, 8 and 9", got)
			}
		})
	}
}

func TestAListReposContinuationIsRefusedByListOwners(t *testing.T) {
	for _, p := range ownerProducts {
		t.Run(p.name, func(t *testing.T) {
			f := p.forge()
			repos := map[string]string{"github": "GET /api/v3/user/repos", "gitlab": "GET /api/v4/projects", "gitea": "GET /api/v1/user/repos"}[p.name]
			f.set(repos, "["+giteaRepoNamed("one", 1)+"]", "["+giteaRepoNamed("two", 2)+"]")
			f.fixed[giteaOrgRoute] = giteaOrgBody
			if p.name == "gitlab" {
				f.set(repos, `[{"id":1,"path_with_namespace":"example/one","namespace":{"id":7,"kind":"group","full_path":"example"}}]`,
					`[{"id":2,"path_with_namespace":"example/two","namespace":{"id":7,"kind":"group","full_path":"example"}}]`)
			}
			if p.name == "github" {
				f.set(repos, `[{"id":1,"full_name":"example/one","owner":{"id":7,"login":"example"}}]`, `[{"id":2,"full_name":"example/two","owner":{"id":7,"login":"example"}}]`)
			}
			srv := f.serve(t)
			page, err := ownerClientOn(t, p.name, srv, tokens("unit-placeholder")).ListRepos(t.Context(), WithPageBound(1))
			if err != nil || page.Next == "" {
				t.Fatalf("Setup: ListRepos = %+v, %v, want a Next", page, err)
			}
			before := len(f.arrived())
			fresh := ownerClientOn(t, p.name, srv, tokens("unit-placeholder"))
			_, err = fresh.ListOwners(t.Context(), WithPageBound(1), WithAfter(page.Next))
			if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeCursorInvalid {
				t.Errorf("ListOwners with a ListRepos continuation = %v, want %q", err, CodeCursorInvalid)
			}
			if sent := f.arrived()[before:]; len(sent) != 0 {
				t.Errorf("the refused call sent %v, want nothing", sent)
			}
		})
	}
}

func TestListOwnersRefusesAnOwnerScope(t *testing.T) {
	f := githubOwnerForge()
	c := ownerClient(t, "github", f, tokens("unit-placeholder"))
	_, err := c.ListOwners(t.Context(), WithOwner("example"))
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeRequestInvalid {
		t.Errorf("ListOwners(WithOwner) = %v, want %q", err, CodeRequestInvalid)
	}
	if got := f.arrived(); len(got) != 0 {
		t.Errorf("sent %v, want nothing", got)
	}
}

func TestAFineGrainedTokensOwnerPageIsTokenScoped(t *testing.T) {
	f := githubOwnerForge()
	f.set(githubOrgsRoute, githubOrgs(7))
	c := ownerClient(t, "github", f, tokens("github_pat_placeholder"))
	page, err := c.ListOwners(t.Context())
	if err != nil {
		t.Fatalf("ListOwners = %v", err)
	}
	if !slices.Equal(ownerIDs(page), []int64{42}) || page.Next != "" || page.Partial == nil || page.Partial.Reason != PartialTokenScoped {
		t.Errorf("a fine-grained token's page = %+v, want the own namespace, %v and no Next", page, PartialTokenScoped)
	}
	if n := f.count(githubOrgsRoute); n != 0 {
		t.Errorf("read the organization list %d times, want never: it answers a fine-grained token empty", n)
	}
}

// appUserWalk runs an App user token's owner walk at bound 2 over orgs and
// installs, calling between after the first list's last page.
func appUserWalk(t *testing.T, f *ownerForge, between func()) ([]Page[Owner], error) {
	t.Helper()
	c := ownerClient(t, "github", f, tokens("ghu_placeholder"))
	var pages []Page[Owner]
	var after Cursor
	for range 10 {
		page, err := c.ListOwners(t.Context(), WithPageBound(2), WithAfter(after))
		if err != nil {
			return pages, err
		}
		pages = append(pages, page)
		if page.Next == "" {
			return pages, nil
		}
		if strings.HasPrefix(string(page.Next), githubInstallsCursorPrefix) && !strings.HasPrefix(string(after), githubInstallsCursorPrefix) {
			between()
		}
		after = page.Next
	}
	t.Fatal("the walk did not end in 10 pages")
	return nil, nil
}

const githubInstallsBody = `{"installations":[{"account":{"id":7,"login":"org7","type":"Organization"}},{"account":{"id":42,"login":"example-user","type":"User"}},{"account":{"id":11,"login":"org11","type":"Organization","html_url":"https://forge.example/org11"}},{"account":{"id":90,"slug":"an-enterprise"}}]}`

func TestAnAppUserTokensOwnerWalkAnswersEachOwnerOnce(t *testing.T) {
	f := githubOwnerForge()
	f.set(githubOrgsRoute, githubOrgs(7), githubOrgs(8))
	f.fixed[githubInstallsRoute] = githubInstallsBody
	pages, err := appUserWalk(t, f, func() {})
	if err != nil {
		t.Fatalf("the walk = %v", err)
	}
	var got []int64
	for _, p := range pages {
		got = append(got, ownerIDs(p)...)
	}
	if !slices.Equal(got, []int64{42, 7, 8, 11}) {
		t.Errorf("the walk answered %v, want 42, 7, 8 and 11 once each", got)
	}
	last := pages[len(pages)-1]
	if last.Partial == nil || last.Partial.Reason != PartialTokenScoped || last.Next != "" {
		t.Errorf("the last page = %+v, want %v and no Next", last, PartialTokenScoped)
	}
	for _, p := range pages[:len(pages)-1] {
		if p.Partial != nil {
			t.Errorf("an earlier page carries %+v, want none", p.Partial)
		}
	}
}

func TestAnAppUserTokensOwnerWalkAnswersAChangedMembership(t *testing.T) {
	f := githubOwnerForge()
	f.set(githubOrgsRoute, githubOrgs(7), githubOrgs(8))
	f.fixed[githubInstallsRoute] = githubInstallsBody
	_, err := appUserWalk(t, f, func() { f.set(githubOrgsRoute, githubOrgs(7), githubOrgs(8, 12)) })
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeListChanged || fe.Kind != KindConflict {
		t.Errorf("a walk whose organizations changed between its lists = %v, want %q, %v", err, CodeListChanged, KindConflict)
	}
}

// gitlabGroupsFinder is a GitLab instance answering GET /groups as
// app/finders/groups_finder.rb does: all_available true, or absent for an
// administrator, adds every public group; min_access_level reads direct
// memberships at or above it alone.
type gitlabGroupsFinder struct {
	member map[int]int // group id to the account's direct access level
	public []int
	admin  bool
}

func (g *gitlabGroupsFinder) answer(q url.Values) string {
	all := q.Get("all_available") == "true" || (!q.Has("all_available") && g.admin)
	var ids []int
	for _, id := range slices.Sorted(maps.Keys(g.member)) {
		if floor, err := strconv.Atoi(q.Get("min_access_level")); err == nil && g.member[id] < floor {
			continue
		}
		ids = append(ids, id)
	}
	if all {
		for _, id := range g.public {
			if _, ok := g.member[id]; !ok {
				ids = append(ids, id)
			}
		}
	}
	return gitlabGroups(ids...)
}

func TestGitLabListOwnersListsTheGroupsTheAccountBelongsTo(t *testing.T) {
	for _, admin := range []bool{false, true} {
		t.Run("admin_"+strconv.FormatBool(admin), func(t *testing.T) {
			finder := &gitlabGroupsFinder{member: map[int]int{7: 5, 8: 30}, public: []int{20}, admin: admin}
			var mu sync.Mutex
			var asked url.Values
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				body := gitlabCurrentBody
				if r.URL.Path == "/api/v4/groups" {
					mu.Lock()
					asked = r.URL.Query()
					mu.Unlock()
					body = finder.answer(r.URL.Query())
				}
				gitlabLastPage(w.Header(), r, body)
				if _, err := w.Write([]byte(body)); err != nil {
					t.Errorf("Setup: %v", err)
				}
			}))
			t.Cleanup(srv.Close)
			d, err := gitlabOpen(&Connection{WebBaseURL: srv.URL, Credential: tokens("unit-placeholder")}, time.Now,
				WithWireTransport(srv.Client().Transport), WithPlaintextHTTP(true), WithPrivateAddresses(true))
			if err != nil {
				t.Fatalf("Setup: %v", err)
			}
			page, err := (&Client{d: d}).ListOwners(t.Context())
			if err != nil {
				t.Fatalf("ListOwners = %v", err)
			}
			if got := ownerIDs(page); !slices.Equal(got, []int64{42, 7, 8}) {
				t.Errorf("ListOwners = %v, want the own namespace, the level-5 group 7 and group 8, never public group 20", got)
			}
			mu.Lock()
			defer mu.Unlock()
			if asked.Get("all_available") != "false" || asked.Has("min_access_level") {
				t.Errorf("the groups read asked %v, want all_available=false and no min_access_level", asked)
			}
		})
	}
}

// TestATokenWithoutTheScopeForOrganizationsKeepsItsOwnNamespace has each forge refuse
// the organizations or groups to a token that may read its account, for the scope
// and for other reasons.
func TestATokenWithoutTheScopeForOrganizationsKeepsItsOwnNamespace(t *testing.T) {
	// What github.com accepted for this route on 30 December 2026.
	github := http.Header{"X-Oauth-Scopes": {"gist, read:user"}, "X-Accepted-Oauth-Scopes": {"admin:org, read:org, repo, user, write:org"}}
	for name, tc := range map[string]struct {
		product, route, body string
		open                 func() *ownerForge
		header               http.Header
		status               int
		kept                 bool
	}{
		"github, without a scope for it": {
			product: "github", route: githubOrgsRoute, open: githubOwnerForge, status: 403, header: github, kept: true,
			body: `{"message":"You need at least read:org scope or user scope to list your organizations."}`,
		},
		"github, single sign-on":   {product: "github", route: githubOrgsRoute, open: githubOwnerForge, status: 403, header: http.Header{"X-Github-Sso": {"required; url=https://github.com/orgs/a/sso"}}, body: `{"message":"Resource protected by organization SAML enforcement."}`},
		"github, no such route":    {product: "github", route: githubOrgsRoute, open: githubOwnerForge, status: 404, body: `{"message":"Not Found"}`},
		"gitlab, without read_api": {product: "gitlab", route: gitlabGroupsRoute, open: gitlabOwnerForge, status: 403, body: `{"error":"insufficient_scope","error_description":"The request requires higher privileges than provided by the access token.","scope":"api read_api"}`, kept: true},
		"gitlab, a plain refusal":  {product: "gitlab", route: gitlabGroupsRoute, open: gitlabOwnerForge, status: 403, body: `{"message":"403 Forbidden"}`},
		"gitlab, no such route":    {product: "gitlab", route: gitlabGroupsRoute, open: gitlabOwnerForge, status: 404, body: `{"message":"404 Not Found"}`},
		"gitea, without read:organization": {
			product: "gitea", route: giteaOrgsRoute, open: giteaOwnerForge, status: 403, kept: true,
			body: `{"message":"token does not have at least one of required scope(s), required=[read:organization], token scope=read:user"}`,
		},
		"gitea, no such route": {product: "gitea", route: giteaOrgsRoute, open: giteaOwnerForge, status: 404, body: `{"message":"Not Found"}`},
	} {
		t.Run(name, func(t *testing.T) {
			f := tc.open()
			f.fixed[tc.route], f.status[tc.route], f.headers[tc.route] = tc.body, tc.status, tc.header
			c := ownerClient(t, tc.product, f, tokens("unit-placeholder"), WithRetries(0))
			page, err := c.ListOwners(t.Context())
			if n := f.count(tc.route); n != 1 {
				t.Fatalf("Setup: the list was asked for %d times, want once", n)
			}
			if !tc.kept {
				if fe := asError(t, err); fe.Status != tc.status {
					t.Errorf("ListOwners = %+v, %v, want the forge's %d", page, err, tc.status)
				}
				return
			}
			if err != nil {
				t.Fatalf("ListOwners = %v, want the own namespace", err)
			}
			if p := page.Partial; p == nil || p.Reason != PartialTokenScoped || p.OmittedAtLeast != 0 || page.Next != "" || !slices.Equal(ownerIDs(page), []int64{42}) {
				t.Errorf("ListOwners = %+v (partial %+v), want the own namespace marked %v and no Next", page, p, PartialTokenScoped)
			}
			rows, err := ListAll(t.Context(), c.ListOwners, func(o Owner) int64 { return o.ForgeID })
			if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeListIncomplete || fe.Kind != KindForbidden {
				t.Errorf("ListAll = %+v, %v, want %s: one owner is not taken for all", rows, err, CodeListIncomplete)
			}
			// The call that holds no namespace of its own has nothing to answer.
			alone, err := c.ListOwners(t.Context(), WithPageBound(1))
			if err != nil || alone.Next == "" {
				t.Fatalf("Setup: ListOwners of one row = %+v, %v", alone, err)
			}
			before := f.count(tc.route)
			next, err := c.ListOwners(t.Context(), WithPageBound(1), WithAfter(alone.Next))
			if fe := asError(t, err); fe.Status != http.StatusForbidden || f.count(tc.route) != before+1 {
				t.Errorf("the second page = %+v, %v, want the forge's refusal", next, err)
			}
		})
	}
}

// TestAGiteaFamilyThatHoldsTheListBackIsNoMissingScope answers the organizations with
// a throttle that Gitea sends as a 403, refuses the settings that the list needs first,
// and has the credential's own source refuse.
func TestAGiteaFamilyThatHoldsTheListBackIsNoMissingScope(t *testing.T) {
	throttled := giteaOwnerForge()
	throttled.fixed[giteaOrgsRoute], throttled.status[giteaOrgsRoute] = `{"message":"no"}`, http.StatusForbidden
	throttled.headers[giteaOrgsRoute] = http.Header{"Ratelimit": {"r=0;t=10"}}
	page, err := ownerClient(t, "gitea", throttled, tokens("unit-placeholder"), WithRetries(0)).ListOwners(t.Context())
	if err != nil || page.Partial == nil || page.Partial.Reason != PartialRateLimited || page.Next == "" {
		t.Errorf("under a throttle ListOwners = %+v (partial %+v), %v, want %v and a Next", page, page.Partial, err, PartialRateLimited)
	}
	const settings = "GET /api/v1/settings/api"
	refused := giteaOwnerForge()
	refused.fixed[settings], refused.status[settings] = `{"message":"no"}`, http.StatusForbidden
	c := ownerClient(t, "gitea", refused, tokens("unit-placeholder"), WithRetries(0))
	c.d.(*giteaClient).maxItems = 0
	page, err = c.ListOwners(t.Context())
	if fe := asError(t, err); fe.Status != http.StatusForbidden || refused.count(settings) != 1 || refused.count(giteaOrgsRoute) != 0 {
		t.Errorf("without the settings ListOwners = %+v, %v after %v, want their refusal and no request for the list", page, err, refused.arrived())
	}
	src := &heldSource{err: &Error{Kind: KindForbidden, Status: http.StatusForbidden}}
	src.calls.Store(1) // the account is this family's only read before the list
	own := giteaOwnerForge()
	own.set(giteaOrgsRoute, giteaOrgs(7))
	page, err = ownerClient(t, "gitea", own, src, WithRetries(0)).ListOwners(t.Context())
	if err == nil || own.count(giteaUserRoute) != 1 || own.count(giteaOrgsRoute) != 0 {
		t.Errorf("under a source that refuses ListOwners = %+v after %v, want its error", page, own.arrived())
	}
}

// TestAnAppUserTokenWithoutItsOrganizationsIsRefused keeps the walk over the
// installations from ending before it began.
func TestAnAppUserTokenWithoutItsOrganizationsIsRefused(t *testing.T) {
	f := githubOwnerForge()
	f.fixed[githubOrgsRoute], f.status[githubOrgsRoute] = `{"message":"no"}`, http.StatusForbidden
	f.headers[githubOrgsRoute] = http.Header{"X-Oauth-Scopes": {"gist"}, "X-Accepted-Oauth-Scopes": {"read:org"}}
	f.fixed[githubInstallsRoute] = githubInstallsBody
	page, err := ownerClient(t, "github", f, tokens("ghu_placeholder"), WithRetries(0)).ListOwners(t.Context())
	if fe := asError(t, err); fe.Status != http.StatusForbidden {
		t.Errorf("ListOwners = %+v, %v, want the refusal", page, err)
	}
}

// TestAHeldInCallReadMarksTheRowsReserveHeld is UG-7's pair on the one in-call
// read a base list makes, the owner list after the own namespace: held at the
// reserve, the rows are marked PartialReserveHeld with the pool and nothing is
// sent; throttled by the instance, they are marked PartialRateLimited and
// After sees the 429.
func TestAHeldInCallReadMarksTheRowsReserveHeld(t *testing.T) {
	t.Run("held", func(t *testing.T) {
		f := githubOwnerForge()
		f.set(githubOrgsRoute, githubOrgs(7))
		f.headers[githubUserRoute] = http.Header{
			"X-Ratelimit-Remaining": {"10"}, "X-Ratelimit-Limit": {"5000"}, "X-Ratelimit-Resource": {"core"},
			"X-Ratelimit-Reset": {strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)},
		}
		c := ownerClient(t, "github", f, tokens("unit-placeholder"), WithMutationReserve(50))
		page, err := c.ListOwners(t.Context())
		if err != nil {
			t.Fatalf("ListOwners = %v, want the held read marked on the rows", err)
		}
		if p := page.Partial; p == nil || p.Reason != PartialReserveHeld || p.Pool != "core" || !slices.Equal(ownerIDs(page), []int64{42}) || page.Next == "" {
			t.Errorf("ListOwners = %+v (partial %+v), want the own namespace marked %v on pool core with a Next", page, p, PartialReserveHeld)
		}
		if n := f.count(githubOrgsRoute); n != 0 {
			t.Errorf("the held read was sent %d times, want none", n)
		}
	})
	t.Run("throttled", func(t *testing.T) {
		f := githubOwnerForge()
		f.fixed[githubOrgsRoute] = `{"message":"API rate limit exceeded"}`
		f.status[githubOrgsRoute] = http.StatusTooManyRequests
		f.headers[githubOrgsRoute] = http.Header{"Retry-After": {"60"}}
		var mu sync.Mutex
		var statuses []int
		hook := WithAttemptHook(AttemptHook{After: func(_ context.Context, a Attempt, ans Answer) {
			mu.Lock()
			defer mu.Unlock()
			if a.Op == "ListOwners" {
				statuses = append(statuses, ans.Status)
			}
		}})
		c := ownerClient(t, "github", f, tokens("unit-placeholder"), hook, WithRetries(0))
		page, err := c.ListOwners(t.Context())
		if err != nil {
			t.Fatalf("ListOwners = %v, want the throttled read marked on the rows", err)
		}
		if p := page.Partial; p == nil || p.Reason != PartialRateLimited || p.Pool != "" || !slices.Equal(ownerIDs(page), []int64{42}) {
			t.Errorf("ListOwners = %+v (partial %+v), want the own namespace marked %v", page, p, PartialRateLimited)
		}
		mu.Lock()
		defer mu.Unlock()
		if !slices.Contains(statuses, http.StatusTooManyRequests) {
			t.Errorf("After saw statuses %v, want the 429", statuses)
		}
	})
}

// heldSource answers its token for the versions and account reads, then
// the hold err.
type heldSource struct {
	err   error
	calls atomic.Int32
}

func (s *heldSource) Token(context.Context) (string, error) {
	if s.calls.Add(1) <= 2 {
		return "unit-placeholder", nil
	}
	return "", s.err
}
func (*heldSource) Kind() CredKind   { return CredKindStatic }
func (*heldSource) State() CredState { return CredValid }

// A credential source's own throttle or hold says nothing the instance or
// the governor decided, so it is the call's error, never a partial page.
func TestASourcesHoldAfterTheOwnNamespaceIsTheCallsError(t *testing.T) {
	for name, held := range map[string]error{
		"throttle": &Error{Kind: KindRateLimited, RetryAfter: time.Minute},
		"reserve":  &Error{Code: CodeReserveHeld, Kind: KindDeferred, Pool: "core"},
		"an_inner_clients_reserve": errorOf(&transport.Failure{
			Code: codes.ReserveHeld, Kind: codes.KindDeferred, Pool: transport.Own("core"), Message: transport.Own("held"),
		}, nil),
		"a_missing_scope": &Error{Code: CodeScopeInsufficient, Kind: KindForbidden, Status: http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			f := githubOwnerForge()
			f.set(githubOrgsRoute, githubOrgs(7))
			src := &heldSource{err: held}
			c := ownerClient(t, "github", f, src, WithRetries(0))
			page, err := c.ListOwners(t.Context())
			if err == nil {
				t.Fatalf("ListOwners = %+v, want the source's hold as the error", page)
			}
			if got := f.arrived(); !slices.Equal(got, []string{githubVersionsRoute, githubUserRoute}) {
				t.Errorf("sent %v, want the versions and account reads before the source held", got)
			}
		})
	}
}

func TestAnAppUserOwnerContinuationRefusesAPageAnIntMayNotHold(t *testing.T) {
	c, err := githubOpen(staticConn(t, Connection{WebBaseURL: "https://forge.example"}, githubTestToken), time.Now)
	if err != nil {
		t.Fatalf("Setup: githubOpen: %v", err)
	}
	t.Cleanup(c.core.Close)
	set, err := ownerListing(nil)
	if err != nil {
		t.Fatalf("Setup: ownerListing: %v", err)
	}
	call := c.core.PageCall(transport.CallName{Op: "ListOwners", Scope: RepoRef{}.Encode()}, &set)
	for name, tc := range map[string]struct {
		page int64
		ok   bool
	}{
		"the first page":         {page: 1, ok: true},
		"the largest int32 page": {page: math.MaxInt32, ok: true},
		"page zero":              {page: 0},
		"a page past int32":      {page: math.MaxInt32 + 1},
	} {
		t.Run(name, func(t *testing.T) {
			position := append([]int64{tc.page, 42}, make([]int64, githubDigestWords)...)
			walk, err := githubOwnerWalkAt(call, Cursor(call.MintWide(githubOrgsCursorPrefix, position...)))
			if tc.ok {
				if err != nil || int64(walk.page) != tc.page || walk.own != 42 {
					t.Errorf("githubOwnerWalkAt = page %d own %d, %v; want page %d own 42", walk.page, walk.own, err, tc.page)
				}
				return
			}
			if f, ok := errors.AsType[*transport.Failure](err); !ok || f.Code != CodeCursorInvalid {
				t.Errorf("githubOwnerWalkAt = %v, want %q", err, CodeCursorInvalid)
			}
		})
	}
}

func TestAnAppUserOwnerWalkResumedAtAnotherBoundIsRefusedNamingBoth(t *testing.T) {
	f := githubOwnerForge()
	f.set(githubOrgsRoute, githubOrgs(7), githubOrgs(8))
	srv := f.serve(t)
	first, err := ownerClientOn(t, "github", srv, tokens("ghu_placeholder")).ListOwners(t.Context(), WithPageBound(2))
	if err != nil || !strings.HasPrefix(string(first.Next), githubOrgsCursorPrefix) {
		t.Fatalf("Setup: ListOwners = %+v, %v, want the App user walk's continuation", first, err)
	}
	before := len(f.arrived())
	_, err = ownerClientOn(t, "github", srv, tokens("ghu_placeholder")).ListOwners(t.Context(), WithPageBound(3), WithAfter(first.Next))
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeCursorInvalid || !strings.Contains(err.Error(), "page bound of 2 and this call's is 3") {
		t.Errorf("ListOwners at bound 3 from a bound 2 walk = %v, want %q naming both bounds", err, CodeCursorInvalid)
	}
	if sent := f.arrived()[before:]; len(sent) != 0 {
		t.Errorf("the refused call sent %v, want nothing", sent)
	}
}

func TestAGitHubOwnerWalkRefusesAnUnreadLinkField(t *testing.T) {
	unread := http.Header{"Link": {`</next?page=2>; rel="next"; title="open`}}
	refused := func(t *testing.T, err error) {
		t.Helper()
		if fe := asError(t, err); fe.Code != CodeAnswerMismatch || fe.Kind != KindUpstream {
			t.Errorf("the walk = %v, want %s", err, CodeAnswerMismatch)
		}
	}
	t.Run("own_list", func(t *testing.T) {
		f := githubOwnerForge()
		f.set(githubOrgsRoute, githubOrgs(7))
		f.headers[githubOrgsRoute] = unread
		_, err := ownerClient(t, "github", f, tokens("unit-placeholder")).ListOwners(t.Context(), WithPageBound(3))
		refused(t, err)
	})
	for name, route := range map[string]string{"app_first_list": githubOrgsRoute, "app_second_list": githubInstallsRoute, "app_replay": "", "app_empty_replay_page": ""} {
		t.Run(name, func(t *testing.T) {
			f := githubOwnerForge()
			f.set(githubOrgsRoute, githubOrgs(7), githubOrgs(8))
			if name == "app_empty_replay_page" {
				f.set(githubOrgsRoute, githubOrgs(7), "[]")
			}
			f.fixed[githubInstallsRoute] = githubInstallsBody
			if route != "" {
				f.headers[route] = unread
			}
			_, err := appUserWalk(t, f, func() {
				f.mu.Lock()
				defer f.mu.Unlock()
				switch route {
				case "":
					f.headers[githubOrgsRoute] = unread
				case githubOrgsRoute:
					delete(f.headers, githubOrgsRoute)
				}
			})
			refused(t, err)
		})
	}
}

func TestAGitHubPageNumberWalkReadsANextLinkWithNoQuery(t *testing.T) {
	f := newOwnerForge(func(h http.Header, _ int) { h.Set("Link", `</elsewhere>; rel="next"`) })
	f.fixed[githubUserRoute] = ownerUserBody
	f.fixed[githubVersionsRoute] = githubServedVersions
	f.set(githubOrgsRoute, githubOrgs(7), githubOrgs(8))
	c := ownerClient(t, "github", f, tokens("unit-placeholder"))
	rows, err := ListAll(t.Context(), c.ListOwners, func(o Owner) int64 { return o.ForgeID }, WithPageBound(2))
	got := make([]int64, 0, len(rows))
	for _, o := range rows {
		got = append(got, o.ForgeID)
	}
	if err != nil || !slices.Equal(got, []int64{42, 7, 8}) || f.query(githubOrgsRoute).Get("page") != "2" {
		t.Errorf("ListAll(ListOwners) under a next link with no query = (%v, %v), last page %q, want 42, 7 and 8 and page 2 on the organizations route", got, err, f.query(githubOrgsRoute).Get("page"))
	}
}
