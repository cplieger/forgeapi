package conformance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// liveMutation is what one mutation needs around its call when it runs live
// on a sandbox. prepare makes what the call writes against under the lane's
// marks, points the subject at it and registers each removal; made, where the
// answer leaves something to remove or to read back, does that before the
// removals prepare registered. fixes is every cell of the answer the prepared
// subject and the call's own request fix, with the value each must hold, which
// the live case asserts (liveCellFailures).
type liveMutation struct {
	prepare func(t *testing.T, l *lane, s *subject)
	made    func(t *testing.T, l *lane, s subject, got any)
	fixes   func(s subject) map[string]any
	// answered is why err is the documented answer to what the case met,
	// empty where it is a failure; it skips the case where what it met
	// leaves the call nothing to be held to.
	answered func(t *testing.T, l *lane, s subject, err error) string
}

// liveMutations holds one entry per mutation the contract declares, which
// TestEveryMutationHasItsLiveSetup holds in both directions.
var liveMutations = joinedMutations(workItemLiveMutations, pullLiveMutations)

// joinedMutations is every entry of each set.
func joinedMutations(sets ...map[string]liveMutation) map[string]liveMutation {
	out := map[string]liveMutation{}
	for _, set := range sets {
		maps.Copy(out, set)
	}
	return out
}

