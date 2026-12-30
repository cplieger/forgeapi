package forgeapi

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// repoListAnswer is one route's answer on a [repoListForge].
type repoListAnswer struct {
	header http.Header
	body   string
	status int
}

// repoListSent is one request a [repoListForge] received.
type repoListSent struct {
	query url.Values
	key   string
	body  string
}

// repoListForge answers each route from answers and 404 elsewhere, recording
// each request's route, query and body.
type repoListForge struct {
	answers map[string]repoListAnswer
	sent    []repoListSent
	mu      sync.Mutex
}

func newRepoListForge(answers map[string]repoListAnswer) *repoListForge {
	return &repoListForge{answers: answers}
}

func (f *repoListForge) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.EscapedPath()
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("Setup: reading %s: %v", key, err)
		}
		f.mu.Lock()
		f.sent = append(f.sent, repoListSent{key: key, query: r.URL.Query(), body: string(body)})
		a, ok := f.answers[key+"?"+r.URL.RawQuery]
		if !ok {
			a, ok = f.answers[key]
		}
		f.mu.Unlock()
		if !ok {
			a = repoListAnswer{status: http.StatusNotFound, body: `{"message":"Not Found"}`}
		}
		maps.Copy(w.Header(), a.header)
		gitlabLastPage(w.Header(), r, a.body)
		w.Header().Set("Content-Type", "application/json")
		if a.status != 0 {
			w.WriteHeader(a.status)
		}
		if _, err := w.Write([]byte(a.body)); err != nil {
			t.Errorf("Setup: writing %s: %v", key, err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// keys is every request's route, in order, less the setup reads every
// product's first request sends.
func (f *repoListForge) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, s := range f.sent {
		if s.key != githubVersionsRoute {
			out = append(out, s.key)
		}
	}
	return out
}

// last is the last request to key.
func (f *repoListForge) last(t *testing.T, key string) repoListSent {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range slices.Backward(f.sent) {
		if s.key == key {
			return s
		}
	}
	t.Fatalf("no request reached %s", key)
	return repoListSent{}
}

// repoListClient is product's client over f; a Gitea-family client reports
// version, "" for one detection has not read.
func repoListClient(t *testing.T, product string, f *repoListForge, version string, opts ...Option) *Client {
	t.Helper()
	if product == "github" {
		if _, ok := f.answers[githubVersionsRoute]; !ok {
			f.answers[githubVersionsRoute] = repoListAnswer{body: githubServedVersions}
		}
	}
	c := ownerClientOn(t, product, f.serve(t), tokens("unit-placeholder"), opts...)
	if g, ok := c.d.(*giteaClient); ok {
		g.version = version
	}
	return c
}

// Each product's repository list route as these cases serve it.
const (
	repoListGitHubREST  = "GET /api/v3/user/repos"
	repoListGitHubOwned = "POST /api/graphql"
	repoListGitLab      = "GET /api/v4/projects"
	repoListGitLabGroup = "GET /api/v4/groups/example/projects"
	repoListGitea       = "GET /api/v1/user/repos"
	repoListGiteaOwner  = "GET /api/v1/users/example/repos"
)

func githubListRow(id int, private bool) string {
	return `{"id":` + strconv.Itoa(id) + `,"full_name":"example/r` + strconv.Itoa(id) + `","private":` + strconv.FormatBool(private) +
		`,"owner":{"id":7,"login":"example","type":"Organization"}}`
}

func gitlabListRow(id int, visibility string) string {
	return `{"id":` + strconv.Itoa(id) + `,"path_with_namespace":"example/r` + strconv.Itoa(id) + `","visibility":"` + visibility +
		`","namespace":{"id":7,"kind":"group","full_path":"example"}}`
}

func giteaListRow(id int, private bool) string {
	return `{"id":` + strconv.Itoa(id) + `,"full_name":"example/r` + strconv.Itoa(id) + `","private":` + strconv.FormatBool(private) +
		`,"owner":{"id":7,"login":"example","type":"Organization"}}`
}

func repoRows(r ...string) string {
	out := "["
	for i, row := range r {
		if i > 0 {
			out += ","
		}
		out += row
	}
	return out + "]"
}

func repoIDs(page Page[Repository]) []int64 {
	ids := make([]int64, 0, len(page.Items))
	for i := range page.Items {
		ids = append(ids, page.Items[i].ForgeID)
	}
	return ids
}

// documentVariables is the variables a document request posted.
func documentVariables(t *testing.T, s repoListSent) map[string]any {
	t.Helper()
	var posted struct {
		Variables map[string]any `json:"variables"`
	}
	if err := json.Unmarshal([]byte(s.body), &posted); err != nil {
		t.Fatalf("Setup: decoding the posted document %q: %v", s.body, err)
	}
	return posted.Variables
}

func TestWithVisibilityIsSentAsTheForgesFilterWhereItHasOne(t *testing.T) {
	for _, test := range []struct {
		name       string
		visibility []ListOption
		rest, doc  any
	}{
		{name: "none", rest: "", doc: nil},
		{name: "private", visibility: []ListOption{WithVisibility(VisibilityPrivate)}, rest: "private", doc: "PRIVATE"},
		{name: "public", visibility: []ListOption{WithVisibility(VisibilityPublic)}, rest: "public", doc: "PUBLIC"},
	} {
		t.Run("github_rest_"+test.name, func(t *testing.T) {
			f := newRepoListForge(map[string]repoListAnswer{repoListGitHubREST: {body: repoRows(githubListRow(3, true))}})
			if _, err := repoListClient(t, "github", f, "").ListRepos(t.Context(), test.visibility...); err != nil {
				t.Fatalf("ListRepos = %v", err)
			}
			if got := f.last(t, repoListGitHubREST).query.Get("visibility"); got != test.rest {
				t.Errorf("ListRepos sent visibility=%q, want %q", got, test.rest)
			}
		})
		t.Run("github_document_"+test.name, func(t *testing.T) {
			f := newRepoListForge(map[string]repoListAnswer{repoListGitHubOwned: {body: githubOwnedPage(githubOwnedNode(3, true))}})
			opts := append([]ListOption{WithOwner("example")}, test.visibility...)
			if _, err := repoListClient(t, "github", f, "").ListRepos(t.Context(), opts...); err != nil {
				t.Fatalf("ListRepos(WithOwner) = %v", err)
			}
			vars := documentVariables(t, f.last(t, repoListGitHubOwned))
			if got, ok := vars["privacy"]; !ok || got != test.doc {
				t.Errorf("RepoOwned sent privacy %v (present %v), want %v", got, ok, test.doc)
			}
		})
	}
	for _, route := range []struct {
		name string
		key  string
		opts []ListOption
	}{
		{name: "membership", key: repoListGitLab},
		{name: "group", key: repoListGitLabGroup, opts: []ListOption{WithOwner("example")}},
	} {
		t.Run("gitlab_public_"+route.name, func(t *testing.T) {
			f := newRepoListForge(map[string]repoListAnswer{route.key: {body: repoRows(gitlabListRow(3, "public"))}})
			opts := append(slices.Clone(route.opts), WithVisibility(VisibilityPublic))
			if _, err := repoListClient(t, "gitlab", f, "").ListRepos(t.Context(), opts...); err != nil {
				t.Fatalf("ListRepos = %v", err)
			}
			if got := f.last(t, route.key).query.Get("visibility"); got != "public" {
				t.Errorf("ListRepos sent visibility=%q, want public", got)
			}
		})
	}
	t.Run("gitlab_public_user_namespace", func(t *testing.T) {
		userRoute := "GET /api/v4/users/example/projects"
		f := newRepoListForge(map[string]repoListAnswer{userRoute: {body: repoRows(gitlabListRow(3, "public"))}})
		if _, err := repoListClient(t, "gitlab", f, "").ListRepos(t.Context(), WithOwner("example"), WithVisibility(VisibilityPublic)); err != nil {
			t.Fatalf("ListRepos = %v", err)
		}
		if got := f.keys(); !slices.Equal(got, []string{repoListGitLabGroup, userRoute}) {
			t.Fatalf("ListRepos sent %v, want the group route then the user route", got)
		}
		if got := f.last(t, userRoute).query.Get("visibility"); got != "public" {
			t.Errorf("the user route sent visibility=%q, want public", got)
		}
	})
}

// GitLab answers a private profile's projects as an empty list, and its
// visibility parameter holds the list to one level ("List a user's
// projects", doc/api/projects.md), so an empty first page is hidden only
// where it states the list ends and no filter was sent or the user's
// projects at every level are empty too; a page the private filter emptied
// on the client is not.
func TestGitLabAUserNamespacesEmptyFirstPageIsProfileHidden(t *testing.T) {
	const (
		userRoute = "GET /api/v4/users/example/projects"
		probe     = userRoute + "?page=1&per_page=1"
	)
	nextPage2 := http.Header{"X-Next-Page": {"2"}}
	for _, test := range []struct {
		answers map[string]repoListAnswer
		name    string
		opts    []ListOption
		sent    int
		hidden  bool
	}{
		{name: "an_unfiltered_empty_list", answers: map[string]repoListAnswer{userRoute: {body: repoRows()}}, sent: 1, hidden: true},
		{
			name: "a_filtered_empty_list_of_a_user_with_projects", opts: []ListOption{WithVisibility(VisibilityPrivate)}, sent: 2,
			answers: map[string]repoListAnswer{userRoute: {body: repoRows()}, probe: {body: repoRows(gitlabListRow(3, "public"))}},
		},
		{
			name: "a_filtered_empty_list_of_a_hidden_profile", opts: []ListOption{WithVisibility(VisibilityPrivate)}, sent: 2, hidden: true,
			answers: map[string]repoListAnswer{userRoute: {body: repoRows()}, probe: {body: repoRows()}},
		},
		{
			name: "a_list_the_private_filter_emptied", opts: []ListOption{WithVisibility(VisibilityPrivate)}, sent: 1,
			answers: map[string]repoListAnswer{userRoute: {body: repoRows(gitlabListRow(3, "public"))}},
		},
		{name: "an_empty_first_page_naming_the_next", answers: map[string]repoListAnswer{userRoute: {body: repoRows(), header: nextPage2}}, sent: 1},
		{
			name: "a_filtered_empty_list_whose_probe_names_the_next", opts: []ListOption{WithVisibility(VisibilityPrivate)}, sent: 2,
			answers: map[string]repoListAnswer{userRoute: {body: repoRows()}, probe: {body: repoRows(), header: nextPage2}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newRepoListForge(test.answers)
			page, err := repoListClient(t, "gitlab", f, "").ListRepos(t.Context(), append([]ListOption{WithOwner("example")}, test.opts...)...)
			if err != nil || len(page.Items) != 0 {
				t.Fatalf("ListRepos = (%+v, %v), want no rows", page, err)
			}
			if hidden := page.Partial != nil && page.Partial.Reason == PartialProfileHidden; hidden != test.hidden {
				t.Errorf("ListRepos = partial %+v, want profile_hidden %t", page.Partial, test.hidden)
			}
			sent := 0
			for _, key := range f.keys() {
				if key == userRoute {
					sent++
				}
			}
			if sent != test.sent {
				t.Errorf("ListRepos sent the user route %d times, want %d", sent, test.sent)
			}
		})
	}
	t.Run("list_all_of_a_filtered_empty_list", func(t *testing.T) {
		f := newRepoListForge(map[string]repoListAnswer{userRoute: {body: repoRows()}, probe: {body: repoRows(gitlabListRow(3, "public"))}})
		c := repoListClient(t, "gitlab", f, "")
		rows, err := ListAll(t.Context(), c.ListRepos, func(r Repository) int64 { return r.ForgeID }, WithOwner("example"), WithVisibility(VisibilityPrivate))
		if err != nil || len(rows) != 0 {
			t.Errorf("ListAll = (%+v, %v), want the whole empty list", rows, err)
		}
	})
}

// GitLab's projects routes take visibility as public, internal or private
// (doc/api/projects.md "List all projects"), one level each, so the route
// holds the list to the filter and X-Total counts it.
func TestGitLabWithVisibilitySendsTheLevel(t *testing.T) {
	for v, level := range map[Visibility]string{VisibilityPrivate: "private", VisibilityPublic: "public", VisibilityInternal: "internal"} {
		t.Run(level, func(t *testing.T) {
			f := newRepoListForge(map[string]repoListAnswer{repoListGitLab: {header: http.Header{"X-Total": {"1"}}, body: repoRows(gitlabListRow(4, level))}})
			page, err := repoListClient(t, "gitlab", f, "").ListRepos(t.Context(), WithVisibility(v))
			if err != nil || !slices.Equal(repoIDs(page), []int64{4}) || page.Total == nil || *page.Total != 1 {
				t.Fatalf("ListRepos(%v) = (%+v, %v), want the row and its Total", v, page, err)
			}
			if got := f.last(t, repoListGitLab).query.Get("visibility"); got != level {
				t.Errorf("ListRepos(%v) sent visibility=%q, want %q", v, got, level)
			}
		})
	}
}

// GitHub's /user/repos takes visibility as all, public or private, and an
// internal repository is private there (its REST "private" is true), so
// the private and internal filters both send private and drop the other's
// rows.
func TestGitHubThePrivateAndInternalFiltersShareTheRoutesPrivate(t *testing.T) {
	row := func(id int, visibility string) string {
		return `{"id":` + strconv.Itoa(id) + `,"full_name":"example/r` + strconv.Itoa(id) + `","private":true,"visibility":"` + visibility +
			`","owner":{"id":7,"login":"example","type":"Organization"}}`
	}
	for v, want := range map[Visibility]int64{VisibilityPrivate: 1, VisibilityInternal: 2} {
		t.Run(v.String(), func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{"GET /api/v3/user/repos": repoRows(row(1, "private"), row(2, "internal"))})
			page, err := h.client.ListRepos(t.Context(), WithVisibility(v))
			if err != nil || !slices.Equal(repoIDs(page), []int64{want}) {
				t.Fatalf("ListRepos(%v) = (%v, %v), want row %d alone", v, repoIDs(page), err, want)
			}
			h.instance.mu.Lock()
			got := h.instance.queries["GET /api/v3/user/repos"].Get("visibility")
			h.instance.mu.Unlock()
			if got != "private" {
				t.Errorf("ListRepos(%v) sent visibility=%q, want private", v, got)
			}
		})
	}
}

