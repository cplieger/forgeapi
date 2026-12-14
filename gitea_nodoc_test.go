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
// are answered from the version, at internal/spec's Floor constants. Read
// 14 Dec 2026 in the API document each go-gitea/gitea tag ships: the lock
// absent at v1.23.8, present at v1.24.0; rerun and rerun-failed-jobs absent
// at v1.25.0, present at v1.26.0. Forgejo's lock and re-run: absent at its
// v16.0 branch, present at v17.0, read 13 Dec 2026.
func TestAGiteaFamilyServingNoDocumentAnswersFromItsVersion(t *testing.T) {
	const unknown, no, yes = forgeapi.SupportUnknown, forgeapi.SupportNo, forgeapi.SupportYes
	// No Gitea release sends X-Gitea-Version, and Open refuses a real Gitea
	// serving no document: these rows stand for one that sends it.
	gitea := func(version string) http.Header { return http.Header{"X-Gitea-Version": {version}} }
	for _, tc := range []struct {
		name, version string
		header        http.Header
		lock, rerun   forgeapi.Support
		route         string
		scope         forgeapi.RerunScope
	}{
		{name: "forgejo_17", version: "17.0.0+gitea-1.22.0", lock: yes, rerun: yes, route: noDocRerun, scope: forgeapi.RerunScopeWholeRun},
		{name: "forgejo_17_dev", version: "17.0.0-dev-753-6bcc6da0+gitea-1.22.0", lock: unknown, rerun: unknown},
		{name: "forgejo_16", version: "16.0.5+gitea-1.22.0", lock: no, rerun: no},
		{name: "gitea_1.26", version: "1.26.0", header: gitea("1.26.0"), lock: yes, rerun: yes, route: noDocFailed, scope: forgeapi.RerunScopeFailedJobs},
		{name: "gitea_1.25", version: "1.25.0", header: gitea("1.25.0"), lock: yes, rerun: no},
		{name: "gitea_1.24", version: "1.24.0", header: gitea("1.24.0"), lock: yes, rerun: no},
		{name: "gitea_1.24_dev", version: "1.24.0+dev-12-g1f3981a301", header: gitea("1.24.0+dev-12-g1f3981a301"), lock: unknown, rerun: no},
		{name: "gitea_1.23", version: "1.23.8", header: gitea("1.23.8"), lock: no, rerun: no},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCapsFake(t, tc.header, map[string]string{
				noDocVersion: `{"version":"` + tc.version + `"}`,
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
			noDocWrote(t, "LockIssue", lockErr, forgeapi.CapLockIssues, tc.lock == yes, slices.Contains(sent, noDocLock))
			noDocWrote(t, "RerunFailedRun", rerunErr, forgeapi.CapRerunChecks, tc.rerun == yes,
				slices.Contains(sent, noDocRerun) || slices.Contains(sent, noDocFailed))
			if tc.route != "" && !slices.Contains(sent, tc.route) {
				t.Errorf("RerunFailedRun sent %q, want %s", sent, tc.route)
			}
			caps := client.Caps()
			for verdict, want := range map[forgeapi.ConnectionCap]forgeapi.Support{forgeapi.CapLockIssues: tc.lock, forgeapi.CapRerunChecks: tc.rerun} {
				if s, ev := caps.Support(verdict); s != want || ev.Source != forgeapi.EvidenceVersion {
					t.Errorf("Caps()[%s] = %v, %+v, want %v from the version", verdict, s, ev, want)
				}
			}
			if scope, _ := caps.RerunScope(); scope != tc.scope {
				t.Errorf("Caps().RerunScope = %v, want %v", scope, tc.scope)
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