// workItemLiveMutations is the live setup of each issue, label, status,
// run, release, tag and repository write.
var workItemLiveMutations = map[string]liveMutation{
	"Client.CreateIssue": {
		prepare: func(_ *testing.T, _ *lane, s *subject) { titled(s) },
		made: func(t *testing.T, l *lane, _ subject, got any) {
			n := got.(forgeapi.Issue).Ref.Number
			l.later(t, "closing the issue the case opened", func(ctx context.Context) error { return l.closeIssue(ctx, n) })
		},
		fixes: func(s subject) map[string]any {
			return map[string]any{
				"State": forgeapi.IssueStateOpen, "Title": s.prefix + issueTitle, "Body": issueBody, "Labels[].Name": s.label,
			}
		},
	},
	"Client.CloseIssue": {
		prepare: func(t *testing.T, l *lane, s *subject) { openLaneIssue(t, l, s, "the case closes") },
		fixes:   func(s subject) map[string]any { return openedIssue(s, forgeapi.IssueStateClosed) },
	},
	"Client.ReopenIssue": {
		prepare: func(t *testing.T, l *lane, s *subject) {
			openLaneIssue(t, l, s, "the case reopens")
			if err := l.closeIssue(t.Context(), s.issue.Number); err != nil {
				t.Fatalf("Setup: closing the issue the case reopens: %v", err)
			}
		},
		made: func(t *testing.T, l *lane, s subject, _ any) {
			if err := l.reopen(t.Context(), l.issuePath(s.issue.Number)); err != nil {
				t.Errorf("reopening the issue the case reopened, now open: %v, want the forge's answer with no error, which ReopenIssue states", err)
			}
		},
		fixes: func(s subject) map[string]any { return openedIssue(s, forgeapi.IssueStateOpen) },
	},
	"Client.EditIssue": {
		prepare: func(t *testing.T, l *lane, s *subject) { openLaneIssue(t, l, s, "the case edits") },
		fixes:   func(s subject) map[string]any { return openedIssue(s, forgeapi.IssueStateOpen) },
	},
	"Client.LockIssue": {
		prepare: func(t *testing.T, l *lane, s *subject) { openLaneIssue(t, l, s, "the case locks") },
	},
	"Client.UnlockIssue": {
		prepare: func(t *testing.T, l *lane, s *subject) {
			openLaneIssue(t, l, s, "the case unlocks")
			if declared, err := l.declaresLock(t.Context()); err != nil {
				t.Fatalf("Setup: reading the instance's API document: %v", err)
			} else if !declared {
				t.Logf("the instance's API document declares no issue lock route, so the case meets the refusal with nothing locked")
				return
			}
			if err := l.lockIssue(t.Context(), s.issue.Number); err != nil {
				t.Fatalf("Setup: locking the issue the case unlocks: %v", err)
			}
		},
	},
	"Client.AddComment": {
		prepare: func(t *testing.T, l *lane, s *subject) { openLaneIssue(t, l, s, "the case comments on") },
		fixes:   func(subject) map[string]any { return map[string]any{"Body": commentBody} },
	},
	"Client.AddLabels": {
		prepare: func(t *testing.T, l *lane, s *subject) { openLaneIssue(t, l, s, "the case labels") },
		made:    func(t *testing.T, l *lane, s subject, _ any) { checkCarries(t, l, s, true) },
	},
	"Client.RemoveLabels": {
		prepare: func(t *testing.T, l *lane, s *subject) {
			openLaneIssue(t, l, s, "the case unlabels")
			if err := l.labelIssue(t.Context(), s.issue.Number, s.label); err != nil {
				t.Fatalf("Setup: labelling the issue the case unlabels: %v", err)
			}
		},
		made: func(t *testing.T, l *lane, s subject, _ any) { checkCarries(t, l, s, false) },
	},
	"Client.CreateLabel": {
		prepare: func(t *testing.T, l *lane, s *subject) { laneLabelNamed(t, l, s, "label", false) },
		fixes: func(s subject) map[string]any {
			return map[string]any{"Name": s.label, "Color": labelColor, "Description": labelDesc}
		},
	},
	"Client.EditLabel": {
		prepare: func(t *testing.T, l *lane, s *subject) { laneLabelNamed(t, l, s, "edit-label", true) },
		fixes: func(s subject) map[string]any {
			return map[string]any{"Name": s.label, "Color": labelColor, "Description": labelDesc}
		},
	},
	"Client.DeleteLabel": {
		prepare: func(t *testing.T, l *lane, s *subject) { laneLabelNamed(t, l, s, "del-label", true) },
	},
	"Client.SetCommitStatus": {
		prepare: func(t *testing.T, l *lane, s *subject) {
			s.ref = mustBranchWithCommit(t, l, laneName("status"))
		},
		fixes: func(subject) map[string]any {
			return map[string]any{
				"Name": statusContext, "Description": statusDesc, "TargetURL": statusTarget, "State": forgeapi.CheckPassing,
			}
		},
	},
	"Client.RerunFailedRun": {prepare: prepareRerun},
	"Client.CancelRun":      {prepare: prepareCancel, answered: finishedFirst},
	"Client.CreateRelease": {
		prepare: func(t *testing.T, l *lane, s *subject) {
			titled(s)
			s.tag, s.ref = laneName("release"), trunk(t, l)
			// The tag is known before the call, so its removal is registered
			// before it: a creation that failed half way leaves nothing
			// behind either.
			tag := s.tag
			l.later(t, "removing the release the case created and its tag", func(ctx context.Context) error { return l.removeRelease(ctx, tag) })
		},
		fixes: func(s subject) map[string]any {
			return map[string]any{"TagName": s.tag, "Name": s.prefix + releaseName, "Body": releaseBody, "Draft": false}
		},
	},
	"Client.EditRelease": {
		prepare: func(t *testing.T, l *lane, s *subject) { laneReleaseNamed(t, l, s, "edit-release") },
		fixes: func(s subject) map[string]any {
			return map[string]any{"TagName": s.tag, "Name": s.prefix + releaseName, "Body": releaseBody}
		},
	},
	"Client.DeleteRelease": {
		prepare: func(t *testing.T, l *lane, s *subject) { laneReleaseNamed(t, l, s, "del-release") },
	},
	"Client.AddReleaseAsset": {
		prepare: func(t *testing.T, l *lane, s *subject) { laneReleaseNamed(t, l, s, "asset") },
		fixes:   func(subject) map[string]any { return map[string]any{"Name": assetName} },
	},
	"Client.DeleteReleaseAsset": {
		prepare: func(t *testing.T, l *lane, s *subject) {
			r := laneReleaseNamed(t, l, s, "del-asset")
			if err := l.addAsset(t.Context(), r, assetName); err != nil {
				t.Fatalf("Setup: adding the asset the case deletes: %v", err)
			}
		},
	},
	"Client.CreateTag": {
		prepare: func(t *testing.T, l *lane, s *subject) {
			s.tag, s.ref = laneName("tag"), trunk(t, l)
			tag := s.tag
			l.later(t, "deleting the tag the case created", func(ctx context.Context) error { return l.deleteTag(ctx, tag) })
		},
		fixes: func(s subject) map[string]any { return map[string]any{"Name": s.tag, "Message": tagMessage} },
	},
	"Client.DeleteTag": {
		prepare: func(t *testing.T, l *lane, s *subject) {
			s.tag = laneName("del-tag")
			tag := s.tag
			l.later(t, "deleting the tag the setup created", func(ctx context.Context) error { return l.deleteTag(ctx, tag) })
			if err := l.createTag(t.Context(), tag); err != nil {
				t.Fatalf("Setup: creating the tag the case deletes: %v", err)
			}
		},
	},
	"Client.EditRepo": {
		prepare: func(t *testing.T, l *lane, s *subject) {
			r, err := l.repository(t.Context())
			if err != nil {
				t.Fatalf("Setup: reading the sandbox's description: %v", err)
			}
			l.later(t, "restoring the sandbox's description", func(ctx context.Context) error { return l.describe(ctx, r.Description) })
			s.edit = forgeapi.RepoEdit{Description: new(laneTitlePrefix() + repoDesc)}
		},
		fixes: func(s subject) map[string]any { return map[string]any{"Description": *s.edit.Description} },
	},
	"Client.ArchiveRepo": {
		prepare: func(t *testing.T, l *lane, _ *subject) { unarchiveLater(t, l) },
		fixes:   func(subject) map[string]any { return map[string]any{"Archived": true} },
	},
	"Client.UnarchiveRepo": {
		prepare: func(t *testing.T, l *lane, _ *subject) {
			unarchiveLater(t, l)
			if err := l.archive(t.Context(), true); err != nil {
				t.Fatalf("Setup: archiving the sandbox the case unarchives: %v", err)
			}
		},
		fixes: func(subject) map[string]any { return map[string]any{"Archived": false} },
	},
}

