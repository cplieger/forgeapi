package forgeapi

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Expected values: GitHub's "Re-run failed jobs from a workflow run" (201),
// "Cancel a workflow run" and "Force cancel a workflow run" (202, 409 when
// finished) at API version 2026-03-10; GitLab v19.6.3-ee
// lib/api/ci/pipelines.rb:446 (retry, 409 in flight) and :475 (cancel); Gitea
// routers/api/v1/api.go v1.27.3:1352-1353 and v28.4.0:1427-1428, and
// routers/api/v1/repo/actions_run.go:142-143 at v28.4.0 (409 when finished);
// Forgejo v17.0.3 routers/api/v1/api.go:943-944 and
// routers/api/v1/repo/action.go:1167-1237 (any finished run reruns).

// The version read the re-run and the lock are gated on, and a Forgejo 17
// release's answer to it.
const (
	giteaVersionRoute = "GET /api/v1/version"
	forgejoRelease17  = `{"version":"17.0.0+gitea-1.22.0"}`
	giteaRunRoute     = "GET /api/v1/repos/example/example/actions/runs/5"
)

// giteaVersionBody is the version route's answer naming version.
func giteaVersionBody(version string) string { return `{"version":"` + version + `"}` }

func TestGitHubRunWritesPostTheirRoutes(t *testing.T) {
	const runs = "POST /api/v3/repos/example/example/actions/runs/42/"
	for _, test := range []struct {
		name, route string
		write       func(*Client) error
	}{
		{"rerun", runs + "rerun-failed-jobs", func(c *Client) error {
			return c.RerunFailedRun(t.Context(), githubTestRef(), RunRef{ID: 42, Number: 7})
		}},
		{"cancel", runs + "cancel", func(c *Client) error {
			return c.CancelRun(t.Context(), githubTestRef(), RunRef{ID: 42}, RunCancel{})
		}},
		{"force_cancel", runs + "force-cancel", func(c *Client) error {
			return c.CancelRun(t.Context(), githubTestRef(), RunRef{ID: 42}, RunCancel{Force: true})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{test.route: `{}`})
			if err := test.write(h.client); err != nil {
				t.Fatalf("the write = %v, want nil", err)
			}
			sent := slices.DeleteFunc(h.instance.arrived(), func(r string) bool { return r == githubVersionsRoute })
			if !slices.Equal(sent, []string{test.route}) {
				t.Errorf("the write sent %v, want [%s] alone", sent, test.route)
			}
		})
	}
}

func TestGitHubACancelOfAFinishedRunIsAConflict(t *testing.T) {
	h := githubNewAnsweringHarness(t, http.StatusConflict, nil, `{"message":"Cannot cancel a workflow run that is completed."}`)
	err := h.client.CancelRun(t.Context(), githubTestRef(), RunRef{ID: 42}, RunCancel{})
	var fe *Error
	if !githubAsError(err, &fe) || fe.Kind != KindConflict || fe.Status != http.StatusConflict {
		t.Errorf("CancelRun of a finished run = %v, want KindConflict at 409", err)
	}
}

func TestGitHubARunWriteToAMovedRepositoryIsNeverFollowed(t *testing.T) {
	const from = "/api/v3/repos/example/example/actions/runs/42/rerun-failed-jobs"
	h := githubNewHarnessOver(t, githubHopInstance(t, from, `{}`, func(*http.Request) string {
		return "/api/v3/repositories/7/actions/runs/42/rerun-failed-jobs"
	}))
	err := h.client.RerunFailedRun(t.Context(), githubTestRef(), RunRef{ID: 42})
	arrived := slices.DeleteFunc(h.instance.arrived(), func(r string) bool { return r == githubVersionsRoute })
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeRepoRefStale || fe.Kind != KindMoved {
		t.Errorf("RerunFailedRun answered a redirect = %v, want %s under KindMoved", err, CodeRepoRefStale)
	}
	if len(arrived) != 1 {
		t.Errorf("RerunFailedRun answered a redirect after %v, want the first request alone", arrived)
	}
}

