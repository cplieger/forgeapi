package forgeapi_test

import (
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// The routes a Gitea-family write reaches, on the repository example/example,
// the API document no lock or re-run reads, and Forgejo's own version route,
// which names the product on a pinned connection.
const (
	noDocVersion  = "GET /api/v1/version"
	noDocDocument = "GET /swagger.v1.json"
	noDocRoute    = "GET /api/forgejo/v1/version"
	noDocLock     = "PUT /api/v1/repos/example/example/issues/7/lock"
	noDocRun      = "GET /api/v1/repos/example/example/actions/runs/5"
	noDocRerun    = "POST /api/v1/repos/example/example/actions/runs/5/rerun"
	noDocFailed   = "POST /api/v1/repos/example/example/actions/runs/5/rerun-failed-jobs"
)

// noDocRef is the repository every case here writes to.
var noDocRef = forgeapi.RepoRef{Family: forgeapi.FamilyGitea, Selector: "example/example", DisplayPath: "example/example"}

// The lock and the re-run are answered from the version, at internal/spec's
// Floor constants. Read 14 Dec 2026 in the API document each go-gitea/gitea
// tag ships: the lock absent at v1.23.8, present at v1.24.0; rerun and
// rerun-failed-jobs absent at v1.25.0, present at v1.26.0. Forgejo's lock and
// re-run: absent at its v16.0 branch, present at v17.0, read 13 Dec 2026. A
// version the table cannot place, a development, pre-release or other
// unreleased build of a floor's own release, answers unknown and is refused;
// a describe build N > 0 commits past a release is placed at it, and one of a
// later release is placed by its numbers.
func TestAGiteaFamilyAnswersTheLockAndTheRerunFromItsVersion(t *testing.T) {
	const unknown, no, yes = forgeapi.SupportUnknown, forgeapi.SupportNo, forgeapi.SupportYes
	// No Gitea release sends X-Gitea-Version: these rows stand for one that
	// sends it, which names the product with no other read.
	gitea := func(version string) http.Header { return http.Header{"X-Gitea-Version": {version}} }
	forgejo := func(version string) http.Header { return http.Header{"X-Forgejo-Version": {version}} }
	for _, tc := range []struct {
		name, version string
		header        http.Header
		lock, rerun   forgeapi.Support
		route         string
		scope         forgeapi.RerunScope
	}{
		{name: "forgejo_17", version: "17.0.0+gitea-1.22.0", lock: yes, rerun: yes, route: noDocRerun, scope: forgeapi.RerunScopeWholeRun},
		{name: "forgejo_17.0.3", version: "17.0.3+gitea-1.22.0", lock: yes, rerun: yes, route: noDocRerun, scope: forgeapi.RerunScopeWholeRun},
		{name: "forgejo_17_dev", version: "17.0.0-dev-753-6bcc6da0+gitea-1.22.0", lock: unknown, rerun: unknown},
		{name: "forgejo_17_rc", version: "17.0.0-rc1+gitea-1.22.0", lock: unknown, rerun: unknown},
		// codeberg.org's answer on 17 Dec 2026, a describe build 166
		// commits past the 17.0.0 tag, which holds all of 17.0.0.
		{name: "forgejo_17_describe", version: "17.0.0-166-9de2751+gitea-1.22.0", lock: yes, rerun: yes, route: noDocRerun, scope: forgeapi.RerunScopeWholeRun},
		{name: "forgejo_17_describe_g_hash", version: "17.0.0-166-g9de2751+gitea-1.22.0", lock: yes, rerun: yes, route: noDocRerun, scope: forgeapi.RerunScopeWholeRun},
		{name: "forgejo_17_describe_full_hash", version: "17.0.0-3-9de2751c4f1b2a3e5d6c7b8a9f0e1d2c3b4a5f6e+gitea-1.22.0", lock: yes, rerun: yes, route: noDocRerun, scope: forgeapi.RerunScopeWholeRun},
		{name: "forgejo_17_describe_no_mark", version: "17.0.0-166-9de2751", header: forgejo("17.0.0-166-9de2751"), lock: yes, rerun: yes, route: noDocRerun, scope: forgeapi.RerunScopeWholeRun},
		{name: "forgejo_17_describe_zero_commits", version: "17.0.0-0-9de2751+gitea-1.22.0", lock: unknown, rerun: unknown},
		{name: "forgejo_17_describe_short_hash", version: "17.0.0-166-9de275+gitea-1.22.0", lock: unknown, rerun: unknown},
		{name: "forgejo_17_describe_long_hash", version: "17.0.0-3-9de2751c4f1b2a3e5d6c7b8a9f0e1d2c3b4a5f6e7+gitea-1.22.0", lock: unknown, rerun: unknown},
		{name: "forgejo_17_describe_other_metadata", version: "17.0.0-166-9de2751+build.5", header: forgejo("17.0.0-166-9de2751+build.5"), lock: unknown, rerun: unknown},
		{name: "forgejo_17_describe_leading_zero_count", version: "17.0.0-01-9de2751+gitea-1.22.0", lock: yes, rerun: yes, route: noDocRerun, scope: forgeapi.RerunScopeWholeRun},
		{name: "forgejo_17_describe_zero_count_two_digits", version: "17.0.0-00-9de2751+gitea-1.22.0", lock: unknown, rerun: unknown},
		{name: "forgejo_17_describe_mixed_case_hash", version: "17.0.0-166-9De2751+gitea-1.22.0", lock: yes, rerun: yes, route: noDocRerun, scope: forgeapi.RerunScopeWholeRun},
		{name: "forgejo_17_describe_plus_separator_bare_hash", version: "17.0.0+166-9de2751+gitea-1.22.0", lock: yes, rerun: yes, route: noDocRerun, scope: forgeapi.RerunScopeWholeRun},
		{name: "forgejo_17_describe_empty_mark", version: "17.0.0-166-9de2751+gitea-", header: forgejo("17.0.0-166-9de2751+gitea-"), lock: unknown, rerun: unknown},
		{name: "forgejo_17_describe_second_tail", version: "17.0.0-166-9de2751+gitea-1.22.0+x", header: forgejo("17.0.0-166-9de2751+gitea-1.22.0+x"), lock: unknown, rerun: unknown},
		{name: "forgejo_17_describe_no_count", version: "17.0.0--9de2751+gitea-1.22.0", lock: unknown, rerun: unknown},
		{name: "forgejo_17_describe_letter_count", version: "17.0.0-1a-9de2751+gitea-1.22.0", lock: unknown, rerun: unknown},
		{name: "forgejo_17_describe_no_hash", version: "17.0.0-166-+gitea-1.22.0", lock: unknown, rerun: unknown},
		{name: "forgejo_17_describe_dot_separator", version: "17.0.0-166.9de2751+gitea-1.22.0", lock: unknown, rerun: unknown},
		{name: "forgejo_17_describe_non_hex_digit", version: "17.0.0-166-9de275z+gitea-1.22.0", lock: unknown, rerun: unknown},
		{name: "forgejo_17_describe_capital_g", version: "17.0.0-166-G9de2751+gitea-1.22.0", lock: unknown, rerun: unknown},
		{name: "forgejo_17_describe_double_g", version: "17.0.0-166-gg9de2751+gitea-1.22.0", lock: unknown, rerun: unknown},
		{name: "forgejo_18_dev", version: "18.0.0-dev-12-4c1e0a2+gitea-1.22.0", lock: yes, rerun: yes, route: noDocRerun, scope: forgeapi.RerunScopeWholeRun},
		{name: "forgejo_16", version: "16.0.5+gitea-1.22.0", lock: no, rerun: no},
		{name: "gitea_1.26", version: "1.26.0", header: gitea("1.26.0"), lock: yes, rerun: yes, route: noDocFailed, scope: forgeapi.RerunScopeFailedJobs},
		{name: "gitea_1.26_dev", version: "1.26.0+dev-12-g1f3981a301", header: gitea("1.26.0+dev-12-g1f3981a301"), lock: yes, rerun: unknown},
		{name: "gitea_1.26_describe", version: "1.26.0+5-g1f3981a301", header: gitea("1.26.0+5-g1f3981a301"), lock: yes, rerun: yes, route: noDocFailed, scope: forgeapi.RerunScopeFailedJobs},
		{name: "gitea_1.26_rc_metadata", version: "1.26.0+rc1", header: gitea("1.26.0+rc1"), lock: yes, rerun: unknown},
		{name: "gitea_1.24_describe", version: "1.24.0+3-gabcdef1", header: gitea("1.24.0+3-gabcdef1"), lock: yes, rerun: no},
		{name: "gitea_1.26_rc", version: "1.26.0-rc1", header: gitea("1.26.0-rc1"), lock: yes, rerun: unknown},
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
			if slices.Contains(f.requests(), noDocDocument) {
				t.Errorf("Open and the writes sent %q, want no document read", f.requests())
			}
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

// A served document never answers the lock or the re-run: a Gitea answers
// both from its version, whatever the document declares. A walk reads the
// document once, for the title; a connection that names the family reads
// none, since Forgejo's route answering 404 names Gitea; no write reads it.
func TestAGiteaFamilysDocumentNeverAnswersTheLockOrTheRerun(t *testing.T) {
	const (
		declaresBoth = `{"info":{"title":"Gitea API"},"paths":{"/repos/{owner}/{repo}/issues/{index}/lock":{"put":{},"delete":{}},` +
			`"/repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs":{"post":{}}}}`
		declaresNeither = `{"info":{"title":"Gitea API"},"paths":{}}`
	)
	for _, tc := range []struct {
		name, version, document string
		served                  bool
	}{
		{name: "declared_below_the_floor", version: "1.23.8", document: declaresBoth},
		{name: "undeclared_from_the_floor", version: "1.26.0", document: declaresNeither, served: true},
	} {
		for _, family := range []forgeapi.Family{forgeapi.FamilyGitea, forgeapi.FamilyUnknown} {
			t.Run(tc.name+"_"+family.String(), func(t *testing.T) {
				f := newCapsFake(t, nil, map[string]string{
					noDocVersion:  `{"version":"` + tc.version + `"}`,
					noDocDocument: tc.document,
					noDocLock:     "",
					noDocFailed:   "",
				})
				client := f.open(t, family)
				opened := len(f.requests())
				for range 2 {
					lockErr := client.LockIssue(t.Context(), noDocRef, forgeapi.IssueRef{Number: 7}, forgeapi.IssueLock{Reason: forgeapi.LockSpam})
					rerunErr := client.RerunFailedRun(t.Context(), noDocRef, forgeapi.RunRef{ID: 5})
					sent := f.requests()[opened:]
					noDocWrote(t, "LockIssue", lockErr, forgeapi.CapLockIssues, tc.served, slices.Contains(sent, noDocLock))
					noDocWrote(t, "RerunFailedRun", rerunErr, forgeapi.CapRerunChecks, tc.served, slices.Contains(sent, noDocFailed))
				}
				reads, want := 0, 0
				if family == forgeapi.FamilyUnknown {
					want = 1
				}
				for _, r := range f.requests() {
					if r == noDocDocument {
						reads++
					}
				}
				if reads != want || slices.Contains(f.requests()[opened:], noDocDocument) {
					t.Errorf("Open, two locks and two re-runs sent %q, want %d document read(s), all Open's", f.requests(), want)
				}
				for _, capability := range []forgeapi.ConnectionCap{forgeapi.CapLockIssues, forgeapi.CapRerunChecks} {
					if s, ev := client.Caps().Support(capability); (s == forgeapi.SupportYes) != tc.served || ev.Source != forgeapi.EvidenceVersion {
						t.Errorf("Caps()[%s] = %v, %+v, want served %t from the version", capability, s, ev, tc.served)
					}
				}
			})
		}
	}
}

// A Forgejo whose version body carries no mark, named by its API document's
// title on a walk and by its own version route on a connection that names the
// family, takes Forgejo's floors and its whole-run re-run, never Gitea's: the
// product Open established decides the write, not the version body's form.
func TestAForgejoItsVersionDoesNotNameWritesAsForgejo(t *testing.T) {
	const titled = `{"info":{"title":"Forgejo API"},"paths":{}}`
	for _, tc := range []struct {
		name, version string
		served        bool
	}{
		{name: "release", version: "17.0.3", served: true},
		{name: "release_candidate", version: "17.0.0-rc1"},
	} {
		for _, family := range []forgeapi.Family{forgeapi.FamilyGitea, forgeapi.FamilyUnknown} {
			t.Run(tc.name+"_"+family.String(), func(t *testing.T) {
				f := newCapsFake(t, nil, map[string]string{
					noDocVersion:  `{"version":"` + tc.version + `"}`,
					noDocDocument: titled,
					noDocRoute:    `{"version":"` + tc.version + `"}`,
					noDocLock:     "",
					noDocRun:      `{"id":5,"status":"failure"}`,
					noDocRerun:    "",
					noDocFailed:   "",
				})
				client := f.open(t, family)
				opened := len(f.requests())
				lockErr := client.LockIssue(t.Context(), noDocRef, forgeapi.IssueRef{Number: 7}, forgeapi.IssueLock{Reason: forgeapi.LockResolved})
				rerunErr := client.RerunFailedRun(t.Context(), noDocRef, forgeapi.RunRef{ID: 5})
				sent := f.requests()[opened:]
				noDocWrote(t, "LockIssue", lockErr, forgeapi.CapLockIssues, tc.served, slices.Contains(sent, noDocLock))
				noDocWrote(t, "RerunFailedRun", rerunErr, forgeapi.CapRerunChecks, tc.served, slices.Contains(sent, noDocRerun))
				var writes []string
				if tc.served {
					writes = []string{noDocLock, noDocRun, noDocRerun}
				}
				if !slices.Equal(sent, writes) {
					t.Errorf("the writes sent %q, want %q: Forgejo's lock, its run read and its whole-run re-run where placed, nothing where not", sent, writes)
				}
				caps := client.Caps()
				if caps.Product != forgeapi.ProductForgejo {
					t.Errorf("Caps().Product = %v, want %v", caps.Product, forgeapi.ProductForgejo)
				}
				want, scope := forgeapi.SupportUnknown, forgeapi.RerunScopeUnknown
				if tc.served {
					want, scope = forgeapi.SupportYes, forgeapi.RerunScopeWholeRun
				}
				for _, capability := range []forgeapi.ConnectionCap{forgeapi.CapLockIssues, forgeapi.CapRerunChecks} {
					if s, ev := caps.Support(capability); s != want || ev.Source != forgeapi.EvidenceVersion {
						t.Errorf("Caps()[%s] = %v, %+v, want %v from the version", capability, s, ev, want)
					}
				}
				if got, _ := caps.RerunScope(); got != scope {
					t.Errorf("Caps().RerunScope = %v, want %v", got, scope)
				}
			})
		}
	}
}

// Every rule that differs by product follows the product Open established,
// so a product its version body does not name, as every Gitea is, takes its
// own rules: named by its API document's title on a walk, and by Forgejo's
// own version route, a release or a 404, on a connection that names the
// family.
func TestAProductItsVersionDoesNotNameTakesItsOwnRules(t *testing.T) {
	const (
		settings = "GET /api/v1/settings/api"
		labels   = "GET /api/v1/repos/example/example/issues/7/labels"
		byName   = "DELETE /api/v1/repos/example/example/issues/7/labels/bug"
		create   = "POST /api/v1/repos/example/example/releases"
		byTag    = "GET /api/v1/repos/example/example/releases/tags/v1"
		upload   = "POST /api/v1/repos/example/example/releases/41/assets"
		runs     = "GET /api/v1/repos/example/example/actions/runs"
		noRuns   = `{"total_count":0,"workflow_runs":[]}`
	)
	issue := forgeapi.IssueRef{Number: 7}
	listRuns := func(state forgeapi.RunState) func(*forgeapi.Client) error {
		return func(c *forgeapi.Client) error {
			_, err := c.ListRuns(t.Context(), noDocRef, forgeapi.WithRunState(state))
			return err
		}
	}
	for _, tc := range []struct {
		call                  func(*forgeapi.Client) error
		routes                map[string]string
		name, refuse, version string
		sent, status          []string
		forgejo               bool
	}{
		{
			name: "forgejo_removes_a_label_by_its_name", forgejo: true,
			routes: map[string]string{labels: `[{"id":42,"name":"bug"},{"id":7,"name":"42"}]`, byName: ""},
			call: func(c *forgeapi.Client) error {
				return c.RemoveLabels(t.Context(), noDocRef, forgeapi.LabelTarget{Issue: issue}, []string{"bug"})
			},
			sent: []string{labels, byName},
		},
		{
			name: "forgejo_hides_archive_links", forgejo: true,
			routes: map[string]string{create: `{"id":41,"tag_name":"v1","hide_archive_links":true}`},
			call: func(c *forgeapi.Client) error {
				_, err := c.CreateRelease(t.Context(), noDocRef, forgeapi.NewRelease{TagName: "v1", HideArchiveLinks: true})
				return err
			},
			sent: []string{create},
		},
		{
			name: "forgejo_takes_no_tag_message", forgejo: true,
			call: func(c *forgeapi.Client) error {
				_, err := c.CreateRelease(t.Context(), noDocRef, forgeapi.NewRelease{TagName: "v1", TagMessage: "release v1"})
				return err
			},
			refuse: forgeapi.CodeRequestInvalid,
		},
		{
			name: "forgejo_links_an_asset", forgejo: true,
			routes: map[string]string{
				byTag:  `{"id":41,"tag_name":"v1"}`,
				upload: `{"id":53,"name":"app","type":"external","browser_download_url":"https://forge.example/attachments/v"}`,
			},
			call: func(c *forgeapi.Client) error {
				_, err := c.AddReleaseAsset(t.Context(), noDocRef, "v1", forgeapi.NewAsset{Name: "app", URL: "https://cdn.example/app"})
				return err
			},
			sent: []string{byTag, upload},
		},
		{
			name: "forgejo_locks_only_with_a_reason", forgejo: true,
			call: func(c *forgeapi.Client) error {
				return c.LockIssue(t.Context(), noDocRef, issue, forgeapi.IssueLock{})
			},
			refuse: forgeapi.CodeRequestInvalid,
		},
		{
			name: "forgejo_filters_runs_by_its_statuses", forgejo: true,
			routes: map[string]string{runs: noRuns}, call: listRuns(forgeapi.RunInProgress),
			sent: []string{runs}, status: []string{"running"},
		},
		{
			name: "forgejo_has_no_forced_cancel", forgejo: true,
			call: func(c *forgeapi.Client) error {
				return c.CancelRun(t.Context(), noDocRef, forgeapi.RunRef{ID: 5}, forgeapi.RunCancel{Force: true})
			},
			refuse: forgeapi.CodeRequestInvalid,
		},
		{
			name: "forgejo_reads_an_owner_as_an_organization_first", forgejo: true, version: "28.0.0",
			routes: map[string]string{"GET /api/v1/orgs/example": `{"id":7,"name":"example"}`},
			call: func(c *forgeapi.Client) error {
				_, err := c.ResolveOwner(t.Context(), "example")
				return err
			},
			sent: []string{"GET /api/v1/orgs/example"},
		},
		{
			name:   "gitea_filters_runs_by_its_statuses",
			routes: map[string]string{runs: noRuns}, call: listRuns(forgeapi.RunCompleted),
			sent: []string{runs}, status: []string{"completed"},
		},
		{name: "gitea_refuses_a_waiting_filter", call: listRuns(forgeapi.RunWaiting), refuse: forgeapi.CodeRequestInvalid},
	} {
		product, version := "Gitea", "1.27.3"
		if tc.forgejo {
			product, version = "Forgejo", "17.0.3"
		}
		if tc.version != "" {
			version = tc.version
		}
		for _, family := range []forgeapi.Family{forgeapi.FamilyGitea, forgeapi.FamilyUnknown} {
			t.Run(tc.name+"_"+family.String(), func(t *testing.T) {
				routes := map[string]string{
					noDocVersion:  `{"version":"` + version + `"}`,
					noDocDocument: `{"info":{"title":"` + product + ` API"},"paths":{}}`,
					settings:      `{"max_response_items":50,"default_paging_num":30}`,
				}
				if tc.forgejo {
					routes[noDocRoute] = `{"version":"` + version + `"}`
				}
				maps.Copy(routes, tc.routes)
				f := newCapsFake(t, nil, routes)
				client := f.open(t, family)
				if got := client.Caps().Product.String(); !strings.EqualFold(got, product) {
					t.Fatalf("Caps().Product = %s, want %s", got, product)
				}
				opened := len(f.requests())
				err := tc.call(client)
				// Where the page size is read is the path's, not the product's.
				sent := slices.DeleteFunc(f.requests()[opened:], func(r string) bool { return r == settings })
				if tc.refuse != "" {
					if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != tc.refuse || len(sent) != 0 {
						t.Errorf("the call = %v after %q, want %s with nothing sent", err, sent, tc.refuse)
					}
					return
				}
				if err != nil || !slices.Equal(sent, tc.sent) {
					t.Errorf("the call = %v after %q, want nil after %q", err, sent, tc.sent)
				}
				if got := f.query(runs)["status"]; !slices.Equal(got, tc.status) {
					t.Errorf("the run list's status filter = %q, want %q", got, tc.status)
				}
			})
		}
	}
}

// An anonymous connection is refused the lock and the re-run before anything
// is sent and before its version is consulted: the anonymous refusal comes
// first whether or not the client also refuses mutations, and whatever the
// version serves, as on every other request.
func TestAnAnonymousGiteaFamilyIsRefusedTheLockAndTheRerunFirst(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mutations bool
	}{{name: "mutations_on", mutations: true}, {name: "mutations_off"}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCapsFake(t, nil, map[string]string{noDocVersion: `{"version":"16.0.5+gitea-1.22.0"}`})
			opts := []forgeapi.Option{
				forgeapi.WithWireTransport(f.srv.Client().Transport), forgeapi.WithPlaintextHTTP(true), forgeapi.WithPrivateAddresses(true),
				forgeapi.WithLogger(slog.New(slog.DiscardHandler)), forgeapi.WithMutations(tc.mutations),
			}
			client, err := forgeapi.Open(t.Context(), forgeapi.Connection{WebBaseURL: f.srv.URL, Family: forgeapi.FamilyGitea, Anonymous: true}, opts...)
			if err != nil {
				t.Fatalf("Setup: Open = %v", err)
			}
			t.Cleanup(client.Close)
			opened := len(f.requests())
			for name, write := range map[string]func() error{
				"LockIssue": func() error {
					return client.LockIssue(t.Context(), noDocRef, forgeapi.IssueRef{Number: 7}, forgeapi.IssueLock{Reason: forgeapi.LockSpam})
				},
				"UnlockIssue":    func() error { return client.UnlockIssue(t.Context(), noDocRef, forgeapi.IssueRef{Number: 7}) },
				"RerunFailedRun": func() error { return client.RerunFailedRun(t.Context(), noDocRef, forgeapi.RunRef{ID: 5}) },
				"RerunFailedChecks": func() error {
					return client.RerunFailedChecks(t.Context(), noDocRef, forgeapi.PRRef{Number: 3}, "")
				},
			} {
				if fe, ok := errors.AsType[*forgeapi.Error](write()); !ok || fe.Code != forgeapi.CodeAnonymousRefused {
					t.Errorf("%s = %v, want %s", name, fe, forgeapi.CodeAnonymousRefused)
				}
			}
			if sent := f.requests()[opened:]; len(sent) != 0 {
				t.Errorf("the writes sent %q, want nothing", sent)
			}
		})
	}
}
