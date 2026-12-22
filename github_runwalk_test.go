package forgeapi

import (
	"cmp"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

type modelRun struct {
	created time.Time
	id      int64
}

// modelRuns lays runs out newest first from start. pairs are (seconds, runs each):
// that many consecutive seconds, each holding that many runs. Ids fall with time and
// are spaced as a busy repository's are, so a continuation naming them costs what
// it would on github.com.
func modelRuns(start time.Time, pairs ...int) []modelRun {
	var runs []modelRun
	id := int64(38_104_061_176)
	second := 0
	for i := 0; i+1 < len(pairs); i += 2 {
		for range pairs[i] {
			at := start.Add(-time.Duration(second) * time.Second)
			for range pairs[i+1] {
				id -= 137
				runs = append(runs, modelRun{id: id, created: at})
			}
			second++
		}
	}
	return runs
}

// runsListing serves runs as "List workflow runs for a repository" serves a created
// filter, per the reference and reads of a repository with 1,045 runs in 72 hours:
// ">=" or the inclusive "lo..hi" search-syntax range, newest first, one second's runs
// in an order the query decides, at most 100 a page with a next relation while the
// total holds more, through the first whole page reaching the 1,000th run; a page
// past that answers no rows, total_count 0 and no link.
// https://docs.github.com/en/rest/actions/workflow-runs#list-workflow-runs-for-a-repository
type runsListing struct {
	listed map[string][]modelRun
	tie    func(filter string, id int64) int64
	runs   []modelRun
	mu     sync.Mutex
}

// matching is the runs filter selects in the order the route serves them, kept per
// filter so a long walk sorts each one once.
func (l *runsListing) matching(filter string, lo, hi time.Time) []modelRun {
	l.mu.Lock()
	defer l.mu.Unlock()
	if listed, ok := l.listed[filter]; ok {
		return listed
	}
	var matching []modelRun
	for _, run := range l.runs {
		if !run.created.Before(lo) && !run.created.After(hi) {
			matching = append(matching, run)
		}
	}
	tie := l.tie
	if tie == nil {
		tie = tieRank
	}
	slices.SortStableFunc(matching, func(a, b modelRun) int {
		if c := b.created.Compare(a.created); c != 0 {
			return c
		}
		return cmp.Compare(tie(filter, a.id), tie(filter, b.id))
	})
	if l.listed == nil {
		l.listed = map[string][]modelRun{}
	}
	l.listed[filter] = matching
	return matching
}

func (l *runsListing) handle(t *testing.T, in *githubInstance) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() == "/api/v3/versions" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(githubServedVersions))
			return
		}
		key := r.Method + " " + r.URL.EscapedPath()
		q := r.URL.Query()
		in.mu.Lock()
		in.requests = append(in.requests, key)
		in.queries[key] = q
		in.mu.Unlock()
		lo, hi, ok := createdRange(q.Get("created"))
		if key != githubRunsRoute || !ok {
			http.Error(w, `{"message":"Validation Failed"}`, http.StatusUnprocessableEntity)
			return
		}
		matching := l.matching(q.Get("created"), lo, hi)
		n, _ := strconv.Atoi(q.Get("per_page"))
		n = min(n, githubRestPerPageMax)
		page, _ := strconv.Atoi(q.Get("page"))
		answer := restWorkflowRunsBody{Runs: []map[string]any{}}
		if (page-1)*n < 1000 {
			answer.TotalCount = len(matching)
			for _, run := range matching[min((page-1)*n, len(matching)):min(page*n, len(matching))] {
				answer.Runs = append(answer.Runs, map[string]any{"id": run.id, "run_number": 1, "created_at": run.created.Format(time.RFC3339)})
			}
			if page*n < len(matching) {
				w.Header().Set("Link", `<https://forge.example/runs?page=`+strconv.Itoa(page+1)+`>; rel="next"`)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(answer); err != nil {
			t.Errorf("Setup: writing the run listing: %v", err)
		}
	}
}

type restWorkflowRunsBody struct {
	Runs       []map[string]any `json:"workflow_runs"`
	TotalCount int              `json:"total_count"`
}

// tieRank orders the runs of one second by the query that lists them, so two
// queries over one second may serve its runs in two orders.
func tieRank(filter string, id int64) int64 {
	h := fnv.New32a()
	fmt.Fprintf(h, "%s/%d", filter, id)
	return int64(uint16(h.Sum32()))
}

func createdRange(filter string) (lo, hi time.Time, ok bool) {
	far := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	if rest, found := strings.CutPrefix(filter, ">="); found {
		lo, err := time.Parse(time.RFC3339, rest)
		return lo, far, err == nil
	}
	from, to, found := strings.Cut(filter, "..")
	if !found {
		return lo, hi, false
	}
	lo, errLo := time.Parse(time.RFC3339, from)
	hi, errHi := time.Parse(time.RFC3339, to)
	return lo, hi, errLo == nil && errHi == nil && !hi.Before(lo)
}

// listingHarness is a client over runsListing, with a page cap no walk here reaches.
func listingHarness(t *testing.T, runs []modelRun) *githubHarness {
	t.Helper()
	return orderedListingHarness(t, &runsListing{runs: runs})
}

func orderedListingHarness(t *testing.T, l *runsListing) *githubHarness {
	t.Helper()
	in := githubNewInstance()
	in.server = httptest.NewServer(l.handle(t, in))
	t.Cleanup(in.server.Close)
	return githubNewHarnessOver(t, in, WithListPages(1<<20))
}

type walkedRuns struct {
	last    Page[Run]
	ids     []int64
	filters []string
	pages   int
}

// walkRuns follows one walk's continuations to its end, failing on an error, on a
// page before the last carrying a marker, and on a walk that does not end.
func walkRuns(t *testing.T, h *githubHarness, opts ...ListOption) walkedRuns {
	t.Helper()
	var w walkedRuns
	var after Cursor
	for w.pages < 20_000 {
		call := opts
		if after != "" {
			call = append(slices.Clone(opts), WithAfter(after))
		}
		page, err := h.client.ListRuns(t.Context(), githubTestRef(), call...)
		if err != nil {
			t.Fatalf("ListRuns page %d = %v, want the page", w.pages+1, err)
		}
		w.pages++
		w.filters = append(w.filters, h.instance.query(githubRunsRoute, "created"))
		for _, run := range page.Items {
			w.ids = append(w.ids, run.Ref.ID)
		}
		if page.Next == "" {
			w.last = page
			return w
		}
		if page.Partial != nil {
			t.Errorf("ListRuns page %d = Partial %+v beside Next, want none: the page cap is out of reach", w.pages, page.Partial)
		}
		after = page.Next
	}
	t.Fatalf("ListRuns walked %d pages without ending", w.pages)
	return w
}

func duplicates(ids []int64) []int64 {
	seen := map[int64]bool{}
	var dup []int64
	for _, id := range ids {
		if seen[id] {
			dup = append(dup, id)
		}
		seen[id] = true
	}
	return dup
}

var walkBound = time.Date(2026, 10, 8, 2, 11, 46, 0, time.UTC)