func TestGitLabRunWritesPostTheirRoutes(t *testing.T) {
	const pipeline = "POST /api/v4/projects/group%2Fproject/pipelines/77/"
	for _, test := range []struct {
		name, route string
		write       func(*Client) error
	}{
		{"retry", pipeline + "retry", func(c *Client) error {
			return c.RerunFailedRun(t.Context(), gitlabRepoRef("group/project"), RunRef{ID: 77})
		}},
		{"cancel", pipeline + "cancel", func(c *Client) error {
			return c.CancelRun(t.Context(), gitlabRepoRef("group/project"), RunRef{ID: 77}, RunCancel{})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{test.route: `{"id":77,"status":"pending"}`})
			if err := test.write(h.client); err != nil {
				t.Fatalf("the write = %v, want nil", err)
			}
			if sent := h.instance.arrived(); !slices.Equal(sent, []string{test.route}) {
				t.Errorf("the write sent %v, want [%s] alone", sent, test.route)
			}
		})
	}
	h := gitlabNewHarness(t, nil)
	err := h.client.CancelRun(t.Context(), gitlabRepoRef("group/project"), RunRef{ID: 77}, RunCancel{Force: true})
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeRequestInvalid || h.instance.count() != 0 {
		t.Errorf("a forced cancel on GitLab = %v after %d request(s), want %s with nothing sent", err, h.instance.count(), CodeRequestInvalid)
	}
}

func TestGitLabARetryWhereTheRerunVerdictIsShortOfYesIsRefused(t *testing.T) {
	const retry = "POST /api/v4/projects/group%2Fproject/pipelines/77/retry"
	h := gitlabNewHarness(t, map[string]string{retry: `{}`})
	ev := Evidence{Source: EvidenceMetadata, Detail: "the metadata endpoint answered Unauthorized"}
	caps := gitlabCaps(SupportUnknown, ev, RerunScopeUnknown, ev)
	h.driver.mu.Lock()
	h.driver.caps = &caps
	h.driver.mu.Unlock()
	err := h.client.RerunFailedRun(t.Context(), gitlabRepoRef("group/project"), RunRef{ID: 77})
	fe, ok := errors.AsType[*Error](err)
	if !ok || fe.Code != CodeCapabilityUnsupported || fe.Capability != CapRerunChecks || fe.Evidence.Detail != ev.Detail {
		t.Errorf("RerunFailedRun short of yes = %v, want %s on %s with the verdict's evidence", err, CodeCapabilityUnsupported, CapRerunChecks)
	}
	if n := h.instance.count(); n != 0 {
		t.Errorf("RerunFailedRun short of yes sent %d request(s), want none", n)
	}
}

func TestGitLabARetryOfAPipelineWhoseRetryIsInFlightIsAConflict(t *testing.T) {
	const retry = "POST /api/v4/projects/group%2Fproject/pipelines/77/retry"
	h := gitlabNewHarness(t, map[string]string{retry: `{"message":"409 Conflict"}`})
	h.instance.status(retry, http.StatusConflict)
	err := h.client.RerunFailedRun(t.Context(), gitlabRepoRef("group/project"), RunRef{ID: 77})
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Kind != KindConflict {
		t.Errorf("RerunFailedRun on a 409 = %v, want KindConflict", err)
	}
}

// The re-run takes the route the version serves: Gitea's failed-jobs route
// from 1.26 and Forgejo's whole-run route from 17. A version below the floor,
// and one the table cannot place, are refused with the version read alone
// sent, and no API document is read.
func TestGiteaFamilyRerunTakesTheRouteTheVersionServes(t *testing.T) {
	for _, test := range []struct {
		name, version, route string
		forgejo              bool
	}{
		{name: "gitea_1.26", version: "1.26.0", route: "rerun-failed-jobs"},
		{name: "gitea_1.25", version: "1.25.0"},
		{name: "gitea_1.26_dev", version: "1.26.0+dev-12-g1f3981a301"},
		{name: "forgejo_17", version: "17.0.0+gitea-1.22.0", route: "rerun", forgejo: true},
		{name: "forgejo_16", version: "16.0.5+gitea-1.22.0", forgejo: true},
		{name: "forgejo_17_describe", version: "17.0.0-166-9de2751+gitea-1.22.0", route: "rerun", forgejo: true},
		{name: "forgejo_17_rc", version: "17.0.0-rc1+gitea-1.22.0", forgejo: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			post := "POST /api/v1/repos/example/example/actions/runs/5/" + test.route
			h := giteaNewHarness(t, map[string]string{
				giteaVersionRoute: giteaVersionBody(test.version),
				giteaRunRoute:     `{"id":5,"status":"failure"}`,
				post:              "",
			})
			h.named(test.forgejo)
			err := h.client.RerunFailedRun(t.Context(), giteaTestRef(), RunRef{ID: 5})
			sent := h.instance.arrived()
			if test.route == "" {
				fe, ok := errors.AsType[*Error](err)
				if !ok || fe.Code != CodeCapabilityUnsupported || fe.Capability != CapRerunChecks {
					t.Errorf("RerunFailedRun = %v, want %s on %s", err, CodeCapabilityUnsupported, CapRerunChecks)
				}
				if !slices.Equal(sent, []string{giteaVersionRoute}) {
					t.Errorf("RerunFailedRun sent %v, want the version read alone", sent)
				}
				return
			}
			if err != nil || !slices.Contains(sent, post) {
				t.Errorf("RerunFailedRun = %v after %v, want nil after %s", err, sent, post)
			}
		})
	}
}

