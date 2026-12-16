package conformance

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// pullLiveMutations is the live setup of each pull request write, joined
// into liveMutations.
var pullLiveMutations = map[string]liveMutation{
	"Client.CreatePR": {
		prepare: func(t *testing.T, l *lane, s *subject) {
			titled(s)
			s.source, s.target = laneName("pr"), trunk(t, l)
			mustBranchWithCommit(t, l, s.source)
		},
		made: func(t *testing.T, l *lane, _ subject, got any) {
			n := got.(forgeapi.PullRequest).Ref.Number
			l.later(t, "closing the pull request the case opened", func(ctx context.Context) error { return l.closePR(ctx, n) })
		},
		fixes: func(s subject) map[string]any { return openedPR(s, forgeapi.PRStateOpen) },
	},
	"Client.ClosePR": {
		prepare: func(t *testing.T, l *lane, s *subject) { openLanePR(t, l, s, "pr-close") },
		fixes:   func(s subject) map[string]any { return openedPR(s, forgeapi.PRStateClosed) },
	},
	"Client.ReopenPR": {
		prepare: func(t *testing.T, l *lane, s *subject) {
			openLanePR(t, l, s, "pr-reopen")
			if err := l.closePR(t.Context(), s.pr.Number); err != nil {
				t.Fatalf("Setup: closing the pull request the case reopens: %v", err)
			}
		},
		fixes: func(s subject) map[string]any { return openedPR(s, forgeapi.PRStateOpen) },
	},
	"Client.RerunFailedChecks": {prepare: prepareChecksRerun},
	"Client.EditPR": {
		prepare: func(t *testing.T, l *lane, s *subject) { openLanePR(t, l, s, "pr-edit") },
		fixes:   func(s subject) map[string]any { return openedPR(s, forgeapi.PRStateOpen) },
	},
	"Client.MergePR":         {prepare: prepareMerge},
	"Client.MergeResult":     {prepare: prepareMerge},
	"Client.CancelAutoMerge": {prepare: prepareMerge, answered: dotcomCancelRefusal},
	"Client.SetDraft": {
		prepare: func(t *testing.T, l *lane, s *subject) { openLanePR(t, l, s, "pr-draft") },
	},
	"Client.SubmitReview": {
		prepare: func(t *testing.T, l *lane, s *subject) { openLanePR(t, l, s, "pr-review") },
	},
	"Client.RequestReview": {
		prepare: func(t *testing.T, l *lane, s *subject) {
			if s.reviewer == "" {
				t.Skipf("%s names no account the sandbox can ask for a review", liveVar(s.product, "REVIEWER"))
			}
			openLanePR(t, l, s, "pr-request")
		},
	},
	"Client.UpdateBranch": {prepare: prepareBehind},
}

// openedPR is what the lane fixes on a pull request it opened under the
// run's title, in the state the call leaves it.
func openedPR(s subject, state forgeapi.PRState) map[string]any {
	return map[string]any{"State": state, "Title": s.prefix + prTitle, "SourceBranch": s.source, "TargetBranch": s.target}
}

// openLanePR opens a pull request under the run's title from a branch one
// commit ahead of the default branch, registers its closing and points the
// subject at it.
func openLanePR(t *testing.T, l *lane, s *subject, kind string) {
	t.Helper()
	titled(s)
	s.source, s.target = laneName(kind), trunk(t, l)
	mustBranchWithCommit(t, l, s.source)
	n, err := l.openPR(t.Context(), s.prefix+prTitle, s.source, s.target)
	if err != nil {
		t.Fatalf("Setup: opening the pull request from %s: %v", s.source, err)
	}
	l.later(t, "closing the pull request the setup opened", func(ctx context.Context) error { return l.closePR(ctx, n) })
	s.pr = forgeapi.PRRef{Number: n}
}