// A walk under a since bound that reaches the route's window goes on under a created
// range ending at the oldest second the window served, so it answers every run
// created at or after the bound exactly once and ends complete.
func TestABoundedRunWalkPastTheResultWindowAnswersEveryRunOnce(t *testing.T) {
	start := walkBound.Add(72 * time.Hour)
	for name, c := range map[string]struct {
		runs      []modelRun
		pageBound int
		alone     bool
	}{
		// The 1,000th run shares its second with two more, as measured.
		"measured_shape_bound_100": {runs: modelRuns(start, 999, 1, 1, 3, 43, 1), pageBound: 100},
		"measured_shape_bound_30":  {runs: modelRuns(start, 999, 1, 1, 3, 43, 1), pageBound: 30},
		// The window's last page and the page before it both hold that second's runs.
		"second_across_the_last_two_pages_bound_2": {runs: modelRuns(start, 996, 1, 1, 7, 42, 1), pageBound: 2},
		// The window's last page is all one second, which then fills the narrowed
		// range's first two pages and part of its third.
		"second_across_three_pages_bound_100": {runs: modelRuns(start, 880, 1, 1, 250, 50, 1), pageBound: 100},
		"three_windows_bound_100":             {runs: modelRuns(start, 500, 1, 500, 2, 500, 3), pageBound: 100},
		"three_windows_bound_7":               {runs: modelRuns(start, 500, 1, 500, 2, 500, 3), pageBound: 7},
		// One second's runs answered before the window's last page are more than a
		// continuation names.
		"second_past_a_continuation_bound_100": {runs: modelRuns(start, 700, 1, 1, 400), pageBound: 100, alone: true},
		"second_past_a_continuation_bound_2":   {runs: modelRuns(start, 880, 1, 1, 200, 50, 1), pageBound: 2, alone: true},
		"a_window_in_one_second_bound_100":     {runs: modelRuns(start, 10, 1, 1, 1000, 10, 1), pageBound: 100, alone: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := listingHarness(t, c.runs)
			w := walkRuns(t, h, WithSince(walkBound), WithPageBound(c.pageBound))
			if dup := duplicates(w.ids); len(dup) > 0 {
				t.Errorf("the walk answered %d run(s) twice, first %d", len(dup), dup[0])
			}
			if len(w.ids) != len(c.runs) {
				t.Errorf("the walk answered %d run(s), want all %d", len(w.ids), len(c.runs))
			}
			if w.last.Partial != nil {
				t.Errorf("the walk ended with Partial %+v, want none: every run was reachable", w.last.Partial)
			}
			narrowed, alone := 0, 0
			for _, f := range w.filters {
				if strings.HasPrefix(f, "2026-10-08T02:11:46Z..") {
					narrowed++
				}
				if lo, hi, found := strings.Cut(f, ".."); found && lo == hi {
					alone++
				}
			}
			if narrowed == 0 {
				t.Errorf("the walk sent created filters %v, want a range from the bound once past the window", slices.Compact(w.filters))
			}
			if c.alone && alone == 0 {
				t.Errorf("the walk sent created filters %v, want one second's own range for the second a continuation cannot name", slices.Compact(w.filters))
			}
		})
	}
}

// More runs than the window holds share one second, so no created range reaches the
// rest of that second: the walk answers every other run once, goes on below that
// second, and ends with the result window counting the walk and the runs of such
// seconds it never answered.
func TestABoundedRunWalkEndsWithTheResultWindowWhereOneSecondHoldsMoreThanTheWindow(t *testing.T) {
	start := walkBound.Add(time.Hour)
	for name, c := range map[string]struct {
		start time.Time
		runs  []int
	}{
		"990_then_1100_in_one_second":              {runs: []int{990, 1, 1, 1100}},
		"1100_in_one_second_partly_answered_first": {runs: []int{10, 1, 1, 1100}},
		"runs_below_a_dense_second":                {runs: []int{10, 1, 1, 1100, 50, 1}},
		"two_dense_seconds":                        {runs: []int{10, 1, 1, 1100, 20, 1, 1, 1200, 5, 1}},
		"a_dense_second_at_the_bound":              {start: walkBound.Add(10 * time.Second), runs: []int{10, 1, 1, 1100, 5, 1}},
	} {
		t.Run(name, func(t *testing.T) {
			runs := modelRuns(cmp.Or(c.start, start), c.runs...)
			w := walkRuns(t, listingHarness(t, runs), WithSince(walkBound), WithPageBound(100))
			if dup := duplicates(w.ids); len(dup) > 0 {
				t.Errorf("the walk answered %d run(s) twice, first %d", len(dup), dup[0])
			}
			reachable, dense := runsReached(runs, githubRunWindow)
			if missed := missing(reachable, w.ids); len(missed) > 0 {
				t.Errorf("the walk left %d run(s) outside a second holding more than the window, first %d", len(missed), missed[0])
			}
			eligible := len(reachable) + dense
			p := w.last.Partial
			if p == nil || p.Reason != PartialResultWindow || p.Fetched != len(w.ids) || p.OmittedAtLeast != eligible-len(w.ids) || p.OmittedAtLeast < 1 {
				t.Errorf("the walk over %d run(s) at or after the bound answered %d and ended with Partial %+v, want result_window with %d fetched and %d omitted", eligible, len(w.ids), p, len(w.ids), eligible-len(w.ids))
			}
		})
	}
}

// Two created filters can serve two windows of one second's runs, so the runs a walk
// answered under one filter count beside the window that second's own range serves:
// the walk ends complete where the two together hold every run of the second.
func TestABoundedRunWalkCountsTheRunsOfADenseSecondItAnsweredBeforeReadingItAlone(t *testing.T) {
	start := walkBound.Add(time.Hour)
	// The open range serves the second's runs lowest id first, the second's own range
	// highest id first, so the open range's first page answers 90 runs the second's
	// own window leaves out.
	lowestFirst := func(filter string, id int64) int64 {
		if strings.HasPrefix(filter, ">=") {
			return id
		}
		return -id
	}
	for name, c := range map[string]struct {
		runs []int
		left int
	}{
		"the_two_windows_hold_the_second":        {runs: []int{10, 1, 1, 1090, 30, 1}},
		"the_two_windows_leave_runs_of_a_second": {runs: []int{10, 1, 1, 1100, 30, 1}, left: 10},
	} {
		t.Run(name, func(t *testing.T) {
			runs := modelRuns(start, c.runs...)
			w := walkRuns(t, orderedListingHarness(t, &runsListing{runs: runs, tie: lowestFirst}), WithSince(walkBound), WithPageBound(100))
			if dup := duplicates(w.ids); len(dup) > 0 {
				t.Errorf("the walk answered %d run(s) twice, first %d", len(dup), dup[0])
			}
			if len(w.ids) != len(runs)-c.left {
				t.Errorf("the walk answered %d of %d run(s), want %d", len(w.ids), len(runs), len(runs)-c.left)
			}
			p := w.last.Partial
			switch {
			case c.left == 0 && p != nil:
				t.Errorf("the walk ended with Partial %+v, want none: it answered every run", p)
			case c.left > 0 && (p == nil || p.Reason != PartialResultWindow || p.Fetched != len(w.ids) || p.OmittedAtLeast != c.left):
				t.Errorf("the walk ended with Partial %+v, want result_window with %d fetched and %d omitted", p, len(w.ids), c.left)
			}
		})
	}
}

// runsReached is the runs created at or after walkBound outside every second holding
// more than a range serves, which a walk answers whatever the order it is served them
// in, and the count of runs in those seconds.
func runsReached(runs []modelRun, served int) (reachable []int64, dense int) {
	per := map[time.Time]int{}
	for _, run := range runs {
		per[run.created]++
	}
	for _, run := range runs {
		switch {
		case run.created.Before(walkBound):
		case per[run.created] > served:
			dense++
		default:
			reachable = append(reachable, run.id)
		}
	}
	return reachable, dense
}

func missing(want, got []int64) []int64 {
	var missed []int64
	for _, id := range want {
		if !slices.Contains(got, id) {
			missed = append(missed, id)
		}
	}
	return missed
}

// sweptRuns is a random repository from start back: mostly one run a second, with
// bursts of up to burst runs in one second, ids falling by random gaps up to gap.
func sweptRuns(r *rand.Rand, start time.Time, total, burst int, gap int64) (runs []modelRun, densest int) {
	id := int64(38_104_061_176)
	for second := 0; len(runs) < total; second++ {
		n := 1
		if r.IntN(40) == 0 {
			n = 1 + r.IntN(burst)
		}
		densest = max(densest, n)
		for range n {
			id -= 1 + r.Int64N(gap)
			runs = append(runs, modelRun{id: id, created: start.Add(-time.Duration(second) * time.Second)})
		}
	}
	return runs, densest
}