func TestWithVisibilityFiltersTheRowsWhereTheForgeHasNoFilter(t *testing.T) {
	internal := `{"id":3,"full_name":"example/r3","private":false,"internal":true,"owner":{"id":7,"login":"example","type":"Organization"}}`
	for _, test := range []struct {
		visibility Visibility
		want       []int64
	}{
		{VisibilityPrivate, []int64{2}},
		{VisibilityPublic, []int64{1}},
		{VisibilityInternal, []int64{3}},
	} {
		t.Run("gitea_"+strconv.Itoa(int(test.visibility)), func(t *testing.T) {
			f := newRepoListForge(map[string]repoListAnswer{repoListGitea: {header: http.Header{"X-Total-Count": {"3"}}, body: repoRows(giteaListRow(1, false), giteaListRow(2, true), internal)}})
			page, err := repoListClient(t, "gitea", f, "28.0.0").ListRepos(t.Context(), WithVisibility(test.visibility))
			if err != nil {
				t.Fatalf("ListRepos = %v", err)
			}
			if got := repoIDs(page); !slices.Equal(got, test.want) || page.Total != nil {
				t.Errorf("ListRepos(%v) = rows %v, Total %v, want %v and no Total", test.visibility, got, page.Total, test.want)
			}
			if q := f.last(t, repoListGitea).query; len(q) != 2 || !q.Has(giteaKeyPage) || !q.Has(giteaKeyLimit) {
				t.Errorf("ListRepos sent %v, want the page and the limit alone", q)
			}
		})
	}
	t.Run("gitea_a_full_page_of_dropped_rows_continues", func(t *testing.T) {
		f := newRepoListForge(map[string]repoListAnswer{repoListGitea: {body: repoRows(giteaListRow(1, false))}})
		page, err := repoListClient(t, "gitea", f, "28.0.0").ListRepos(t.Context(), WithPageBound(1), WithVisibility(VisibilityPrivate))
		if err != nil || len(page.Items) != 0 || page.Next == "" {
			t.Errorf("ListRepos over a full page of public rows = %+v, %v, want no rows and a Next", page, err)
		}
	})
}

