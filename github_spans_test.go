package forgeapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// spanSent is one request a [spanForge] answered.
type spanSent struct {
	path, inm, ims string
	page, status   int
}

// spanForge is a GitHub instance whose list routes send an ETag and a
// Last-Modified on every 200 and answer a replayed ETag 304, with
// X-GitHub-SSO on a route's every answer while sso names it. A 200 sends
// link as its Link field where it is set, else a next link before the last
// page; a 304 sends none, as GitHub's does.
type spanForge struct {
	pages map[string][]string
	fixed map[string]string
	sso   map[string]bool
	link  string
	sent  []spanSent
	mu    sync.Mutex
}

func newSpanForge() *spanForge {
	return &spanForge{
		pages: map[string][]string{},
		fixed: map[string]string{"/api/v3" + githubVersionsPath: githubServedVersions, "/api/v3/user": ownerUserBody},
		sso:   map[string]bool{},
	}
}

func (f *spanForge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if body, ok := f.fixed[r.URL.Path]; ok {
		_, _ = w.Write([]byte(body))
		return
	}
	pages, ok := f.pages[r.URL.Path]
	page, err := 1, error(nil)
	if q := r.URL.Query().Get("page"); q != "" {
		page, err = strconv.Atoi(q)
	}
	if !ok || err != nil || page < 1 || page > len(pages) {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	sum := sha256.Sum256([]byte(pages[page-1]))
	etag := `W/"` + hex.EncodeToString(sum[:8]) + `"`
	s := spanSent{path: r.URL.Path, page: page, inm: r.Header.Get("If-None-Match"), ims: r.Header.Get("If-Modified-Since"), status: http.StatusOK}
	if f.sso[r.URL.Path] {
		w.Header().Set("X-GitHub-SSO", githubSSOPartial)
	}
	w.Header().Set("ETag", etag)
	w.Header().Set("Last-Modified", "Mon, 01 Dec 2025 00:00:00 GMT")
	if s.inm == etag {
		s.status = http.StatusNotModified
		f.sent = append(f.sent, s)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	f.sent = append(f.sent, s)
	switch {
	case f.link != "":
		w.Header().Set("Link", f.link)
	case page < len(pages):
		w.Header().Set("Link", `<https://forge.example/next?page=`+strconv.Itoa(page+1)+`>; rel="next"`)
	}
	_, _ = w.Write([]byte(pages[page-1]))
}

func (f *spanForge) withSSO(path string, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sso[path] = on
}

// since answers the list requests sent from mark on, and the mark to take next.
func (f *spanForge) since(mark int) ([]spanSent, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sent[mark:]), len(f.sent)
}

func (f *spanForge) client(t *testing.T, token string) *Client {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return ownerClientOn(t, "github", srv, tokens(token))
}

func githubRepoRows(ids ...int) string {
	rows := make([]string, 0, len(ids))
	for _, id := range ids {
		n := strconv.Itoa(id)
		rows = append(rows, `{"id":`+n+`,"full_name":"example/r`+n+`","owner":{"id":7,"login":"example","type":"Organization"}}`)
	}
	return "[" + strings.Join(rows, ",") + "]"
}

// unconditional checks every request sent carried neither validator and was
// answered 200, one per page asked.
func unconditional(t *testing.T, name string, sent []spanSent, pages int) {
	t.Helper()
	if len(sent) != pages {
		t.Errorf("%s sent %d list request(s), want %d", name, len(sent), pages)
	}
	for _, s := range sent {
		if s.inm != "" || s.ims != "" || s.status != http.StatusOK {
			t.Errorf("%s sent page %d with If-None-Match %q and If-Modified-Since %q, answered %d, want neither validator and a 200", name, s.page, s.inm, s.ims, s.status)
		}
	}
}

// revalidated checks every request sent carried the held ETag and was
// answered 304, one per page asked.
func revalidated(t *testing.T, name string, sent []spanSent, pages int) {
	t.Helper()
	if len(sent) != pages {
		t.Errorf("%s sent %d list request(s), want %d", name, len(sent), pages)
	}
	for _, s := range sent {
		if s.inm == "" || s.status != http.StatusNotModified {
			t.Errorf("%s sent page %d with If-None-Match %q, answered %d, want the held ETag answered 304", name, s.page, s.inm, s.status)
		}
	}
}

func TestAnOwnerSpanningPageOnATokenNoAppHoldsIsSentUnconditional(t *testing.T) {
	type list struct {
		name, path string
		read       func(c *Client) (*Partial, int, error)
	}
	repos := list{"ListRepos", "/api/v3/user/repos", func(c *Client) (*Partial, int, error) {
		p, err := c.ListRepos(t.Context(), WithPageBound(2))
		return p.Partial, len(p.Items), err
	}}
	owners := list{"ListOwners", "/api/v3/user/orgs", func(c *Client) (*Partial, int, error) {
		p, err := c.ListOwners(t.Context(), WithPageBound(3))
		return p.Partial, len(p.Items), err
	}}
	for _, tc := range []struct {
		token string
		lists []list
	}{
		{"ghp_placeholder", []list{repos, owners}},
		{"gho_placeholder", []list{repos, owners}},
		{"github_pat_placeholder", []list{repos}},
		{"unprefixed-placeholder", []list{repos, owners}},
	} {
		for _, l := range tc.lists {
			t.Run(tc.token+"/"+l.name, func(t *testing.T) {
				f := newSpanForge()
				f.pages["/api/v3/user/repos"] = []string{githubRepoRows(1, 2), githubRepoRows(3)}
				f.pages["/api/v3/user/orgs"] = []string{githubOrgs(7, 8), githubOrgs(9)}
				c := f.client(t, tc.token)
				if p, _, err := l.read(c); err != nil || p != nil {
					t.Fatalf("first %s = %+v, %v, want a complete page", l.name, p, err)
				}
				_, mark := f.since(0)
				f.withSSO(l.path, true)
				p, rows, err := l.read(c)
				if err != nil {
					t.Fatal(err)
				}
				ssoWithheld(t, l.name+" with the header", p, rows)
				sent, mark := f.since(mark)
				unconditional(t, l.name+" with the header", sent, 1)
				f.withSSO(l.path, false)
				if p, _, err := l.read(c); err != nil || p != nil {
					t.Errorf("%s without the header = %+v, %v, want the fresh 200's complete page", l.name, p, err)
				}
				sent, _ = f.since(mark)
				unconditional(t, l.name+" without the header", sent, 1)
			})
		}
	}
}

func TestListAllOnATokenNoAppHoldsSendsEachOwnerSpanningPageUnconditional(t *testing.T) {
	f := newSpanForge()
	f.pages["/api/v3/user/repos"] = []string{githubRepoRows(1, 2), githubRepoRows(3)}
	c := f.client(t, "ghp_placeholder")
	key := func(r Repository) int64 { return r.ForgeID }
	if rows, err := ListAll(t.Context(), c.ListRepos, key, WithPageBound(2)); err != nil || len(rows) != 3 {
		t.Fatalf("first ListAll = %d rows, %v, want all 3", len(rows), err)
	}
	_, mark := f.since(0)
	f.withSSO("/api/v3/user/repos", true)
	rows, err := ListAll(t.Context(), c.ListRepos, key, WithPageBound(2))
	fe, ok := errors.AsType[*Error](err)
	if !ok || fe.Code != CodeListIncomplete || fe.Kind != KindForbidden || rows != nil {
		t.Fatalf("ListAll on a header page = %d rows, %v, want no rows and CodeListIncomplete, KindForbidden", len(rows), err)
	}
	sent, _ := f.since(mark)
	unconditional(t, "ListAll on a header page", sent, 1)
}

func TestListAllAfterAWithheldPageFinishesOnAFreshCompletePage(t *testing.T) {
	f := newSpanForge()
	f.pages["/api/v3/user/repos"] = []string{githubRepoRows(1, 2), githubRepoRows(3)}
	f.withSSO("/api/v3/user/repos", true)
	c := f.client(t, "ghp_placeholder")
	page, err := c.ListRepos(t.Context(), WithPageBound(2))
	if err != nil {
		t.Fatal(err)
	}
	ssoWithheld(t, "the stored page", page.Partial, 2)
	_, mark := f.since(0)
	f.withSSO("/api/v3/user/repos", false)
	rows, err := ListAll(t.Context(), c.ListRepos, func(r Repository) int64 { return r.ForgeID }, WithPageBound(2))
	if err != nil || len(rows) != 3 {
		t.Fatalf("ListAll once authorized = %d rows, %v, want all 3", len(rows), err)
	}
	sent, _ := f.since(mark)
	unconditional(t, "ListAll once authorized", sent, 2)
}

func TestAnOwnerSpanningPageOnAnAppTokenKeepsItsRevalidation(t *testing.T) {
	for _, token := range []string{"ghs_placeholder", "ghu_placeholder"} {
		t.Run(token, func(t *testing.T) {
			f := newSpanForge()
			f.pages["/api/v3/user/repos"] = []string{githubRepoRows(1, 2), githubRepoRows(3)}
			c := f.client(t, token)
			key := func(r Repository) int64 { return r.ForgeID }
			if rows, err := ListAll(t.Context(), c.ListRepos, key, WithPageBound(2)); err != nil || len(rows) != 3 {
				t.Fatalf("first ListAll = %d rows, %v, want all 3", len(rows), err)
			}
			_, mark := f.since(0)
			rows, err := ListAll(t.Context(), c.ListRepos, key, WithPageBound(2))
			if err != nil || len(rows) != 3 {
				t.Fatalf("revalidated ListAll = %d rows, %v, want the held 3", len(rows), err)
			}
			sent, mark := f.since(mark)
			revalidated(t, "ListAll", sent, 2)
			if page, err := c.ListRepos(t.Context(), WithPageBound(2)); err != nil || len(page.Items) != 2 {
				t.Errorf("single-page ListRepos = %d rows, %v, want the held 2", len(page.Items), err)
			}
			sent, _ = f.since(mark)
			revalidated(t, "single-page ListRepos", sent, 1)
		})
	}
}

func TestAOneOwnerListKeepsItsRevalidationOnATokenNoAppHolds(t *testing.T) {
	for _, tc := range []struct{ owner, path, fixed string }{
		{"example", "/api/v3/orgs/example/repos", githubProbeOrg},
		{"example-user", "/api/v3/user/repos", `{"id":42,"login":"example-user","type":"User"}`},
	} {
		t.Run(tc.path, func(t *testing.T) {
			f := newSpanForge()
			f.fixed["/api/v3/users/"+tc.owner] = tc.fixed
			f.fixed["/api/v3/repos/example/example/pulls"] = `[]`
			f.pages[tc.path] = []string{githubProbeRepos}
			c := f.client(t, "github_pat_placeholder")
			for range 2 {
				if _, err := c.GrantCaps(t.Context(), WithProbe(tc.owner, "pull_requests:read")); err != nil {
					t.Fatalf("GrantCaps = %v", err)
				}
			}
			sent, _ := f.since(0)
			if len(sent) != 2 || sent[0].inm != "" || sent[1].inm == "" || sent[1].status != http.StatusNotModified {
				t.Errorf("the probe's repository page sent %+v, want the second read revalidated and answered 304", sent)
			}
		})
	}
}

func githubIssueRows(numbers ...int) string {
	rows := make([]string, 0, len(numbers))
	for _, n := range numbers {
		s := strconv.Itoa(n)
		rows = append(rows, `{"id":`+s+`00,"number":`+s+`,"title":"Issue `+s+`","state":"open","html_url":"https://github.com/example/example/issues/`+s+`","user":{"login":"octocat","id":1,"type":"User"},"labels":[]}`)
	}
	return "[" + strings.Join(rows, ",") + "]"
}

// TestListAllOfARepositorysIssuesKeepsItsRevalidationOnAClassicToken: a
// repository's issue list answers one owner's rows, so a classic token's
// walk sends each stored page's ETag and finishes on the 304s.
func TestListAllOfARepositorysIssuesKeepsItsRevalidationOnAClassicToken(t *testing.T) {
	f := newSpanForge()
	f.pages["/api/v3/repos/example/example/issues"] = []string{githubIssueRows(1, 2), githubIssueRows(3)}
	c := f.client(t, "ghp_placeholder")
	repo := RepoRef{Family: FamilyGitHub, Selector: "example/example"}
	list := func(ctx context.Context, opts ...ListOption) (Page[Issue], error) {
		return c.ListIssues(ctx, repo, opts...)
	}
	key := func(i Issue) int { return i.Ref.Number }
	if rows, err := ListAll(t.Context(), list, key, WithPageBound(2)); err != nil || len(rows) != 3 {
		t.Fatalf("first ListAll = %d rows, %v, want all 3", len(rows), err)
	}
	_, mark := f.since(0)
	rows, err := ListAll(t.Context(), list, key, WithPageBound(2))
	if err != nil || len(rows) != 3 {
		t.Fatalf("revalidated ListAll = %d rows, %v, want the held 3", len(rows), err)
	}
	sent, _ := f.since(mark)
	revalidated(t, "ListAll of the issues", sent, 2)
}

// A full page revalidated by a 304 is answered with its held Link field,
// which is read before the page's fullness counts: a field the reader
// refuses is refused again, never read as a page after it.
func TestAFullRevalidatedGitHubPageStillRefusesAnUnreadLinkField(t *testing.T) {
	f := newSpanForge()
	f.pages["/api/v3/repos/example/example/issues"] = []string{githubIssueRows(1, 2)}
	f.link = `</next?page=2>; rel="next"; title="open`
	c := f.client(t, "ghp_placeholder")
	repo := RepoRef{Family: FamilyGitHub, Selector: "example/example"}
	for _, status := range []int{http.StatusOK, http.StatusNotModified} {
		_, mark := f.since(0)
		page, err := c.ListIssues(t.Context(), repo, WithPageBound(2))
		sent, _ := f.since(mark)
		if fe := asError(t, err); fe.Code != CodeAnswerMismatch || page.Next != "" || len(sent) != 1 || sent[0].status != status {
			t.Errorf("ListIssues on a full page answered %d = (next %q, %v) after %+v, want %s and no continuation", status, page.Next, err, sent, CodeAnswerMismatch)
		}
	}
}