// Over random repositories, a walk answers every run once but the ones of a second
// holding more runs than a range serves through the window that no filter it sent
// served, ends complete where it left none, and otherwise ends with the result window
// counting what it answered and what it left, whatever its page bound and however much
// room its continuation has for one second's runs.
func TestABoundedRunWalkEndsWithTheResultWindowOnlyWhereOneSecondHoldsMoreThanTheWindow(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	start := walkBound.Add(72 * time.Hour)
	for i := range 24 {
		bound := 2 + r.IntN(99)
		runs, densest := sweptRuns(r, start, 900+r.IntN(2600), []int{300, 1000, 1000, 1150}[i%4], []int64{137, 5000, 200_000}[i%3])
		n := min(bound, githubRestPerPageMax)
		served := (githubRunWindow + n - 1) / n * n
		t.Run(fmt.Sprintf("walk_%d_bound_%d_densest_%d", i, bound, densest), func(t *testing.T) {
			w := walkRuns(t, listingHarness(t, runs), WithSince(walkBound), WithPageBound(bound))
			if dup := duplicates(w.ids); len(dup) > 0 {
				t.Errorf("the walk answered %d run(s) twice, first %d", len(dup), dup[0])
			}
			if densest <= served && len(w.ids) != len(runs) {
				t.Errorf("the walk answered %d of %d run(s), want all: no second holds more than the %d a range serves", len(w.ids), len(runs), served)
			}
			reachable, _ := runsReached(runs, served)
			if missed := missing(reachable, w.ids); len(missed) > 0 {
				t.Errorf("the walk left %d run(s) outside a second holding more than the window, first %d", len(missed), missed[0])
			}
			left, p := len(runs)-len(w.ids), w.last.Partial
			switch {
			case left == 0 && p != nil:
				t.Errorf("the walk answered all %d run(s) and ended with Partial %+v, want none", len(runs), p)
			case left > 0 && (p == nil || p.Reason != PartialResultWindow || p.Fetched != len(w.ids) || p.OmittedAtLeast != left):
				t.Errorf("the walk answered %d of %d run(s) and ended with Partial %+v, want result_window with %d fetched and %d omitted", len(w.ids), len(runs), p, len(w.ids), left)
			}
		})
	}
}

func runCursor(t *testing.T, client *Client, w githubSinceWalk, opts ...ListOption) Cursor {
	t.Helper()
	w.call = listCall(t, client, "ListRuns", githubTestRef(), opts...)
	return w.mint()
}

// boundedRunsPage is one page of a created-filtered run listing inside its window:
// rows one second apart, newest first from 2026-01-02, and the listing's whole total.
func boundedRunsPage(rows, total int) string {
	var b strings.Builder
	fmt.Fprintf(&b, `{"total_count":%d,"workflow_runs":[`, total)
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	for i := range rows {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":%d,"created_at":%q}`, i+1, base.Add(-time.Duration(i)*time.Second).Format(time.RFC3339))
	}
	b.WriteString("]}")
	return b.String()
}

var nextLink = http.Header{"Link": []string{`<https://forge.example/runs?page=next>; rel="next"`}}

// The page that reaches the window answers every run but those of its oldest second,
// and its continuation asks the inclusive created range from the bound to that second
// from the first page, so the next page serves that second's runs from its first row.
func TestABoundedRunWalkReachingTheResultWindowGoesOnBelowItsOldestSecond(t *testing.T) {
	bound := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		pageBound, page, rows, total int
		oldest                       string
	}{
		"bound_200_page_10": {pageBound: 200, page: 10, rows: 100, total: 1872, oldest: "2026-01-01T23:58:21Z"},
		"bound_30_page_34":  {pageBound: 30, page: 34, rows: 30, total: 2500, oldest: "2026-01-01T23:59:31Z"},
	} {
		t.Run(name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubRunsRoute: boundedRunsPage(c.rows, c.total)}, WithListPages(40))
			h.instance.answerHeaders(githubRunsRoute, nextLink)
			opts := []ListOption{WithPageBound(c.pageBound), WithSince(bound)}
			after := runCursor(t, h.client, githubSinceWalk{page: c.page, window: c.page, fetched: (c.page - 1) * min(c.pageBound, 100)}, opts...)
			page, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(after))...)
			if err != nil {
				t.Fatalf("ListRuns(page %d at bound %d under a since bound) = %v, want the page", c.page, c.pageBound, err)
			}
			if len(page.Items) != c.rows-1 || page.Partial != nil || page.Next == "" {
				t.Fatalf("ListRuns(page %d at bound %d, total %d) = %d row(s), Partial %+v, Next %q, want %d rows, no marker and a continuation", c.page, c.pageBound, c.total, len(page.Items), page.Partial, page.Next, c.rows-1)
			}
			h.instance.serve(githubRunsRoute, `{"total_count":0,"workflow_runs":[]}`)
			if _, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(page.Next))...); err != nil {
				t.Fatalf("ListRuns(WithAfter(Next)) = %v, want the page", err)
			}
			if got, want := h.instance.query(githubRunsRoute, "created"), "2026-01-01T00:00:00Z.."+c.oldest; got != want {
				t.Errorf("ListRuns(WithAfter(Next)) sent created %q, want %q", got, want)
			}
			if got := h.instance.query(githubRunsRoute, "page"); got != "1" {
				t.Errorf("ListRuns(WithAfter(Next)) sent page %q, want 1, the narrowed range's first", got)
			}
		})
	}
}

// The page before the window's last still has a page inside the window after it, so
// the walk goes on to it under the same filter rather than narrowing.
func TestABoundedRunWalkInsideTheResultWindowContinues(t *testing.T) {
	bound := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	h := githubNewHarness(t, map[string]string{githubRunsRoute: boundedRunsPage(30, 2500)}, WithListPages(40))
	h.instance.answerHeaders(githubRunsRoute, nextLink)
	opts := []ListOption{WithPageBound(30), WithSince(bound)}
	after := runCursor(t, h.client, githubSinceWalk{page: 33, window: 33, fetched: 960}, opts...)
	page, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(after))...)
	if err != nil || len(page.Items) != 30 || page.Partial != nil || page.Next == "" {
		t.Fatalf("ListRuns(page 33 at bound 30, total 2500) = %d row(s), Partial %+v, Next %q, error %v, want 30 rows, no marker and a continuation", len(page.Items), page.Partial, page.Next, err)
	}
	if _, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(page.Next))...); err != nil {
		t.Fatalf("ListRuns(WithAfter(Next)) = %v, want the page", err)
	}
	if got, want := h.instance.query(githubRunsRoute, "created")+" page "+h.instance.query(githubRunsRoute, "page"), ">=2026-01-01T00:00:00+00:00 page 34"; got != want {
		t.Errorf("ListRuns(WithAfter(Next)) sent created %q, want %q: page 34 is still inside the window", got, want)
	}
}

// The window's last page served the whole stated total, so its next relation leads
// only past the window, which GitHub serves no row of: the walk ends complete there.
func TestABoundedRunWalkFollowsNoNextRelationPastTheResultWindow(t *testing.T) {
	bound := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	h := githubNewHarness(t, map[string]string{githubRunsRoute: boundedRunsPage(100, 950)}, WithListPages(40))
	h.instance.answerHeaders(githubRunsRoute, nextLink)
	opts := []ListOption{WithPageBound(100), WithSince(bound)}
	after := runCursor(t, h.client, githubSinceWalk{page: 10, window: 10, fetched: 900}, opts...)
	page, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(after))...)
	if err != nil || len(page.Items) != 100 || page.Next != "" || page.Partial != nil {
		t.Errorf("ListRuns(page 10 at bound 100, total 950, a next relation) = %d row(s), Next %q, Partial %+v, error %v, want 100 rows, complete", len(page.Items), page.Next, page.Partial, err)
	}
}

