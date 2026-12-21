package merge

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// The rows the reads send.
const (
	rowProject = "GET /projects/{id}"
	rowActive  = "GET /projects/{id}/merge_trains"
	rowBranch  = "GET /projects/{id}/merge_trains/{target_branch}"
	rowCar     = "GET /projects/{id}/merge_trains/merge_requests/{merge_request_iid}"
	rowMR      = "GET /projects/{id}/merge_requests/{iid}"
)

// keyScope is the train lists' scope key.
const keyScope = "scope"

// The pages a train list is read in: 100 cars, GitLab's most
// (config/initializers/kaminari_config.rb at v19.6.3-ee), and at most
// pageCeiling of them.
const (
	pageSize    = 100
	pageCeiling = 20
)

// The car statuses (ee/app/models/merge_trains/car.rb:13-14 at v19.6.3-ee).
const (
	carIdle       = "idle"
	carStale      = "stale"
	carFresh      = "fresh"
	carMerging    = "merging"
	carMerged     = "merged"
	carSkipMerged = "skip_merged"
)

// wireProject is what the reads take of a project
// (ee/lib/ee/api/entities/project.rb:62, lib/api/entities/project.rb).
type wireProject struct {
	// Trains is merge_trains_enabled, absent where the project's plan
	// carries no merge pipelines.
	Trains       *bool  `json:"merge_trains_enabled"`
	Path         string `json:"path_with_namespace"`
	SquashOption string `json:"squash_option"`
	ID           int64  `json:"id"`
}

// wireMR is what the reads take of a merge request
// (lib/api/entities/merge_request_basic.rb at v19.6.3-ee).
type wireMR struct {
	State         string `json:"state"`
	SHA           string `json:"sha"`
	TargetBranch  string `json:"target_branch"`
	WebURL        string `json:"web_url"`
	ProjectID     int64  `json:"project_id"`
	IID           int    `json:"iid"`
	AutoMerge     bool   `json:"merge_when_pipeline_succeeds"`
	Squash        bool   `json:"squash"`
	SquashOnMerge bool   `json:"squash_on_merge"`
}

// wireCar is one car (ee/lib/api/entities/merge_trains/car.rb:7-41 at
// v19.6.3-ee), its merge request a MergeRequestSimple
// (lib/api/entities/merge_request_simple.rb, issuable_entity.rb).
type wireCar struct {
	MergeRequest *struct {
		State     string `json:"state"`
		WebURL    string `json:"web_url"`
		ProjectID int64  `json:"project_id"`
		IID       int    `json:"iid"`
	} `json:"merge_request"`
	User *struct {
		Username string `json:"username"`
	} `json:"user"`
	Pipeline *struct {
		Status string `json:"status"`
		WebURL string `json:"web_url"`
		ID     int64  `json:"id"`
	} `json:"pipeline"`
	CreatedAt    *time.Time `json:"created_at"`
	UpdatedAt    *time.Time `json:"updated_at"`
	MergedAt     *time.Time `json:"merged_at"`
	Duration     *int64     `json:"duration"`
	TargetBranch string     `json:"target_branch"`
	Status       string     `json:"status"`
	ID           int64      `json:"id"`
}

// active reports a car on the active list.
func (c *wireCar) active() bool {
	return c.Status == carIdle || c.Status == carStale || c.Status == carFresh
}

// iid is the car's merge request, 0 where it names none.
func (c *wireCar) iid() int {
	if c.MergeRequest == nil {
		return 0
	}
	return c.MergeRequest.IID
}

// train is one call's reads of a project addressed by its id, each sent
// by read as the call's own operation.
type train struct {
	x       *seam.Conn
	read    func(ctx context.Context, call *seam.Call, into any) (seam.Answer, error)
	repo    forgeapi.RepoRef
	id      string
	forgeID int64
}

// projectID is a stored project id as a route segment, or the refusal
// [forgeapi.CodeRequestInvalid] of one that is not positive.
func projectID(id int64) (string, error) {
	if id < 1 {
		return "", seam.Invalid(seam.Say("the call names no stored project id"))
	}
	return strconv.FormatInt(id, 10), nil
}

