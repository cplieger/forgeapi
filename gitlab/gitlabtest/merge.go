package gitlabtest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Car is one car of a project's merge train: one merge request on it
// (gitlab-src ee/app/models/merge_trains/car.rb:5-89).
type Car struct {
	// CreatedAt is when it joined the train, the time it is added where
	// zero; UpdatedAt and MergedAt are answered as null where zero.
	CreatedAt time.Time
	UpdatedAt time.Time
	MergedAt  time.Time
	// TargetBranch is the branch the train merges into, the merge
	// request's where empty.
	TargetBranch string
	// Status is idle, stale, fresh, merging, merged or skip_merged, idle
	// where empty (car.rb:38-84).
	Status string
	// PipelineStatus is the train pipeline's REST status, such as
	// "running" or "success", empty answered as no pipeline
	// (app/models/concerns/ci/has_status.rb:9-26).
	PipelineStatus string
	// User is the username of the account that added it, the fake's user
	// where empty.
	User string
	// ID orders the cars, the next of the fake's ids where zero.
	ID int64
	// PipelineID is the train pipeline's id.
	PipelineID int64
	// Duration is the seconds it took to merge, answered only on a merged
	// car (car.rb:60-64).
	Duration int64
	// IID is the merge request it carries.
	IID int
}

// scopeActive is the train list's active scope (ee/lib/api/merge_trains.rb:39-45).
const scopeActive = "active"

// sortAsc is a list's sort value for oldest, or lowest, first.
const sortAsc = "asc"

// Merge is the projects' merge trains, beside the merge requests they
// carry.
type Merge struct{ s *MergeRequests }

// AddCar adds a copy of car to project projectID's train, after every car
// already there.
func (m *Merge) AddCar(projectID int64, car *Car) {
	c := *car
	if c.ID == 0 {
		c.ID = m.s.f.nextID()
	}
	m.s.mu.Lock()
	defer m.s.mu.Unlock()
	m.join(projectID, &c)
}

// join adds c with the defaults [Car] names; s.mu is held.
func (m *Merge) join(projectID int64, c *Car) {
	if m.s.cars == nil {
		m.s.cars = map[int64][]Car{}
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = m.s.f.now()
	}
	if c.Status == "" {
		c.Status = "idle"
	}
	if c.TargetBranch == "" {
		if i := slices.IndexFunc(m.s.held[projectID], func(mr MergeRequest) bool { return mr.IID == c.IID }); i >= 0 {
			c.TargetBranch = m.s.held[projectID][i].TargetBranch
		}
	}
	m.s.cars[projectID] = append(m.s.cars[projectID], *c)
}

// carOf is the index of merge request iid's car on project projectID's
// train, -1 for none; s.mu is held. A merge request has one car
// (car.rb:19).
func (m *Merge) carOf(projectID int64, iid int) int {
	return slices.IndexFunc(m.s.cars[projectID], func(c Car) bool { return c.IID == iid })
}

// leave removes merge request iid's car; s.mu is held.
func (m *Merge) leave(projectID int64, iid int) {
	if i := m.carOf(projectID, iid); i >= 0 {
		m.s.cars[projectID] = slices.Delete(m.s.cars[projectID], i, i+1)
	}
}

// routes routes the merge trains API (gitlab-src ee/lib/api/merge_trains.rb:17-184),
// which only Enterprise Edition carries.
func (m *Merge) routes(mux *seam.Mux) {
	const train = "/projects/{id}/merge_trains"
	mux.HandleFunc("GET "+train, m.reading(m.list))
	mux.HandleFunc("GET "+train+"/{target_branch}", m.reading(m.list))
	mux.HandleFunc("GET "+train+"/merge_requests/{iid}", m.reading(func(w http.ResponseWriter, r *http.Request, _ project) { m.s.trained(m.car)(w, r) }))
	mux.HandleFunc("POST "+train+"/merge_requests/{iid}", m.s.f.writing(m.enterprise(m.s.trained(m.add))))
}

