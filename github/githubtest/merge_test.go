package githubtest_test

import (
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

const mergeHead = "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d"

func mergeRequest() forgeapi.MergeRequest {
	return forgeapi.MergeRequest{RepoForgeID: 3, HeadSHA: mergeHead, BaseRef: "main", Strategy: "merge"}
}

// The fake merges on github.com by merge-async, answering 202 with the
// pending request's handle, and on GHES by the synchronous route.
func TestFakeMergesAPullRequestOnEachEdition(t *testing.T) {
	for _, test := range []struct {
		product forgeapi.Product
		want    forgeapi.MergeOutcomeState
		ticket  bool
	}{
		{product: forgeapi.ProductGitHubCom, want: forgeapi.MergeAccepted, ticket: true},
		{product: forgeapi.ProductGHES, want: forgeapi.MergeMerged},
	} {
		t.Run(test.product.String(), func(t *testing.T) {
			f := seeded(t, test.product)
			c := f.Client(t, "ghp_example")
			ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}
			got, err := c.MergePR(t.Context(), ref, forgeapi.PRRef{Number: 1}, mergeRequest())
			if err != nil || got.State != test.want || (got.Ticket != "") != test.ticket || !got.Attributed {
				t.Fatalf("MergePR = (%+v, %v), want %s, attributed, ticket %v", got, err, test.want, test.ticket)
			}
			if pr, err := c.ReadPR(t.Context(), ref, forgeapi.PRRef{Number: 1}); err != nil || pr.State != forgeapi.PRStateMerged {
				t.Errorf("ReadPR after the merge = (%v, %v), want merged", pr.State, err)
			}
		})
	}
}

func TestFakeAnswersAQueueAStackAndAnArm(t *testing.T) {
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}
	for name, test := range map[string]struct {
		pr   githubtest.PullRequest
		req  func(*forgeapi.MergeRequest)
		want forgeapi.MergeOutcomeState
		code string
	}{
		"queue":   {pr: githubtest.PullRequest{MergeQueue: true, MergeState: "CLEAN"}, want: forgeapi.MergeRefused, code: forgeapi.CodeQueueRequired},
		"stack":   {pr: githubtest.PullRequest{StackPosition: 2, MergeState: "CLEAN"}, want: forgeapi.MergeRefused, code: forgeapi.CodeStackRequired},
		"armed":   {pr: githubtest.PullRequest{MergeState: "BLOCKED"}, req: func(r *forgeapi.MergeRequest) { r.AutoMerge, r.ArmLatestHead = true, true }, want: forgeapi.MergeArmed},
		"blocked": {pr: githubtest.PullRequest{MergeState: "BLOCKED"}, want: forgeapi.MergeAccepted},
	} {
		t.Run(name, func(t *testing.T) {
			f := githubtest.New(t, forgeapi.ProductGitHubCom)
			f.SetUser(&user)
			f.AddRepo(&repo)
			pr := test.pr
			pr.Number, pr.State, pr.HeadSHA, pr.BaseRef, pr.HeadRef, pr.Title = 1, "OPEN", mergeHead, "main", "example-feature", "Example pull request"
			f.Pulls.Add("example/example", &pr)
			req := mergeRequest()
			if test.req != nil {
				test.req(&req)
			}
			got, err := f.Client(t, "ghp_example").MergePR(t.Context(), ref, forgeapi.PRRef{Number: 1}, req)
			code := ""
			if got.Refusal != nil {
				code = got.Refusal.Code
			}
			if err != nil || got.State != test.want || code != test.code {
				t.Errorf("MergePR = (%+v, %v), want %s %q", got, err, test.want, test.code)
			}
		})
	}
}

// A github.com merge's ticket reads its result, and the merge state names
// who merged it.
func TestFakeReadsAMergesResultAndState(t *testing.T) {
	f := seeded(t, forgeapi.ProductGitHubCom)
	c := f.Client(t, "ghp_example")
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}
	pr := forgeapi.PRRef{Number: 1}
	merged, err := c.MergePR(t.Context(), ref, pr, mergeRequest())
	if err != nil || merged.Ticket == "" {
		t.Fatalf("MergePR = (%+v, %v), want an accepted merge with its ticket", merged, err)
	}
	if got, err := c.MergeResult(t.Context(), ref, pr, merged.Ticket); err != nil || got.State != forgeapi.MergeMerged || !got.Attributed {
		t.Errorf("MergeResult = (%+v, %v), want merged by this request", got, err)
	}
	st, err := c.MergeStatus(t.Context(), ref, pr, 3)
	if err != nil || st.State != forgeapi.PRStateMerged || st.MergedBy != user.Login || st.MergeCommit != mergeHead {
		t.Errorf("MergeStatus = (%+v, %v), want merged by %s at the head", st, err, user.Login)
	}
}

func TestFakeCancelsAnArmedAutoMerge(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.SetUser(&user)
	f.AddRepo(&repo)
	f.Pulls.Add("example/example", &githubtest.PullRequest{
		Number: 1, State: "OPEN", HeadSHA: mergeHead, BaseRef: "main", HeadRef: "example-feature", Title: "Example pull request", MergeState: "BLOCKED", AutoMerge: true,
	})
	c := f.Client(t, "ghp_example")
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/example"}
	if err := c.CancelAutoMerge(t.Context(), ref, forgeapi.PRRef{Number: 1}, forgeapi.CancelRequest{RepoForgeID: 3, HeadSHA: mergeHead, BaseRef: "main"}); err != nil {
		t.Fatalf("CancelAutoMerge = %v, want nil", err)
	}
	if st, err := c.MergeStatus(t.Context(), ref, forgeapi.PRRef{Number: 1}, 3); err != nil || st.AutoMergeArmed != forgeapi.SupportNo {
		t.Errorf("MergeStatus after the cancel = (%+v, %v), want nothing armed", st, err)
	}
}