func TestWithVisibilityRefusesAnyOtherValueAndAnyOtherList(t *testing.T) {
	for _, product := range []string{"github", "gitlab", "gitea"} {
		for _, v := range []Visibility{VisibilityUnknown, VisibilityInternal + 1, -1} {
			t.Run(product+"_"+strconv.Itoa(int(v)), func(t *testing.T) {
				f := newRepoListForge(map[string]repoListAnswer{})
				_, err := repoListClient(t, product, f, "28.0.0").ListRepos(t.Context(), WithVisibility(v))
				if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeRequestInvalid {
					t.Errorf("ListRepos(WithVisibility(%d)) = %v, want %q", v, err, CodeRequestInvalid)
				}
				if sent := f.keys(); len(sent) != 0 {
					t.Errorf("the refused call sent %v, want nothing", sent)
				}
			})
		}
		t.Run(product+"_ListOwners", func(t *testing.T) {
			f := newRepoListForge(map[string]repoListAnswer{})
			_, err := repoListClient(t, product, f, "28.0.0").ListOwners(t.Context(), WithVisibility(VisibilityPrivate))
			if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeRequestInvalid {
				t.Errorf("ListOwners(WithVisibility) = %v, want %q", err, CodeRequestInvalid)
			}
			if sent := f.keys(); len(sent) != 0 {
				t.Errorf("the refused call sent %v, want nothing", sent)
			}
		})
	}
}

