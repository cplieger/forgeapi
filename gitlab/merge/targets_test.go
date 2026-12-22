package merge_test

import (
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	"github.com/cplieger/forgeapi/v3/gitlab/merge"
)

func TestListTargetsAnswersEveryActiveCarByGitLabsRule(t *testing.T) {
	var mrs []gitlabtest.MergeRequest
	for i := 1; i <= 6; i++ {
		mrs = append(mrs, opened(i, main))
	}
	mrs = append(mrs, opened(7, "release/1.x"))
	f := trained(t, true, mrs...)
	cars := []gitlabtest.Car{
		{IID: 1, Status: "fresh", PipelineStatus: "success", PipelineID: 501, User: "ada", CreatedAt: joined},
		{IID: 2, Status: "fresh", PipelineStatus: "success", PipelineID: 502},
		{IID: 3, Status: "fresh", PipelineStatus: "running", PipelineID: 503},
		{IID: 4, Status: "fresh", PipelineStatus: "failed", PipelineID: 504},
		{IID: 5, Status: "idle"},
		{IID: 6, Status: "stale", PipelineStatus: "canceling", PipelineID: 506},
		{IID: 7, Status: "fresh"},
	}
	for i := range cars {
		f.Merge.AddCar(projectID, &cars[i])
	}
	c := f.Client(t, token)
	n := len(f.Requests())
	page, err := merge.ListTargets(t.Context(), c, project, projectID, nil)
	if err != nil {
		t.Fatalf("ListTargets = %v", err)
	}
	want := []struct {
		state    merge.EntryState
		branch   string
		position int
	}{
		{merge.EntryMergeable, main, 1}, // car.rb:199-201: the first car whose pipeline passed
		{merge.EntryWaiting, main, 2},   // car.rb:194-197: passed behind another car
		{merge.EntryChecking, main, 3},  // has_status.rb: running is not complete
		{merge.EntryUnmergeable, main, 4},
		{merge.EntryWaiting, main, 5}, // idle: before its first pipeline
		{merge.EntryWaiting, main, 6}, // stale, whatever its pipeline
		{merge.EntryUnknown, "release/1.x", 1},
	}
	if len(page.Items) != len(want) {
		t.Fatalf("rows = %d, want %d", len(page.Items), len(want))
	}
	for i, w := range want {
		row := page.Items[i]
		if row.PR != i+1 || row.State != forgeapi.PRStateOpen || row.HeadSHA != "" || !row.Queue ||
			row.Entry.State != w.state || row.Entry.Branch != w.branch || row.Entry.Position != w.position {
			t.Errorf("row %d = %+v, want !%d open, no head, on a train, %v at %d of %s", i, row, i+1, w.state, w.position, w.branch)
		}
	}
	if first := page.Items[0]; !first.Entry.EnqueuedAt.Equal(joined) || first.Entry.AddedBy != "ada" || first.Entry.PipelineID != 501 ||
		!strings.HasSuffix(first.Entry.PipelineURL, "/group/app/-/pipelines/501") || first.Entry.Duration != merge.DurationUnknown ||
		!strings.HasSuffix(first.WebURL, "/group/app/-/merge_requests/1") {
		t.Errorf("first row = %+v, want the car's facts", first)
	}
	if page.Next != "" || page.Total != nil || page.Moved != nil {
		t.Errorf("page = (next %q, total %v, moved %v), want a whole answer", page.Next, page.Total, page.Moved)
	}
	if got := sent(f, n); !slices.Equal(got, []string{"GET /projects/7", "GET /projects/7/merge_trains"}) {
		t.Errorf("sent %v, want the project and one page of the active list", got)
	}
	if q := query(f, "GET /projects/7/merge_trains"); q != "page=1&per_page=100&scope=active&sort=asc" {
		t.Errorf("active list query = %q", q)
	}
}