// openedIssue is what the lane fixes on an issue it opened under the run's
// title, in the state the call leaves it.
func openedIssue(s subject, state forgeapi.IssueState) map[string]any {
	return map[string]any{"State": state, "Title": s.prefix + issueTitle, "Body": issueBody}
}

// titled points a creation's text at this run: every title starts with the
// run's prefix, and the label applied is the lane's.
func titled(s *subject) {
	s.prefix = laneTitlePrefix()
	s.label = laneLabel(s.product)
}

// laneLabel is the label the lane applies to an issue: one the sandbox holds,
// named by the product's LABEL variable, where it differs from the canonical
// one.
func laneLabel(p spec.Product) string {
	return env(p, "LABEL", labelName)
}

// openLaneIssue opens an issue under the run's title, registers its closing
// and points the subject at it.
func openLaneIssue(t *testing.T, l *lane, s *subject, what string) {
	t.Helper()
	titled(s)
	n, err := l.openIssue(t.Context(), s.prefix+issueTitle)
	if err != nil {
		t.Fatalf("Setup: opening the issue %s: %v", what, err)
	}
	l.later(t, "closing the issue the setup opened", func(ctx context.Context) error { return l.closeIssue(ctx, n) })
	s.issue = forgeapi.IssueRef{Number: n}
}