// reading is the merge trains API's before block on a read
// (ee/lib/api/merge_trains.rb:10-12, :194-196, authorize! :read_merge_train,
// user_project): the project first, 404 where the caller cannot read it,
// then the ability, which an anonymous caller lacks, 403.
func (m *Merge) reading(next func(http.ResponseWriter, *http.Request, project)) http.HandlerFunc {
	return m.enterprise(m.s.f.inProject(func(w http.ResponseWriter, r *http.Request, p project) {
		if !authorized(r) {
			forbidden(w)
			return
		}
		next(w, r, p)
	}))
}

// enterprise answers 404 on Community Edition, which mounts no route of
// ee/lib/api/merge_trains.rb.
func (m *Merge) enterprise(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		m.s.f.mu.Lock()
		ee := m.s.f.metadata.enterprise
		m.s.f.mu.Unlock()
		if !ee {
			notFound(w, "")
			return
		}
		next(w, r)
	}
}

// list answers a project's cars, or a branch's under target_branch: scope
// active or complete filters by status, sort orders by id, desc where it
// is absent, under offset pagination (gitlab-src ee/lib/api/merge_trains.rb:21-89,
// ee/app/finders/merge_trains/cars_finder.rb:16-49, car.rb:13-14,86-90).
func (m *Merge) list(w http.ResponseWriter, r *http.Request, p project) {
	q := r.URL.Query()
	scope, sort, branch := q.Get("scope"), cmp.Or(q.Get("sort"), "desc"), r.PathValue("target_branch")
	if scope != "" && scope != scopeActive && scope != "complete" || sort != sortAsc && sort != "desc" {
		sendAt(w, http.StatusBadRequest, map[string]any{keyError: "scope, sort does not have a valid value"})
		return
	}
	m.s.mu.Lock()
	var cars []Car
	for i := range m.s.cars[p.id] {
		c := &m.s.cars[p.id][i]
		active := c.Status == "idle" || c.Status == "stale" || c.Status == "fresh"
		if (branch == "" || c.TargetBranch == branch) && (scope == "" || (scope == scopeActive) == active) {
			cars = append(cars, *c)
		}
	}
	slices.SortFunc(cars, func(a, b Car) int { return cmp.Compare(a.ID, b.ID) })
	if sort == "desc" {
		slices.Reverse(cars)
	}
	page := paged(w, r, cars)
	out := make([]map[string]any, 0, len(page))
	for i := range page {
		out = append(out, m.record(p, &page[i]))
	}
	m.s.mu.Unlock()
	send(w, out)
}

// car answers the merge request's car, 404 "Merge Train Merge Request Not
// Found" where it has none (gitlab-src ee/lib/api/merge_trains.rb:94-119).
func (m *Merge) car(w http.ResponseWriter, _ *http.Request, t trainState, mr *MergeRequest) {
	i := m.carOf(t.id, mr.IID)
	if i < 0 {
		notFound(w, "Merge Train Merge Request")
		return
	}
	send(w, m.record(project{id: t.id, path: t.path}, &m.s.cars[t.id][i]))
}