// Forgejo's whole-run re-run starts any finished run again, so the run is
// read first and one that neither failed nor was cancelled is refused before
// any write.
func TestForgejoAWholeRunRerunReadsTheRunFirst(t *testing.T) {
	const post = "POST /api/v1/repos/example/example/actions/runs/5/rerun"
	for _, test := range []struct {
		name, run string
		rerun     bool
	}{
		{name: "a_failed_run", run: `{"id":5,"status":"failure"}`, rerun: true},
		{name: "a_cancelled_run", run: `{"id":5,"status":"cancelled"}`, rerun: true},
		{name: "a_succeeded_run", run: `{"id":5,"status":"success"}`},
		{name: "a_skipped_run", run: `{"id":5,"status":"skipped"}`},
		{name: "a_running_run", run: `{"id":5,"status":"running"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := giteaNewHarness(t, map[string]string{
				giteaVersionRoute: forgejoRelease17,
				giteaRunRoute:     test.run,
				post:              "",
			})
			h.named(true)
			err := h.client.RerunFailedRun(t.Context(), giteaTestRef(), RunRef{ID: 5})
			sent := h.instance.arrived()
			if test.rerun {
				if err != nil || !slices.Equal(sent, []string{giteaVersionRoute, giteaRunRoute, post}) {
					t.Errorf("RerunFailedRun = %v after %v, want nil after the version read, the run read and %s", err, sent, post)
				}
				return
			}
			fe, ok := errors.AsType[*Error](err)
			if !ok || fe.Code != CodeRunNotFailed || fe.Kind != KindConflict {
				t.Errorf("RerunFailedRun = %v, want %s on KindConflict", err, CodeRunNotFailed)
			}
			if slices.Contains(sent, post) {
				t.Errorf("RerunFailedRun sent %v, want no re-run", sent)
			}
		})
	}
}

func TestARunRerunOnAReadOnlyClientSendsNothing(t *testing.T) {
	github := githubNewHarness(t, nil, WithMutations(false))
	gitlab := gitlabNewHarness(t, nil, WithMutations(false))
	forgejo := giteaNewHarness(t, map[string]string{
		giteaVersionRoute: forgejoRelease17,
		giteaRunRoute:     `{"id":5,"status":"failure"}`,
	}, WithMutations(false))
	forgejo.named(true)
	for name, write := range map[string]func() error{
		"github": func() error { return github.client.RerunFailedRun(t.Context(), githubTestRef(), RunRef{ID: 5}) },
		"gitlab": func() error {
			return gitlab.client.RerunFailedRun(t.Context(), gitlabRepoRef("group/project"), RunRef{ID: 5})
		},
		"forgejo": func() error { return forgejo.client.RerunFailedRun(t.Context(), giteaTestRef(), RunRef{ID: 5}) },
		"forgejo_lock": func() error {
			return forgejo.client.LockIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7}, IssueLock{Reason: LockSpam})
		},
	} {
		t.Run(name, func(t *testing.T) {
			if fe, ok := errors.AsType[*Error](write()); !ok || fe.Code != CodeMutationsDisabled {
				t.Errorf("RerunFailedRun on a read-only client = %v, want %s", fe, CodeMutationsDisabled)
			}
		})
	}
	sent := append(append(slices.DeleteFunc(github.instance.arrived(), func(r string) bool { return r == githubVersionsRoute }),
		gitlab.instance.arrived()...), forgejo.instance.arrived()...)
	if len(sent) != 0 {
		t.Errorf("a read-only client sent %v, want nothing: the version and run reads a write relies on are refused with it", sent)
	}
}

// A lock or a re-run refused before its version read is recorded and counted
// as a refused request is: one failure line naming the write's method and the
// refusal's diagnostic id, answered unsent, and nothing as the call's cost,
// after a read that cost one.
func TestAGiteaFamilyWriteRefusedBeforeItsVersionIsRecordedAsARefusal(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{
		giteaVersionRoute: forgejoRelease17,
		giteaRunRoute:     `{"id":5,"status":"failure","created":"2026-01-01T00:00:00Z","updated":"2026-01-01T00:00:00Z"}`,
	}, WithMutations(false))
	h.named(true)
	for _, w := range []struct {
		op, method string
		write      func() error
	}{
		{op: "LockIssue", method: http.MethodPut, write: func() error {
			return h.driver.lockIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7}, IssueLock{Reason: LockSpam})
		}},
		{op: "UnlockIssue", method: http.MethodDelete, write: func() error {
			return h.driver.unlockIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7})
		}},
		{op: "RerunFailedRun", method: http.MethodPost, write: func() error {
			return h.driver.rerunFailedRun(t.Context(), giteaTestRef(), RunRef{ID: 5})
		}},
		{op: "RerunFailedChecks", method: http.MethodPost, write: func() error {
			return h.driver.rerunFailedChecks(t.Context(), giteaTestRef(), PRRef{Number: 3}, "")
		}},
	} {
		t.Run(w.op, func(t *testing.T) {
			if _, err := h.client.ReadRun(t.Context(), giteaTestRef(), RunRef{ID: 5}); err != nil || h.client.BudgetState().LastCost == 0 {
				t.Fatalf("Setup: ReadRun = %v, last cost %d, want a read that cost", err, h.client.BudgetState().LastCost)
			}
			h.logs.Reset()
			sent := len(h.instance.arrived())
			fe, ok := errors.AsType[*transport.Failure](w.write())
			if !ok || fe.Code != CodeMutationsDisabled || fe.Dispatch != transport.DispatchUnsent {
				t.Fatalf("%s = %v, want %s answered unsent", w.op, fe, CodeMutationsDisabled)
			}
			var refused []string
			for line := range strings.Lines(h.logs.String()) {
				if strings.Contains(line, "code="+CodeMutationsDisabled) {
					refused = append(refused, line)
				}
			}
			if len(refused) != 1 || !strings.Contains(refused[0], "op="+w.op) || !strings.Contains(refused[0], "method="+w.method) ||
				!strings.Contains(refused[0], "diag_id="+fe.DiagID) {
				t.Errorf("%s logged %q, want one refusal line naming op=%s, method=%s and diag_id=%s", w.op, refused, w.op, w.method, fe.DiagID)
			}
			if cost := h.client.BudgetState().LastCost; cost != 0 {
				t.Errorf("BudgetState().LastCost = %d after the refusal, want 0: nothing was sent", cost)
			}
			if n := len(h.instance.arrived()) - sent; n != 0 {
				t.Errorf("%s sent %d requests, want none", w.op, n)
			}
		})
	}
}

// A capability refusal is answered unsent as a refused request is, and the
// call's cost it publishes is its own: its version read where it made one,
// nothing where it sent nothing, never the cost of the call before it.
func TestAGiteaFamilyCapabilityRefusalIsAnsweredUnsentAtItsOwnCost(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{
		giteaVersionRoute: `{"version":"16.0.5+gitea-1.22.0"}`,
		giteaRunRoute:     `{"id":5,"status":"failure","created":"2026-01-01T00:00:00Z","updated":"2026-01-01T00:00:00Z"}`,
	})
	h.named(true)
	if fe, ok := errors.AsType[*Error](h.client.UnlockIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7})); !ok || fe.Code != CodeCapabilityUnsupported {
		t.Fatalf("Setup: UnlockIssue on Forgejo 16 = %v, want %s after its version read", fe, CodeCapabilityUnsupported)
	}
	if cost := h.client.BudgetState().LastCost; cost != 1 {
		t.Errorf("BudgetState().LastCost = %d after a refusal that read the version, want 1", cost)
	}
	if _, err := h.client.ReadRun(t.Context(), giteaTestRef(), RunRef{ID: 5}); err != nil || h.client.BudgetState().LastCost == 0 {
		t.Fatalf("Setup: ReadRun = %v, last cost %d, want a read that cost", err, h.client.BudgetState().LastCost)
	}
	sent := len(h.instance.arrived())
	fe, ok := errors.AsType[*transport.Failure](h.driver.lockIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7}, IssueLock{Reason: LockSpam}))
	if !ok || fe.Code != CodeCapabilityUnsupported || fe.Dispatch != transport.DispatchUnsent {
		t.Fatalf("LockIssue on Forgejo 16 = %v, want %s answered unsent", fe, CodeCapabilityUnsupported)
	}
	if n := len(h.instance.arrived()) - sent; n != 0 {
		t.Errorf("LockIssue sent %d requests, want none: the version is held", n)
	}
	if cost := h.client.BudgetState().LastCost; cost != 0 {
		t.Errorf("BudgetState().LastCost = %d after the refusal, want 0: nothing was sent", cost)
	}
}

func TestGiteaFamilyCancelPostsItsRoute(t *testing.T) {
	const runs = "POST /api/v1/repos/example/example/actions/runs/5/"
	for _, test := range []struct {
		name, route string
		force       bool
		forgejo     bool
	}{
		{name: "gitea_cancel", route: runs + "cancel"},
		{name: "gitea_force_cancel", route: runs + "force-cancel", force: true},
		{name: "forgejo_cancel", route: runs + "cancel", forgejo: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := giteaNewHarness(t, map[string]string{test.route: `{"id":5,"status":"cancelled"}`})
			h.named(test.forgejo)
			if err := h.client.CancelRun(t.Context(), giteaTestRef(), RunRef{ID: 5}, RunCancel{Force: test.force}); err != nil {
				t.Fatalf("CancelRun = %v, want nil", err)
			}
			if sent := h.instance.arrived(); !slices.Equal(sent, []string{test.route}) {
				t.Errorf("CancelRun sent %v, want [%s] alone", sent, test.route)
			}
		})
	}
	h := giteaNewHarness(t, nil)
	h.named(true)
	err := h.client.CancelRun(t.Context(), giteaTestRef(), RunRef{ID: 5}, RunCancel{Force: true})
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeRequestInvalid || len(h.instance.arrived()) != 0 {
		t.Errorf("a forced cancel on Forgejo = %v, want %s with nothing sent", err, CodeRequestInvalid)
	}
	h = giteaNewAnsweringHarness(t, http.StatusConflict, nil, `{"message":"run is already completed"}`)
	err = h.client.CancelRun(t.Context(), giteaTestRef(), RunRef{ID: 5}, RunCancel{})
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Kind != KindConflict {
		t.Errorf("CancelRun of a finished run on Gitea = %v, want KindConflict", err)
	}
}

func TestARunWriteOfARunWithNoIDSendsNothing(t *testing.T) {
	github := githubNewHarness(t, nil)
	gitlab := gitlabNewHarness(t, nil)
	gitea := giteaNewHarness(t, nil)
	for _, id := range []int64{0, -1} {
		for name, write := range map[string]func() error{
			"github_rerun": func() error { return github.client.RerunFailedRun(t.Context(), githubTestRef(), RunRef{ID: id}) },
			"github_cancel": func() error {
				return github.client.CancelRun(t.Context(), githubTestRef(), RunRef{ID: id}, RunCancel{})
			},
			"gitlab_rerun": func() error {
				return gitlab.client.RerunFailedRun(t.Context(), gitlabRepoRef("group/project"), RunRef{ID: id})
			},
			"gitlab_cancel": func() error {
				return gitlab.client.CancelRun(t.Context(), gitlabRepoRef("group/project"), RunRef{ID: id}, RunCancel{})
			},
			"gitea_rerun":  func() error { return gitea.client.RerunFailedRun(t.Context(), giteaTestRef(), RunRef{ID: id}) },
			"gitea_cancel": func() error { return gitea.client.CancelRun(t.Context(), giteaTestRef(), RunRef{ID: id}, RunCancel{}) },
		} {
			if fe, ok := errors.AsType[*Error](write()); !ok || fe.Code != CodeRepoRefInvalid {
				t.Errorf("%s of run %d = %v, want %s", name, id, fe, CodeRepoRefInvalid)
			}
		}
	}
	if sent := append(append(github.instance.arrived(), gitlab.instance.arrived()...), gitea.instance.arrived()...); len(sent) != 0 {
		t.Errorf("a run write of no run sent %v, want nothing", sent)
	}
}
