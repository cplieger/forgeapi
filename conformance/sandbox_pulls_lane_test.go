package conformance

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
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

// answeredBy is the live setup's verdict on err for one method, empty
// where the method's setup has none.
func answeredBy(t *testing.T, method string, l *lane, err error) string {
	t.Helper()
	if a := liveMutations[method].answered; a != nil {
		return a(t, l, subject{product: l.product, run: forgeapi.RunRef{ID: 42}}, err)
	}
	return ""
}

// gitlab.com refuses a cancel of an auto-merge request_invalid before any
// request, as its table row states, so the live case holds that answer
// there and nowhere else.
func TestTheLiveCancelOfAnAutoMergeTakesGitLabDotcomsRefusal(t *testing.T) {
	local := &forgeapi.Error{Code: forgeapi.CodeRequestInvalid}
	for _, test := range []struct {
		name string
		base string
		err  error
		want bool
	}{
		{name: "dotcom_refusal", base: "https://gitlab.com", err: local, want: true},
		{name: "self_managed", base: "https://gitlab.example", err: local},
		{name: "dotcom_after_a_request", base: "https://gitlab.com", err: &forgeapi.Error{Code: forgeapi.CodeRequestInvalid, Status: 400}},
	} {
		t.Run(test.name, func(t *testing.T) {
			l := newLane(spec.GitLab, test.base, "lane-placeholder", selector)
			if got := answeredBy(t, "Client.CancelAutoMerge", l, test.err) != ""; got != test.want {
				t.Errorf("the live CancelAutoMerge takes %v at %s = %t, want %t", test.err, test.base, got, test.want)
			}
		})
	}
}

// GitHub answers a cancel that reaches a run already finished 409, as
// documented, and the sandbox's CI finishes in seconds: a run that reads
// finished on its own, once its record catches up, leaves the case nothing
// to hold, so it skips, while a run the cancel did reach still fails it.
func TestTheLiveCancelOfARunThatFinishedFirstSkips(t *testing.T) {
	conflict := &forgeapi.Error{Kind: forgeapi.KindConflict, Status: http.StatusConflict}
	for _, test := range []struct {
		name       string
		conclusion string
		err        error
		wantSkip   bool
	}{
		{name: "finished_on_its_own", conclusion: "failure", err: conflict, wantSkip: true},
		{name: "cancelled", conclusion: "cancelled", err: conflict},
		{name: "another_refusal", conclusion: "failure", err: &forgeapi.Error{Kind: forgeapi.KindNotFound, Status: http.StatusNotFound}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var mu sync.Mutex
			reads := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				reads++
				answer := `{"id":42,"status":"completed","conclusion":"` + test.conclusion + `"}`
				if reads == 1 {
					answer = `{"id":42,"status":"in_progress","conclusion":null}`
				}
				w.Header().Set("Content-Type", "application/json")
				if _, err := io.WriteString(w, answer); err != nil {
					t.Errorf("Setup: answering the run read: %v", err)
				}
			}))
			t.Cleanup(srv.Close)
			l := newLane(spec.GitHub, srv.URL, "lane-placeholder", selector)
			l.settle, l.poll = 200*time.Millisecond, time.Millisecond
			var why string
			skipped := false
			t.Run("case", func(t *testing.T) {
				defer func() { skipped = t.Skipped() }()
				why = answeredBy(t, "Client.CancelRun", l, test.err)
			})
			if skipped != test.wantSkip || why != "" {
				t.Errorf("the live CancelRun over a run concluding %s and %v: skipped %t, answered %q, want skipped %t and no answer", test.conclusion, test.err, skipped, why, test.wantSkip)
			}
		})
	}
}

// GitLab rebases a merge request's branch in the background, so the
// UpdateBranch cleanup reads the merge request until no rebase is in
// progress before it deletes that branch.
func TestTheUpdateBranchCleanupWaitsForAGitLabRebase(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	rebaseReads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		answer := `{}`
		switch {
		case r.Method == http.MethodDelete && rebaseReads < 3:
			t.Errorf("the cleanup sent %s %s while the merge request still read a rebase in progress", r.Method, r.URL.Path)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/repository/commits"):
			answer = `{"id":"` + headSHA + `"}`
		case r.Method == http.MethodPost:
			answer = `{"iid":7}`
		case r.URL.Query().Has("include_rebase_in_progress"):
			rebaseReads++
			answer = `{"state":"opened","rebase_in_progress":` + strconv.FormatBool(rebaseReads < 3) + `}`
		case r.Method == http.MethodGet:
			answer = `{"state":"opened"}`
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, answer); err != nil {
			t.Errorf("Setup: answering %s %s: %v", r.Method, r.URL.Path, err)
		}
	}))
	t.Cleanup(srv.Close)
	l := newLane(spec.GitLab, srv.URL, "lane-placeholder", selector)
	l.trunk, l.settle, l.poll = "main", 200*time.Millisecond, time.Millisecond

	t.Run("case", func(t *testing.T) {
		s := subject{product: spec.GitLab}
		pullLiveMutations["Client.UpdateBranch"].prepare(t, l, &s)
	})
	if rebaseReads < 3 {
		t.Errorf("the UpdateBranch cleanup read the rebase %d times, want until it read none in progress; it sent %q", rebaseReads, seen)
	}
}

// A GitHub branch a merge is still writing can outlive the deletion that
// answered for it, so the lane reads the ref back and deletes it again
// until the read answers 404.
func TestTheLaneDeletesAGitHubRefUntilItsReadIsGone(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	deletes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, r.Method)
		if r.Method == http.MethodDelete {
			deletes++
			http.Error(w, `{"message":"Reference does not exist"}`, http.StatusUnprocessableEntity)
			return
		}
		if deletes < 2 {
			w.Header().Set("Content-Type", "application/json")
			if _, err := io.WriteString(w, `{"object":{"sha":"`+headSHA+`"}}`); err != nil {
				t.Errorf("Setup: answering the ref read: %v", err)
			}
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	l := newLane(spec.GitHub, srv.URL, "lane-placeholder", selector)
	l.settle, l.poll = 200*time.Millisecond, time.Millisecond

	if err := l.deleteBranch(t.Context(), laneMark+"20261214-merge-base"); err != nil {
		t.Errorf("deleteBranch = %v, want nil once the ref reads gone", err)
	}
	want := []string{http.MethodDelete, http.MethodGet, http.MethodDelete, http.MethodGet}
	if !slices.Equal(seen, want) {
		t.Errorf("deleteBranch sent [%s], want [%s]", strings.Join(seen, ", "), strings.Join(want, ", "))
	}
}
