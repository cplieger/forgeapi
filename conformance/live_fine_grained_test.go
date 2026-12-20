package conformance

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/livetap"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// fineGrainedTokenVar names a GitLab fine-grained token granted Project:
// Read and Merge Request: Read on the sandbox and nothing else.
const fineGrainedTokenVar = "FORGEAPI_LIVE_GITLAB_FG_TOKEN"

// mergeableWait bounds how long the setup waits for GitLab to check a new
// merge request mergeable.
const mergeableWait = time.Minute

// fineGrained is the lane on the GitLab sandbox, which its classic token
// sets up, and the fine-grained token; a case skips without either.
func fineGrained(t *testing.T) (*lane, string) {
	t.Helper()
	p := spec.GitLab
	tok := os.Getenv(fineGrainedTokenVar)
	l, ok := sandboxLane(p)
	if !ok || tok == "" {
		t.Skipf("%s, %s, %s or %s is unset, so no GitLab sandbox and fine-grained token are named", liveURLVar(p), liveTokenVar(p), liveVar(p, "SANDBOX"), fineGrainedTokenVar)
	}
	return l, tok
}

// GitLab answers the fine-grained token's version read 403
// insufficient_granular_scope naming Metadata: Read, which it withholds
// (lib/api/metadata.rb, lib/api/api_guard.rb at v19.6.3-ee). The client
// never sends this read on gitlab.com, so the case sends it itself, as the
// capture the offline replay through a self-managed fake stands on.
func TestLiveAFineGrainedTokenIsRefusedTheVersionRead(t *testing.T) {
	l, tok := fineGrained(t)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, l.api+"/metadata", http.NoBody)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := l.client.Do(req)
	if err != nil {
		t.Fatalf("GET /metadata = %v", err)
	}
	defer resp.Body.Close()
	var body struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("GET /metadata answered %d with a body that does not decode: %v", resp.StatusCode, err)
	}
	t.Logf("GET /api/v4/metadata answered %d: %s, %s", resp.StatusCode, body.Error, body.Description)
	if resp.StatusCode != http.StatusForbidden || body.Error != "insufficient_granular_scope" || !strings.Contains(body.Description, "[Metadata: Read]") {
		t.Errorf("GET /metadata answered %d %q, want 403 insufficient_granular_scope naming [Metadata: Read]", resp.StatusCode, body.Error)
	}
}

// The merge's two reads take the granted permissions and its write the
// withheld Merge Request: Merge (lib/api/projects.rb, lib/api/merge_requests.rb,
// config/authz/permission_groups/assignable_permissions/repository/merge_request/
// at v19.6.3-ee). The wire holds exactly the two reads and the one write
// GitLab refuses, with no version read, retry or resend, and the refusal
// names the permission GitLab says is missing.
func TestLiveAFineGrainedMergeIsRefusedAtItsWrite(t *testing.T) {
	l, tok := fineGrained(t)
	bracketLane(t, l)
	s := liveSubject(spec.GitLab)
	prepareMerge(t, l, &s)
	waitMergeable(t, l, s.pr.Number)

	tap := &livetap.Tap{}
	conn, err := static(pin(forgeapi.Connection{WebBaseURL: os.Getenv(liveURLVar(spec.GitLab))}, forgeapi.FamilyGitLab), tok)
	if err != nil {
		t.Fatalf("Setup: NewStaticSource: %v", err)
	}
	c, err := guard(func() (*forgeapi.Client, error) { return forgeapi.Open(t.Context(), conn, tap.Option()) })
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	tap.Mark()
	out, err := c.MergePR(t.Context(), s.repo, s.pr, forgeapi.MergeRequest{RepoForgeID: s.forgeID, HeadSHA: s.ref, BaseRef: s.target})
	refusal := out.Refusal
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok {
		refusal = fe
	}
	if refusal == nil || refusal.Code != forgeapi.CodeScopeInsufficient || !slices.Equal(refusal.Needs, []string{"Merge Request: Merge"}) {
		t.Errorf("MergePR = (%+v, %v), want %s needing Merge Request: Merge", out, err, forgeapi.CodeScopeInsufficient)
	}
	project := "/api/v4/projects/" + strconv.FormatInt(s.forgeID, 10)
	mr := project + "/merge_requests/" + strconv.Itoa(s.pr.Number)
	want := []livetap.Record{
		{Method: http.MethodGet, Path: project, Status: http.StatusOK},
		{Method: http.MethodGet, Path: mr, Status: http.StatusOK},
		{Method: http.MethodPut, Path: mr + "/merge", Status: http.StatusForbidden},
	}
	if got := tap.Since(); !slices.Equal(got, want) {
		t.Errorf("the wire was handed %+v, want %+v", got, want)
	}
}

// waitMergeable waits for GitLab to check merge request n mergeable, with
// no auto-merge set, as the case's direct merge needs; anything else after
// the bound is a setup failure, never a result.
func waitMergeable(t *testing.T, l *lane, n int) {
	t.Helper()
	var mr struct {
		Status    string `json:"detailed_merge_status"`
		AutoMerge bool   `json:"merge_when_pipeline_succeeds"`
	}
	deadline := time.Now().Add(mergeableWait)
	for {
		if _, err := l.call(t.Context(), http.MethodGet, l.pullPath(n), nil, &mr); err != nil {
			t.Fatalf("Setup: reading merge request !%d: %v", n, err)
		}
		if mr.Status == "mergeable" && !mr.AutoMerge {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Setup: merge request !%d reads %q, auto-merge %v after %s, want mergeable with none set", n, mr.Status, mr.AutoMerge, mergeableWait)
		}
		if err := sleepCtx(t.Context(), lanePoll); err != nil {
			t.Fatalf("Setup: waiting for merge request !%d to settle: %v", n, err)
		}
	}
}