// laneLabelNamed points the subject at a repository label the run owns,
// registers its removal and, where made is set, makes it first.
func laneLabelNamed(t *testing.T, l *lane, s *subject, kind string, made bool) {
	t.Helper()
	s.label = laneName(kind)
	name := s.label
	l.later(t, "deleting the label "+name, func(ctx context.Context) error { return l.removeLabel(ctx, name) })
	if made {
		if err := l.createLabel(t.Context(), name); err != nil {
			t.Fatalf("Setup: creating the label %s: %v", name, err)
		}
	}
}

// laneReleaseNamed makes a release the run owns under the run's title, with
// its tag, registers their removal and points the subject at it.
func laneReleaseNamed(t *testing.T, l *lane, s *subject, kind string) laneRelease {
	t.Helper()
	titled(s)
	s.tag = laneName(kind)
	tag := s.tag
	l.later(t, "removing the release the setup created and its tag", func(ctx context.Context) error { return l.removeRelease(ctx, tag) })
	r, err := l.createRelease(t.Context(), tag, s.prefix+releaseName)
	if err != nil {
		t.Fatalf("Setup: creating the release %s: %v", tag, err)
	}
	return r
}

// unarchiveLater registers the sandbox's unarchiving, which a case archiving
// it needs before any later case writes there.
func unarchiveLater(t *testing.T, l *lane) {
	t.Helper()
	l.later(t, "unarchiving the sandbox", func(ctx context.Context) error { return l.archive(ctx, false) })
}

// trunk is the sandbox's default branch, a setup's failure where it cannot be
// read.
func trunk(t *testing.T, l *lane) string {
	t.Helper()
	b, err := l.defaultBranch(t.Context())
	if err != nil {
		t.Fatalf("Setup: reading the sandbox's default branch: %v", err)
	}
	return b
}

// checkCarries reads the subject's issue back and holds it to carrying the
// lane's label or not, which is the whole effect of a label change answering
// nothing.
func checkCarries(t *testing.T, l *lane, s subject, want bool) {
	t.Helper()
	if err := carriesLabel(t.Context(), l, s, want); err != nil {
		t.Error(err)
	}
}

// carriesLabel is checkCarries' verdict: nil where the issue read back carries
// the lane's label exactly when want says it should.
func carriesLabel(ctx context.Context, l *lane, s subject, want bool) error {
	names, err := l.issueLabels(ctx, s.issue.Number)
	if err != nil {
		return fmt.Errorf("reading back the issue the case changed: %w", err)
	}
	if got := slices.Contains(names, s.label); got != want {
		return fmt.Errorf("issue %d carries %q = %v after the case, want %v: its labels are %v", s.issue.Number, s.label, got, want, names)
	}
	return nil
}

// mustBranchWithCommit makes a branch one commit ahead of the default branch,
// registers its removal, and answers the commit.
func mustBranchWithCommit(t *testing.T, l *lane, name string) string {
	t.Helper()
	sha, err := l.createBranchWithCommit(t.Context(), name)
	if err != nil {
		t.Fatalf("Setup: creating the branch %s with a commit: %v", name, err)
	}
	l.later(t, "deleting the branch "+name, func(ctx context.Context) error { return l.deleteBranch(ctx, name) })
	return sha
}

// runWait is how long a case waits for the sandbox's own CI: the product's
// RUN_WAIT variable, whose zero says the instance runs no CI at all, which is
// the lane's own throwaway instances, so the case skips with that reason.
func runWait(t *testing.T, s *subject, what string) time.Duration {
	t.Helper()
	name := liveVar(s.product, "RUN_WAIT")
	raw := os.Getenv(name)
	if raw == "" {
		raw = laneRunWaitDefault
	}
	bound, err := time.ParseDuration(raw)
	if err != nil || bound < 0 {
		t.Fatalf("Setup: %s = %q, want a duration such as %s, or 0 for an instance that runs no CI", name, raw, laneRunWaitDefault)
	}
	if bound == 0 {
		t.Skipf("%s is 0, so this instance runs no CI and %s", name, what)
	}
	return bound
}