// A page whose listing sends no next relation while its total states more narrows as
// the window's last page does, and the narrowed range answers the held-back second.
func TestABoundedRunPageEndingShortOfItsTotalGoesOnBelowItsOldestSecond(t *testing.T) {
	bound := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	h := githubNewHarness(t, map[string]string{githubRunsRoute: `{"total_count":10,"workflow_runs":[` +
		`{"id":6,"created_at":"2026-01-02T00:00:01Z"},{"id":5,"created_at":"2026-01-02T00:00:00Z"}]}`}, WithListPages(40))
	opts := []ListOption{WithPageBound(2), WithSince(bound)}
	page, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(runCursor(t, h.client, githubSinceWalk{page: 3, window: 3, fetched: 4}, opts...)))...)
	if err != nil || len(page.Items) != 1 || page.Items[0].Ref.ID != 6 || page.Next == "" || page.Partial != nil {
		t.Fatalf("ListRuns(page 3 under a bound, total 10, no next relation) = %+v, error %v, want run 6 alone and a continuation", page, err)
	}
	h.instance.serve(githubRunsRoute, `{"total_count":2,"workflow_runs":[{"id":5,"created_at":"2026-01-02T00:00:00Z"},{"id":4,"created_at":"2026-01-01T12:00:00Z"}]}`)
	last, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(page.Next))...)
	if got, want := h.instance.query(githubRunsRoute, "created"), "2026-01-01T00:00:00Z..2026-01-02T00:00:00Z"; got != want {
		t.Errorf("ListRuns(WithAfter(Next)) sent created %q, want %q", got, want)
	}
	if err != nil || len(last.Items) != 2 || last.Items[0].Ref.ID != 5 || last.Next != "" || last.Partial != nil {
		t.Errorf("ListRuns(the narrowed range) = %+v, error %v, want runs 5 and 4, complete", last, err)
	}
	unbounded := githubNewHarness(t, map[string]string{githubRunsRoute: `{"total_count":10,"workflow_runs":[{"id":2},{"id":1}]}`})
	if page, err := unbounded.client.ListRuns(t.Context(), githubTestRef(), WithPageBound(2)); err != nil || page.Partial != nil || page.Next != "" {
		t.Errorf("ListRuns(no bound, no next, total 10) = Next %q, Partial %+v, error %v, want neither: the window applies to a filtered listing", page.Next, page.Partial, err)
	}
}

// A page that ends its range short of its total with no row goes on under the
// previous page's oldest second alone, dropping the runs of it already answered.
func TestABoundedRunPageServingNoRowGoesOnUnderThePreviousPagesOldestSecond(t *testing.T) {
	bound := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	second := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	h := githubNewHarness(t, map[string]string{githubRunsRoute: `{"total_count":2500,"workflow_runs":[]}`}, WithListPages(40))
	opts := []ListOption{WithPageBound(100), WithSince(bound)}
	after := runCursor(t, h.client, githubSinceWalk{page: 3, window: 3, fetched: 200, seen: second.Unix(), ids: []int64{7}}, opts...)
	page, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(after))...)
	if err != nil || len(page.Items) != 0 || page.Partial != nil || page.Next == "" {
		t.Fatalf("ListRuns(page 3 serving no row of 2500) = %+v, error %v, want no row, no marker and a continuation", page, err)
	}
	h.instance.serve(githubRunsRoute, `{"total_count":2,"workflow_runs":[{"id":8,"created_at":"2026-01-02T00:00:00Z"},{"id":7,"created_at":"2026-01-02T00:00:00Z"}]}`)
	alone, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(page.Next))...)
	if got, want := h.instance.query(githubRunsRoute, "created"), "2026-01-02T00:00:00Z..2026-01-02T00:00:00Z"; got != want {
		t.Errorf("ListRuns(WithAfter(Next)) sent created %q, want %q", got, want)
	}
	if err != nil || len(alone.Items) != 1 || alone.Items[0].Ref.ID != 8 || alone.Next == "" || alone.Partial != nil {
		t.Errorf("ListRuns(the second's own range) = %+v, error %v, want run 8 alone and a continuation below the second", alone, err)
	}
}

// Short of its stated total, a range that served no row or a second's own range below
// the window has no second holding more runs than the window to explain the rest, so
// the walk fails on the total the route stated rather than ending with the result window.
func TestABoundedRunRangeEndingShortOfItsTotalBelowTheWindowFails(t *testing.T) {
	bound := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	second := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).Unix()
	opts := []ListOption{WithPageBound(100), WithSince(bound)}
	for name, c := range map[string]struct {
		body string
		walk githubSinceWalk
	}{
		"open_range_first_page_with_no_row":    {body: `{"total_count":2500,"workflow_runs":[]}`},
		"open_range_pages_with_no_row":         {body: `{"total_count":2500,"workflow_runs":[]}`, walk: githubSinceWalk{page: 2, window: 2}},
		"bound_range_first_page_with_no_row":   {body: `{"total_count":2500,"workflow_runs":[]}`, walk: githubSinceWalk{page: 4, window: 1, kind: githubBoundRange, upper: second, fetched: 300}},
		"second_range_short_on_its_first_page": {body: `{"total_count":5,"workflow_runs":[{"id":8,"created_at":"2026-01-02T00:00:00Z"}]}`, walk: githubSinceWalk{page: 4, window: 1, kind: githubSecondRange, seen: second, fetched: 300}},
		"second_range_short_on_a_later_page":   {body: `{"total_count":500,"workflow_runs":[]}`, walk: githubSinceWalk{page: 6, window: 3, kind: githubSecondRange, seen: second, fetched: 500}},
	} {
		t.Run(name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubRunsRoute: c.body}, WithListPages(40))
			call := opts
			if c.walk.page > 0 {
				call = append(slices.Clone(opts), WithAfter(runCursor(t, h.client, c.walk, opts...)))
			}
			page, err := h.client.ListRuns(t.Context(), githubTestRef(), call...)
			var fe *Error
			if !githubAsError(err, &fe) || fe.Code != CodeValidation || fe.Kind != KindUpstream {
				t.Errorf("ListRuns(%s) = %+v, %v, want code %q of kind %v", name, page, err, CodeValidation, KindUpstream)
			}
		})
	}
}

