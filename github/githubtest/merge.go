package githubtest

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
)

const (
	docEnableAutoMerge  = "EnableAutoMerge"
	docMerged           = "MERGED"
	keyPullRequest      = "pullRequest"
	keyHeadRefOID       = "headRefOid"
	keyDetails          = "details"
	keyMerged           = "merged"
	resultPending       = "pending"
	resultEnqueued      = "enqueued"
	resultFailed        = "failed"
	keyOID              = "oid"
	keyEnabledAt        = "enabledAt"
	keyAutoMergeRequest = "autoMergeRequest"
	keyMergeMethod      = "merge_method"
	typeNotFound        = "NOT_FOUND"
	keyMergeAllowed     = "mergeCommitAllowed"
	keySquashAllowed    = "squashMergeAllowed"
	keyRebaseAllowed    = "rebaseMergeAllowed"
	keyArmMethod        = "mergeMethod"
	keyQueueEntry       = "mergeQueueEntry"
)

// mergeableNow is the mergeStateStatus members GitHub describes as
// mergeable (https://docs.github.com/en/graphql/reference/enums#mergestatestatus).
var mergeableNow = []string{"CLEAN", "HAS_HOOKS", "UNSTABLE"}

// armOf is pr's auto-merge request as the target read selects it, null
// where none is armed.
func (s *Pulls) armOf(pr *PullRequest) any {
	if !pr.AutoMerge {
		return nil
	}
	return map[string]any{keyEnabledAt: stamp(pr.UpdatedAt)}
}

// stackOf is pr's stack entry, null outside a stack.
func (s *Pulls) stackOf(pr *PullRequest) any {
	if pr.StackPosition == 0 {
		return nil
	}
	return map[string]any{keyPosition: pr.StackPosition}
}

