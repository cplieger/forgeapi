package githubtest

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
)

const (
	docEnableAutoMerge = "EnableAutoMerge"
	docMerged          = "MERGED"
	keyPullRequest     = "pullRequest"
	keyHeadRefOID      = "headRefOid"
	keyDetails         = "details"
	keyMerged          = "merged"
)

// mergeableNow is the mergeStateStatus members GitHub describes as
// mergeable (https://docs.github.com/en/graphql/reference/enums#mergestatestatus).
var mergeableNow = []string{"CLEAN", "HAS_HOOKS", "UNSTABLE"}

// stackOf is pr's stack entry, null outside a stack.
func (s *Pulls) stackOf(pr *PullRequest) any {
	if pr.StackPosition == 0 {
		return nil
	}
	return map[string]any{"position": pr.StackPosition}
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
		"mergeCommitAllowed": r.MergeCommit, "squashMergeAllowed": r.SquashMerge, "rebaseMergeAllowed": r.RebaseMerge,
		keyPullRequest: nil,
	}
	if i := slices.IndexFunc(s.held[repo], func(pr PullRequest) bool { return pr.Number == v.Number }); i >= 0 {
		pr := &s.held[repo][i]
		node := map[string]any{
			keyID: nodeID(repo, pr), keyState: pr.State, keyHeadRefOID: pr.HeadSHA, "baseRefName": pr.BaseRef,
			"mergeStateStatus": pr.MergeState, "isMergeQueueEnabled": pr.MergeQueue,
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
		send(w, map[string]any{keyDocData: map[string]any{field: map[string]any{keyPullRequest: map[string]any{"autoMergeRequest": map[string]any{"enabledAt": stamp(pr.UpdatedAt)}}}}})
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
}

// mergeAsync answers github.com's merge: 200 on one already merged, 400 on
// a closed one, else 202 with the pending request's handle, merging it at
// once where its head is the pinned one and no merge queue takes it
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
		_ = json.NewEncoder(w).Encode(map[string]any{keyStatus: "failed", keyDetails: map[string]any{keyMessage: "Pull request is closed."}})
		return
	}
	if !pr.MergeQueue && body.SHA == pr.HeadSHA {
		pr.State, pr.MergedAt = docMerged, s.f.now()
	}
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{keyStatus: "pending", keyDetails: map[string]any{
		keyMessage: "Merge request enqueued.", "uuid": "00000000-0000-4000-8000-" + strconv.FormatInt(int64(100000000000+pr.Number), 10),
		"merge_method": body.MergeMethod, "merge_action": "default", "expected_head_sha": body.SHA, "bypass_rules": false,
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
		pr.State, pr.MergedAt = docMerged, s.f.now()
		send(w, map[string]any{keySHA: pr.HeadSHA, keyMerged: true, keyMessage: "Pull Request successfully merged"})
	}
}
