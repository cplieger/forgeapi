package gitlabtest

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// mergeRecord is mr of project id at path as the merge request's single
// answer carries it (gitlab-src lib/api/entities/merge_request_basic.rb:14,
// 57, 125, 146, 186-193, 241, 270-276; lib/api/entities/merge_request.rb:24-49).
func (s *MergeRequests) mergeRecord(id int64, path string, mr *MergeRequest) map[string]any {
	var commit, user any
	if mr.State == stateMerged {
		commit = mr.HeadSHA
	}
	if mr.MergedBy != "" {
		user = s.f.userBasic(0, mr.MergedBy, mr.MergedBy)
	}
	return map[string]any{
		keyIID: mr.IID, keyProjectID: id, "title": mr.Title, keyState: mr.State, keySHA: mr.HeadSHA,
		keyTargetBranch: mr.TargetBranch, keyWebURL: s.f.WebURL() + "/" + path + "/-/merge_requests/" + strconv.Itoa(mr.IID),
		keyDetailedStatus: strings.ToLower(mr.DetailedMergeStatus), "merge_commit_sha": commit, "squash_commit_sha": nil,
		"merge_user": user, keyReferences: map[string]any{"full": path + "!" + strconv.Itoa(mr.IID)},
		keyMWPS: mr.AutoMerge, "squash": mr.Squash, "squash_on_merge": mr.SquashOnMerge,
		"latest_build_started_at": stamp(mr.BuildStartedAt), "latest_build_finished_at": stamp(mr.BuildFinishedAt),
		"first_deployed_to_production_at": stamp(mr.DeployedAt),
	}
}

// mergeRoutes routes the merge, the auto-merge cancels and the car read.
func (s *MergeRequests) mergeRoutes(m *http.ServeMux) {
	const one = "/projects/{id}/merge_requests/{iid}"
	m.HandleFunc("PUT "+one+"/merge", s.f.writing(s.trained(s.merge)))
	m.HandleFunc("POST "+one+"/cancel_auto_merge", s.f.writing(s.trained(s.cancel)))
	m.HandleFunc("POST "+one+"/cancel_merge_when_pipeline_succeeds", s.f.writing(s.trained(s.cancelOld)))
	m.HandleFunc("GET /projects/{id}/merge_trains/merge_requests/{iid}", authed(s.trained(s.car)))
}

// trainState is what a merge route reads of the project beside its merge
// request: whether a merge train takes it, on Enterprise Edition alone.
type trainState struct {
	path   string
	id     int64
	trains bool
}

// trained answers the route's merge request to next with the project's
// train state, read before s.mu is taken, as every other route takes the
// two locks.
func (s *MergeRequests) trained(next func(http.ResponseWriter, *http.Request, trainState, *MergeRequest)) http.HandlerFunc {
	return s.f.inProject(func(w http.ResponseWriter, r *http.Request, p project) {
		s.f.mu.Lock()
		t := trainState{path: p.path, id: p.id}
		if i := s.f.projectAt(strconv.FormatInt(p.id, 10)); i >= 0 {
			t.trains = s.f.projects[i].MergeTrains && s.f.metadata.enterprise
		}
		s.f.mu.Unlock()
		s.withMR(func(w http.ResponseWriter, r *http.Request, _ project, mr *MergeRequest) { next(w, r, t, mr) })(w, r, p)
	})
}

// merge answers the merge as execute_merge does: a sha other than the head
// 409, auto_merge (or merge_when_pipeline_succeeds) onto a train where one
// takes the project, else set to merge when an unfinished pipeline
// passes, else merged at once where it can merge, 422 where the merge
// fails and 405 where it cannot merge now (gitlab-src
// lib/api/merge_requests.rb:934-951, 148-182; lib/api/helpers.rb:643-647;
// app/services/auto_merge_service.rb:72-80).
func (s *MergeRequests) merge(w http.ResponseWriter, r *http.Request, t trainState, mr *MergeRequest) {
	var body struct {
		SHA       string `json:"sha"`
		AutoMerge bool   `json:"auto_merge"`
		Legacy    bool   `json:"merge_when_pipeline_succeeds"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		apiError(w, http.StatusBadRequest, "400 Bad request")
		return
	}
	if body.SHA != "" && body.SHA != mr.HeadSHA {
		apiError(w, http.StatusConflict, "SHA does not match HEAD of source branch: "+mr.HeadSHA)
		return
	}
	pipelineDone := mr.PipelineStatus == "" || mr.PipelineStatus == "SUCCESS"
	switch {
	case (body.AutoMerge || body.Legacy) && t.trains:
		mr.AutoMerge, mr.OnTrain, mr.MergedBy = true, true, s.f.login()
	case (body.AutoMerge || body.Legacy) && !pipelineDone:
		mr.AutoMerge, mr.MergedBy = true, s.f.login()
	case body.AutoMerge || body.Legacy || mr.Mergeable:
		if !mr.Mergeable {
			apiError(w, http.StatusUnprocessableEntity, "Branch cannot be merged")
			return
		}
		mr.State, mr.MergedAt, mr.MergedBy = stateMerged, s.f.now(), s.f.login()
	default:
		apiError(w, http.StatusMethodNotAllowed, "405 Method Not Allowed")
		return
	}
	send(w, s.mergeRecord(t.id, t.path, mr))
}

// cancel answers cancel_auto_merge: 409 with nothing set, else 201 with the
// merge request, any car removed (gitlab-src lib/api/merge_requests.rb:1020-1030,
// app/services/auto_merge_service.rb:56-62).
func (s *MergeRequests) cancel(w http.ResponseWriter, _ *http.Request, t trainState, mr *MergeRequest) {
	if !mr.AutoMerge {
		apiError(w, http.StatusConflict, "Can't cancel the automatic merge")
		return
	}
	mr.AutoMerge, mr.OnTrain = false, false
	sendAt(w, http.StatusCreated, s.mergeRecord(t.id, t.path, mr))
}

// cancelOld answers the deprecated cancel with its status hash, 201 either
// way (gitlab-src lib/api/merge_requests.rb:998-1004).
func (s *MergeRequests) cancelOld(w http.ResponseWriter, _ *http.Request, _ trainState, mr *MergeRequest) {
	if !mr.AutoMerge {
		sendAt(w, http.StatusCreated, map[string]any{keyStatus: "error", keyMessage: "Can't cancel the automatic merge", "http_status": 406})
		return
	}
	mr.AutoMerge, mr.OnTrain = false, false
	sendAt(w, http.StatusCreated, map[string]any{keyStatus: "success"})
}

// car answers the merge train status of the merge request, 404 where no
// car is on the train for it (gitlab-src ee/lib/api/merge_trains.rb:110-118,
// ee/lib/api/entities/merge_trains/car.rb:7-39).
func (s *MergeRequests) car(w http.ResponseWriter, _ *http.Request, t trainState, mr *MergeRequest) {
	if !mr.OnTrain {
		notFound(w, "Merge Train Merge Request")
		return
	}
	send(w, map[string]any{keyID: int64(mr.IID), keyStatus: "idle", keyTargetBranch: mr.TargetBranch, keyProjectID: t.id})
}