// ListTargets answers one row per active car of project repoForgeID, ascending
// id, then one per merge request of inLine the active list lacks, in inLine's
// order. The active list is walked whole first, so such a car has left it:
// merging answers open with EntryMerging, merged answers merged, off the train
// its own state and head; one its read shows still active means the list
// changed, [forgeapi.CodeListChanged] with no rows. A number naming no merge
// request has no row; the page never continues; a cut walk answers no rows.
//
// Per forge:
//
//	GitHub   no route: this product carries no such verb, so the call is refused
//	GitLab   every read by the project's id, so a project now at the address is never read; GET /projects/{id} for merge_trains_enabled, its id compared with the stored one, another refused moved, repo_ref_stale; where it is true GET /projects/{id}/merge_trains?scope=active&sort=asc&per_page=100 to its end, at most 20 pages, the next page while the answer names the page after it, in x-next-page or the link field's next relation, an answer naming another page, naming one twice, naming two pages in its two fields or stating neither a next page nor the end refused answer_mismatch, each car's merge_request.project_id compared with the project's id, another refused moved, repo_ref_stale, one row per car in ascending id; then for each named merge request the walk lacks GET /projects/{id}/merge_trains/merge_requests/{merge_request_iid}, a car merging answering open and merging, merged or skip_merged merged, a 404 then GET /projects/{id}/merge_requests/{iid} for the merge request's state and head with no entry, an active car the walk lacked refused list_changed, retryable, with no rows, and a 404 on both reads no row; where merge_trains_enabled is not true no train read and each named merge request's own read; a project at another path answers Moved, 1 to 21 requests plus 2 per named merge request the active list lacks
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	merge.ListTargets  GitLab throttle_authenticated_api, estimate 1
func ListTargets(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, repoForgeID int64, inLine []int) (_ forgeapi.Page[Target], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	if s, _ := x.Support(opListTargets); s == forgeapi.SupportNo {
		return forgeapi.Page[Target]{}, x.Require(ctx, opListTargets)
	}
	id, err := projectID(repoForgeID)
	if err != nil {
		return forgeapi.Page[Target]{}, err
	}
	if slices.ContainsFunc(inLine, func(n int) bool { return n < 1 }) {
		return forgeapi.Page[Target]{}, seam.Invalid(seam.Say("a merge request number is not positive"))
	}
	t := &train{x: x, read: func(ctx context.Context, call *seam.Call, into any) (seam.Answer, error) {
		return x.Read(ctx, opListTargets, call, into)
	}, repo: repo, id: id, forgeID: repoForgeID}
	p, a, err := t.project(ctx)
	if err != nil {
		return forgeapi.Page[Target]{}, err
	}
	var page forgeapi.Page[Target]
	if seam.FoldASCII(p.Path) != seam.FoldASCII(repo.Selector) {
		page.Moved = x.Move(p.Path, p.ID)
	}
	queue := p.Trains != nil && *p.Trains
	var cars []wireCar
	if queue {
		if cars, err = t.cars(ctx, rowActive, url.Values{keyScope: {"active"}}, ""); err != nil {
			return forgeapi.Page[Target]{}, err
		}
	}
	later, err := t.lackedRows(ctx, a, cars, inLine, queue)
	if err != nil {
		return forgeapi.Page[Target]{}, err
	}
	merging := map[string]bool{}
	for i := range later {
		if later[i].Entry.State == EntryMerging {
			merging[later[i].Entry.Branch] = true
		}
	}
	for i := range cars {
		page.Items = append(page.Items, t.row(&cars[i], cars, merging))
	}
	page.Items = append(page.Items, later...)
	if page.Items == nil {
		page.Items = []Target{}
	}
	return page, nil
}

// lackedRows is the rows of the merge requests in inLine the active walk,
// cars, lacked, in inLine's order, each read once.
func (t *train) lackedRows(ctx context.Context, a seam.Answer, cars []wireCar, inLine []int, queue bool) ([]Target, error) {
	walked := map[int]bool{}
	for i := range cars {
		walked[cars[i].iid()] = true
	}
	var later []Target
	for _, n := range inLine {
		if walked[n] {
			continue
		}
		walked[n] = true
		row, found, err := t.lacked(ctx, a, n, queue)
		if err != nil {
			return nil, err
		}
		if found {
			later = append(later, row)
		}
	}
	return later, nil
}

// lacked is the row of merge request n that the active walk lacked, false
// where n names no merge request.
func (t *train) lacked(ctx context.Context, a seam.Answer, n int, queue bool) (Target, bool, error) {
	if !queue {
		return t.mrRow(ctx, n, false)
	}
	car, _, ok, err := t.car(ctx, n)
	switch {
	case err != nil:
		return Target{}, false, err
	case !ok:
		return t.mrRow(ctx, n, true)
	case car.active():
		return Target{}, false, a.Changed(seam.Say("the merge train changed while it was read; read it again"))
	}
	return t.row(&car, nil, nil), true, nil
}