// prepareRerun pushes a commit the sandbox's own CI runs on and waits a
// bounded time for that CI to finish with its failing job, which is what a
// re-run of the failed jobs acts on; the failed run is the subject's run.
func prepareRerun(t *testing.T, l *lane, s *subject) {
	t.Helper()
	bound := runWait(t, s, "no run ever finishes there with a failed job to re-run")
	sha := mustBranchWithCommit(t, l, laneCIName("rerun"))
	v, err := l.waitForRuns(t.Context(), sha, bound, func(v runVerdict) bool { return v.finished })
	switch {
	case err != nil:
		t.Fatalf("Setup: reading the CI runs on %s: %v", sha, err)
	case v.refused:
		t.Skipf("the instance failed every CI run on %s before any job started (%s), so there is no failed job to re-run: gitlab.com answers this way, with the failure reason that the user is not verified, for an account whose identity it has not verified", sha, v.summary)
	case !v.finished:
		t.Skipf("the sandbox's own CI on %s had not finished within %s (%s), so there is no failed job to re-run: an instance whose runners take none of its jobs answers this way", sha, bound, v.summary)
	case !v.failed:
		t.Fatalf("Setup: the sandbox's own CI on %s finished with %s and no failing run, want its failing job: the sandbox's CI configuration yields one passing and one failing job on a push to a forgeapi-ci-* branch", sha, v.summary)
	}
	t.Logf("the sandbox's own CI on %s finished with %s", sha, v.summary)
	s.run = forgeapi.RunRef{ID: v.failedRun}
}

// prepareCancel pushes a commit the sandbox's own CI runs on and points the
// subject at its first run as soon as one is listed. GitHub and Gitea refuse
// the cancel of a finished run, so there a run that finished before the lane
// saw it unfinished skips the case; GitLab and Forgejo answer the cancel
// whatever the run's state.
func prepareCancel(t *testing.T, l *lane, s *subject) {
	t.Helper()
	bound := runWait(t, s, "no run ever starts there to cancel")
	sha := mustBranchWithCommit(t, l, laneCIName("cancel"))
	v, err := l.waitForRuns(t.Context(), sha, bound, func(v runVerdict) bool { return v.first != 0 })
	switch {
	case err != nil:
		t.Fatalf("Setup: reading the CI runs on %s: %v", sha, err)
	case v.first == 0:
		t.Skipf("the sandbox's own CI listed no run on %s within %s, so there is none to cancel", sha, bound)
	case v.firstDone && (s.product == spec.GitHub || s.product == spec.Gitea):
		t.Skipf("the sandbox's own CI on %s finished (%s) before the lane saw it unfinished, and %s refuses the cancel of a finished run", sha, v.summary, s.product)
	}
	s.run = forgeapi.RunRef{ID: v.first}
}

// finishedFirst skips a case whose cancel answered 409 because its run
// finished on its own first, which GitHub and Gitea answer so as documented:
// the sandbox's CI finishes within seconds, so the cancel can lose that race.
// The run's record can read unfinished for a moment after that 409, so it is
// read until completed, within the lane's bound.
func finishedFirst(t *testing.T, l *lane, s subject, err error) string {
	t.Helper()
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Kind != forgeapi.KindConflict || fe.Status != http.StatusConflict {
		return ""
	}
	deadline := time.Now().Add(l.settle)
	for {
		var run laneCIRun
		if _, readErr := l.call(t.Context(), http.MethodGet, l.repoPath("/actions/runs/"+strconv.FormatInt(s.run.ID, 10)), nil, &run); readErr != nil {
			t.Fatalf("reading run %d after its cancel answered %v: %v", s.run.ID, err, readErr)
		}
		switch {
		case run.Status == "completed" && run.Conclusion != "cancelled":
			t.Skipf("run %d finished %s before the cancel reached it, which %s answers 409 as documented", s.run.ID, run.Conclusion, l.product)
		case run.Status == "completed" || time.Now().After(deadline):
			return ""
		}
		if waitErr := l.wait(t.Context()); waitErr != nil {
			t.Fatalf("waiting to read run %d again: %v", s.run.ID, waitErr)
		}
	}
}

