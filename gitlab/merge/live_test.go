package merge_test

import (
	"os"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/merge"
	"github.com/cplieger/go/core/masked"
)

// The live lane's GitLab instance and token, the conformance suite's, and
// the variable naming a Premium project with merge trains on, which the
// lane does not have yet.
const (
	liveURLVar     = "FORGEAPI_LIVE_GITLAB_URL"
	liveTokenVar   = "FORGEAPI_LIVE_GITLAB_TOKEN"
	liveTrainVar   = "FORGEAPI_LIVE_GITLAB_TRAIN"
	liveTrainIDVar = "FORGEAPI_LIVE_GITLAB_TRAIN_ID"
)

// TestLiveTrains reads the active train of a project whose merge trains are
// on, each car's merge request open and placed on its target branch's train.
// The live lane holds no Premium project, so the case is written and
// pending until the variables name one.
func TestLiveTrains(t *testing.T) {
	base, tok, project, id := os.Getenv(liveURLVar), os.Getenv(liveTokenVar), os.Getenv(liveTrainVar), os.Getenv(liveTrainIDVar)
	if project == "" || id == "" {
		t.Skipf("pending: the live lane holds no GitLab Premium project with merge trains on; %s and %s name one when it does", liveTrainVar, liveTrainIDVar)
	}
	if base == "" || tok == "" {
		t.Skipf("%s or %s is unset, so no live GitLab is named", liveURLVar, liveTokenVar)
	}
	var forgeID int64
	for _, r := range id {
		if r < '0' || r > '9' {
			t.Fatalf("Setup: %s = %q, want the project's numeric id", liveTrainIDVar, id)
		}
		forgeID = forgeID*10 + int64(r-'0')
	}
	conn := forgeapi.Connection{WebBaseURL: base, Family: forgeapi.FamilyGitLab}
	src, err := forgeapi.NewStaticSource(conn, masked.NewSecret(tok))
	if err != nil {
		t.Fatalf("Setup: NewStaticSource: %v", err)
	}
	conn.Credential = src
	c, err := forgeapi.Open(t.Context(), conn)
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	if s, ev := merge.Offered(c, merge.FeatureTrain); s != forgeapi.SupportYes {
		t.Fatalf("Offered = (%v, %+v), want yes on a project with trains", s, ev)
	}
	repo := forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: project}
	page, err := merge.ListTargets(t.Context(), c, repo, forgeID, nil)
	if err != nil {
		t.Fatalf("ListTargets = %v", err)
	}
	for _, target := range page.Items {
		if target.State != forgeapi.PRStateOpen || !target.Queue {
			t.Errorf("car !%d = state %v, on a train %v, want an open merge request on its train", target.PR, target.State, target.Queue)
		}
	}
}