// add answers the train add: a sha other than the head 409, an auto-merge
// already set 409, trains off 400, then with auto_merge and the head pipeline
// running the merge request set to join once it passes, 202, else with a
// finished pipeline a car joined, 201, else 400; the body is the branch's
// whole train (gitlab-src ee/lib/api/merge_trains.rb:121-183, lib/api/helpers.rb:643-647,
// ee/app/services/merge_trains/add_merge_request_service.rb:10-49,
// ee/app/services/auto_merge/merge_train_service.rb:67-84 and
// add_to_merge_train_when_checks_pass_service.rb:62-76).
func (m *Merge) add(w http.ResponseWriter, r *http.Request, t trainState, mr *MergeRequest) {
	var body struct {
		SHA       string `json:"sha"`
		AutoMerge bool   `json:"auto_merge"`
		Legacy    bool   `json:"when_pipeline_succeeds"`
		Squash    bool   `json:"squash"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		apiError(w, http.StatusBadRequest, "400 Bad request")
		return
	}
	running := mr.PipelineStatus != "" && !slices.Contains([]string{"SUCCESS", "FAILED", "CANCELED", "SKIPPED"}, mr.PipelineStatus)
	switch {
	case body.SHA != "" && !strings.EqualFold(body.SHA, mr.HeadSHA):
		apiError(w, http.StatusConflict, "SHA does not match HEAD of source branch: "+mr.HeadSHA)
		return
	case mr.AutoMerge:
		apiError(w, http.StatusConflict, "Merge request is already set to Auto-Merge")
		return
	case !t.trains:
		apiError(w, http.StatusBadRequest, "Merge trains are not enabled for this project")
		return
	}
	if body.Squash {
		mr.Squash = true
	}
	status := http.StatusCreated
	switch {
	case (body.AutoMerge || body.Legacy) && running:
		mr.AutoMerge, mr.MergedBy, status = true, m.s.f.login(), http.StatusAccepted
	case mr.PipelineStatus == "" || running:
		apiError(w, http.StatusBadRequest, "No available merge train strategy")
		return
	default:
		mr.AutoMerge, mr.MergedBy = true, m.s.f.login()
		m.join(t.id, &Car{ID: m.s.f.nextID(), IID: mr.IID, TargetBranch: mr.TargetBranch, User: m.s.f.login()})
	}
	whole := []map[string]any{}
	for i := range m.s.cars[t.id] {
		if c := &m.s.cars[t.id][i]; c.TargetBranch == mr.TargetBranch {
			whole = append(whole, m.record(project{id: t.id, path: t.path}, c))
		}
	}
	sendAt(w, status, whole)
}

// record is c as Entities::MergeTrains::Car answers it, its merge request a
// MergeRequestSimple and its pipeline a PipelineBasic; s.mu is held
// (gitlab-src ee/lib/api/entities/merge_trains/car.rb:7-41,
// lib/api/entities/merge_request_simple.rb:5-13, issuable_entity.rb:6-15,
// lib/api/entities/ci/pipeline_basic.rb:7-27, user_basic.rb).
func (m *Merge) record(p project, c *Car) map[string]any {
	var mr map[string]any
	if i := slices.IndexFunc(m.s.held[p.id], func(x MergeRequest) bool { return x.IID == c.IID }); i >= 0 {
		x := &m.s.held[p.id][i]
		mr = map[string]any{
			keyID: int64(x.IID) + p.id*1000, keyIID: x.IID, keyProjectID: p.id, keyTitle: x.Title, keyDescription: x.Description,
			keyState: x.State, keyCreatedAt: stamp(x.CreatedAt), keyUpdatedAt: stamp(x.UpdatedAt),
			keyWebURL: m.s.f.WebURL() + "/" + p.path + "/-/merge_requests/" + strconv.Itoa(x.IID),
		}
	}
	var pipeline, duration any
	if c.PipelineStatus != "" {
		pipeline = map[string]any{
			keyID: c.PipelineID, keyIID: c.PipelineID, keyProjectID: p.id, keySHA: fmt.Sprintf("%040x", c.PipelineID), keyRef: "refs/merge-requests/" + strconv.Itoa(c.IID) + "/train",
			keyStatus: c.PipelineStatus, "source": "merge_request_event", keyCreatedAt: stamp(c.CreatedAt), keyUpdatedAt: stamp(c.CreatedAt),
			keyWebURL: m.s.f.WebURL() + "/" + p.path + "/-/pipelines/" + strconv.FormatInt(c.PipelineID, 10),
		}
	}
	if c.Status == "merged" {
		duration = c.Duration
	}
	user := cmp.Or(c.User, m.s.f.login())
	return map[string]any{
		keyID: c.ID, "merge_request": mr, "user": m.s.f.userBasic(0, user, user), "pipeline": pipeline,
		keyCreatedAt: stamp(c.CreatedAt), keyUpdatedAt: stamp(c.UpdatedAt), keyTargetBranch: c.TargetBranch,
		keyStatus: c.Status, keyMergedAt: stamp(c.MergedAt), "duration": duration,
	}
}
