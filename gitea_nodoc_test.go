package forgeapi_test

import (
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// The routes a Gitea-family write on an instance serving no API document
// reaches, on the repository example/example.
const (
	noDocVersion  = "GET /api/v1/version"
	noDocDocument = "GET /swagger.v1.json"
	noDocLock     = "PUT /api/v1/repos/example/example/issues/7/lock"
	noDocRun      = "GET /api/v1/repos/example/example/actions/runs/5"
	noDocRerun    = "POST /api/v1/repos/example/example/actions/runs/5/rerun"
	noDocFailed   = "POST /api/v1/repos/example/example/actions/runs/5/rerun-failed-jobs"
)

// noDocRef is the repository every case here writes to.
var noDocRef = forgeapi.RepoRef{Family: forgeapi.FamilyGitea, Selector: "example/example", DisplayPath: "example/example"}

// On an instance whose /swagger.v1.json answers 404, the lock and the re-run
// are answered from the version the connection holds, at the floors
// giteaLockFloor, giteaRerunFloor and forgejoNoDocFloor state. A Gitea body
// carries no product mark, so its fake names the product with
// X-Gitea-Version, the one witness left where the document is off.
func TestAGiteaFamilyServingNoDocumentAnswersFromItsVersion(t *testing.T) {
	for _, tc := range []struct {
		name, version string
		header        http.Header
		lock          bool
		rerun         string
	}{
		{name: "forgejo_17", version: `{"version":"17.0.0+gitea-1.22.0"}`, lock: true, rerun: noDocRerun},
		{name: "forgejo_16", version: `{"version":"16.0.5+gitea-1.22.0"}`},
		{name: "gitea_1.26", version: `{"version":"1.26.0"}`, header: http.Header{"X-Gitea-Version": {"1.26.0"}}, lock: true, rerun: noDocFailed},
		{name: "gitea_1.25", version: `{"version":"1.25.0"}`, header: http.Header{"X-Gitea-Version": {"1.25.0"}}, lock: true},
		{name: "gitea_1.23", version: `{"version":"1.23.8"}`, header: http.Header{"X-Gitea-Version": {"1.23.8"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCapsFake(t, tc.header, map[string]string{
				noDocVersion: tc.version,
				noDocLock:    "",
				noDocRun:     `{"id":5,"status":"failure"}`,
				noDocRerun:   "",
				noDocFailed:  "",
			})
			client := f.open(t, forgeapi.FamilyGitea)
			opened := len(f.requests())
			lockErr := client.LockIssue(t.Context(), noDocRef, forgeapi.IssueRef{Number: 7}, forgeapi.IssueLock{Reason: forgeapi.LockResolved})
			rerunErr := client.RerunFailedRun(t.Context(), noDocRef, forgeapi.RunRef{ID: 5})
			sent := f.requests()[opened:]
			noDocWrote(t, "LockIssue", lockErr, forgeapi.CapLockIssues, tc.lock, slices.Contains(sent, noDocLock))
			noDocWrote(t, "RerunFailedRun", rerunErr, forgeapi.CapRerunChecks, tc.rerun != "",
				slices.Contains(sent, noDocRerun) || slices.Contains(sent, noDocFailed))
			if tc.rerun != "" && !slices.Contains(sent, tc.rerun) {
				t.Errorf("RerunFailedRun sent %q, want %s", sent, tc.rerun)
			}
			caps := client.Caps()
			for verdict, want := range map[forgeapi.ConnectionCap]bool{forgeapi.CapLockIssues: tc.lock, forgeapi.CapRerunChecks: tc.rerun != ""} {
				s, ev := caps.Support(verdict)
				if (s == forgeapi.SupportYes) != want || s == forgeapi.SupportUnknown || ev.Source != forgeapi.EvidenceVersion {
					t.Errorf("Caps()[%s] = %v, %+v, want served %t from the version", verdict, s, ev, want)
				}
			}
		})
	}
}

// noDocWrote holds one write's outcome: done where served, else refused
// capability_unsupported on capability with nothing of its own sent.
func noDocWrote(t *testing.T, op string, err error, capability forgeapi.ConnectionCap, served, wrote bool) {
	t.Helper()
	if served {
		if err != nil || !wrote {
			t.Errorf("%s = %v, wrote %t, want nil after its write", op, err, wrote)
		}
		return
	}
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != forgeapi.CodeCapabilityUnsupported || fe.Capability != capability || wrote {
		t.Errorf("%s = %v, wrote %t, want %s on %s with no write", op, err, wrote, forgeapi.CodeCapabilityUnsupported, capability)
	}
}

// An instance serving no API document is read once per connection, as a
// served one is: a second lock sends its write alone.
func TestAGiteaFamilysAbsentDocumentIsReadOnce(t *testing.T) {
	f := newCapsFake(t, nil, map[string]string{noDocVersion: `{"version":"17.0.0+gitea-1.22.0"}`, noDocLock: ""})
	client := f.open(t, forgeapi.FamilyGitea)
	for range 2 {
		if err := client.LockIssue(t.Context(), noDocRef, forgeapi.IssueRef{Number: 7}, forgeapi.IssueLock{Reason: forgeapi.LockSpam}); err != nil {
			t.Fatalf("LockIssue = %v, want nil", err)
		}
	}
	reads := 0
	for _, r := range f.requests() {
		if r == noDocDocument {
			reads++
		}
	}
	if reads != 1 {
		t.Errorf("two locks sent %q, want one document read", f.requests())
	}
}
