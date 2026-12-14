package conformance

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// pullInstance answers one pull request's read in state and refuses any
// close of one not open, as Gitea and Forgejo answer a merged pull
// request's close 412; it records each request.
type pullInstance struct {
	state string
	seen  []string
	mu    sync.Mutex
}

func (pi *pullInstance) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	pi.mu.Lock()
	defer pi.mu.Unlock()
	pi.seen = append(pi.seen, r.Method)
	if r.Method != http.MethodGet {
		if pi.state != "open" && pi.state != "opened" {
			http.Error(w, `{"message":"cannot change state of this pull request, it was already merged"}`, http.StatusPreconditionFailed)
			return
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if _, err := io.WriteString(w, `{"state":"`+pi.state+`"}`); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// A setup's pull request may be merged or closed by the case before its
// cleanup runs, so the cleanup reads it first and closes only one still
// open: a merged pull request's close is refused on the Gitea family.
func TestTheLaneClosesOnlyAPullRequestStillOpen(t *testing.T) {
	for _, test := range []struct {
		product spec.Product
		state   string
		want    []string
	}{
		{spec.Gitea, "closed", []string{http.MethodGet}},
		{spec.Forgejo, "open", []string{http.MethodGet, http.MethodPatch}},
		{spec.GitHub, "closed", []string{http.MethodGet}},
		{spec.GitLab, "merged", []string{http.MethodGet}},
		{spec.GitLab, "opened", []string{http.MethodGet, http.MethodPut}},
	} {
		t.Run(string(test.product)+"_"+test.state, func(t *testing.T) {
			pi := &pullInstance{state: test.state}
			srv := httptest.NewServer(pi)
			t.Cleanup(srv.Close)
			l := newLane(test.product, srv.URL, "lane-placeholder", selector)
			if err := l.closePR(t.Context(), 7); err != nil {
				t.Errorf("closePR on a pull request reading %s = %v, want nil", test.state, err)
			}
			if !slices.Equal(pi.seen, test.want) {
				t.Errorf("closePR on a pull request reading %s sent [%s], want [%s]", test.state, strings.Join(pi.seen, ", "), strings.Join(test.want, ", "))
			}
		})
	}
}
