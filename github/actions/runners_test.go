package actions_test

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/actions"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

const (
	repoRunners = "GET /repos/octocat/Hello-World/actions/runners"
	orgRunners  = "GET /orgs/octo-org/actions/runners"
)

var (
	repoScope = actions.RepoScope(helloWorld)
	orgScope  = actions.OrgScope("octo-org")
)

// mbp is the runner of GitHub's "Get a self-hosted runner" example.
func mbp() *githubtest.Runner {
	return &githubtest.Runner{
		ID: 23, Name: "MBP", OS: "macos", Status: "online", Busy: true, Version: "2.323.0",
		Labels: []githubtest.RunnerLabel{
			{ID: 5, Name: "self-hosted", Type: "read-only"},
			{ID: 7, Name: "X64", Type: "read-only"},
			{ID: 20, Name: "macOS", Type: "read-only"},
			{ID: 21, Name: "no-gpu", Type: "custom"},
		},
	}
}

var mbpLabels = []actions.Label{
	{ID: 5, Name: "self-hosted", Kind: actions.LabelReadOnly},
	{ID: 7, Name: "X64", Kind: actions.LabelReadOnly},
	{ID: 20, Name: "macOS", Kind: actions.LabelReadOnly},
	{ID: 21, Name: "no-gpu", Kind: actions.LabelCustom},
}

func TestReadRunnerAnswersTheDocumentedRunnerInEitherScope(t *testing.T) {
	for _, c := range []struct {
		scope actions.Scope
		key   string
		route string
	}{
		{repoScope, "octocat/Hello-World", repoRunners + "/23"},
		{orgScope, "octo-org", orgRunners + "/23"},
	} {
		t.Run(c.key, func(t *testing.T) {
			client, f := dotCom(t)
			f.Actions.AddRunner(c.key, mbp())
			got, err := actions.ReadRunner(t.Context(), client, c.scope, 23)
			if err != nil || got.ID != 23 || got.Name != "MBP" || got.OS != "macos" || got.Status != "online" || !got.Online ||
				!got.Busy || got.Ephemeral || got.Version != "2.323.0" || !slices.Equal(got.Labels, mbpLabels) {
				t.Errorf("ReadRunner = (%+v, %v), want the documented runner", got, err)
			}
			if f.Sent(c.route) != 1 {
				t.Errorf("sent %v, want one %s", f.Requests(), c.route)
			}
		})
	}
}

func TestReadRunnerTellsAGoneRunnerFromAScopeTheTokenCannotSee(t *testing.T) {
	t.Run("gone", func(t *testing.T) {
		c, f := dotCom(t)
		f.Actions.AddRunner("octo-org", mbp())
		_, err := actions.ReadRunner(t.Context(), c, orgScope, 99)
		if e := asError(t, err); e.Kind != forgeapi.KindNotFound || e.Code != forgeapi.CodeGone {
			t.Errorf("ReadRunner = (%v, %q), want not found, %q", e.Kind, e.Code, forgeapi.CodeGone)
		}
		probe := f.Requests()[len(f.Requests())-1]
		if q, _ := url.ParseQuery(probe.Query); probe.Route != orgRunners || q.Get("per_page") != "1" || f.Sent(orgRunners+"/99") != 1 {
			t.Errorf("sent %v, want the runner read, then one one-row list read", f.Requests())
		}
	})
	t.Run("scope_not_visible", func(t *testing.T) {
		c, f := dotCom(t)
		_, err := actions.ReadRunner(t.Context(), c, repoScope, 23)
		if e := asError(t, err); e.Kind != forgeapi.KindNotFound || e.Code != forgeapi.CodeScopeNotVisible {
			t.Errorf("ReadRunner = (%v, %q), want not found, %q", e.Kind, e.Code, forgeapi.CodeScopeNotVisible)
		}
		if f.Sent(repoRunners+"/23") != 1 || f.Sent(repoRunners) != 1 {
			t.Errorf("sent %v, want one runner read and one list read", f.Requests())
		}
	})
}