func TestListTargetsReadsTheCarsTheWalkLacks(t *testing.T) {
	done := opened(3, main)
	done.State = "merged"
	f := trained(t, true, opened(1, main), opened(2, main), done, opened(4, main))
	merged := joined.Add(127 * time.Second)
	for _, car := range []gitlabtest.Car{
		{IID: 1, Status: "fresh", PipelineStatus: "success", PipelineID: 11},
		{IID: 2, Status: "merging", PipelineStatus: "success", PipelineID: 12},
		{IID: 3, Status: "merged", PipelineStatus: "success", PipelineID: 13, CreatedAt: joined, MergedAt: merged, Duration: 127},
	} {
		f.Merge.AddCar(projectID, &car)
	}
	c := f.Client(t, token)
	n := len(f.Requests())
	page, err := merge.ListTargets(t.Context(), c, project, projectID, []int{2, 3, 4, 5, 1})
	if err != nil {
		t.Fatalf("ListTargets = %v", err)
	}
	var prs []int
	for _, row := range page.Items {
		prs = append(prs, row.PR)
	}
	if !slices.Equal(prs, []int{1, 2, 3, 4}) {
		t.Fatalf("rows %v, want the active car, then the named ones the walk lacked, and none for a number naming nothing", prs)
	}
	rows := page.Items
	if rows[0].Entry.State != merge.EntryWaiting || rows[0].Entry.Position != 1 {
		t.Errorf("the active car = %+v, want waiting at 1: a car of its branch is merging (car.rb:194-197)", rows[0].Entry)
	}
	if rows[1].State != forgeapi.PRStateOpen || rows[1].Entry.State != merge.EntryMerging || rows[1].Entry.Position != merge.PositionUnknown {
		t.Errorf("the merging car = %+v, want open and merging with no place", rows[1])
	}
	if rows[2].State != forgeapi.PRStateMerged || rows[2].Entry.State != merge.EntryNone || !rows[2].Entry.MergedAt.Equal(merged) || rows[2].Entry.Duration != 127*time.Second {
		t.Errorf("the merged car = %+v, want merged with its time and duration", rows[2])
	}
	if rows[3].State != forgeapi.PRStateOpen || rows[3].HeadSHA != head || rows[3].Entry.State != merge.EntryNone || !rows[3].Queue {
		t.Errorf("the merge request on no train = %+v, want open with its head and no entry", rows[3])
	}
	want := []string{
		"GET /projects/7", "GET /projects/7/merge_trains",
		"GET /projects/7/merge_trains/merge_requests/2", "GET /projects/7/merge_trains/merge_requests/3",
		"GET /projects/7/merge_trains/merge_requests/4", "GET /projects/7/merge_requests/4",
		"GET /projects/7/merge_trains/merge_requests/5", "GET /projects/7/merge_requests/5",
	}
	if got := sent(f, n); !slices.Equal(got, want) {
		t.Errorf("sent %v, want %v", got, want)
	}
}

func TestListTargetsRefusesAListThatChangedUnderItsWalk(t *testing.T) {
	f := trained(t, true, opened(1, main))
	f.Merge.AddCar(projectID, &gitlabtest.Car{IID: 1, Status: "idle"})
	f.Answer("GET /projects/7/merge_trains", http.StatusOK, http.Header{"X-Next-Page": {""}}, "[]")
	_, err := merge.ListTargets(t.Context(), f.Client(t, token), project, projectID, []int{1})
	if e := asError(t, err); e.Kind != forgeapi.KindConflict || e.Code != forgeapi.CodeListChanged || !e.Retryable {
		t.Errorf("ListTargets = (%v, %q, retryable %v), want a retryable list_changed", e.Kind, e.Code, e.Retryable)
	}
}

