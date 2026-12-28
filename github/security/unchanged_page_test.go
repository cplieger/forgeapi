package security_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/forgeapi/v3/github/security"
)

// grown answers the Dependabot list's first page as GitHub does before and
// after an alert was added past it: the page's body and so its ETag stay, its
// 200 names a next page only afterwards, and its 304 names none (measured on
// 28 December 2026: four lists' 304 carried no Link).
type grown struct {
	sent  []string
	added bool
}

func (g *grown) RoundTrip(r *http.Request) (*http.Response, error) {
	held := r.Header.Get("If-None-Match") != ""
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}, "X-Github-Request-Id": {"A:B:C"}}, Request: r, ProtoMajor: 1, ProtoMinor: 1}
	body := `["2022-11-28","2026-03-10"]`
	if strings.HasSuffix(r.URL.Path, "/dependabot/alerts") {
		body = `[{"number":1,"state":"open"}]`
		resp.Header.Set("ETag", `"page"`)
		switch {
		case held:
			g.sent = append(g.sent, "held")
			resp.StatusCode, body = http.StatusNotModified, ""
		default:
			g.sent = append(g.sent, "plain")
			if g.added {
				resp.Header.Set("Link", `<https://api.github.com/repositories/1/dependabot/alerts?per_page=1&after=c1>; rel="next"`)
			}
		}
	}
	resp.Body = io.NopCloser(strings.NewReader(body))
	return resp, nil
}

func TestAnUnchangedFullPageIsReadAgainBeforeItEndsAListPagedByCursor(t *testing.T) {
	g := &grown{}
	c := githubtest.New(t, forgeapi.ProductGitHubCom).Client(t, "security-test-token", forgeapi.WithWireTransport(g))
	list := func() forgeapi.Page[security.Finding] {
		t.Helper()
		page, err := security.ListFindings(t.Context(), c, widgetRef, security.ClassDependency, nil, forgeapi.WithPageBound(1))
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("ListFindings = (%+v, %v), want the one alert", page, err)
		}
		return page
	}
	if page := list(); page.Next != "" {
		t.Fatalf("the first read continues at %q, want its end", page.Next)
	}
	g.added = true
	if page := list(); page.Next == "" {
		t.Errorf("the read after an alert was added ends the list after %v, want a page after it", g.sent)
	}
}