func TestListRunnersAnswersTheDocumentedPage(t *testing.T) {
	var u unknowns
	c, f := dotCom(t, forgeapi.WithCounters(u.counters()))
	f.Actions.AddRunner("octo-org", &githubtest.Runner{
		ID: 23, Name: "linux_runner", OS: "linux", Status: "online", Busy: true, Version: "2.323.0",
		Labels: []githubtest.RunnerLabel{{ID: 5, Name: "self-hosted", Type: "read-only"}, {ID: 7, Name: "X64", Type: "read-only"}, {ID: 11, Name: "Linux", Type: "read-only"}},
	})
	f.Actions.AddRunner("octo-org", &githubtest.Runner{
		ID: 24, Name: "mac_runner", OS: "macos", Status: "offline", Version: "2.323.0",
		Labels: []githubtest.RunnerLabel{{ID: 21, Name: "no-gpu", Type: "custom"}, {ID: 22, Name: "odd", Type: "brand_new"}},
	})
	all, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[actions.Runner], error) {
		return actions.ListRunners(ctx, c, orgScope, opts...)
	}, func(r actions.Runner) int64 { return r.ID }, forgeapi.WithPageBound(1))
	if err != nil || len(all) != 2 {
		t.Fatalf("ListAll = (%+v, %v), want both runners", all, err)
	}
	if all[0].Status != "online" || !all[0].Online || all[1].Status != "offline" || all[1].Online {
		t.Errorf("statuses = (%q %t, %q %t), want online and offline", all[0].Status, all[0].Online, all[1].Status, all[1].Online)
	}
	if got := all[1].Labels; len(got) != 2 || got[0].Kind != actions.LabelCustom || got[1].Kind != actions.LabelUnknown {
		t.Errorf("labels = %+v, want custom, then unknown", got)
	}
	if got := u.seen(); !slices.Equal(got, []string{"runner label type (rest)"}) {
		t.Errorf("counted %q, want the label type once", got)
	}
	if n := f.Sent(orgRunners); n != 2 {
		t.Errorf("sent %d list reads, want 2 pages", n)
	}
}

func TestDeleteRunnerReadsARunnerAlreadyRemovedAsRemoved(t *testing.T) {
	c, f := dotCom(t, forgeapi.WithMutationInterval(0))
	f.Actions.AddRunner("octo-org", mbp())
	for range 2 {
		if err := actions.DeleteRunner(t.Context(), c, orgScope, 23); err != nil {
			t.Errorf("DeleteRunner = %v, want nil", err)
		}
	}
	if _, held := f.Actions.Runner("octo-org", 23); held || f.Sent("DELETE /orgs/octo-org/actions/runners/23") != 2 {
		t.Errorf("runner held %t after %d deletes, want removed after one delete each", held, f.Sent("DELETE /orgs/octo-org/actions/runners/23"))
	}
}

// TestARunnerWriteAnswered5xxIsSentOnce holds a write to the base's rule:
// a 5xx may follow a write GitHub carried out, so the library never sends
// it again and its attempt's result is unknown; whether to try again is the
// caller's, from the error's status.
func TestARunnerWriteAnswered5xxIsSentOnce(t *testing.T) {
	var results []forgeapi.Result
	c, f := dotCom(t, forgeapi.WithRetries(2), forgeapi.WithAttemptHook(forgeapi.AttemptHook{
		After: func(_ context.Context, _ forgeapi.Attempt, ans forgeapi.Answer) {
			results = append(results, ans.Result)
		},
	}))
	f.Answer("DELETE /orgs/octo-org/actions/runners/23", http.StatusBadGateway, nil, `{"message":"Bad Gateway"}`)
	err := actions.DeleteRunner(t.Context(), c, orgScope, 23)
	if e := asError(t, err); e.Status != http.StatusBadGateway || e.Kind != forgeapi.KindUpstream {
		t.Errorf("DeleteRunner = (%v, status %d), want the 502, upstream", e.Kind, e.Status)
	}
	if n := f.Sent("DELETE /orgs/octo-org/actions/runners/23"); n != 1 {
		t.Errorf("sent %d deletes, want 1", n)
	}
	if len(results) == 0 || results[len(results)-1] != forgeapi.ResultUnknown {
		t.Errorf("attempt results = %v, want the delete's unknown", results)
	}
}