// The walk holds a page's oldest second back for that second's own range where the
// longest continuation the range mints, carrying the second's ids, would pass the
// walk's 512-byte budget: the range serves at most one window, from the page after.
// After page 9 of the open range, 89 ids from 200000000000000 make that one 512 bytes
// and 90 from 20000000000 make it 513, each spaced by 1,000.
func TestABoundedRunPageHoldsItsOldestSecondBackPastTheSplitBudget(t *testing.T) {
	bound := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	second := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	opts := []ListOption{WithPageBound(100), WithSince(bound)}
	for name, c := range map[string]struct {
		runs     int
		first    int64
		heldBack bool
	}{"at_the_budget": {89, 200000000000000, false}, "a_byte_past_it": {90, 20000000000, true}} {
		t.Run(name, func(t *testing.T) {
			h := githubNewHarness(t, nil, WithListPages(40))
			h.instance.answerHeaders(githubRunsRoute, nextLink)
			ids := make([]int64, c.runs)
			for i := range ids {
				ids[i] = c.first + int64(i)*1000
			}
			var b strings.Builder
			fmt.Fprintf(&b, `{"total_count":5000,"workflow_runs":[{"id":1,"created_at":%q}`, second.Add(time.Second).Format(time.RFC3339))
			for _, id := range ids {
				fmt.Fprintf(&b, `,{"id":%d,"created_at":%q}`, id, second.Format(time.RFC3339))
			}
			b.WriteString("]}")
			h.instance.serve(githubRunsRoute, b.String())
			after := runCursor(t, h.client, githubSinceWalk{page: 9, window: 9, fetched: 800}, opts...)
			page, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(after))...)
			want, created := append([]int64{1}, ids...), ">=2026-01-01T00:00:00+00:00"
			if c.heldBack {
				want, created = []int64{1}, "2026-01-02T00:00:00Z..2026-01-02T00:00:00Z"
			}
			if err != nil || page.Next == "" || len(page.Next) > githubSinceSplitBytes {
				t.Fatalf("ListRuns(page 9, then %d runs of one second) = Next of %d bytes, error %v, want a continuation of 512 bytes at most", len(ids), len(page.Next), err)
			}
			got := make([]int64, len(page.Items))
			for i, run := range page.Items {
				got[i] = run.Ref.ID
			}
			if !slices.Equal(got, want) {
				t.Errorf("ListRuns(page 9, then %d runs of one second) answered runs %v, want %v", len(ids), got, want)
			}
			empty := `{"total_count":0,"workflow_runs":[]}`
			h.instance.serve(githubRunsRoute, empty)
			if c.heldBack {
				h.instance.serve(githubRunsRoute, fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"id":%d,"created_at":%q}]}`, ids[0], second.Format(time.RFC3339)))
			}
			h.instance.answerHeaders(githubRunsRoute, nil)
			last, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(page.Next))...)
			if err != nil || (last.Next != "") != c.heldBack {
				t.Fatalf("ListRuns(WithAfter(Next)) = Next %q, %v, want the page, with a continuation below the second only where it was held back", last.Next, err)
			}
			if got := h.instance.query(githubRunsRoute, "created"); got != created {
				t.Errorf("ListRuns(WithAfter(Next)) sent created %q, want %q", got, created)
			}
			if !c.heldBack {
				return
			}
			if at := h.instance.query(githubRunsRoute, githubKeyPage); at != "1" || len(last.Items) != 1 || last.Items[0].Ref.ID != ids[0] {
				t.Errorf("ListRuns(WithAfter(Next)) at page %q answered %+v, want the held second's run %d from page 1", at, last.Items, ids[0])
			}
			h.instance.serve(githubRunsRoute, empty)
			if _, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(last.Next))...); err != nil {
				t.Errorf("ListRuns(WithAfter(the held second's Next)) = %v, want the page", err)
			}
			below, at := h.instance.query(githubRunsRoute, "created"), h.instance.query(githubRunsRoute, githubKeyPage)
			if below != "2026-01-01T00:00:00Z..2026-01-01T23:59:59Z" || at != "1" {
				t.Errorf("ListRuns(WithAfter(the held second's Next)) sent created %q at page %q, want the bound to the second below the held one at page 1", below, at)
			}
		})
	}
}

// A linked page serving no row goes on in its range only while the continuation fits
// the walk's budget: a bound range's carries its upper bound, so the page and window
// numbers gaining a digit hold the previous page's oldest second back for its own range.
func TestABoundedRunPageServingNoRowPastTheSplitBudgetHoldsItsSecondBack(t *testing.T) {
	bound := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	second := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	opts := []ListOption{WithPageBound(100), WithSince(bound)}
	h := githubNewHarness(t, map[string]string{githubRunsRoute: `{"total_count":5000,"workflow_runs":[]}`}, WithListPages(40))
	h.instance.answerHeaders(githubRunsRoute, nextLink)
	call := listCall(t, h.client, "ListRuns", githubTestRef(), opts...)
	state := func(ids []int64) githubSinceWalk {
		return githubSinceWalk{call: call, kind: githubBoundRange, upper: second.Add(time.Hour).Unix(), seen: second.Unix(), ids: ids, page: 99, window: 9, fetched: 1000}
	}
	at := state(idsMinting(t, githubSinceSplitBytes, state))
	page, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(at.mint()))...)
	if err != nil || len(page.Items) != 0 || page.Next == "" || len(page.Next) > githubSinceSplitBytes {
		t.Fatalf("ListRuns(page 99 of a walk, 512 bytes, serving no row) = %+v, Next of %d bytes, error %v, want no row and a continuation of 512 bytes at most", page, len(page.Next), err)
	}
	if _, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(page.Next))...); err != nil {
		t.Errorf("ListRuns(WithAfter(Next)) = %v, want the page", err)
	}
	if got, want := h.instance.query(githubRunsRoute, "created"), "2026-01-02T00:00:00Z..2026-01-02T00:00:00Z"; got != want {
		t.Errorf("ListRuns(WithAfter(Next)) sent created %q, want %q", got, want)
	}
}

// At a page bound of 50 a second's own range keeps its page and window widths to the
// window's last page, so only the answered runs, past 1,000, gain a digit there.
func TestABoundedRunStateLeadingPastTheSplitBudgetIsRefused(t *testing.T) {
	bound := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	second := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		pageBound int
		walk      githubSinceWalk
	}{
		"open_range":        {100, githubSinceWalk{seen: second.Unix(), page: 9, window: 9, fetched: 800}},
		"second_range":      {100, githubSinceWalk{kind: githubSecondRange, seen: second.Unix(), page: 9, window: 8, fetched: 799}},
		"second_range_runs": {50, githubSinceWalk{kind: githubSecondRange, seen: second.Unix(), page: 20, window: 10, fetched: 900}},
	} {
		t.Run(name, func(t *testing.T) {
			opts, walk := []ListOption{WithPageBound(c.pageBound), WithSince(bound)}, c.walk
			h := githubNewHarness(t, map[string]string{githubRunsRoute: `{"total_count":5000,"workflow_runs":[]}`}, WithListPages(40))
			h.instance.answerHeaders(githubRunsRoute, nextLink)
			call := listCall(t, h.client, "ListRuns", githubTestRef(), opts...)
			state := func(ids []int64) githubSinceWalk {
				w := walk
				w.call, w.ids = call, ids
				return w
			}
			at := state(idsMinting(t, githubSinceSplitBytes, state))
			page, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(at.mint()))...)
			var fe *Error
			if !githubAsError(err, &fe) || fe.Code != CodeCursorInvalid || h.instance.count() != 0 {
				t.Errorf("ListRuns(a %s's 512-byte state) = Next of %d bytes, %v after %d request(s), want code %q before any request", name, len(page.Next), err, h.instance.count(), CodeCursorInvalid)
			}
		})
	}
}

// The walk mints no continuation past its budget, so a longer one is refused before
// any request and one at the budget is read. Each is a second's own range at the
// window's last page, from which the walk mints none longer.
func TestABoundedRunContinuationPastTheSplitBudgetIsRefused(t *testing.T) {
	bound := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	second := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	opts := []ListOption{WithPageBound(100), WithSince(bound)}
	for name, c := range map[string]struct {
		bytes   int
		refused bool
	}{"at_the_budget": {512, false}, "a_byte_past_it": {513, true}} {
		t.Run(name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubRunsRoute: `{"total_count":0,"workflow_runs":[]}`}, WithListPages(40))
			call := listCall(t, h.client, "ListRuns", githubTestRef(), opts...)
			state := func(ids []int64) githubSinceWalk {
				return githubSinceWalk{call: call, kind: githubSecondRange, seen: second.Unix(), ids: ids, page: 20, window: 10, fetched: 1900}
			}
			at := state(idsMinting(t, c.bytes, state))
			_, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(at.mint()))...)
			var fe *Error
			switch {
			case c.refused && (!githubAsError(err, &fe) || fe.Code != CodeCursorInvalid || h.instance.count() != 0):
				t.Errorf("ListRuns(a continuation of %d bytes) = %v after %d request(s), want code %q before any request", c.bytes, err, h.instance.count(), CodeCursorInvalid)
			case !c.refused && (err != nil || h.instance.count() == 0):
				t.Errorf("ListRuns(a continuation of %d bytes) = %v after %d request(s), want the page", c.bytes, err, h.instance.count())
			}
		})
	}
}

// A page breaking a fact the walk mints its state from is refused, on the walk's first
// page or after it narrowed: the narrowed cases answer one run of total 2 at bound 1, so
// the walk goes on under the range from the bound to that run's second.
func TestABoundedRunAnswerBreakingTheWalksStateIsRefused(t *testing.T) {
	bound := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	second := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	run := func(id int64, created time.Time) string {
		return fmt.Sprintf(`{"id":%d,"created_at":%q}`, id, created.Format(time.RFC3339))
	}
	listed := func(total int, runs ...string) string {
		return fmt.Sprintf(`{"total_count":%d,"workflow_runs":[%s]}`, total, strings.Join(runs, ","))
	}
	type answer struct {
		body string
		next bool
	}
	narrowed := answer{body: listed(2, run(1, second))}
	for name, c := range map[string]struct {
		code      string
		pages     []answer
		pageBound int
	}{
		"more_runs_than_the_page_size":   {CodeAnswerMismatch, []answer{{boundedRunsPage(3, 5000), true}}, 2},
		"more_runs_than_githubs_maximum": {CodeAnswerMismatch, []answer{{boundedRunsPage(101, 5000), true}}, 200},
		"one_run_twice":                  {CodeAnswerMismatch, []answer{{listed(5000, run(2, second), run(2, second)), true}}, 2},
		"a_run_before_the_bound":         {CodeAnswerMismatch, []answer{{listed(5000, run(2, second), run(1, bound.Add(-time.Second))), true}}, 2},
		"a_run_past_the_bound_range":     {CodeAnswerMismatch, []answer{narrowed, {listed(2, run(2, second.Add(time.Second))), true}}, 1},
		"a_run_outside_its_seconds_range": {CodeAnswerMismatch, []answer{
			narrowed, {body: listed(2, run(3, second))}, {body: listed(1, run(4, second.Add(-time.Second)))},
		}, 1},
		"a_total_below_zero":                         {CodeValidation, []answer{{body: listed(-1)}}, 2},
		"an_undated_run_after_one_outside_the_range": {CodeRunUndated, []answer{{listed(5000, run(2, bound.Add(-time.Second)), `{"id":3}`), true}}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			h := githubNewHarness(t, nil, WithListPages(40))
			opts := []ListOption{WithPageBound(c.pageBound), WithSince(bound)}
			var after Cursor
			for i, a := range c.pages {
				h.instance.serve(githubRunsRoute, a.body)
				var link http.Header
				if a.next {
					link = nextLink
				}
				h.instance.answerHeaders(githubRunsRoute, link)
				call := opts
				if after != "" {
					call = append(slices.Clone(opts), WithAfter(after))
				}
				page, err := h.client.ListRuns(t.Context(), githubTestRef(), call...)
				if i < len(c.pages)-1 {
					if err != nil || page.Next == "" {
						t.Fatalf("ListRuns(page %d) = Next %q, %v, want a continuation", i+1, page.Next, err)
					}
					after = page.Next
					continue
				}
				var fe *Error
				if !githubAsError(err, &fe) || fe.Code != c.code || fe.Kind != KindUpstream || page.Items != nil {
					t.Errorf("ListRuns(page %d, %s) = %d run(s), %v, want code %q of kind %v", i+1, name, len(page.Items), err, c.code, KindUpstream)
				}
			}
		})
	}
}

// idsMinting is ids, spaced as a busy second's runs are, that make the continuation
// state(ids) mints exactly n bytes long: each digit of the first adds one.
func idsMinting(t *testing.T, n int, state func(ids []int64) githubSinceWalk) []int64 {
	t.Helper()
	for m := 1; m < 100; m++ {
		for first := int64(2); first < 1e15; first *= 10 {
			ids := make([]int64, m)
			for i := range ids {
				ids[i] = first + int64(i)*1000
			}
			if w := state(ids); len(w.mint()) == n {
				return ids
			}
		}
	}
	t.Fatalf("Setup: no ids make a continuation of %d bytes", n)
	return nil
}

// The page cap counts the walk's pages, so a narrowed range's first page is the walk's
// next page, not its first.
func TestTheListPageCapCountsABoundedRunWalkAcrossItsRanges(t *testing.T) {
	bound := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	h := githubNewHarness(t, map[string]string{githubRunsRoute: boundedRunsPage(100, 500)})
	h.instance.answerHeaders(githubRunsRoute, nextLink)
	opts := []ListOption{WithPageBound(100), WithSince(bound)}
	upper := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC).Unix()
	after := runCursor(t, h.client, githubSinceWalk{page: 11, window: 1, kind: githubBoundRange, upper: upper, fetched: 999}, opts...)
	page, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(after))...)
	if err != nil || page.Next == "" || page.Partial == nil || page.Partial.Reason != PartialPaginationCap {
		t.Errorf("ListRuns(page 11 of a walk, the first of its range, cap %d) = Next %q, Partial %+v, error %v, want pagination_cap beside a continuation", DefaultListPages, page.Next, page.Partial, err)
	}
	unpaged := githubNewHarness(t, nil, WithListPages(0))
	first, err := unpaged.client.ListRuns(t.Context(), githubTestRef(), opts...)
	if want := runCursor(t, unpaged.client, githubSinceWalk{page: 1, window: 1}, opts...); err != nil || first.Next != want || unpaged.instance.count() != 0 {
		t.Errorf("ListRuns(cap 0 under a bound) = Next %q, error %v after %d request(s), want %q and none", first.Next, err, unpaged.instance.count(), want)
	}
}

// A page read from no answer states no count.
func TestAZeroPageBudgetRunListCarriesNoTotal(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubRunsRoute: `{"total_count":7,"workflow_runs":[]}`}, WithListPages(0))
	page, err := h.client.ListRuns(t.Context(), githubTestRef())
	if err != nil || page.Total != nil || h.instance.count() != 0 {
		t.Errorf("ListRuns(cap 0) = Total %v, error %v after %d request(s), want no total and no request", page.Total, err, h.instance.count())
	}
	h = githubNewHarness(t, map[string]string{githubRunsRoute: `{"total_count":7,"workflow_runs":[]}`})
	if page, err := h.client.ListRuns(t.Context(), githubTestRef()); err != nil || page.Total == nil || *page.Total != 7 {
		t.Errorf("ListRuns = Total %v, error %v, want the stated 7", page.Total, err)
	}
}

// A bound range's filter comes from the walk's kind, never from its upper second's
// value, so the last second a created filter spells still sends a closed range.
func TestABoundRangeSendsItsClosedRangeWhateverItsUpper(t *testing.T) {
	bound := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	h := githubNewHarness(t, map[string]string{githubRunsRoute: `{"total_count":0,"workflow_runs":[]}`})
	opts := []ListOption{WithPageBound(100), WithSince(bound)}
	after := runCursor(t, h.client, githubSinceWalk{page: 4, window: 1, kind: githubBoundRange, upper: githubLastSecond, fetched: 300}, opts...)
	if _, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(after))...); err != nil {
		t.Errorf("ListRuns(a bound range up to 9999-12-31T23:59:59Z) = %v, want the page", err)
	}
	if got, want := h.instance.query(githubRunsRoute, "created"), "2026-01-01T00:00:00Z..9999-12-31T23:59:59Z"; got != want {
		t.Errorf("ListRuns(a bound range up to 9999-12-31T23:59:59Z) sent created %q, want %q", got, want)
	}
}

func TestAContinuationMintedUnderOneBoundIsRefusedUnderAnother(t *testing.T) {
	bound := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	h := githubNewHarness(t, nil)
	after := runCursor(t, h.client, githubSinceWalk{page: 2, window: 2, fetched: 30}, WithSince(bound))
	for name, opts := range map[string][]ListOption{
		"no_bound":      {WithAfter(after)},
		"another_bound": {WithSince(bound.Add(time.Second)), WithAfter(after)},
		"a_page_cursor": {WithSince(bound), WithAfter(restCursor(t, h.client, "ListRuns", githubTestRef(), 2, WithSince(bound)))},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := h.client.ListRuns(t.Context(), githubTestRef(), opts...)
			var fe *Error
			if !githubAsError(err, &fe) || fe.Code != CodeCursorInvalid {
				t.Errorf("ListRuns(a continuation minted under %v) = %v, want code %q", bound, err, CodeCursorInvalid)
			}
		})
	}
	if got := h.instance.count(); got != 0 {
		t.Errorf("the refused continuations sent %d request(s), want 0", got)
	}
}

// A continuation is untrusted input on its way into a request, so one naming a
// position no walk this library runs can stand at is refused before any request.
func TestABoundedRunContinuationNamingNoWalkIsRefused(t *testing.T) {
	bound := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	since, upper := bound.Unix(), bound.Add(time.Hour).Unix()
	h := githubNewHarness(t, nil)
	opts := []ListOption{WithSince(bound)}
	call := listCall(t, h.client, "ListRuns", githubTestRef(), opts...)
	for name, position := range map[string][]int64{
		"window_zero":                         {2, 0, 0, 0, 0, 0, 0, 0},
		"window_past_the_page":                {2, 3, 0, 0, 0, 0, 0, 0},
		"open_range_window_behind_its_page":   {3, 1, 0, 0, 2, 0, 0, 0},
		"range_kind_three":                    {2, 1, 3, upper, 0, 0, 0, 0},
		"bound_range_on_the_walks_first_page": {1, 1, 1, upper, 0, 0, 0, 0},
		"bound_range_window_at_its_page":      {2, 2, 1, upper, 0, 0, 0, 0},
		"range_before_the_bound":              {2, 1, 1, since - 1, 0, 0, 0, 0},
		"range_past_the_last_second":          {2, 1, 1, githubLastSecond + 1, 0, 0, 0, 0},
		"upper_on_the_open_range":             {2, 2, 0, upper, 0, 0, 0, 0},
		"second_range_on_the_walks_page":      {2, 2, 2, 0, 0, upper, 0, 0},
		"second_range_naming_an_upper":        {3, 1, 2, upper, 0, upper, 0, 0},
		"second_range_before_the_bound":       {3, 1, 2, 0, 0, since - 1, 0, 0},
		"second_range_past_the_last_second":   {3, 1, 2, 0, 0, githubLastSecond + 1, 0, 0},
		"answers_on_the_first_page":           {1, 1, 0, 0, 1, 0, 0, 0},
		"answers_past_the_pages_before":       {3, 3, 0, 0, 201, 0, 0, 0},
		"negative_fetched":                    {2, 2, 0, 0, -1, 0, 0, 0},
		"ids_past_the_answers":                {3, 3, 0, 0, 1, upper, 0, 2, 5, 4},
		"second_without_ids":                  {2, 2, 0, 0, 0, upper, 0, 0},
		"ids_without_a_second":                {2, 2, 0, 0, 1, 0, 0, 1, 5},
		"ids_on_a_ranges_first_page":          {3, 1, 1, upper, 10, upper, 0, 1, 5},
		"second_before_the_bound":             {2, 2, 0, 0, 1, since - 1, 0, 1, 5},
		"second_past_the_last_second":         {2, 2, 0, 0, 1, githubLastSecond + 1, 0, 1, 5},
		"second_above_the_range":              {3, 2, 1, upper, 1, upper + 1, 0, 1, 5},
		"id_count_short":                      {2, 2, 0, 0, 2, upper, 0, 2, 5},
		"id_count_negative":                   {2, 2, 0, 0, 1, upper, 0, -1, 5},
		"ids_not_ascending":                   {2, 2, 0, 0, 2, upper, 0, 2, 5, 0},
		"id_zero":                             {2, 2, 0, 0, 1, upper, 0, 1, 0},
		"too_few_numbers":                     {2, 2, 0, 0, 0, 0, 0},
		"ids_overflowing_the_number":          {2, 2, 0, 0, 2, upper, 0, 2, 1<<62 + 1, 1 << 62},
		"open_range_past_the_window":          {11, 11, 0, 0, 1000, upper, 0, 1, 5},
		"bound_range_past_the_window":         {12, 11, 1, upper, 1000, upper, 0, 1, 5},
		"second_range_past_the_window":        {12, 11, 2, 0, 1000, upper, 0, 0},
		"omitted_negative":                    {3, 1, 1, upper, 0, 0, -1, 0},
		"omitted_on_the_open_range":           {2, 2, 0, 0, 0, 0, 1, 0},
		"open_range_at_the_largest_page":      {math.MaxInt, math.MaxInt, 0, 0, 0, 0, 0, 0},
		"bound_range_at_the_largest_page":     {math.MaxInt, 1, 1, upper, 0, 0, 0, 0},
		"bound_range_past_the_page_reserve":   {math.MaxInt - githubRunWindow - 1, 1, 1, upper, 0, 0, 0, 0},
		"second_range_at_the_largest_page":    {math.MaxInt, 1, 2, 0, 0, upper, 0, 0},
		"bound_range_past_the_answer_reserve": {math.MaxInt - githubRunWindow - 2, 1, 1, upper, math.MaxInt - githubRunWindow - 299, 0, 0, 0},
		"second_range_at_the_largest_answers": {math.MaxInt - githubRunWindow - 2, 1, 2, 0, math.MaxInt, upper, 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			after := call.MintWide(githubSincePrefix, position...)
			_, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(Cursor(after)))...)
			var fe *Error
			if !githubAsError(err, &fe) || fe.Code != CodeCursorInvalid {
				t.Errorf("ListRuns(WithAfter(%q)) = %v, want code %q", after, err, CodeCursorInvalid)
			}
		})
	}
	minted := githubSinceWalk{call: call, page: 3, window: 3, fetched: 200}
	edited := Cursor(strings.Replace(string(minted.mint()), "w3.3.", "w3.1.", 1))
	_, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(edited))...)
	if fe := (*Error)(nil); !githubAsError(err, &fe) || fe.Code != CodeCursorInvalid {
		t.Errorf("ListRuns(WithAfter(%q), the page-3 continuation edited to the open range's first page) = %v, want code %q", edited, err, CodeCursorInvalid)
	}
	if got := h.instance.count(); got != 0 {
		t.Errorf("the refused continuations sent %d request(s), want 0", got)
	}
	set := &transport.ListSettings{Since: bound, SinceSet: true, PageBound: DefaultPageBound}
	for name, c := range map[string]struct {
		position []int64
		kind     int64
	}{
		"bound_range":                           {position: []int64{3, 2, 1, upper, 7, upper, 0, 2, 5, 9}, kind: githubBoundRange},
		"bound_range_at_the_reserve":            {position: []int64{math.MaxInt - githubRunWindow - 2, 2, 1, upper, math.MaxInt - githubRunWindow - 300, upper, 0, 2, 5, 9}, kind: githubBoundRange},
		"bound_range_behind_a_dense_second":     {position: []int64{3, 2, 1, upper, 7, upper, 4, 2, 5, 9}, kind: githubBoundRange},
		"second_range_behind_a_dense_second":    {position: []int64{3, 1, 2, 0, 7, upper, 4, 2, 5, 9}, kind: githubSecondRange},
		"second_range":                          {position: []int64{3, 1, 2, 0, 7, upper, 0, 2, 5, 9}, kind: githubSecondRange},
		"open_range_at_the_windows_last_page":   {position: []int64{10, 10, 0, 0, 900, upper, 0, 2, 5, 9}, kind: githubOpenRange},
		"bound_range_at_the_windows_last_page":  {position: []int64{11, 10, 1, upper, 900, upper, 0, 2, 5, 9}, kind: githubBoundRange},
		"second_range_at_the_windows_last_page": {position: []int64{11, 10, 2, 0, 900, upper, 0, 2, 5, 9}, kind: githubSecondRange},
	} {
		set.After = call.MintWide(githubSincePrefix, c.position...)
		if w, err := githubSinceWalkAt(call, set); err != nil || !slices.Equal(w.ids, []int64{5, 14}) || w.seen != upper || w.kind != c.kind || int64(w.omitted) != c.position[6] {
			t.Errorf("githubSinceWalkAt(%q) = %+v, %v, want the %s walk holding runs 5 and 14 at its second and %d omitted", set.After, w, err, name, c.position[6])
		}
	}
}

// A range serves 10 pages of 100 through the window, so a returned continuation edited
// to an eleventh names no position a walk reaches and is refused before its request.
func TestABoundedRunContinuationEditedPastTheResultWindowIsRefused(t *testing.T) {
	h := listingHarness(t, modelRuns(walkBound.Add(time.Hour), 1500, 1))
	opts := []ListOption{WithSince(walkBound), WithPageBound(100)}
	first, err := h.client.ListRuns(t.Context(), githubTestRef(), opts...)
	if err != nil || first.Next == "" {
		t.Fatalf("ListRuns(the first page of 1,500 runs) = Next %q, error %v, want a continuation", first.Next, err)
	}
	edited := Cursor(strings.Replace(string(first.Next), "w2.2.", "w11.11.", 1))
	if edited == first.Next {
		t.Fatalf("Setup: continuation %q names no second page to edit", first.Next)
	}
	_, err = h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(edited))...)
	var fe *Error
	if !githubAsError(err, &fe) || fe.Code != CodeCursorInvalid {
		t.Errorf("ListRuns(WithAfter(%q)) = %v, want code %q", edited, err, CodeCursorInvalid)
	}
	if got := h.instance.count(); got != 1 {
		t.Errorf("the walk sent %d request(s), want 1: the edited continuation reaches none", got)
	}
}

// githubRunsRoute is the runs route as the harness records it.
const githubRunsRoute = "GET /api/v3/repos/example/example/actions/runs"

// listCall is the call op's continuations name on client under opts.
func listCall(t *testing.T, client *Client, op string, repo RepoRef, opts ...ListOption) transport.PageCall {
	t.Helper()
	set, err := githubListOptions(opts)
	if err != nil {
		t.Fatalf("Setup: resolving the options: %v", err)
	}
	return client.d.(*githubClient).core.PageCall(transport.CallName{Op: op, Scope: repo.Encode()}, &set)
}

// restCursor is a page-numbered continuation of op on client naming page.
func restCursor(t *testing.T, client *Client, op string, repo RepoRef, page int, opts ...ListOption) Cursor {
	t.Helper()
	return githubRestWalk{call: listCall(t, client, op, repo, opts...), page: page}.here()
}

// serve sets the body route answers.
func (in *githubInstance) serve(route, body string) {
	in.mu.Lock()
	defer in.mu.Unlock()
	in.routes[route] = body
}

// query is the value of key the last request to route carried.
func (in *githubInstance) query(route, key string) string {
	in.mu.Lock()
	defer in.mu.Unlock()
	return in.queries[route].Get(key)
}

// A total_count below zero is no count: the run list refuses it on the paths
// without a since bound too.
func TestARunPageStatingATotalBelowZeroIsRefused(t *testing.T) {
	for name, opts := range map[string][]ListOption{
		"unbounded":      {WithPageBound(30)},
		"three_statuses": {WithPageBound(30), WithRunState(RunQueued)},
	} {
		t.Run(name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubRunsRoute: boundedRunsPage(30, -1)})
			page, err := h.client.ListRuns(t.Context(), githubTestRef(), opts...)
			if fe := asError(t, err); fe.Code != CodeValidation || fe.Kind != KindUpstream || page.Items != nil {
				t.Errorf("ListRuns(%s) stating total_count -1 = (%d rows, %v), want %s of kind %v and no page", name, len(page.Items), err, CodeValidation, KindUpstream)
			}
		})
	}
}

// A run-list continuation is the caller's to hand back, so one naming the
// largest page a continuation may carry is past the result window, not short
// of it.
func TestARunPageFarPastTheResultWindowMarksNoWindow(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubRunsRoute: boundedRunsPage(0, 5)})
	opts := []ListOption{WithPageBound(2), WithRunState(RunCompleted)}
	far := transport.MaxPosition
	after := githubRestWalk{call: listCall(t, h.client, "ListRuns", githubTestRef(), opts...), page: far}.here()
	page, err := h.client.ListRuns(t.Context(), githubTestRef(), append(opts, WithAfter(after))...)
	if err != nil || page.Partial != nil || page.Next != "" {
		t.Errorf("ListRuns at page %d of a window of 5 = (Partial %+v, Next %q, %v), want no marker and the walk ended", far, page.Partial, page.Next, err)
	}
	if got := h.instance.query(githubRunsRoute, "page"); got != strconv.Itoa(far) {
		t.Errorf("ListRuns sent page %q, want %d", got, far)
	}
}

// A run state GitHub spells several ways walks each status and counts the runs each
// total states past what it served, so totals at the largest count mark the page at
// that count rather than wrapping past it.
func TestAStagedRunListCountsHugeStatedTotalsAtTheLargestCount(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubRunsRoute: `{"total_count":` + strconv.Itoa(math.MaxInt) + `,"workflow_runs":[]}`})
	page, err := h.client.ListRuns(t.Context(), githubTestRef(), WithRunState(RunQueued))
	if err != nil || page.Partial == nil || page.Partial.Reason != PartialResultWindow || page.Partial.OmittedAtLeast != math.MaxInt {
		t.Errorf("ListRuns(queued, each status stating %d runs) = Partial %+v, %v, want the result window omitting at least %d", math.MaxInt, page.Partial, err, math.MaxInt)
	}
}

func TestAStagedRunListRefusesARunCreatedBeforeItsBound(t *testing.T) {
	bound := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	early := fmt.Sprintf(`{"total_count":1,"workflow_runs":[{"id":1,"created_at":%q}]}`, bound.Add(-time.Second).Format(time.RFC3339))
	h := githubNewHarness(t, map[string]string{githubRunsRoute: early})
	page, err := h.client.ListRuns(t.Context(), githubTestRef(), WithRunState(RunQueued), WithSince(bound))
	if fe := asError(t, err); fe.Code != CodeAnswerMismatch || fe.Kind != KindUpstream || !reflect.DeepEqual(page, Page[Run]{}) {
		t.Errorf("ListRuns(queued, since %s) served a run a second before it = (%+v, %v), want %s of kind %v and the zero page", bound, page, err, CodeAnswerMismatch, KindUpstream)
	}
	if got := h.instance.query(githubRunsRoute, "created"); got != ">=2026-01-01T00:00:00+00:00" {
		t.Errorf("ListRuns(queued, since %s) sent created %q, want >=2026-01-01T00:00:00+00:00", bound, got)
	}
}

func TestARunPageWhoseLinkFieldIsUnreadIsRefused(t *testing.T) {
	unread := http.Header{"Link": []string{`<https://forge.example/runs?page=next>; rel="next"; title="open`}}
	for name, opts := range map[string][]ListOption{
		"unbounded": {WithPageBound(30)},
		"since":     {WithPageBound(30), WithSince(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))},
	} {
		t.Run(name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{githubRunsRoute: boundedRunsPage(30, 30)})
			h.instance.answerHeaders(githubRunsRoute, unread)
			page, err := h.client.ListRuns(t.Context(), githubTestRef(), opts...)
			if fe := asError(t, err); fe.Code != CodeAnswerMismatch || fe.Kind != KindUpstream || page.Items != nil {
				t.Errorf("ListRuns(%s) under an unread link field = (%d rows, %v), want %s and no page", name, len(page.Items), err, CodeAnswerMismatch)
			}
		})
	}
}
