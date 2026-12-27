package githubtest_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// GitHub's run list answers a created filter the runs created in it
// (https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository).
func TestTheRunListHoldsItsCreatedFilter(t *testing.T) {
	const second = "octocat/busy"
	at := time.Date(2026, 1, 10, 12, 0, 0, 5e8, time.UTC)
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	owner := forgeapi.Owner{Login: "octocat", ForgeID: 1, Kind: forgeapi.OwnerUser}
	f.AddRepo(&githubtest.Repo{ID: 1, Name: "Hello-World", Owner: owner, DefaultBranch: "main"})
	f.AddRepo(&githubtest.Repo{ID: 2, Name: "busy", Owner: owner, DefaultBranch: "main"})
	add := func(repo string, repoID, id int64, created time.Time) {
		f.Actions.AddRun(&githubtest.WorkflowRun{
			ID: id, RunNumber: id, Repo: repo, RepoID: repoID, Name: "ci", Path: ".github/workflows/ci.yaml",
			HeadBranch: "main", Event: "push", Status: "completed", Conclusion: "success", CreatedAt: created, UpdatedAt: created, StartedAt: created,
		})
	}
	add("octocat/Hello-World", 1, 1, at.AddDate(0, 0, -5))
	add("octocat/Hello-World", 1, 2, at)
	// Past 1,000 runs the client goes on by closed ranges, "time..time".
	add(second, 2, 1, at.AddDate(0, 0, -5))
	for i := range int64(1100) {
		add(second, 2, 1101-i, at.Add(-time.Duration(i)*time.Second))
	}
	f.Actions.SetRunWindow(1000)
	c := f.Client(t, "token")
	for _, test := range []struct {
		repo string
		want int
	}{{repo: "octocat/Hello-World", want: 1}, {repo: second, want: 1100}} {
		runs, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Run], error) {
			return c.ListRuns(ctx, forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: test.repo}, opts...)
		}, func(r forgeapi.Run) int64 { return r.Ref.ID }, forgeapi.WithSince(at.AddDate(0, 0, -1)))
		if err != nil || len(runs) != test.want || slices.ContainsFunc(runs, func(r forgeapi.Run) bool { return r.Ref.ID == 1 }) {
			t.Errorf("the runs of %s since yesterday = %d, %v, want %d without the older run 1", test.repo, len(runs), err, test.want)
		}
	}
}