func TestListTargetsOnAProjectWithoutATrainReadsEachMergeRequest(t *testing.T) {
	f := trained(t, false, opened(1, main))
	c := f.Client(t, token)
	n := len(f.Requests())
	page, err := merge.ListTargets(t.Context(), c, project, projectID, []int{1})
	if err != nil {
		t.Fatalf("ListTargets = %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Queue || page.Items[0].HeadSHA != head || page.Items[0].Entry.State != merge.EntryNone {
		t.Errorf("rows = %+v, want one open row on no train with its head", page.Items)
	}
	if got := sent(f, n); !slices.Equal(got, []string{"GET /projects/7", "GET /projects/7/merge_requests/1"}) {
		t.Errorf("sent %v, want the project and the merge request alone", got)
	}
}

func TestListTargetsWalksEveryPageOfTheActiveList(t *testing.T) {
	var mrs []gitlabtest.MergeRequest
	for i := 1; i <= 150; i++ {
		mrs = append(mrs, opened(i, main))
	}
	f := trained(t, true, mrs...)
	for i := 1; i <= 150; i++ {
		f.Merge.AddCar(projectID, &gitlabtest.Car{IID: i, Status: "idle"})
	}
	c := f.Client(t, token)
	n := len(f.Requests())
	page, err := merge.ListTargets(t.Context(), c, project, projectID, nil)
	if err != nil {
		t.Fatalf("ListTargets = %v", err)
	}
	if len(page.Items) != 150 || page.Items[149].PR != 150 || page.Items[149].Entry.Position != 150 {
		t.Errorf("rows = %d, the last %+v, want 150 with the last at 150", len(page.Items), page.Items[len(page.Items)-1])
	}
	if got := sent(f, n); len(got) != 3 {
		t.Errorf("sent %v, want the project and two pages", got)
	}
}

// listed answers the pages it names of the list at path with the test's
// rows and paging headers, after the fake answered and recorded the request.
type listed struct {
	rt    http.RoundTripper
	pages map[string]listPage
	path  string
}

type listPage struct {
	header http.Header
	rows   string
}

func (l *listed) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := l.rt.RoundTrip(r)
	p, ok := l.pages[r.URL.Query().Get("page")]
	if err != nil || !ok || !strings.HasSuffix(r.URL.EscapedPath(), l.path) {
		return resp, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	for _, name := range []string{"Content-Length", "Link", "X-Next-Page", "X-Page", "X-Per-Page", "X-Prev-Page", "X-Total", "X-Total-Pages"} {
		resp.Header.Del(name)
	}
	maps.Copy(resp.Header, p.header)
	resp.Body, resp.ContentLength = io.NopCloser(strings.NewReader(p.rows)), int64(len(p.rows))
	return resp, nil
}

// idleCars is the active list's rows of the idle cars of merge requests
// iids into main, as GitLab answers them.
func idleCars(iids ...int) string {
	rows := make([]string, 0, len(iids))
	for _, iid := range iids {
		n := strconv.Itoa(iid)
		rows = append(rows, `{"id":`+n+`,"merge_request":{"iid":`+n+`,"project_id":7,"state":"opened"},"target_branch":"main","status":"idle"}`)
	}
	return "[" + strings.Join(rows, ",") + "]"
}

// A page's own size says nothing of the next: GitLab names the page after it
// in X-Next-Page, blank on the last (lib/gitlab/pagination/offset_header_builder.rb),
// so a short or empty page naming page 2 is read on.
func TestListTargetsReadsOnPastAShortOrEmptyPageThatNamesTheNext(t *testing.T) {
	for _, x := range []struct {
		name         string
		first, again []int
	}{
		{"a_short_first_page", []int{1}, []int{2}},
		{"an_empty_first_page", nil, []int{1, 2}},
	} {
		t.Run(x.name, func(t *testing.T) {
			f := trained(t, true, opened(1, main), opened(2, main))
			rt := new(http.Transport)
			t.Cleanup(rt.CloseIdleConnections)
			wire := &listed{rt: rt, path: "/projects/7/merge_trains", pages: map[string]listPage{
				"1": {header: http.Header{"X-Next-Page": {"2"}}, rows: idleCars(x.first...)},
				"2": {header: http.Header{"X-Next-Page": {""}}, rows: idleCars(x.again...)},
			}}
			c := f.Client(t, token, forgeapi.WithWireTransport(wire))
			n := len(f.Requests())
			page, err := merge.ListTargets(t.Context(), c, project, projectID, nil)
			if err != nil {
				t.Fatalf("ListTargets = %v", err)
			}
			if len(page.Items) != 2 || page.Items[0].PR != 1 || page.Items[1].PR != 2 || page.Items[1].Entry.Position != 2 {
				t.Errorf("rows = %+v, want both cars, the second page's at 2", page.Items)
			}
			if got := sent(f, n); !slices.Equal(got, []string{"GET /projects/7", "GET /projects/7/merge_trains", "GET /projects/7/merge_trains"}) {
				t.Errorf("sent %v, want the project and both pages", got)
			}
			if q := query(f, "GET /projects/7/merge_trains"); !strings.Contains(q, "page=2&") {
				t.Errorf("last active list query = %q, want page 2", q)
			}
		})
	}
}

// GitLab's offset writer states where a list goes on from one value, so an
// answer naming a page other than the next, or stating neither the next page
// nor the end, is none a walk can follow.
func TestListTargetsRefusesAnActiveListThatCannotSayWhereItGoesOn(t *testing.T) {
	for _, x := range []struct {
		header http.Header
		name   string
	}{
		{name: "naming_a_later_page", header: http.Header{"X-Next-Page": {"3"}}},
		{name: "stating_nothing"},
	} {
		t.Run(x.name, func(t *testing.T) {
			f := trained(t, true, opened(1, main), opened(2, main))
			f.Merge.AddCar(projectID, &gitlabtest.Car{IID: 1, Status: "idle"})
			f.Answer("GET /projects/7/merge_trains", http.StatusOK, x.header, idleCars(1))
			c := f.Client(t, token)
			n := len(f.Requests())
			page, err := merge.ListTargets(t.Context(), c, project, projectID, []int{2})
			if e := asError(t, err); e.Code != forgeapi.CodeAnswerMismatch || page.Items != nil {
				t.Errorf("ListTargets = (%q, %d rows), want answer_mismatch and no rows", e.Code, len(page.Items))
			}
			if got := sent(f, n); !slices.Equal(got, []string{"GET /projects/7", "GET /projects/7/merge_trains"}) {
				t.Errorf("sent %v, want the project and the one page, no later lookup", got)
			}
		})
	}
}

func TestListTargetsReadsAtMostTwentyPagesOfTheActiveList(t *testing.T) {
	ceiling := func(t *testing.T, cars int) (*gitlabtest.Fake, int) {
		t.Helper()
		mrs := make([]gitlabtest.MergeRequest, 0, cars)
		for i := 1; i <= cars; i++ {
			mrs = append(mrs, opened(i, main))
		}
		f := trained(t, true, mrs...)
		for i := 1; i <= cars; i++ {
			f.Merge.AddCar(projectID, &gitlabtest.Car{IID: i, Status: "idle"})
		}
		return f, len(f.Requests())
	}
	t.Run("twenty_full_pages_that_end", func(t *testing.T) {
		f, n := ceiling(t, 20*100)
		page, err := merge.ListTargets(t.Context(), f.Client(t, token), project, projectID, nil)
		if err != nil {
			t.Fatalf("ListTargets = %v", err)
		}
		if len(page.Items) != 2000 || page.Items[1999].PR != 2000 || page.Items[1999].Entry.Position != 2000 {
			t.Errorf("rows = %d, want 2000 with the last at 2000", len(page.Items))
		}
		if got := sent(f, n); len(got) != 21 {
			t.Errorf("sent %d requests, want the project and 20 pages", len(got))
		}
	})
	t.Run("a_page_past_them", func(t *testing.T) {
		f, n := ceiling(t, 20*100+1)
		page, err := merge.ListTargets(t.Context(), f.Client(t, token), project, projectID, nil)
		if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid || page.Items != nil {
			t.Errorf("ListTargets = (%q, %d rows), want request_invalid and no rows", e.Code, len(page.Items))
		}
		if got := sent(f, n); len(got) != 21 {
			t.Errorf("sent %d requests, want the project and the ceiling's 20 pages", len(got))
		}
	})
}

func TestListTargetsRefusesAnotherProjectAtTheStoredID(t *testing.T) {
	t.Run("the_project", func(t *testing.T) {
		f := trained(t, true, opened(1, main))
		f.Answer("GET /projects/7", http.StatusOK, nil, `{"id":9,"path_with_namespace":"group/app","merge_trains_enabled":true}`)
		c := f.Client(t, token)
		n := len(f.Requests())
		page, err := merge.ListTargets(t.Context(), c, project, projectID, []int{1})
		if e := asError(t, err); e.Kind != forgeapi.KindMoved || e.Code != forgeapi.CodeRepoRefStale || page.Items != nil {
			t.Errorf("ListTargets = (%v, %q, %d rows), want moved and no rows", e.Kind, e.Code, len(page.Items))
		}
		if got := sent(f, n); len(got) != 1 {
			t.Errorf("sent %v, want the project read alone", got)
		}
	})
	t.Run("a_car", func(t *testing.T) {
		f := trained(t, true, opened(1, main))
		f.Answer("GET /projects/7/merge_trains", http.StatusOK, nil, `[{"id":3,"merge_request":{"iid":1,"project_id":9,"state":"opened"},"target_branch":"main","status":"idle"}]`)
		_, err := merge.ListTargets(t.Context(), f.Client(t, token), project, projectID, nil)
		if e := asError(t, err); e.Kind != forgeapi.KindMoved || e.Code != forgeapi.CodeRepoRefStale {
			t.Errorf("ListTargets = (%v, %q), want moved", e.Kind, e.Code)
		}
	})
}

func TestListTargetsNeverReadsAProjectCreatedAtThePathLater(t *testing.T) {
	f := gitlabtest.New(t)
	f.AddProject(&gitlabtest.Project{ID: 8, Path: project.Selector, Name: "app", Visibility: "private", AccessLevel: 40, MergeTrains: true})
	mr := opened(1, main)
	f.MergeRequests.Add(8, &mr)
	c := f.Client(t, token)
	n := len(f.Requests())
	page, err := merge.ListTargets(t.Context(), c, project, projectID, []int{1})
	if e := asError(t, err); e.Kind != forgeapi.KindNotFound || page.Items != nil {
		t.Errorf("ListTargets = (%v, %d rows), want the stored project's 404 and no rows", e.Kind, len(page.Items))
	}
	for _, r := range sent(f, n) {
		if !strings.HasPrefix(r, "GET /projects/7") {
			t.Errorf("sent %s, want every read by the stored id", r)
		}
	}
}

func TestListTargetsAnswersMovedWhereTheProjectNowLivesElsewhere(t *testing.T) {
	f := trained(t, true)
	old := forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: "group/old"}
	page, err := merge.ListTargets(t.Context(), f.Client(t, token), old, projectID, nil)
	if err != nil {
		t.Fatalf("ListTargets = %v", err)
	}
	if page.Moved == nil || page.Moved.ForgeID != projectID || page.Moved.To == nil || page.Moved.To.Ref.Selector != project.Selector {
		t.Errorf("Moved = %+v, want the project's new home", page.Moved)
	}
}

