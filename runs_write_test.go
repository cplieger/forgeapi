package forgeapi

import (
	"errors"
	"net/http"
	"slices"
	"testing"
)

// The expected values in this file are each forge's run writes at its pin:
// GitHub's "Re-run failed jobs from a workflow run" (201), "Cancel a workflow
// run" and "Force cancel a workflow run" (202, 409 on a finished run) at API
// version 2026-03-10; GitLab's lib/api/ci/pipelines.rb at v19.6.3-ee
// (:446 POST :id/pipelines/:pipeline_id/retry, its 409 for a retry in
// flight; :475 POST :id/pipelines/:pipeline_id/cancel); Gitea's
// routers/api/v1/api.go (v1.27.3:1352-1353 rerun and rerun-failed-jobs;
// v28.4.0:1427-1428 cancel and force-cancel) and
// routers/api/v1/repo/actions_run.go:142-143 at v28.4.0 (409 on a finished
// run); Forgejo's routers/api/v1/api.go:943-944 at v17.0.3 (cancel, rerun)
// and routers/api/v1/repo/action.go:1167-1237 (RerunActionRun reruns any
// finished run).

// The re-run routes each product's API document declares, as gitea.com's
// 29.0.0+dev document and codeberg.org's 17.0.0 document spell them.
const (
	giteaFailedJobsPath = `"/repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs":{"post":{"operationId":"rerunFailedWorkflowRun"}}`
	giteaWholeRunPath   = `"/repos/{owner}/{repo}/actions/runs/{run}/rerun":{"post":{"operationId":"rerunWorkflowRun"}}`
	forgejoWholeRunPath = `"/repos/{owner}/{repo}/actions/runs/{run_id}/rerun":{"post":{"operationId":"RerunActionRun"}}`
	forgejoJobRerunPath = `"/repos/{owner}/{repo}/actions/jobs/{job_id}/rerun":{"post":{"operationId":"repoRerunActionJob"}}`
	// forgejoFailedJobsPath is the failed-jobs route a Forgejo release would
	// declare were it to add one, under Forgejo's own {run_id}.
	forgejoFailedJobsPath = `"/repos/{owner}/{repo}/actions/runs/{run_id}/rerun-failed-jobs":{"post":{}}`
	giteaSwaggerRoute     = "GET /swagger.v1.json"
	giteaRunRoute         = "GET /api/v1/repos/example/example/actions/runs/5"
)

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

// The failed-jobs route is taken wherever the document declares it, Forgejo's
// exact whole-run route where it declares that alone, and no other: Gitea's
// whole-run route and Forgejo's per-job route are never read as a re-run of
// what failed.
func TestGiteaFamilyRerunTakesTheRouteTheDocumentDeclares(t *testing.T) {
	for _, test := range []struct {
		name, title, paths, route string
		forgejo                   bool
	}{
		{name: "gitea_both", title: "Gitea API", paths: giteaFailedJobsPath + "," + giteaWholeRunPath, route: "rerun-failed-jobs"},
		{name: "gitea_whole_run_alone", title: "Gitea API", paths: giteaWholeRunPath},
		{name: "forgejo_17", title: "Forgejo API", paths: forgejoWholeRunPath + "," + forgejoJobRerunPath, route: "rerun", forgejo: true},
		{name: "forgejo_declaring_failed_jobs", title: "Forgejo API", paths: forgejoWholeRunPath + "," + forgejoFailedJobsPath, route: "rerun-failed-jobs", forgejo: true},
		{name: "forgejo_job_route_alone", title: "Forgejo API", paths: forgejoJobRerunPath, forgejo: true},
		{name: "forgejo_16", title: "Forgejo API", paths: `"/repos/{owner}/{repo}/actions/runs":{"get":{}}`, forgejo: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			post := "POST /api/v1/repos/example/example/actions/runs/5/" + test.route
			h := giteaNewHarness(t, map[string]string{
				giteaSwaggerRoute: `{"info":{"title":"` + test.title + `"},"paths":{` + test.paths + `}}`,
				giteaRunRoute:     `{"id":5,"status":"failure"}`,
				post:              "",
			})
			h.driver.forgejo = test.forgejo
			err := h.client.RerunFailedRun(t.Context(), giteaTestRef(), RunRef{ID: 5})
			sent := h.instance.arrived()
			if test.route == "" {
				fe, ok := errors.AsType[*Error](err)
				if !ok || fe.Code != CodeCapabilityUnsupported || fe.Capability != CapRerunChecks {
					t.Errorf("RerunFailedRun = %v, want %s on %s", err, CodeCapabilityUnsupported, CapRerunChecks)
				}
				if !slices.Equal(sent, []string{giteaSwaggerRoute}) {
					t.Errorf("RerunFailedRun sent %v, want the document read alone", sent)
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
				giteaSwaggerRoute: `{"info":{"title":"Forgejo API"},"paths":{` + forgejoWholeRunPath + `}}`,
				giteaRunRoute:     test.run,
				post:              "",
			})
			h.driver.forgejo = true
			err := h.client.RerunFailedRun(t.Context(), giteaTestRef(), RunRef{ID: 5})
			sent := h.instance.arrived()
			if test.rerun {
				if err != nil || !slices.Equal(sent, []string{giteaSwaggerRoute, giteaRunRoute, post}) {
					t.Errorf("RerunFailedRun = %v after %v, want nil after the document, the run read and %s", err, sent, post)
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
		giteaSwaggerRoute: `{"info":{"title":"Forgejo API"},"paths":{` + forgejoWholeRunPath + `}}`,
		giteaRunRoute:     `{"id":5,"status":"failure"}`,
	}, WithMutations(false))
	forgejo.driver.forgejo = true
	if _, err := forgejo.driver.resolveSwagger(t.Context(), "Open"); err != nil {
		t.Fatalf("Setup: reading the API document: %v", err)
	}
	held := len(forgejo.instance.arrived())
	for name, write := range map[string]func() error{
		"github": func() error { return github.client.RerunFailedRun(t.Context(), githubTestRef(), RunRef{ID: 5}) },
		"gitlab": func() error {
			return gitlab.client.RerunFailedRun(t.Context(), gitlabRepoRef("group/project"), RunRef{ID: 5})
		},
		"forgejo": func() error { return forgejo.client.RerunFailedRun(t.Context(), giteaTestRef(), RunRef{ID: 5}) },
	} {
		t.Run(name, func(t *testing.T) {
			if fe, ok := errors.AsType[*Error](write()); !ok || fe.Code != CodeMutationsDisabled {
				t.Errorf("RerunFailedRun on a read-only client = %v, want %s", fe, CodeMutationsDisabled)
			}
		})
	}
	sent := append(append(slices.DeleteFunc(github.instance.arrived(), func(r string) bool { return r == githubVersionsRoute }),
		gitlab.instance.arrived()...), forgejo.instance.arrived()[held:]...)
	if len(sent) != 0 {
		t.Errorf("a read-only client sent %v, want nothing: the run read a re-run relies on is refused with it", sent)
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
			h.driver.forgejo = test.forgejo
			if err := h.client.CancelRun(t.Context(), giteaTestRef(), RunRef{ID: 5}, RunCancel{Force: test.force}); err != nil {
				t.Fatalf("CancelRun = %v, want nil", err)
			}
			if sent := h.instance.arrived(); !slices.Equal(sent, []string{test.route}) {
				t.Errorf("CancelRun sent %v, want [%s] alone", sent, test.route)
			}
		})
	}
	h := giteaNewHarness(t, nil)
	h.driver.forgejo = true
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