func TestAContinuationNamesTheVisibilityItWasMintedUnder(t *testing.T) {
	f := newRepoListForge(map[string]repoListAnswer{repoListGitea: {body: repoRows(giteaListRow(2, true))}})
	c := repoListClient(t, "gitea", f, "28.0.0")
	first, err := c.ListRepos(t.Context(), WithPageBound(1), WithVisibility(VisibilityPrivate))
	if err != nil || first.Next == "" {
		t.Fatalf("Setup: ListRepos(VisibilityPrivate) = %+v, %v, want a Next", first, err)
	}
	for name, opts := range map[string][]ListOption{
		"another visibility": {WithVisibility(VisibilityPublic)},
		"no visibility":      nil,
	} {
		before := len(f.keys())
		_, err := c.ListRepos(t.Context(), append([]ListOption{WithPageBound(1), WithAfter(first.Next)}, opts...)...)
		if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeCursorInvalid {
			t.Errorf("ListRepos under %s with the continuation = %v, want %q", name, err, CodeCursorInvalid)
		}
		if sent := f.keys()[before:]; len(sent) != 0 {
			t.Errorf("the refused continuation under %s sent %v, want nothing", name, sent)
		}
	}
	if _, err := c.ListRepos(t.Context(), WithPageBound(1), WithAfter(first.Next), WithVisibility(VisibilityPrivate)); err != nil {
		t.Errorf("ListRepos under the minting visibility = %v, want the next page", err)
	}
}

// An owner-repository continuation is the caller's to hand back, so one
// naming a page whose end an int cannot hold ends the walk.
// TestARepositoryWhoseOwnerIsHiddenIsTheCallsError lists a repository of an owner that
// both reads answer 404 for, as Forgejo does for a private organization whose
// repository the account works on. A page that marks it and goes on at itself never ends.
func TestARepositoryWhoseOwnerIsHiddenIsTheCallsError(t *testing.T) {
	hidden := repoListAnswer{status: http.StatusNotFound, body: `{"message":"Not Found"}`}
	f := newRepoListForge(map[string]repoListAnswer{
		repoListGitea:               {body: repoRows(`{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example"}}`)},
		"GET /api/v1/orgs/example":  hidden,
		"GET /api/v1/users/example": hidden,
	})
	c := repoListClient(t, "gitea", f, "16.0.5+gitea-1.22.0")
	c.d.(*giteaClient).named(true)
	page, err := c.ListRepos(t.Context())
	if fe := asError(t, err); fe.Code != CodeOwnerUnresolved {
		t.Errorf("ListRepos = %+v, %v, want %s", page, err, CodeOwnerUnresolved)
	}
}

func TestAGiteaOwnerPageFarPastTheStatedCountEndsTheWalk(t *testing.T) {
	f := newRepoListForge(map[string]repoListAnswer{repoListGiteaOwner: {header: http.Header{"X-Total-Count": {"4"}}, body: repoRows(giteaListRow(3, false))}})
	c := repoListClient(t, "gitea", f, "28.0.0")
	first, err := c.ListRepos(t.Context(), WithPageBound(2), WithOwner("example"))
	if err != nil || !strings.HasPrefix(string(first.Next), giteaCursorPrefix+"2.2.") {
		t.Fatalf("Setup: page 1 = (%+v, %v), want a continuation to page 2 at a limit of 2", first, err)
	}
	far := transport.MaxPosition
	after := Cursor(giteaCursorPrefix + strconv.Itoa(far) + strings.TrimPrefix(string(first.Next), giteaCursorPrefix+"2"))
	page, err := c.ListRepos(t.Context(), WithPageBound(2), WithOwner("example"), WithAfter(after))
	if err != nil || page.Next != "" {
		t.Errorf("ListRepos at page %d of 4 rows = (Next %q, %v), want the walk ended", far, page.Next, err)
	}
	if q := f.last(t, repoListGiteaOwner).query; q.Get("page") != strconv.Itoa(far) || q.Get("limit") != "2" {
		t.Errorf("the resumed page sent page %q and limit %q, want %d and 2", q.Get("page"), q.Get("limit"), far)
	}
}

