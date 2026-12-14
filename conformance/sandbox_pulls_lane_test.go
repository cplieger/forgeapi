package conformance

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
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

// MergeResult follows the ticket its MergePR prelude answered, so the live
// prelude keeps that ticket on the subject as the offline one does.
func TestTheLivePreludeKeepsTheMergesTicket(t *testing.T) {
	e := requireEntry(t, spec.GitHub, "Client.MergeResult")
	f, err := loadFixture(e.Product, e.Method)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	srv, _ := newFixtureServer(t, e.Product, f)
	conn := forgeapi.Connection{WebBaseURL: "https://github.com"}
	opts := append(offlineOptions(srv), forgeapi.WithWireTransport(toFixture(t, srv)))
	client, err := guard(func() (*forgeapi.Client, error) { return newClient(e.Product, conn, opts...) })
	if err != nil {
		t.Fatalf("Setup: GitHub client: %v", err)
	}
	s := canonicalSubject(e.Product)
	runLivePrelude(t, e, "Client.MergePR", client, &s)
	if s.ticket == "" {
		t.Errorf("the subject after the live MergePR prelude holds no ticket, want the one the merge answered")
	}
}

// GitLab answers a merge request it is still preparing or checking with a
// status a merge refuses, so the setup reads it until the status leaves
// those, within its bound.
func TestTheLaneWaitsForAGitLabMergeRequestToSettle(t *testing.T) {
	for _, test := range []struct {
		name    string
		lag     int
		wantErr string
	}{
		{name: "settling_after_two_reads", lag: 2},
		{name: "never_settling", lag: 1 << 20, wantErr: "still reads"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var mu sync.Mutex
			reads := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				reads++
				status := "mergeable"
				if reads <= test.lag {
					status = []string{"preparing", "checking"}[reads%2]
				}
				w.Header().Set("Content-Type", "application/json")
				if _, err := io.WriteString(w, `{"detailed_merge_status":"`+status+`"}`); err != nil {
					t.Errorf("Setup: answering the read: %v", err)
				}
			}))
			t.Cleanup(srv.Close)
			l := newLane(spec.GitLab, srv.URL, "lane-placeholder", selector)
			l.settle, l.poll = 200*time.Millisecond, time.Millisecond

			err := l.awaitSettled(t.Context(), 7)
			switch {
			case test.wantErr == "" && err != nil:
				t.Errorf("awaitSettled = %v, want nil once the read answers mergeable", err)
			case test.wantErr == "" && reads != test.lag+1:
				t.Errorf("awaitSettled read %d time(s), want %d", reads, test.lag+1)
			case test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)):
				t.Errorf("awaitSettled = %v, want a failure saying it %s", err, test.wantErr)
			}
		})
	}
}