// target answers the MergeTarget document: the repository's id and allowed
// methods, and the pull request's node id, state, head, base, merge state,
// queue and stack entry, null where the repository holds no such number.
func (s *Pulls) target(w http.ResponseWriter, v *docVariables) {
	repo := v.Owner + "/" + v.Name
	r, ok := s.f.docRepo(repo)
	if !ok {
		s.f.sendDocumentError(w, 1, keyRepository, "Could not resolve to a Repository with the name '"+repo+"'.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data := map[string]any{
		keyDatabaseID: r.ID, keyNameWithOwner: repo,
		keyMergeAllowed: r.MergeCommit, keySquashAllowed: r.SquashMerge, keyRebaseAllowed: r.RebaseMerge,
		keyPullRequest: nil,
	}
	if i := slices.IndexFunc(s.held[repo], func(pr PullRequest) bool { return pr.Number == v.Number }); i >= 0 {
		pr := &s.held[repo][i]
		node := map[string]any{
			keyID: nodeID(repo, pr), keyState: pr.State, keyHeadRefOID: pr.HeadSHA, keyBaseRefName: pr.BaseRef,
			"mergeStateStatus": pr.MergeState, keyQueueEnabled: pr.MergeQueue, keyAutoMergeRequest: s.armOf(pr),
		}
		if v.stack {
			node["stackEntry"] = s.stackOf(pr)
		}
		data[keyPullRequest] = node
	}
	s.f.sendDocument(w, 1, map[string]any{keyRepository: data})
}

// arm answers the EnableAutoMerge document: the pull request armed, or the
// error GitHub answers one that can merge now or another head
// (https://docs.github.com/en/graphql/reference/mutations#enablepullrequestautomerge).
func (s *Pulls) arm(w http.ResponseWriter, v *docVariables) {
	const field = "enablePullRequestAutoMerge"
	s.mu.Lock()
	defer s.mu.Unlock()
	pr := s.byNode(v.ID)
	refuse := func(message string) {
		send(w, map[string]any{keyDocData: map[string]any{field: nil}, keyErrors: []any{map[string]any{keyType: "UNPROCESSABLE", keyPath: []string{field}, keyMessage: message}}})
	}
	switch {
	case pr == nil:
		refuse("Could not resolve to a node with the global id of '" + v.ID + "'")
	case slices.Contains(mergeableNow, pr.MergeState):
		refuse("Pull request is in " + pr.MergeState + " status")
	case v.Head != "" && v.Head != pr.HeadSHA:
		refuse("Expected head oid does not match")
	default:
		pr.AutoMerge, pr.UpdatedAt = true, s.f.now()
		send(w, map[string]any{keyDocData: map[string]any{field: map[string]any{keyPullRequest: map[string]any{keyAutoMergeRequest: map[string]any{keyEnabledAt: stamp(pr.UpdatedAt)}}}}})
	}
}

// byNode is the pull request of node id, nil for none, s.mu held.
func (s *Pulls) byNode(id string) *PullRequest {
	for repo := range s.held {
		for i := range s.held[repo] {
			if nodeID(repo, &s.held[repo][i]) == id {
				return &s.held[repo][i]
			}
		}
	}
	return nil
}

// mergeBody is a merge route's request body.
type mergeBody struct {
	SHA         string `json:"sha"`
	MergeMethod string `json:"merge_method"`
	MergeAction string `json:"merge_action"`
}

// mergeAsync answers github.com's merge: 200 on one already merged, 400 on
// a closed one, else 202 with the pending request's handle, its result
// enqueued and the pull request on its queue where a merge queue takes it,
// merged where its head is the pinned one and none does, and failed for
// merge_action merge_queue on a branch with no queue, an answer GitHub's
// description does not give
// (https://docs.github.com/en/rest/pulls/pulls?apiVersion=2026-03-10#merge-a-pull-request-asynchronously).
func (s *Pulls) mergeAsync(w http.ResponseWriter, r *http.Request, pr *PullRequest) {
	var body mergeBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		raw(w, http.StatusUnprocessableEntity, `{"message":"Problems parsing JSON"}`)
		return
	}
	switch pr.State {
	case docMerged:
		send(w, map[string]any{keyStatus: keyMerged, keyDetails: map[string]any{keyMessage: "Pull request is already merged.", keySHA: pr.HeadSHA}})
		return
	case docClosed:
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{keyStatus: resultFailed, keyDetails: map[string]any{keyMessage: "Pull request is closed."}})
		return
	}
	pr.MergeRequest, pr.MergeResult = "00000000-0000-4000-8000-"+strconv.FormatInt(int64(100000000000+pr.Number), 10), resultFailed
	action := cmp.Or(body.MergeAction, "default")
	switch {
	case pr.MergeQueue && body.SHA == pr.HeadSHA:
		pr.MergeResult = resultEnqueued
		s.join(r.PathValue("owner")+"/"+r.PathValue("repo"), pr, false)
	case action == "merge_queue":
	case body.SHA == pr.HeadSHA:
		pr.State, pr.MergedAt, pr.MergedBy, pr.MergeResult = docMerged, s.f.now(), s.f.login(), keyMerged
	}
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{keyStatus: resultPending, keyDetails: map[string]any{
		keyMessage: "Merge request enqueued.", "uuid": pr.MergeRequest,
		keyMergeMethod: body.MergeMethod, "merge_action": action, "expected_head_sha": body.SHA, "bypass_rules": false,
	}})
}

// mergeSync answers GHES's synchronous merge: 200 merged, 405 on a pull
// request not mergeable now, 409 on another head
// (https://docs.github.com/en/enterprise-server@3.19/rest/pulls/pulls#merge-a-pull-request).
func (s *Pulls) mergeSync(w http.ResponseWriter, r *http.Request, pr *PullRequest) {
	var body mergeBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		raw(w, http.StatusUnprocessableEntity, `{"message":"Problems parsing JSON"}`)
		return
	}
	switch {
	case body.SHA != pr.HeadSHA:
		raw(w, http.StatusConflict, `{"message":"Head branch was modified. Review and try the merge again."}`)
	case pr.State != docOpen || !slices.Contains(mergeableNow, pr.MergeState):
		raw(w, http.StatusMethodNotAllowed, `{"message":"Pull Request is not mergeable"}`)
	default:
		pr.State, pr.MergedAt, pr.MergedBy = docMerged, s.f.now(), s.f.login()
		send(w, map[string]any{keySHA: pr.HeadSHA, keyMerged: true, keyMessage: "Pull Request successfully merged"})
	}
}