// dotcomCancelRefusal takes the refusal the GitLab row states for
// gitlab.com, request_invalid before any request.
func dotcomCancelRefusal(_ *testing.T, l *lane, _ subject, err error) string {
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || l.product != spec.GitLab || !l.onHost("gitlab.com") || fe.Code != forgeapi.CodeRequestInvalid || fe.Status != 0 {
		return ""
	}
	return "the refusal the table states for gitlab.com, before any request"
}

// prepareBehind opens a pull request whose head lacks a commit its target
// holds, so the update has something to bring in: both branches are cut from
// the default branch with a commit each, and the sandbox's trunk is never
// written.
func prepareBehind(t *testing.T, l *lane, s *subject) {
	t.Helper()
	titled(s)
	base := laneName("update-base")
	mustBranchWithCommit(t, l, base)
	s.source, s.target = laneName("pr-update"), base
	mustBranchWithCommit(t, l, s.source)
	n, err := l.openPR(t.Context(), s.prefix+prTitle, s.source, s.target)
	if err != nil {
		t.Fatalf("Setup: opening the pull request from %s: %v", s.source, err)
	}
	l.later(t, "closing the pull request the setup opened", func(ctx context.Context) error { return l.closePR(ctx, n) })
	l.later(t, "waiting for the rebase the case asked for", func(ctx context.Context) error { return l.awaitRebased(ctx, n) })
	s.pr = forgeapi.PRRef{Number: n}
}

// prepareMerge opens a pull request into a branch the setup makes, never the
// sandbox's trunk, and confirms its head, its base and the repository's id.
func prepareMerge(t *testing.T, l *lane, s *subject) {
	t.Helper()
	titled(s)
	base := laneName("merge-base")
	mustBranchWithCommit(t, l, base)
	s.source, s.target = laneName("merge"), base
	s.ref = mustBranchWithCommit(t, l, s.source)
	r, err := l.repository(t.Context())
	if err != nil || r.ID <= 0 {
		t.Fatalf("Setup: reading the sandbox's id = (%+v, %v), want one", r, err)
	}
	s.forgeID = r.ID
	n, err := l.openPR(t.Context(), s.prefix+prTitle, s.source, s.target)
	if err != nil {
		t.Fatalf("Setup: opening the pull request from %s: %v", s.source, err)
	}
	l.later(t, "closing the pull request the setup opened", func(ctx context.Context) error { return l.closePR(ctx, n) })
	s.pr = forgeapi.PRRef{Number: n}
	if err := l.awaitSettled(t.Context(), n); err != nil {
		t.Fatalf("Setup: waiting for pull request %d to settle: %v", n, err)
	}
}

// prepareChecksRerun pushes a commit the sandbox's own CI runs on, opens a
// pull request from it and waits a bounded time for that CI to finish with
// its failing job; the subject pins that head.
func prepareChecksRerun(t *testing.T, l *lane, s *subject) {
	t.Helper()
	bound := runWait(t, s, "no run ever finishes there with a failed job to re-run")
	titled(s)
	s.source, s.target = laneCIName("rerun-pr"), trunk(t, l)
	sha := mustBranchWithCommit(t, l, s.source)
	n, err := l.openPR(t.Context(), s.prefix+prTitle, s.source, s.target)
	if err != nil {
		t.Fatalf("Setup: opening the pull request from %s: %v", s.source, err)
	}
	l.later(t, "closing the pull request the setup opened", func(ctx context.Context) error { return l.closePR(ctx, n) })
	v, err := l.waitForRuns(t.Context(), sha, bound, func(v runVerdict) bool { return v.finished })
	switch {
	case err != nil:
		t.Fatalf("Setup: reading the CI runs on %s: %v", sha, err)
	case v.refused:
		t.Skipf("the instance failed every CI run on %s before any job started (%s), so there is no failed job to re-run", sha, v.summary)
	case !v.finished:
		t.Skipf("the sandbox's own CI on %s had not finished within %s (%s), so there is no failed job to re-run", sha, bound, v.summary)
	case !v.failed:
		t.Fatalf("Setup: the sandbox's own CI on %s finished with %s and no failing run, want its failing job", sha, v.summary)
	}
	s.pr, s.ref = forgeapi.PRRef{Number: n}, sha
}

