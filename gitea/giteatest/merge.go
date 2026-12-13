package giteatest

import (
	"encoding/json"
	"net/http"
	"strconv"
)

// nullString is s, or null for the empty string.
func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// mergedBy is the account that merged pr, null before a merge.
func (s *Pulls) mergedBy(pr *PullRequest) any {
	if !pr.Merged || pr.MergedBy == "" {
		return nil
	}
	return s.f.person(pr.MergedBy)
}

// waitingReason is the merge's 405 message where only the required status
// checks stand in the way: Gitea writes the wrapped reason, Forgejo its
// ErrNotAllowedToMerge (gitea-src services/pull/merge.go:598,
// modules/util/error.go:35-37; forgejo-src models/error.go:337).
func (s *Pulls) waitingReason() string {
	if s.f.forgejo() {
		return "not allowed to merge [reason: Not all required status checks successful]"
	}
	return "Not all required status checks successful"
}

// merge answers the merge form as MergePullRequest does: a closed one 404,
// one merged 405, a schedule asked 201 where the checks are pending, 409
// where one is already set, else a pending check 405 with the waiting
// reason, a head other than head_commit_id 409, and a merge 200 (gitea-src
// routers/api/v1/repo/pull.go:957-1081, models/pull/automerge.go:54-60).
func (s *Pulls) merge(w http.ResponseWriter, r *http.Request, _ string, pr *PullRequest) {
	var form struct {
		Do       string `json:"Do"`
		Head     string `json:"head_commit_id"`
		Manual   string `json:"merge_commit_id"`
		Schedule bool   `json:"merge_when_checks_succeed"`
	}
	if err := json.NewDecoder(r.Body).Decode(&form); err != nil || form.Do == "" {
		apiError(w, http.StatusUnprocessableEntity, "[Do]: Required")
		return
	}
	switch {
	case pr.State != "open" && !pr.Merged:
		notFound(w)
	case pr.Merged:
		apiError(w, http.StatusMethodNotAllowed, "The PR is already merged")
	case form.Schedule && pr.Scheduled:
		apiError(w, http.StatusConflict, "pull request is already scheduled to auto merge when checks succeed [pull_id: "+strconv.Itoa(pr.Number+1000)+"]")
	case form.Schedule && pr.ChecksPending:
		pr.Scheduled = true
		w.WriteHeader(http.StatusCreated)
	case pr.ChecksPending:
		apiError(w, http.StatusMethodNotAllowed, s.waitingReason())
	case form.Head != "" && form.Head != pr.HeadSHA:
		apiError(w, http.StatusConflict, "head out of date")
	default:
		pr.Merged, pr.State, pr.MergedAt, pr.MergedBy = true, "closed", s.f.now(), s.f.login()
		pr.MergeCommit = form.Manual
		if pr.MergeCommit == "" {
			pr.MergeCommit = pr.HeadSHA
		}
		w.WriteHeader(http.StatusOK)
	}
}

// cancel answers DELETE .../merge: 404 with nothing scheduled, else an
// empty 204 (gitea-src routers/api/v1/repo/pull.go:1298-1365).
func (s *Pulls) cancel(w http.ResponseWriter, _ *http.Request, _ string, pr *PullRequest) {
	if !pr.Scheduled {
		notFound(w)
		return
	}
	pr.Scheduled = false
	w.WriteHeader(http.StatusNoContent)
}