// mergeResult answers the result route for the pull request's background
// merge, 404 for any other handle, as for an expired one
// (https://docs.github.com/en/rest/pulls/pulls?apiVersion=2026-03-10#get-the-result-of-an-asynchronous-merge).
func (s *Pulls) mergeResult(w http.ResponseWriter, r *http.Request, pr *PullRequest) {
	if pr.MergeRequest == "" || r.PathValue("uuid") != pr.MergeRequest {
		raw(w, http.StatusNotFound, notFoundBody)
		return
	}
	details := map[string]any{keyMessage: "Merge request is in progress.", "uuid": pr.MergeRequest, keyMergeMethod: "merge", "merge_action": "default", "expected_head_sha": pr.HeadSHA, "bypass_rules": false}
	switch pr.MergeResult {
	case keyMerged:
		details = map[string]any{keyMessage: "Pull request was merged.", keySHA: pr.HeadSHA}
	case resultEnqueued:
		details = map[string]any{keyMessage: "Pull request is in the merge queue."}
	case resultFailed:
		details = map[string]any{keyMessage: "Merge conflict: the pull request could not be merged."}
	}
	send(w, map[string]any{keyStatus: pr.MergeResult, keyDetails: details})
}

// state answers the MergeState document: the pull request's state, merge
// commit, merging account and armed auto-merge, null where the repository
// holds no such number.
func (s *Pulls) state(w http.ResponseWriter, v *docVariables) {
	repo := v.Owner + "/" + v.Name
	r, ok := s.f.docRepo(repo)
	if !ok {
		s.f.sendDocumentError(w, 1, keyRepository, "Could not resolve to a Repository with the name '"+repo+"'.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data := map[string]any{keyDatabaseID: r.ID, keyNameWithOwner: repo, keyPullRequest: nil}
	if i := slices.IndexFunc(s.held[repo], func(pr PullRequest) bool { return pr.Number == v.Number }); i >= 0 {
		pr := &s.held[repo][i]
		var commit, by, auto any
		if pr.State == docMerged {
			commit = map[string]any{keyOID: pr.HeadSHA}
			by = map[string]any{typename: typeUser, keyLogin: pr.MergedBy}
		}
		if pr.AutoMerge {
			auto = map[string]any{
				keyEnabledAt: stamp(pr.UpdatedAt), "enabledBy": map[string]any{keyLogin: s.f.login()}, keyArmMethod: "MERGE",
				"commitHeadline": nil, "commitBody": nil, "authorEmail": nil,
			}
		}
		data[keyPullRequest] = map[string]any{
			keyState: pr.State, keyURL: s.f.web + "/" + repo + "/pull/" + strconv.Itoa(pr.Number),
			"mergeCommit": commit, "mergedBy": by, keyAutoMergeRequest: auto,
		}
	}
	s.f.sendDocument(w, 1, map[string]any{keyRepository: data})
}

// disarm answers the DisableAutoMerge document, the pull request's
// auto-merge cancelled
// (https://docs.github.com/en/graphql/reference/mutations#disablepullrequestautomerge).
func (s *Pulls) disarm(w http.ResponseWriter, v *docVariables) {
	const field = "disablePullRequestAutoMerge"
	s.mu.Lock()
	defer s.mu.Unlock()
	pr := s.byNode(v.ID)
	if pr == nil {
		send(w, map[string]any{keyDocData: map[string]any{field: nil}, keyErrors: []any{map[string]any{keyType: typeNotFound, keyPath: []string{field}, keyMessage: "Could not resolve to a node with the global id of '" + v.ID + "'"}}})
		return
	}
	pr.AutoMerge, pr.ArmStack, pr.UpdatedAt = false, false, s.f.now()
	send(w, map[string]any{keyDocData: map[string]any{field: map[string]any{keyPullRequest: map[string]any{keyAutoMergeRequest: nil}}}})
}