func TestPageTotalIsTheCountTheForgeStatesForTheRowsAnswered(t *testing.T) {
	for _, test := range []struct {
		name, product, key, field, value string
		opts                             []ListOption
		want                             *int
	}{
		{name: "gitlab_stated", product: "gitlab", key: repoListGitLab, field: "X-Total", value: "5", want: new(5)},
		{name: "gitlab_absent", product: "gitlab", key: repoListGitLab},
		{name: "gitlab_public_filter_sent", product: "gitlab", key: repoListGitLab, field: "X-Total", value: "2", opts: []ListOption{WithVisibility(VisibilityPublic)}, want: new(2)},
		{name: "gitea_stated", product: "gitea", key: repoListGitea, field: "X-Total-Count", value: "4", want: new(4)},
		{name: "gitea_absent", product: "gitea", key: repoListGitea},
		{name: "gitea_owner_route_drops_rows", product: "gitea", key: repoListGiteaOwner, field: "X-Total-Count", value: "4", opts: []ListOption{WithOwner("example")}},
		{name: "github_states_none", product: "github", key: repoListGitHubREST},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := map[string]string{"github": repoRows(githubListRow(3, false)), "gitlab": repoRows(gitlabListRow(3, "public")), "gitea": repoRows(giteaListRow(3, false))}[test.product]
			answer := repoListAnswer{header: http.Header{}, body: body}
			if test.field != "" {
				answer.header.Set(test.field, test.value)
			}
			f := newRepoListForge(map[string]repoListAnswer{test.key: answer})
			page, err := repoListClient(t, test.product, f, "28.0.0").ListRepos(t.Context(), test.opts...)
			if err != nil {
				t.Fatalf("ListRepos = %v", err)
			}
			if (page.Total == nil) != (test.want == nil) || (page.Total != nil && *page.Total != *test.want) {
				t.Errorf("ListRepos Total = %v, want %v", page.Total, test.want)
			}
		})
	}
	for _, test := range []struct{ product, key, field string }{
		{"gitlab", repoListGitLab, "X-Total"},
		{"gitea", repoListGitea, "X-Total-Count"},
	} {
		for _, value := range []string{"-1", "many"} {
			t.Run(test.product+"_"+value, func(t *testing.T) {
				body := map[string]string{"gitlab": repoRows(gitlabListRow(3, "public")), "gitea": repoRows(giteaListRow(3, false))}[test.product]
				f := newRepoListForge(map[string]repoListAnswer{test.key: {header: http.Header{test.field: {value}}, body: body}})
				_, err := repoListClient(t, test.product, f, "28.0.0").ListRepos(t.Context())
				if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeValidation {
					t.Errorf("ListRepos over %s: %s = %v, want %q", test.field, value, err, CodeValidation)
				}
			})
		}
	}
}

func TestListAllUnderNoPageBudgetSendsNothingOnEveryListReposArm(t *testing.T) {
	for _, product := range []string{"gitlab", "gitea"} {
		for name, opts := range map[string][]ListOption{"credential": nil, "owner": {WithOwner("example")}} {
			t.Run(product+"_"+name, func(t *testing.T) {
				f := newRepoListForge(map[string]repoListAnswer{})
				c := repoListClient(t, product, f, "28.0.0", WithListPages(0))
				got, err := ListAll(t.Context(), c.ListRepos, func(r Repository) int64 { return r.ForgeID }, opts...)
				if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeListIncomplete || got != nil {
					t.Errorf("ListAll under WithListPages(0) = %v, %v, want %q and no rows", got, err, CodeListIncomplete)
				}
				if sent := f.keys(); len(sent) != 0 {
					t.Errorf("the instance received %v, want nothing", sent)
				}
			})
		}
	}
}

func githubOwnedNode(id int, private bool) string {
	return `{"databaseId":` + strconv.Itoa(id) + `,"nameWithOwner":"example/r` + strconv.Itoa(id) + `","url":"https://forge.example/example/r` +
		strconv.Itoa(id) + `","visibility":"` + map[bool]string{true: "PRIVATE", false: "PUBLIC"}[private] + `"}`
}

func githubOwnedPage(nodes ...string) string {
	return `{"data":{"repositoryOwner":{"__typename":"Organization","login":"example","url":"https://forge.example/example","databaseId":7,` +
		`"repositories":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":` + repoRows(nodes...) + `}}}}`
}