func TestListTargetsRefusesWhatItCannotSendBeforeAnyRequest(t *testing.T) {
	f := trained(t, true)
	c := f.Client(t, token)
	n := len(f.Requests())
	for name, run := range map[string]func() error{
		"no_stored_id": func() error { _, err := merge.ListTargets(t.Context(), c, project, 0, nil); return err },
		"a_number":     func() error { _, err := merge.ListTargets(t.Context(), c, project, projectID, []int{0}); return err },
		"a_github_ref": func() error {
			_, err := merge.ListTargets(t.Context(), c, forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "a/b"}, projectID, nil)
			return err
		},
	} {
		if err := run(); err == nil {
			t.Errorf("%s answered no refusal", name)
		}
	}
	if got := sent(f, n); len(got) != 0 {
		t.Errorf("sent %v, want nothing", got)
	}
}

func TestReadTargetPlacesAnActiveCarAmongItsBranch(t *testing.T) {
	f := trained(t, true, opened(1, "release/1.x"), opened(2, "release/1.x"), opened(3, main))
	for _, car := range []gitlabtest.Car{
		{IID: 3, Status: "idle"},
		{IID: 1, Status: "idle"},
		{IID: 2, Status: "fresh", PipelineStatus: "pending", PipelineID: 22},
	} {
		f.Merge.AddCar(projectID, &car)
	}
	c := f.Client(t, token)
	n := len(f.Requests())
	got, err := merge.ReadTarget(t.Context(), c, project, 2)
	if err != nil {
		t.Fatalf("ReadTarget = %v", err)
	}
	if got.PR != 2 || got.State != forgeapi.PRStateOpen || got.Entry.State != merge.EntryChecking || got.Entry.Position != 2 || got.Entry.Branch != "release/1.x" {
		t.Errorf("ReadTarget = %+v, want checking at 2 of release/1.x", got)
	}
	want := []string{"GET /projects/group%2Fapp", "GET /projects/7/merge_trains/merge_requests/2", "GET /projects/7/merge_trains/release%2F1.x"}
	if got := sent(f, n); !slices.Equal(got, want) {
		t.Errorf("sent %v, want %v", got, want)
	}
}