// gitlabUnsettled are the detailed merge statuses GitLab answers while it
// still prepares or checks a merge request, which clear on their own
// (doc/api/merge_requests.md "Merge status").
var gitlabUnsettled = []string{"preparing", "checking", "unchecked", "approvals_syncing"}

// awaitSettled returns once GitLab's read of merge request n shows a
// status other than gitlabUnsettled, within the lane's bound; the other
// families answer at once.
func (l *lane) awaitSettled(ctx context.Context, n int) error {
	if l.product != spec.GitLab {
		return nil
	}
	deadline := time.Now().Add(l.settle)
	for {
		var mr struct {
			Status string `json:"detailed_merge_status"`
		}
		if _, err := l.call(ctx, http.MethodGet, l.pullPath(n), nil, &mr); err != nil {
			return err
		}
		if !slices.Contains(gitlabUnsettled, mr.Status) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("merge request %d still reads %s %s after it opened", n, mr.Status, l.settle)
		}
		if err := l.wait(ctx); err != nil {
			return err
		}
	}
}

// awaitRebased returns once GitLab's read of merge request n shows no
// rebase in progress, within the lane's bound: GitLab rebases in the
// background, and a branch it is still rewriting refuses its deletion 400.
// Gitea and Forgejo update before they answer; a GitHub branch deletion
// reads its ref back (deleteGitHubRef).
func (l *lane) awaitRebased(ctx context.Context, n int) error {
	if l.product != spec.GitLab {
		return nil
	}
	deadline := time.Now().Add(l.settle)
	for {
		var mr struct {
			Rebasing bool `json:"rebase_in_progress"`
		}
		if _, err := l.call(ctx, http.MethodGet, l.pullPath(n)+"?include_rebase_in_progress=true", nil, &mr); err != nil {
			return err
		}
		if !mr.Rebasing {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("merge request %d still reads a rebase in progress %s after the case", n, l.settle)
		}
		if err := l.wait(ctx); err != nil {
			return err
		}
	}
}

// pullPath is one pull request's own route.
func (l *lane) pullPath(n int) string {
	if l.product == spec.GitLab {
		return l.repoPath("/merge_requests/" + strconv.Itoa(n))
	}
	return l.repoPath("/pulls/" + strconv.Itoa(n))
}

// openPR opens a pull request from head into base.
func (l *lane) openPR(ctx context.Context, title, head, base string) (int, error) {
	route, body := "/pulls", map[string]string{"title": title, "head": head, "base": base}
	if l.product == spec.GitLab {
		route, body = "/merge_requests", map[string]string{"title": title, "source_branch": head, "target_branch": base}
	}
	var got laneNumber
	if _, err := l.call(ctx, http.MethodPost, l.repoPath(route), body, &got); err != nil {
		return 0, err
	}
	return got.of(l.product), nil
}

// closePR closes one pull request where a read shows it still open: Gitea
// and Forgejo answer a merged pull request's close 412.
func (l *lane) closePR(ctx context.Context, n int) error {
	var pull struct {
		State string `json:"state"`
	}
	if _, err := l.call(ctx, http.MethodGet, l.pullPath(n), nil, &pull); err != nil {
		return err
	}
	if pull.State != "open" && pull.State != "opened" {
		return nil
	}
	if l.product == spec.GitLab {
		_, err := l.call(ctx, http.MethodPut, l.pullPath(n), map[string]string{"state_event": "close"}, nil)
		return err
	}
	_, err := l.call(ctx, http.MethodPatch, l.pullPath(n), map[string]string{"state": "closed"}, nil)
	return err
}