func TestEveryListedRepositoryCarriesItsForgeIDAndItsOwnersKind(t *testing.T) {
	org := Owner{ForgeID: 7, Login: "example", Kind: OwnerOrg}
	user := Owner{ForgeID: 9, Login: "someone", Kind: OwnerUser}
	userRow := func(id int) string {
		return `{"id":` + strconv.Itoa(id) + `,"full_name":"someone/r` + strconv.Itoa(id) + `","owner":{"id":9,"login":"someone"}}`
	}
	orgRow := func(id int) string {
		return `{"id":` + strconv.Itoa(id) + `,"full_name":"example/r` + strconv.Itoa(id) + `","owner":{"id":7,"login":"example"}}`
	}
	for _, test := range []struct {
		answers map[string]repoListAnswer
		name    string
		product string
		version string
		opts    []ListOption
		owners  []Owner
		sent    []string
	}{
		{
			name: "github_document", product: "github", opts: []ListOption{WithOwner("example")},
			answers: map[string]repoListAnswer{repoListGitHubOwned: {body: githubOwnedPage(githubOwnedNode(3, false))}},
			owners:  []Owner{{ForgeID: 7, Login: "example", Kind: OwnerOrg, WebURL: "https://forge.example/example"}},
			sent:    []string{repoListGitHubOwned},
		},
		{
			name: "github_rest", product: "github",
			answers: map[string]repoListAnswer{repoListGitHubREST: {body: `[{"id":3,"full_name":"someone/r3","owner":{"id":9,"login":"someone","type":"User"}}]`}},
			owners:  []Owner{user}, sent: []string{repoListGitHubREST},
		},
		{
			name: "gitlab", product: "gitlab",
			answers: map[string]repoListAnswer{repoListGitLab: {body: `[{"id":3,"path_with_namespace":"someone/r3","namespace":{"id":9,"kind":"user","full_path":"someone"}}]`}},
			owners:  []Owner{user}, sent: []string{repoListGitLab},
		},
		{
			name: "gitea_28", product: "gitea", version: "28.0.0",
			answers: map[string]repoListAnswer{repoListGitea: {body: `[{"id":3,"full_name":"someone/r3","owner":{"id":9,"login":"someone","type":"User"}}]`}},
			owners:  []Owner{user}, sent: []string{repoListGitea},
		},
		{
			name: "gitea_before_28", product: "gitea", version: "1.22.0",
			answers: map[string]repoListAnswer{
				repoListGitea:                {body: repoRows(orgRow(1), userRow(2), orgRow(3))},
				"GET /api/v1/orgs/example":   {body: `{"id":7,"name":"example"}`},
				"GET /api/v1/users/someone":  {body: `{"id":9,"login":"someone"}`},
				"GET /api/v1/orgs/someone":   {status: http.StatusNotFound, body: `{"message":"Not Found"}`},
				"GET /api/v1/users/example":  {status: http.StatusInternalServerError, body: `{}`},
				"GET /api/v1/orgs/elsewhere": {status: http.StatusInternalServerError, body: `{}`},
			},
			owners: []Owner{org, user, org},
			sent:   []string{repoListGitea, "GET /api/v1/orgs/example", "GET /api/v1/orgs/someone", "GET /api/v1/users/someone"},
		},
		{
			name: "forgejo", product: "gitea", version: "16.0.5+gitea-1.22.0",
			answers: map[string]repoListAnswer{
				repoListGitea:              {body: repoRows(orgRow(1))},
				"GET /api/v1/orgs/example": {body: `{"id":7,"name":"example"}`},
			},
			owners: []Owner{org}, sent: []string{repoListGitea, "GET /api/v1/orgs/example"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newRepoListForge(test.answers)
			page, err := repoListClient(t, test.product, f, test.version).ListRepos(t.Context(), test.opts...)
			if err != nil {
				t.Fatalf("ListRepos = %v", err)
			}
			if len(page.Items) != len(test.owners) {
				t.Fatalf("ListRepos answered %d rows, want %d", len(page.Items), len(test.owners))
			}
			for i, want := range test.owners {
				got := page.Items[i].Owner
				if want.WebURL == "" {
					got.WebURL = ""
				}
				if got != want || page.Items[i].ForgeID <= 0 {
					t.Errorf("row %d = ForgeID %d, Owner %+v, want a positive ForgeID and %+v", i, page.Items[i].ForgeID, got, want)
				}
			}
			if got := f.keys(); !slices.Equal(got, test.sent) {
				t.Errorf("ListRepos sent %v, want %v: one owner read per distinct owner", got, test.sent)
			}
		})
	}
}

func TestARepositoryRowWithoutItsKeysIsRefused(t *testing.T) {
	for _, row := range []struct{ name, github, gitlab, gitea string }{
		{
			name:   "no_id",
			github: `{"full_name":"example/a","owner":{"id":7,"login":"example"}}`,
			gitlab: `{"path_with_namespace":"example/a","namespace":{"id":7,"kind":"group","full_path":"example"}}`,
			gitea:  `{"full_name":"example/a","owner":{"id":7,"login":"example","type":"Organization"}}`,
		},
		{
			name:   "no_owner_id",
			github: `{"id":3,"full_name":"example/a","owner":{"login":"example"}}`,
			gitlab: `{"id":3,"path_with_namespace":"example/a","namespace":{"kind":"group","full_path":"example"}}`,
			gitea:  `{"id":3,"full_name":"example/a","owner":{"login":"example","type":"Organization"}}`,
		},
		{
			name:   "no_owner_login",
			github: `{"id":3,"full_name":"example/a","owner":{"id":7}}`,
			gitlab: `{"id":3,"path_with_namespace":"example/a","namespace":{"id":7,"kind":"group"}}`,
			gitea:  `{"id":3,"full_name":"example/a","owner":{"id":7,"type":"Organization"}}`,
		},
	} {
		for _, test := range []struct {
			product, key, body string
			opts               []ListOption
		}{
			{"github", repoListGitHubREST, "[" + row.github + "]", nil},
			{"gitlab", repoListGitLab, "[" + row.gitlab + "]", nil},
			{"gitea", repoListGitea, "[" + row.gitea + "]", nil},
		} {
			t.Run(row.name+"_"+test.product, func(t *testing.T) {
				f := newRepoListForge(map[string]repoListAnswer{test.key: {body: test.body}})
				_, err := repoListClient(t, test.product, f, "28.0.0").ListRepos(t.Context(), test.opts...)
				if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeValidation {
					t.Errorf("ListRepos over %s = %v, want %q", test.body, err, CodeValidation)
				}
			})
		}
	}
	for name, node := range map[string]string{
		"no_id":          `{"nameWithOwner":"example/a","url":"https://forge.example/example/a"}`,
		"no_owner_id":    "",
		"no_owner_login": "",
	} {
		t.Run(name+"_github_document", func(t *testing.T) {
			page := githubOwnedPage(githubOwnedNode(3, false))
			switch name {
			case "no_id":
				page = githubOwnedPage(node)
			case "no_owner_id":
				page = `{"data":{"repositoryOwner":{"__typename":"Organization","login":"example",` +
					`"repositories":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[` + githubOwnedNode(3, false) + `]}}}}`
			case "no_owner_login":
				page = `{"data":{"repositoryOwner":{"__typename":"Organization","databaseId":7,` +
					`"repositories":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[` + githubOwnedNode(3, false) + `]}}}}`
			}
			f := newRepoListForge(map[string]repoListAnswer{repoListGitHubOwned: {body: page}})
			_, err := repoListClient(t, "github", f, "").ListRepos(t.Context(), WithOwner("example"))
			if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeValidation {
				t.Errorf("ListRepos(WithOwner) over %s = %v, want %q", page, err, CodeValidation)
			}
		})
	}
}