func TestReadTargetOfAMergeRequestOnNoTrain(t *testing.T) {
	f := trained(t, true, opened(1, main))
	got, err := merge.ReadTarget(t.Context(), f.Client(t, token), project, 1)
	if err != nil || got.State != forgeapi.PRStateOpen || got.HeadSHA != head || got.Entry.State != merge.EntryNone || got.Entry.Position != merge.PositionUnknown {
		t.Errorf("ReadTarget = (%+v, %v), want open with its head and no entry", got, err)
	}
	_, err = merge.ReadTarget(t.Context(), f.Client(t, token), project, 9)
	if e := asError(t, err); e.Kind != forgeapi.KindNotFound || e.Code != forgeapi.CodeRepoOrPRNotVisible {
		t.Errorf("ReadTarget(9) = (%v, %q), want repo_or_pr_not_visible", e.Kind, e.Code)
	}
}

func TestReadTargetRefusesAProjectAnsweringAnotherPath(t *testing.T) {
	f := trained(t, true, opened(1, main))
	f.Answer("GET /projects/group%2Fapp", http.StatusOK, nil, `{"id":7,"path_with_namespace":"group/renamed","merge_trains_enabled":true}`)
	_, err := merge.ReadTarget(t.Context(), f.Client(t, token), project, 1)
	e := asError(t, err)
	if e.Kind != forgeapi.KindMoved || e.Code != forgeapi.CodeRepoRefStale || e.Moved == nil || e.Moved.To == nil || e.Moved.To.Ref.Selector != "group/renamed" {
		t.Errorf("ReadTarget = (%v, %q, %+v), want moved to group/renamed", e.Kind, e.Code, e.Moved)
	}
}