func TestTheLabelWritesAnswerTheLabelsGitHubSendsBack(t *testing.T) {
	const labels = "/actions/runners/23/labels"
	c, f := dotCom(t, forgeapi.WithMutationInterval(0))
	f.Actions.AddRunner("octocat/Hello-World", mbp())
	readOnly := mbpLabels[:3]
	names := func(ls []actions.Label) []string {
		var out []string
		for _, l := range ls {
			out = append(out, l.Name)
		}
		return out
	}
	last := func() githubtest.Request { return f.Requests()[len(f.Requests())-1] }

	got, err := actions.AddRunnerLabels(t.Context(), c, repoScope, 23, []string{"gpu", "accelerated"})
	if want := []string{"self-hosted", "X64", "macOS", "no-gpu", "gpu", "accelerated"}; err != nil || !slices.Equal(names(got), want) {
		t.Errorf("AddRunnerLabels = (%v, %v), want %v", names(got), err, want)
	}
	if r := last(); r.Route != "POST /repos/octocat/Hello-World"+labels || r.Body != `{"labels":["gpu","accelerated"]}` {
		t.Errorf("sent %s %s, want the labels body", r.Route, r.Body)
	}

	got, err = actions.RemoveRunnerLabel(t.Context(), c, repoScope, 23, "gpu")
	if want := []string{"self-hosted", "X64", "macOS", "no-gpu", "accelerated"}; err != nil || !slices.Equal(names(got), want) {
		t.Errorf("RemoveRunnerLabel = (%v, %v), want %v", names(got), err, want)
	}
	if r := last(); r.Route != "DELETE /repos/octocat/Hello-World"+labels+"/gpu" {
		t.Errorf("sent %s, want the label's own route", r.Route)
	}

	got, err = actions.RemoveCustomRunnerLabels(t.Context(), c, repoScope, 23)
	if err != nil || !slices.Equal(got, readOnly) {
		t.Errorf("RemoveCustomRunnerLabels = (%+v, %v), want the read-only labels", got, err)
	}
	if r := last(); r.Route != "DELETE /repos/octocat/Hello-World"+labels || r.Body != "" {
		t.Errorf("sent %s with body %q, want no body", r.Route, r.Body)
	}

	got, err = actions.SetRunnerLabels(t.Context(), c, repoScope, 23, []string{"arm"})
	if want := []string{"self-hosted", "X64", "macOS", "arm"}; err != nil || !slices.Equal(names(got), want) {
		t.Errorf("SetRunnerLabels = (%v, %v), want %v", names(got), err, want)
	}
	got, err = actions.SetRunnerLabels(t.Context(), c, repoScope, 23, nil)
	if err != nil || !slices.Equal(got, readOnly) {
		t.Errorf("SetRunnerLabels(nil) = (%+v, %v), want the read-only labels", got, err)
	}
	if r := last(); r.Route != "PUT /repos/octocat/Hello-World"+labels || r.Body != `{"labels":[]}` {
		t.Errorf("sent %s %s, want an empty labels list", r.Route, r.Body)
	}
}

func TestTheRunnerFunctionsRefuseAnInputTheyCannotSend(t *testing.T) {
	c, f := dotCom(t)
	ctx := t.Context()
	for name, call := range map[string]func() error{
		"a_zero_scope": func() error { _, err := actions.ReadRunner(ctx, c, actions.Scope{}, 23); return err },
		"a_runner_id_not_positive": func() error {
			_, err := actions.ReadRunner(ctx, c, orgScope, 0)
			return err
		},
		"no_label_to_add": func() error {
			_, err := actions.AddRunnerLabels(ctx, c, orgScope, 23, nil)
			return err
		},
		"a_list_in_a_zero_scope": func() error {
			_, err := actions.ListRunners(ctx, c, actions.Scope{})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if e := asError(t, call()); e.Code != forgeapi.CodeRequestInvalid {
				t.Errorf("= %q, want %q", e.Code, forgeapi.CodeRequestInvalid)
			}
		})
	}
	if e := asError(t, actions.DeleteRunner(ctx, c, actions.RepoScope(forgeapi.RepoRef{Selector: "a/b/c"}), 1)); e.Code != forgeapi.CodeRepoRefInvalid {
		t.Errorf("DeleteRunner on a bad reference = %q, want %q", e.Code, forgeapi.CodeRepoRefInvalid)
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("sent %d requests, want none", n)
	}
}