// ReadTarget answers merge request mr's place on its project's train: the
// project read by repo's path, then its car by the project's id, an active
// car's place from its branch's active cars. A merge request on no train
// answers its own state and head with EntryNone; one naming no merge
// request is [forgeapi.CodeRepoOrPRNotVisible].
//
// Per forge:
//
//	GitHub   no route: this product carries no such verb, so the call is refused
//	GitLab   GET /projects/{id} by the reference's path, a project answering another path refused moved, repo_ref_stale, with its new home, then by its id GET /projects/{id}/merge_trains/merge_requests/{merge_request_iid}, a car merging answering open and merging, merged or skip_merged merged, a 404 then GET /projects/{id}/merge_requests/{iid} for the merge request's state and head with no entry, a 404 there too refused repo_or_pr_not_visible; an active car's place from GET /projects/{id}/merge_trains/{target_branch}?scope=active&sort=asc&per_page=100, the branch sent as one argument and checked as a ref first, an answered branch that is no ref upstream; each car's merge_request.project_id compared with the project's id, another refused moved, repo_ref_stale, 2 to 22 requests
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	merge.ReadTarget  GitLab throttle_authenticated_api, estimate 1
func ReadTarget(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, mr int) (_ Target, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	if s, _ := x.Support(opReadTarget); s == forgeapi.SupportNo {
		return Target{}, x.Require(ctx, opReadTarget)
	}
	if mr < 1 {
		return Target{}, seam.Invalid(seam.Say("the merge request number is not positive"))
	}
	call, err := seam.GitLabProject(repo)
	if err != nil {
		return Target{}, err
	}
	call.Row = rowProject
	var p wireProject
	a, err := x.Read(ctx, opReadTarget, call, &p)
	if err != nil {
		return Target{}, err
	}
	if seam.FoldASCII(p.Path) != seam.FoldASCII(repo.Selector) {
		return Target{}, x.Moved(a, seam.Say("the project now lives at another path; re-point the reference that was stored"), p.Path, p.ID)
	}
	id, err := projectID(p.ID)
	if err != nil {
		return Target{}, a.Refuse(forgeapi.CodeAnswerMismatch, seam.Say("the project read answered no project id"))
	}
	t := &train{x: x, read: func(ctx context.Context, call *seam.Call, into any) (seam.Answer, error) {
		return x.Read(ctx, opReadTarget, call, into)
	}, repo: repo, id: id, forgeID: p.ID}
	car, carAnswer, ok, err := t.car(ctx, mr)
	switch {
	case err != nil:
		return Target{}, err
	case ok:
		return t.placed(ctx, carAnswer, &car)
	}
	m, gone, err := t.mr(ctx, mr)
	switch {
	case err != nil:
		return Target{}, err
	case gone != nil:
		return Target{}, gone
	}
	return onNoTrain(t.x, &m, p.Trains != nil && *p.Trains), nil
}

// ListCompleted reads one page of the project's finished cars, newest
// first: those GitLab is merging, has merged, and merged outside the train
// (skip_merged), each a row read from its car, under opts as every list.
//
// Per forge:
//
//	GitHub   no route: this product carries no such verb, so the call is refused
//	GitLab   every read by the project's id, so a project now at the address is never read; GET /projects/{id}/merge_trains?scope=complete&sort=desc, one page of the cars merging, merged and skipped as merged, newest first, each car's merge_request.project_id compared with the project's id, another refused moved, repo_ref_stale, 1 request per page
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	merge.ListCompleted  GitLab throttle_authenticated_api, estimate 1
func ListCompleted(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, repoForgeID int64, opts ...forgeapi.ListOption) (_ forgeapi.Page[Target], err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	if s, _ := x.Support(opListCompleted); s == forgeapi.SupportNo {
		return forgeapi.Page[Target]{}, x.Require(ctx, opListCompleted)
	}
	id, err := projectID(repoForgeID)
	if err != nil {
		return forgeapi.Page[Target]{}, err
	}
	if _, err := seam.GitLabProject(repo); err != nil {
		return forgeapi.Page[Target]{}, err
	}
	t := &train{x: x, read: func(ctx context.Context, call *seam.Call, into any) (seam.Answer, error) {
		return x.Read(ctx, opListCompleted, call, into)
	}, repo: repo, id: id, forgeID: repoForgeID}
	call := &seam.Call{Row: rowActive, Segments: []string{id}, Query: url.Values{keyScope: {"complete"}, "sort": {"desc"}}}
	return seam.List(ctx, x, opListCompleted, call, opts, func(a seam.Answer, cars *[]wireCar) (seam.Rows[Target], error) {
		if err := t.same(a, *cars); err != nil {
			return seam.Rows[Target]{}, err
		}
		rows := seam.Rows[Target]{Items: make([]Target, 0, len(*cars)), Answered: len(*cars)}
		for i := range *cars {
			rows.Items = append(rows.Items, t.row(&(*cars)[i], nil, nil))
		}
		return rows, nil
	})
}