func TestReadTargetRefusesAnAnsweredBranchThatIsNoRef(t *testing.T) {
	f := trained(t, true, opened(1, main))
	f.Answer("GET /projects/7/merge_trains/merge_requests/1", http.StatusOK, nil, `{"id":3,"merge_request":{"iid":1,"project_id":7,"state":"opened"},"target_branch":"a/../b","status":"idle"}`)
	c := f.Client(t, token)
	n := len(f.Requests())
	_, err := merge.ReadTarget(t.Context(), c, project, 1)
	if e := asError(t, err); e.Kind != forgeapi.KindUpstream {
		t.Errorf("ReadTarget = (%v, %q), want upstream", e.Kind, e.Code)
	}
	if got := sent(f, n); len(got) != 2 {
		t.Errorf("sent %v, want no branch list", got)
	}
}

func TestListCompletedPagesTheFinishedCarsNewestFirst(t *testing.T) {
	f := trained(t, true, opened(1, main), opened(2, main), opened(3, main), opened(4, main))
	for _, car := range []gitlabtest.Car{
		{IID: 1, Status: "merged", Duration: 60},
		{IID: 2, Status: "skip_merged"},
		{IID: 3, Status: "idle"},
		{IID: 4, Status: "merging"},
	} {
		f.Merge.AddCar(projectID, &car)
	}
	c := f.Client(t, token)
	first, err := merge.ListCompleted(t.Context(), c, project, projectID, forgeapi.WithPageBound(2))
	if err != nil {
		t.Fatalf("ListCompleted = %v", err)
	}
	if len(first.Items) != 2 || first.Items[0].PR != 4 || first.Items[0].Entry.State != merge.EntryMerging || first.Items[1].PR != 2 || first.Next == "" {
		t.Fatalf("first page = %+v (next %q), want the merging and the skipped car, newest first, and a continuation", first.Items, first.Next)
	}
	if q := query(f, "GET /projects/7/merge_trains"); !strings.Contains(q, "scope=complete") || !strings.Contains(q, "sort=desc") {
		t.Errorf("query = %q, want the complete scope newest first", q)
	}
	second, err := merge.ListCompleted(t.Context(), c, project, projectID, forgeapi.WithPageBound(2), forgeapi.WithAfter(first.Next))
	if err != nil {
		t.Fatalf("ListCompleted(next) = %v", err)
	}
	if len(second.Items) != 1 || second.Items[0].PR != 1 || second.Items[0].Entry.Duration != time.Minute || second.Next != "" {
		t.Errorf("second page = %+v (next %q), want the merged car with its duration and no continuation", second.Items, second.Next)
	}
}

func TestListCompletedRefusesAPageThatCannotSayWhereTheListGoesOn(t *testing.T) {
	f := trained(t, true, opened(1, main))
	f.Answer("GET /projects/7/merge_trains", http.StatusOK, nil,
		`[{"id":1,"merge_request":{"iid":1,"project_id":7,"state":"merged"},"target_branch":"main","status":"merged"}]`)
	page, err := merge.ListCompleted(t.Context(), f.Client(t, token), project, projectID)
	if e := asError(t, err); e.Code != forgeapi.CodeAnswerMismatch || len(page.Items) != 0 || page.Next != "" {
		t.Errorf("ListCompleted = (%q, %d rows, next %q), want answer_mismatch and an empty result", e.Code, len(page.Items), page.Next)
	}
}

func TestACarStatusOutsideTheTableIsUnknown(t *testing.T) {
	f := trained(t, true, opened(1, main))
	f.Merge.AddCar(projectID, &gitlabtest.Car{IID: 1, Status: "parked"})
	got, err := merge.ReadTarget(t.Context(), f.Client(t, token), project, 1)
	if err != nil || got.Entry.State != merge.EntryUnknown || got.Entry.Position != merge.PositionUnknown {
		t.Errorf("ReadTarget = (%+v, %v), want an unknown entry with no place", got.Entry, err)
	}
}