// lockIssue locks one issue with the lane's credential: GitHub's and the Gitea
// family's lock routes, which Forgejo's takes only with a reason, and
// GitLab's update.
func (l *lane) lockIssue(ctx context.Context, n int) error {
	switch l.product {
	case spec.GitLab:
		_, err := l.call(ctx, http.MethodPut, l.issuePath(n), map[string]bool{"discussion_locked": true}, nil)
		return err
	case spec.Forgejo:
		_, err := l.call(ctx, http.MethodPut, l.issuePath(n)+"/lock", map[string]string{"reason": "resolved"}, nil)
		return err
	case spec.GitHub, spec.Gitea:
	}
	_, err := l.call(ctx, http.MethodPut, l.issuePath(n)+"/lock", map[string]string{"lock_reason": "resolved"}, nil)
	return err
}

// laneDocumentBytes bounds the Gitea family's API document, which measures
// near a megabyte on both products.
const laneDocumentBytes = 4 << 20

// declaresLock reports whether the issue lock route is the instance's: on the
// Gitea family, whether its API document declares the route, which Forgejo
// does from 17 alone, and on GitHub and GitLab always.
func (l *lane) declaresLock(ctx context.Context) (bool, error) {
	if l.product != spec.Gitea && l.product != spec.Forgejo {
		return true, nil
	}
	address := strings.TrimSuffix(l.api, "/api/v1") + "/swagger.v1.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	if err != nil {
		return false, err
	}
	resp, err := l.client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("GET %s = status %d", address, resp.StatusCode)
	}
	var doc struct {
		Paths map[string]json.RawMessage `json:"paths"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, laneDocumentBytes)).Decode(&doc); err != nil {
		return false, fmt.Errorf("GET %s: decoding the document: %w", address, err)
	}
	_, ok := doc.Paths["/repos/{owner}/{repo}/issues/{index}/lock"]
	return ok, nil
}

// TestEveryMutationHasItsLiveSetup holds the live setups to the contract in
// both directions: a mutation with no setup would run live against a subject
// nothing made, writing to the canonical numbers and names of whatever the
// sandbox holds, and a setup with no mutation is one nothing runs.
func TestEveryMutationHasItsLiveSetup(t *testing.T) {
	declared := map[string]bool{}
	for _, op := range operations {
		if !op.mutation {
			continue
		}
		declared[op.method] = true
		if _, ok := liveMutations[op.method]; !ok {
			t.Errorf("%s is a mutation with no live setup, want one that makes what it writes against in the sandbox", op.method)
		}
	}
	for method := range liveMutations {
		if !declared[method] {
			t.Errorf("liveMutations carries %q, which the contract declares no mutation for", method)
		}
	}
}

// A fixed cell is found by its path, so a path no case declares would hold
// nothing while reading as held: every cell a mutation's setup fixes is one
// its own case declares.
func TestEveryCellTheLaneFixesIsOneItsCaseDeclares(t *testing.T) {
	s := canonicalSubject(spec.Gitea)
	for method, live := range liveMutations {
		if live.fixes == nil {
			continue
		}
		op, ok := operationFor(method)
		if !ok || op.expect == nil {
			t.Errorf("%s fixes cells, and the contract declares no answer for it", method)
			continue
		}
		declared := map[string]bool{}
		for _, c := range op.expect(s.product, op.zero) {
			declared[c.path] = true
		}
		for path := range live.fixes(s) {
			if !declared[path] {
				t.Errorf("%s fixes %q, a cell its case declares none of, want one of %v", method, path, slices.Sorted(maps.Keys(declared)))
			}
		}
	}
}