// project is the project read by its id, compared with the stored id.
func (t *train) project(ctx context.Context) (wireProject, seam.Answer, error) {
	if _, err := seam.GitLabProject(t.repo); err != nil {
		return wireProject{}, seam.Answer{}, err
	}
	var p wireProject
	a, err := t.read(ctx, &seam.Call{Row: rowProject, Segments: []string{t.id}}, &p)
	if err != nil {
		return p, a, err
	}
	if p.ID != t.forgeID {
		return p, a, t.x.Moved(a, seam.Say("another project answers at this id than the one stored"), "", t.forgeID)
	}
	return p, a, nil
}

// cars is every car of the train list row under query, branch its target
// branch on the branch row, read in ascending id page by page to its end
// ([seam.Answer.StatesNext]), each compared with the project.
func (t *train) cars(ctx context.Context, row string, query url.Values, branch string) ([]wireCar, error) {
	segments := []string{t.id}
	var refs []int
	if branch != "" {
		segments, refs = append(segments, branch), []int{1}
	}
	var out []wireCar
	for page := 1; page <= pageCeiling; page++ {
		q := url.Values{"sort": {"asc"}, "page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(pageSize)}}
		maps.Copy(q, query)
		var cars []wireCar
		a, err := t.read(ctx, &seam.Call{Row: row, Segments: segments, Refs: refs, Query: q}, &cars)
		if err != nil {
			return nil, err
		}
		if err := t.same(a, cars); err != nil {
			return nil, err
		}
		more, err := a.StatesNext(page)
		if err != nil {
			return nil, err
		}
		out = append(out, cars...)
		if !more {
			return out, nil
		}
	}
	return nil, seam.Invalid(seam.Say("the merge train holds more cars than one call reads"))
}

// same is the refusal of a page holding a car of another project.
func (t *train) same(a seam.Answer, cars []wireCar) error {
	for i := range cars {
		if m := cars[i].MergeRequest; m != nil && m.ProjectID != t.forgeID {
			return t.x.Moved(a, seam.Say("the merge train answered a car of another project than the one stored"), "", t.forgeID)
		}
	}
	return nil
}

// car is merge request n's car with the answer it came in, false where it
// has none.
func (t *train) car(ctx context.Context, n int) (wireCar, seam.Answer, bool, error) {
	var car wireCar
	a, err := t.read(ctx, &seam.Call{Row: rowCar, Segments: []string{t.id, strconv.Itoa(n)}, Answers: []int{http.StatusNotFound}}, &car)
	switch {
	case err != nil:
		return car, a, false, err
	case a.Status == http.StatusNotFound:
		return car, a, false, nil
	}
	return car, a, true, t.same(a, []wireCar{car})
}

// mrRow is merge request n as a row on no train, queue the project's train
// switch, false where n names no merge request.
func (t *train) mrRow(ctx context.Context, n int, queue bool) (Target, bool, error) {
	mr, gone, err := t.mr(ctx, n)
	if err != nil || gone != nil {
		return Target{}, false, err
	}
	return onNoTrain(t.x, &mr, queue), true, nil
}

// onNoTrain is mr as a row on no train, queue the project's train switch.
func onNoTrain(x *seam.Conn, mr *wireMR, queue bool) Target {
	return Target{PR: mr.IID, State: prState(x, mr.State), HeadSHA: mr.SHA, WebURL: mr.WebURL, Queue: queue, Entry: none()}
}

// mr is merge request n, or where the project holds none the refusal
// [forgeapi.CodeRepoOrPRNotVisible] as gone.
func (t *train) mr(ctx context.Context, n int) (mr wireMR, gone *forgeapi.Error, err error) {
	a, err := t.read(ctx, &seam.Call{Row: rowMR, Segments: []string{t.id, strconv.Itoa(n)}, Answers: []int{http.StatusNotFound}}, &mr)
	switch {
	case err != nil:
		return mr, nil, err
	case a.Status == http.StatusNotFound:
		return mr, a.Refuse(forgeapi.CodeRepoOrPRNotVisible, seam.Say("no merge request of this number is visible in this project")), nil
	case mr.ProjectID != t.forgeID:
		return mr, nil, t.x.Moved(a, seam.Say("the merge request read answered another project than the one stored"), "", t.forgeID)
	}
	return mr, nil, nil
}

// placed is car's row, read in answer a, an active car placed among its
// branch's active cars.
func (t *train) placed(ctx context.Context, a seam.Answer, car *wireCar) (Target, error) {
	if !car.active() {
		return t.row(car, nil, nil), nil
	}
	if !seam.IsRef(car.TargetBranch) {
		return Target{}, a.Refuse(forgeapi.CodeAnswerMismatch, seam.Say("the car answered a target branch that is no branch name"))
	}
	cars, err := t.cars(ctx, rowBranch, url.Values{keyScope: {"active"}}, car.TargetBranch)
	if err != nil {
		return Target{}, err
	}
	if !slices.ContainsFunc(cars, func(c wireCar) bool { return c.ID == car.ID }) {
		cars = append(cars, *car)
	}
	return t.row(car, cars, nil), nil
}

// row is car's row: its place counted among active, the active cars of the
// same answer, merging the branches whose merging car the answer holds.
func (t *train) row(car *wireCar, active []wireCar, merging map[string]bool) Target {
	out := Target{PR: car.iid(), Queue: true, Entry: t.entry(car, active, merging)}
	if m := car.MergeRequest; m != nil {
		out.State, out.WebURL = prState(t.x, m.State), m.WebURL
	}
	return out
}

// entry is car's Entry by the table on [EntryState].
func (t *train) entry(car *wireCar, active []wireCar, merging map[string]bool) Entry {
	e := Entry{
		Branch: car.TargetBranch, EnqueuedAt: at(car.CreatedAt), UpdatedAt: at(car.UpdatedAt), MergedAt: at(car.MergedAt),
		Position: PositionUnknown, Duration: DurationUnknown,
	}
	if car.User != nil {
		e.AddedBy = car.User.Username
	}
	if car.Pipeline != nil {
		e.PipelineID, e.PipelineURL = car.Pipeline.ID, car.Pipeline.WebURL
	}
	if car.Duration != nil {
		e.Duration = time.Duration(*car.Duration) * time.Second
	}
	ahead := 0
	for i := range active {
		if c := &active[i]; c.active() && c.TargetBranch == car.TargetBranch && c.ID < car.ID {
			ahead++
		}
	}
	switch car.Status {
	case carIdle, carStale:
		e.State, e.Position = EntryWaiting, ahead+1
	case carFresh:
		e.State, e.Position = t.fresh(car, ahead == 0 && !merging[car.TargetBranch]), ahead+1
	case carMerging:
		e.State = EntryMerging
	case carMerged, carSkipMerged:
		e.State = EntryNone
	default:
		t.x.Unmapped(seam.Say("merge train car status"), car.Status)
	}
	return e
}

// The pipeline statuses before completion, and the completed ones other
// than success (app/models/concerns/ci/has_status.rb:9-26 at v19.6.3-ee).
var (
	pipelineRunning = []string{"created", "waiting_for_resource", "preparing", "waiting_for_callback", "pending", "running", "canceling", "manual", "scheduled"}
	pipelineFailed  = []string{"failed", "canceled", "skipped"}
)

// fresh is a fresh car's state by its pipeline, first whether it is the
// first car of its branch with no car of the branch merging: GitLab merges
// only that one once its pipeline passed (ee/app/models/merge_trains/car.rb:190-201
// at v19.6.3-ee).
func (t *train) fresh(car *wireCar, first bool) EntryState {
	switch {
	case car.Pipeline == nil:
		return EntryUnknown
	case slices.Contains(pipelineRunning, car.Pipeline.Status):
		return EntryChecking
	case car.Pipeline.Status == "success" && first:
		return EntryMergeable
	case car.Pipeline.Status == "success":
		return EntryWaiting
	case slices.Contains(pipelineFailed, car.Pipeline.Status):
		return EntryUnmergeable
	}
	t.x.Unmapped(seam.Say("merge train pipeline status"), car.Pipeline.Status)
	return EntryUnknown
}

// at is a time GitLab sent, zero for none.
func at(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// prState is a merge request's state: opened and locked open, closed,
// merged, any other unknown, counted and logged
// (app/graphql/types/merge_request_state_enum.rb at v19.6.3-ee).
func prState(x *seam.Conn, s string) forgeapi.PRState {
	switch strings.ToLower(s) {
	case "opened", "locked":
		return forgeapi.PRStateOpen
	case "closed":
		return forgeapi.PRStateClosed
	case "merged":
		return forgeapi.PRStateMerged
	}
	x.Unmapped(seam.Say("merge request state"), s)
	return forgeapi.PRStateUnknown
}