func TestAnOwnerReadThatCannotBeTheRowsOwnerIsAMismatch(t *testing.T) {
	for _, test := range []struct {
		answers map[string]repoListAnswer
		name    string
		sent    []string
	}{
		{
			name: "another_id",
			answers: map[string]repoListAnswer{
				repoListGitea:              {body: repoRows(`{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example"}}`)},
				"GET /api/v1/orgs/example": {body: `{"id":8,"name":"example"}`},
			},
			sent: []string{repoListGitea, "GET /api/v1/orgs/example"},
		},
		{
			name:    "an_unaddressable_login",
			answers: map[string]repoListAnswer{repoListGitea: {body: repoRows(`{"id":3,"full_name":"example/a","owner":{"id":7,"login":"../admin"}}`)}},
			sent:    []string{repoListGitea},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newRepoListForge(test.answers)
			_, err := repoListClient(t, "gitea", f, "1.22.0").ListRepos(t.Context())
			if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeAnswerMismatch {
				t.Errorf("ListRepos = %v, want %q", err, CodeAnswerMismatch)
			}
			if got := f.keys(); !slices.Equal(got, test.sent) {
				t.Errorf("ListRepos sent %v, want %v", got, test.sent)
			}
		})
	}
	t.Run("read_repo_another_id", func(t *testing.T) {
		f := newRepoListForge(map[string]repoListAnswer{
			"GET /api/v1/repos/example/a": {body: `{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example"}}`},
			"GET /api/v1/orgs/example":    {body: `{"id":8,"name":"example"}`},
		})
		_, err := repoListClient(t, "gitea", f, "1.22.0").ReadRepo(t.Context(), ByRef(ref(FamilyGitea, "example/a")))
		if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeAnswerMismatch {
			t.Errorf("ReadRepo = %v, want %q", err, CodeAnswerMismatch)
		}
	})
}

func TestAnOwnerReadTheTokenIsRefusedAnswersTheRecordsOwnerWithItsKindUnknown(t *testing.T) {
	const refused = `{"message":"token does not have at least one of required scope(s), required=[read:organization], token scope=read:repository"}`
	orgRead := repoListAnswer{status: http.StatusForbidden, body: refused}
	org := Owner{ForgeID: 7, Login: "example", Kind: OwnerUnknown}
	user := Owner{ForgeID: 9, Login: "someone", Kind: OwnerUnknown}
	for _, product := range []struct {
		name, version string
		forgejo       bool
	}{
		{"gitea_1.22", "1.22.0", false},
		{"forgejo", "16.0.5+gitea-1.22.0", true},
	} {
		client := func(t *testing.T, f *repoListForge) *Client {
			t.Helper()
			c := repoListClient(t, "gitea", f, product.version)
			c.d.(*giteaClient).named(product.forgejo)
			return c
		}
		t.Run(product.name+"_list_repos", func(t *testing.T) {
			f := newRepoListForge(map[string]repoListAnswer{
				repoListGitea: {body: repoRows(
					`{"id":1,"full_name":"example/r1","owner":{"id":7,"login":"example"}}`,
					`{"id":2,"full_name":"someone/r2","owner":{"id":9,"login":"someone"}}`,
					`{"id":3,"full_name":"example/r3","owner":{"id":7,"login":"example"}}`,
				)},
				"GET /api/v1/orgs/example":  orgRead,
				"GET /api/v1/orgs/someone":  {status: http.StatusNotFound, body: `{"message":"Not Found"}`},
				"GET /api/v1/users/someone": {status: http.StatusForbidden, body: refused},
			})
			page, err := client(t, f).ListRepos(t.Context())
			if err != nil {
				t.Fatalf("ListRepos = %v, want the authorized rows with their owners' kinds unknown", err)
			}
			if page.Partial != nil || len(page.Items) != 3 {
				t.Fatalf("ListRepos = %d rows (partial %+v), want 3 rows unmarked", len(page.Items), page.Partial)
			}
			for i, want := range []Owner{org, user, org} {
				if got := page.Items[i].Owner; got != want {
					t.Errorf("row %d owner = %+v, want %+v", i, got, want)
				}
			}
			want := []string{repoListGitea, "GET /api/v1/orgs/example", "GET /api/v1/orgs/someone", "GET /api/v1/users/someone"}
			if got := f.keys(); !slices.Equal(got, want) {
				t.Errorf("ListRepos sent %v, want %v: one refused read per distinct owner", got, want)
			}
		})
		t.Run(product.name+"_read_repo", func(t *testing.T) {
			f := newRepoListForge(map[string]repoListAnswer{
				"GET /api/v1/repos/example/a": {body: `{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example"}}`},
				"GET /api/v1/orgs/example":    orgRead,
			})
			repo, err := client(t, f).ReadRepo(t.Context(), ByRef(ref(FamilyGitea, "example/a")))
			if err != nil || repo.ForgeID != 3 || repo.Owner != org {
				t.Fatalf("ReadRepo = %+v, %v, want repository 3 owned by %+v", repo, err, org)
			}
		})
		t.Run(product.name+"_resolve_owner", func(t *testing.T) {
			f := newRepoListForge(map[string]repoListAnswer{"GET /api/v1/orgs/example": orgRead})
			_, err := client(t, f).ResolveOwner(t.Context(), "example")
			if fe, ok := errors.AsType[*Error](err); !ok || fe.Kind != KindForbidden || fe.Status != http.StatusForbidden {
				t.Errorf("ResolveOwner = %v, want %v: the owner read is the call's own answer", err, KindForbidden)
			}
		})
	}
}

