package forgeapi

import (
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v4/internal/githubwire"
)

// TestGitHubAListingRowAnswersNoMergeStrategiesAndTheFullRecordDoes is the measured departure
// this product's minimal repository representation carries, held on both recordings at
// once: the same normalizer answers an empty set from a listing row and the record's own
// flags from the full read, and the evidence per field says which.
func TestGitHubAListingRowAnswersNoMergeStrategiesAndTheFullRecordDoes(t *testing.T) {
	recorded := githubReadCaptures(t)
	var listing, full githubwire.RestRepo
	recorded.row(t, "rest_repo_listing_row", &listing)
	recorded.row(t, "rest_repo", &full)

	fromListing := githubNormalizeAffordances(&listing)
	if len(fromListing.MergeStrategies) != 0 {
		t.Errorf("normalizeAffordances(a listing row).MergeStrategies = %v, want none: this product's listing row carries no strategy flag at all",
			fromListing.MergeStrategies)
	}
	fromRecord := githubNormalizeAffordances(&full)
	// The order is the record's own flag order rather than alphabetical, and the set
	// is what the recorded repository allows: a squash and a rebase, with the merge
	// commit refused, so a normalizer answering a fixed list would pass on a
	// repository that refuses one of them.
	if want := []string{"squash", "rebase"}; !slices.Equal(fromRecord.MergeStrategies, want) {
		t.Errorf("normalizeAffordances(the full record).MergeStrategies = %v, want %v: the recorded record allows a squash and a rebase and refuses a merge commit",
			fromRecord.MergeStrategies, want)
	}
	for _, got := range []RepoAffordances{fromListing, fromRecord} {
		if got.MergeTrain != SupportUnknown {
			t.Errorf("MergeTrain = %v, want %v: a merge queue is a ruleset property here, so no repository record answers it", got.MergeTrain, SupportUnknown)
		}
		if got.HasIssues != SupportYes || got.CanPush != SupportYes {
			t.Errorf("HasIssues = %v and CanPush = %v, want both yes: the recorded records carry both keys", got.HasIssues, got.CanPush)
		}
		if got.DefaultBranch != "main" {
			t.Errorf("DefaultBranch = %q, want %q", got.DefaultBranch, "main")
		}
		if ev := got.Ev[CapMergeTrain]; ev.Source != EvidenceDefault {
			t.Errorf("the merge-train evidence source = %q, want %q: the value is a default rather than something the record answered", ev.Source, EvidenceDefault)
		}
	}
	if ev := fromRecord.Ev[CapCanPush]; ev.Source != EvidenceResponseBody {
		t.Errorf("the push evidence source on the full record = %q, want %q", ev.Source, EvidenceResponseBody)
	}
}

// GitHub sends the permissions header on every answer to a fine-grained actor, so a
// success carrying it is a success.
func TestGitHubASuccessCarryingThePermissionsHeaderIsASuccess(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubUserRoute: githubReadCaptures(t).raw(t, "rest_user")})
	h.instance.answerHeader("X-Accepted-GitHub-Permissions", "metadata=read")
	if _, err := h.client.Whoami(t.Context()); err != nil {
		t.Errorf("Whoami answered 200 with the permissions header = %v, want nil", err)
	}
}
