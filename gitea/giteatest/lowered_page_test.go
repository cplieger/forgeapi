package giteatest_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
)

// lowered is a site whose administrator lowered max_response_items to most
// while the client was in use: every page is cut at it, whatever is asked for
// (gitea-src modules/setting/api.go, services/convert/utils.go ToCorrectPageSize).
type lowered struct {
	http.RoundTripper
	most atomic.Int64
}

func (l *lowered) RoundTrip(r *http.Request) (*http.Response, error) {
	most := l.most.Load()
	if most == 0 {
		return l.RoundTripper.RoundTrip(r)
	}
	r = r.Clone(r.Context())
	if q := r.URL.Query(); q.Get("limit") != "" {
		if n, _ := strconv.ParseInt(q.Get("limit"), 10, 64); n > most {
			q.Set("limit", strconv.FormatInt(most, 10))
			r.URL.RawQuery = q.Encode()
		}
	}
	if strings.HasSuffix(r.URL.Path, "/settings/api") {
		body, _ := json.Marshal(map[string]any{"max_response_items": most, "default_git_trees_per_page": 1000})
		w := httptest.NewRecorder()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
		return w.Result(), nil
	}
	return l.RoundTripper.RoundTrip(r)
}

func TestAListIsWholeThoughTheSiteLoweredItsPageSize(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitea)
	const labels = 130
	for i := range labels {
		f.Issues.AddLabel(repo, giteatest.Label{ID: int64(1000 + i), Name: "label-" + strconv.Itoa(i), Color: "ededed"})
	}
	wire := &lowered{RoundTripper: http.DefaultTransport}
	c := f.Client(t, "test-token", forgeapi.WithWireTransport(wire))
	ref := forgeapi.RepoRef{Selector: repo}
	for name, after := range map[string]int{"between_two_lists": 0, "between_two_pages": 1} {
		t.Run(name, func(t *testing.T) {
			wire.most.Store(0)
			if _, err := c.ListLabels(t.Context(), ref); err != nil {
				t.Fatal(err)
			}
			seen := map[string]bool{}
			var opts []forgeapi.ListOption
			for n := range 20 {
				if n == after {
					wire.most.Store(30 - int64(after)*10)
				}
				page, err := c.ListLabels(t.Context(), ref, opts...)
				if err != nil {
					t.Fatalf("page %d: %v", n+1, err)
				}
				for i := range page.Items {
					seen[page.Items[i].Name] = true
				}
				if page.Next == "" {
					break
				}
				opts = []forgeapi.ListOption{forgeapi.WithAfter(page.Next)}
			}
			for i := range labels {
				if !seen["label-"+strconv.Itoa(i)] {
					t.Fatalf("the list ended after %d labels, want all of %d", len(seen), labels)
				}
			}
		})
	}
}