func TestAThrottledOwnerReadMarksTheRowsAndResumesAtTheirPage(t *testing.T) {
	f := newRepoListForge(map[string]repoListAnswer{
		repoListGitea: {body: repoRows(`{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example"}}`)},
		"GET /api/v1/orgs/example": {
			status: http.StatusTooManyRequests, header: http.Header{"Retry-After": {"60"}}, body: `{"message":"rate limited"}`,
		},
	})
	srv := f.serve(t)
	client := func() *Client {
		c := ownerClientOn(t, "gitea", srv, tokens("unit-placeholder"), WithRetries(0))
		c.d.(*giteaClient).version = "1.22.0"
		return c
	}
	page, err := client().ListRepos(t.Context(), WithPageBound(1))
	if err != nil {
		t.Fatalf("ListRepos = %v, want the throttled read marked on the rows", err)
	}
	want := Partial{Reason: PartialRateLimited, Fetched: 1}
	if page.Partial == nil || *page.Partial != want || len(page.Items) != 1 || page.Items[0].Owner.Kind != OwnerUnknown || page.Total != nil {
		t.Fatalf("ListRepos = %+v (partial %+v), want the row with its kind unknown, marked %+v", page, page.Partial, want)
	}
	f.mu.Lock()
	f.answers["GET /api/v1/orgs/example"] = repoListAnswer{body: `{"id":7,"name":"example"}`}
	f.mu.Unlock()
	resumed, err := client().ListRepos(t.Context(), WithPageBound(1), WithAfter(page.Next))
	if err != nil || len(resumed.Items) != 1 || resumed.Items[0].Owner.Kind != OwnerOrg {
		t.Fatalf("ListRepos(WithAfter(the marked page's Next)) on a client the throttle does not hold = %+v, %v, want the row with its kind", resumed, err)
	}
	if got := f.last(t, repoListGitea).query.Get(giteaKeyPage); got != "1" {
		t.Errorf("the resumed call read page %q, want the marked page again", got)
	}
}

func TestAHeldOwnerReadMarksTheRowsReserveHeld(t *testing.T) {
	f := newRepoListForge(map[string]repoListAnswer{
		repoListGitea: {
			header: http.Header{"Ratelimit": {`"baseline";r=10;t=600`}, "Ratelimit-Policy": {`"baseline";q=5000;w=600`}},
			body:   repoRows(`{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example"}}`),
		},
		"GET /api/v1/orgs/example": {body: `{"id":7,"name":"example"}`},
	})
	c := repoListClient(t, "gitea", f, "16.0.5+gitea-1.22.0", WithMutationReserve(50))
	c.d.(*giteaClient).named(true)
	page, err := c.ListRepos(t.Context(), WithPageBound(1))
	if err != nil {
		t.Fatalf("ListRepos = %v, want the held read marked on the rows", err)
	}
	want := Partial{Reason: PartialReserveHeld, Fetched: 1, Pool: PoolService}
	if page.Partial == nil || *page.Partial != want || len(page.Items) != 1 || page.Items[0].Owner.Kind != OwnerUnknown || page.Next == "" {
		t.Errorf("ListRepos = %+v (partial %+v), want the row with its kind unknown, marked %+v, with a Next", page, page.Partial, want)
	}
	if got := f.keys(); !slices.Equal(got, []string{repoListGitea}) {
		t.Errorf("ListRepos sent %v, want the page alone: the held read is never sent", got)
	}
}

func TestARevalidatedGitLabPageKeepsTheTotalItsAnswerStated(t *testing.T) {
	in := gitlabNewInstance()
	var notModified atomic.Int64
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `W/"projects"`)
		w.Header().Set("X-Next-Page", "")
		if r.Header.Get("If-None-Match") == `W/"projects"` {
			notModified.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Total", "5")
		_, _ = io.WriteString(w, repoRows(gitlabListRow(3, "public")))
	}))
	t.Cleanup(in.server.Close)
	h := gitlabNewHarnessOver(t, in)
	if _, err := h.client.ListRepos(t.Context()); err != nil {
		t.Fatalf("Setup: ListRepos = %v", err)
	}
	page, err := h.client.ListRepos(t.Context())
	if err != nil || notModified.Load() != 1 {
		t.Fatalf("Setup: the second ListRepos = %v after %d not-modified answer(s), want one served", err, notModified.Load())
	}
	if page.Total == nil || *page.Total != 5 {
		t.Errorf("a revalidated ListRepos = Total %v, want 5, the total the held answer stated", page.Total)
	}
}

func TestWithRunStateIsRefusedByEveryListOfSomethingOtherThanRuns(t *testing.T) {
	for _, product := range []string{"github", "gitlab", "gitea"} {
		for name, list := range map[string]func(*Client) error{
			"ListRepos":  func(c *Client) error { _, err := c.ListRepos(t.Context(), WithRunState(RunQueued)); return err },
			"ListOwners": func(c *Client) error { _, err := c.ListOwners(t.Context(), WithRunState(RunQueued)); return err },
		} {
			t.Run(product+"_"+name, func(t *testing.T) {
				f := newRepoListForge(map[string]repoListAnswer{})
				err := list(repoListClient(t, product, f, "28.0.0"))
				if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeRequestInvalid {
					t.Errorf("%s(WithRunState) = %v, want %q", name, err, CodeRequestInvalid)
				}
				if sent := f.keys(); len(sent) != 0 {
					t.Errorf("the refused call sent %v, want nothing", sent)
				}
			})
		}
	}
}
