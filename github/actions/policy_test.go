package actions_test

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/actions"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

const policyRoute = "/orgs/octo-org/actions/permissions/self-hosted-runners"

func TestSelfHostedPolicyAnswersEachDocumentedSetting(t *testing.T) {
	for raw, want := range map[string]actions.Enabled{
		"all": actions.EnabledAll, "selected": actions.EnabledSelected, "none": actions.EnabledNone,
	} {
		t.Run(raw, func(t *testing.T) {
			c, f := dotCom(t)
			f.Actions.SetSelfHostedPolicy("octo-org", raw)
			if got, err := actions.SelfHostedPolicy(t.Context(), c, "octo-org"); err != nil || got != want {
				t.Errorf("SelfHostedPolicy = (%v, %v), want %v", got, err, want)
			}
		})
	}
}

func TestSelfHostedPolicyCountsASettingOutsideItsTable(t *testing.T) {
	var u unknowns
	c, f := dotCom(t, forgeapi.WithCounters(u.counters()))
	f.Answer("GET "+policyRoute, http.StatusOK, nil, `{"enabled_repositories":"some"}`)
	if got, err := actions.SelfHostedPolicy(t.Context(), c, "octo-org"); err != nil || got != actions.EnabledUnknown {
		t.Errorf("SelfHostedPolicy = (%v, %v), want unknown", got, err)
	}
	if got := u.seen(); !slices.Equal(got, []string{"self-hosted runner policy (rest)"}) {
		t.Errorf("counted %q, want the policy once", got)
	}
}

func TestSetSelfHostedPolicySendsTheSetting(t *testing.T) {
	c, f := dotCom(t)
	f.Actions.SetSelfHostedPolicy("octo-org", "all")
	if err := actions.SetSelfHostedPolicy(t.Context(), c, "octo-org", actions.EnabledSelected); err != nil {
		t.Fatalf("SetSelfHostedPolicy = %v", err)
	}
	if got, _ := f.Actions.SelfHostedPolicy("octo-org"); got != "selected" {
		t.Errorf("policy = %q, want selected", got)
	}
	if sent := mustJSON(t, body(t, f, "PUT "+policyRoute)); sent != `{"enabled_repositories":"selected"}` {
		t.Errorf("sent %s", sent)
	}
	for _, e := range []actions.Enabled{actions.EnabledUnknown, actions.Enabled(9)} {
		err := actions.SetSelfHostedPolicy(t.Context(), c, "octo-org", e)
		if got := asError(t, err); got.Code != forgeapi.CodeRequestInvalid || f.Sent("PUT "+policyRoute) != 1 {
			t.Errorf("SetSelfHostedPolicy(%d) = %q after %d writes, want %q and nothing sent", e, got.Code, f.Sent("PUT "+policyRoute), forgeapi.CodeRequestInvalid)
		}
	}
}

func TestTheSelfHostedRepositoriesAreReadSetAddedAndRemoved(t *testing.T) {
	c, f := dotCom(t, forgeapi.WithMutationInterval(0))
	octocat := forgeapi.Owner{ForgeID: 1, Login: "octocat", Kind: forgeapi.OwnerUser}
	for i, name := range []string{"Hello-World", "Spoon-Knife", "linguist"} {
		f.AddRepo(&githubtest.Repo{ID: int64(1296269 + i), Name: name, Owner: octocat})
	}
	f.Actions.SetSelfHostedPolicy("octo-org", "selected", 1296269)
	if err := actions.SetSelfHostedRepos(t.Context(), c, "octo-org", []int64{1296269, 1296270}); err != nil {
		t.Fatalf("SetSelfHostedRepos = %v", err)
	}
	if err := actions.AddSelfHostedRepo(t.Context(), c, "octo-org", 1296271); err != nil {
		t.Fatalf("AddSelfHostedRepo = %v", err)
	}
	if err := actions.RemoveSelfHostedRepo(t.Context(), c, "octo-org", 1296269); err != nil {
		t.Fatalf("RemoveSelfHostedRepo = %v", err)
	}
	all, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Repository], error) {
		return actions.ListSelfHostedRepos(ctx, c, "octo-org", opts...)
	}, func(r forgeapi.Repository) int64 { return r.ForgeID }, forgeapi.WithPageBound(1))
	if err != nil || len(all) != 2 || all[0].Ref.Selector != "octocat/Spoon-Knife" || all[1].Ref.Selector != "octocat/linguist" {
		t.Errorf("ListAll = (%+v, %v), want Spoon-Knife and linguist", all, err)
	}
	if sent := mustJSON(t, body(t, f, "PUT "+policyRoute+"/repositories")); sent != `{"selected_repository_ids":[1296269,1296270]}` {
		t.Errorf("sent %s, want the whole set", sent)
	}
	if f.Sent("PUT "+policyRoute+"/repositories/1296271") != 1 || f.Sent("DELETE "+policyRoute+"/repositories/1296269") != 1 {
		t.Errorf("sent %v, want one add and one remove", f.Requests())
	}
	for name, call := range map[string]func() error{
		"no_org":    func() error { return actions.SetSelfHostedRepos(t.Context(), c, "", nil) },
		"bad_id":    func() error { return actions.SetSelfHostedRepos(t.Context(), c, "octo-org", []int64{-3}) },
		"add_zero":  func() error { return actions.AddSelfHostedRepo(t.Context(), c, "octo-org", 0) },
		"list_none": func() error { _, err := actions.ListSelfHostedRepos(t.Context(), c, ""); return err },
	} {
		if e := asError(t, call()); e.Code != forgeapi.CodeRequestInvalid {
			t.Errorf("%s = %q, want %q", name, e.Code, forgeapi.CodeRequestInvalid)
		}
	}
}

// TestTheSelfHostedPolicyIsServedFromGHES319 holds the policy rows' floor:
// GitHub's Enterprise Server descriptions list the routes from 3.19
// (https://docs.github.com/en/enterprise-server@3.19/rest/actions/permissions).
func TestTheSelfHostedPolicyIsServedFromGHES319(t *testing.T) {
	for _, c := range []struct {
		version string
		served  bool
	}{{"3.18.4", false}, {"3.19.0", true}} {
		t.Run(c.version, func(t *testing.T) {
			f := githubtest.New(t, forgeapi.ProductGHES)
			f.SetInstalledVersion(c.version)
			f.Actions.SetSelfHostedPolicy("octo-org", "none")
			client := f.Client(t, token)
			got, err := actions.SelfHostedPolicy(t.Context(), client, "octo-org")
			if c.served {
				if err != nil || got != actions.EnabledNone {
					t.Errorf("SelfHostedPolicy = (%v, %v), want none", got, err)
				}
				return
			}
			if e := asError(t, err); e.Kind != forgeapi.KindUnsupported || e.Code != forgeapi.CodeCapabilityUnsupported || e.Evidence.Floor != "3.19" {
				t.Errorf("SelfHostedPolicy = (%v, %q, floor %q), want unsupported below 3.19", e.Kind, e.Code, e.Evidence.Floor)
			}
			if f.Sent("GET "+policyRoute) != 0 {
				t.Errorf("sent %v, want nothing of the policy's own", f.Requests())
			}
			if s, _ := actions.Offered(client, actions.FeatureSelfHostedPolicy); s != forgeapi.SupportNo {
				t.Errorf("Offered = %v, want no below the floor", s)
			}
		})
	}
}