// GitHub serves up to 1,000 results under a created filter as under a status
// one, while total_count states every match, and every run under no filter
// (https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository).
// It links the page past the window too, and answers it with no run and a
// total_count of 0 (read from github.com on 27 December 2026).
func TestTheRunWindowBindsACreatedFilter(t *testing.T) {
	at := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.AddRepo(&githubtest.Repo{ID: 1, Name: "Hello-World", Owner: forgeapi.Owner{Login: "octocat", ForgeID: 1, Kind: forgeapi.OwnerUser}, DefaultBranch: "main"})
	for id := range int64(5) {
		f.Actions.AddRun(&githubtest.WorkflowRun{
			ID: id + 1, RunNumber: id + 1, Repo: "octocat/Hello-World", RepoID: 1, Name: "ci", Path: ".github/workflows/ci.yaml",
			HeadBranch: "main", Event: "push", Status: "completed", Conclusion: "success", CreatedAt: at, UpdatedAt: at, StartedAt: at,
		})
	}
	f.Actions.SetRunWindow(3)
	for name, test := range map[string]struct {
		created string
		page    string
		rows    int
		total   int
		next    bool
	}{
		"open_range":        {created: ">=2026-01-09T12:00:00Z", page: "2", rows: 2, total: 5, next: true},
		"closed_range":      {created: "2026-01-09T12:00:00Z..2026-01-11T12:00:00Z", page: "2", rows: 2, total: 5, next: true},
		"up_to":             {created: "<=2026-01-11T12:00:00Z", page: "2", rows: 2, total: 5, next: true},
		"past_the_window":   {created: ">=2026-01-09T12:00:00Z", page: "3"},
		"no_filter":         {page: "2", rows: 2, total: 5, next: true},
		"no_filter_to_last": {page: "3", rows: 1, total: 5},
	} {
		t.Run(name, func(t *testing.T) {
			q := url.Values{"per_page": {"2"}, "page": {test.page}}
			if test.created != "" {
				q.Set("created", test.created)
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.APIURL()+"/repos/octocat/Hello-World/actions/runs?"+q.Encode(), http.NoBody)
			if err != nil {
				t.Fatalf("Setup: %v", err)
			}
			req.Header.Set("Authorization", "Bearer example")
			resp, err := http.DefaultTransport.RoundTrip(req)
			if err != nil {
				t.Fatalf("GET = %v", err)
			}
			defer resp.Body.Close()
			var page struct {
				Runs  []json.RawMessage `json:"workflow_runs"`
				Total int               `json:"total_count"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
				t.Fatalf("GET = %d, %v", resp.StatusCode, err)
			}
			if next := resp.Header.Get("Link") != ""; len(page.Runs) != test.rows || page.Total != test.total || next != test.next {
				t.Errorf("page %s = %d runs, total_count %d, a next page %t, want %d, %d and %t", test.page, len(page.Runs), page.Total, next, test.rows, test.total, test.next)
			}
		})
	}
}

// GitHub links the page past its 1,000-run window and answers it with no run
// and a total_count of 0 (read from github.com on 27 December 2026), so a walk
// that follows the link ends at a page that hides what the window cut. A state
// GitHub spells several ways is walked by time, which reads on below the
// window but for a second that holds more runs than it.
func TestListRunsByStateEndsAtTheResultWindow(t *testing.T) {
	const runsRoute = "GET /repos/octocat/Hello-World/actions/runs"
	at := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	for name, test := range map[string]struct {
		status, conclusion string
		state              forgeapi.RunState
		apart              time.Duration
		requests, omitted  int
	}{
		"one_status":                  {status: "completed", conclusion: "success", state: forgeapi.RunCompleted, apart: time.Second, requests: 10, omitted: 50},
		"several_statuses":            {status: "queued", state: forgeapi.RunQueued, apart: time.Second, requests: 13},
		"several_statuses_one_second": {status: "queued", state: forgeapi.RunQueued, requests: 13, omitted: 50},
	} {
		t.Run(name, func(t *testing.T) {
			f := githubtest.New(t, forgeapi.ProductGitHubCom)
			f.AddRepo(&githubtest.Repo{ID: 1, Name: "Hello-World", Owner: forgeapi.Owner{Login: "octocat", ForgeID: 1, Kind: forgeapi.OwnerUser}, DefaultBranch: "main"})
			for id := range int64(1050) {
				f.Actions.AddRun(&githubtest.WorkflowRun{
					ID: id + 1, RunNumber: id + 1, Repo: "octocat/Hello-World", RepoID: 1, Name: "ci", Event: "push",
					Status: test.status, Conclusion: test.conclusion, CreatedAt: at.Add(-time.Duration(id) * test.apart),
				})
			}
			f.Actions.SetRunWindow(1000)
			c := f.Client(t, "token", forgeapi.WithListPages(50))
			var last forgeapi.Page[forgeapi.Run]
			read := 0
			for next := forgeapi.Cursor(""); read == 0 || next != ""; next = last.Next {
				opts := []forgeapi.ListOption{forgeapi.WithRunState(test.state), forgeapi.WithPageBound(100)}
				if next != "" {
					opts = append(opts, forgeapi.WithAfter(next))
				}
				page, err := c.ListRuns(t.Context(), forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "octocat/Hello-World"}, opts...)
				if err != nil {
					t.Fatalf("ListRuns = %v", err)
				}
				read += len(page.Items)
				last = page
			}
			switch p := last.Partial; {
			case read != 1050-test.omitted, test.omitted == 0 && p != nil:
				t.Errorf("the walk read %d runs and ended with %+v, want %d", read, p, 1050-test.omitted)
			case test.omitted > 0 && (p == nil || p.Reason != forgeapi.PartialResultWindow || p.OmittedAtLeast != test.omitted):
				t.Errorf("the walk ended with %+v, want the result window and %d omitted", p, test.omitted)
			}
			if n := f.Sent(runsRoute); n != test.requests {
				t.Errorf("the walk sent %d requests, want %d", n, test.requests)
			}
		})
	}
}
