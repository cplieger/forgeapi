package actions_test

import (
	"context"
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

func TestTheRunnerFunctionsRefuseAnInputTheyCannotSend(t *testing.T) {
	c, f := dotCom(t)
	ctx := t.Context()
	for name, call := range map[string]func() error{
		"a_zero_scope": func() error { _, err := actions.ReadRunner(ctx, c, actions.Scope{}, 23); return err },
		"a_runner_id_not_positive": func() error {
			_, err := actions.ReadRunner(ctx, c, orgScope, 0)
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
	_, err := actions.ReadRunner(ctx, c, actions.RepoScope(forgeapi.RepoRef{Selector: "a/b/c"}), 1)
	if e := asError(t, err); e.Code != forgeapi.CodeRepoRefInvalid {
		t.Errorf("ReadRunner on a bad reference = %q, want %q", e.Code, forgeapi.CodeRepoRefInvalid)
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("sent %d requests, want none", n)
	}
}
