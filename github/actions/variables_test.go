package actions_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/actions"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// Expected values: GitHub's REST page "Variables" and the examples its REST
// description gives "Get a repository variable", "List repository
// variables" and "Get an organization variable"
// (https://docs.github.com/en/rest/actions/variables).

const (
	repoVariables = "/repos/octocat/Hello-World/actions/variables"
	orgVariables  = "/orgs/octo-org/actions/variables"
	envVariables  = "/repos/octocat/Hello-World/environments/production/variables"
)

var (
	repoScopeVars = actions.RepoVariables(helloWorld)
	orgScopeVars  = actions.OrgVariables("octo-org")
	envScopeVars  = actions.EnvVariables(helloWorld, "production")
	repoVars      = &repoScopeVars
	orgVars       = &orgScopeVars
	envVars       = &envScopeVars
)

func stampAt(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func TestReadVariableDecodesTheDocumentedVariableInEveryScope(t *testing.T) {
	for _, c := range []struct {
		scope *actions.VariableScope
		key   string
		route string
	}{
		{repoVars, "octocat/Hello-World", repoVariables},
		{orgVars, "octo-org", orgVariables},
		{envVars, githubtest.EnvScope("octocat/Hello-World", "production"), envVariables},
	} {
		t.Run(c.route, func(t *testing.T) {
			client, f := dotCom(t)
			f.Actions.SetVariable(c.key, &githubtest.Variable{
				Name: "USERNAME", Value: "octocat",
				CreatedAt: stampAt(t, "2021-08-10T14:59:22Z"), UpdatedAt: stampAt(t, "2022-01-10T14:59:22Z"),
			})
			got, found, err := actions.ReadVariable(t.Context(), client, c.scope, "USERNAME")
			want := actions.Variable{
				Name: "USERNAME", Value: "octocat",
				CreatedAt: stampAt(t, "2021-08-10T14:59:22Z"), UpdatedAt: stampAt(t, "2022-01-10T14:59:22Z"),
			}
			if err != nil || !found || got != want {
				t.Errorf("ReadVariable = (%+v, %v, %v), want the documented variable", got, found, err)
			}
			if f.Sent("GET "+c.route+"/USERNAME") != 1 {
				t.Errorf("sent %v, want one read of %s", f.Requests(), c.route)
			}
		})
	}
}

// GitHub's environment routes take the name URL-encoded, "any slashes in the
// name must be replaced with %2F"
// (https://docs.github.com/en/rest/actions/variables#get-an-environment-variable).
func TestAnEnvironmentsNameIsSentPercentEscaped(t *testing.T) {
	client, f := dotCom(t)
	f.Actions.SetVariable(githubtest.EnvScope("octocat/Hello-World", "review/pr 12"), &githubtest.Variable{Name: "USERNAME", Value: "octocat"})
	env := actions.EnvVariables(helloWorld, "review/pr 12")
	got, found, err := actions.ReadVariable(t.Context(), client, &env, "USERNAME")
	if err != nil || !found || got.Value != "octocat" {
		t.Errorf("ReadVariable = (%+v, %v, %v), want the environment's variable", got, found, err)
	}
	if n := f.Sent("GET /repos/octocat/Hello-World/environments/review%2Fpr%2012/variables/USERNAME"); n != 1 {
		t.Errorf("sent %v, want one read with the name escaped", f.Requests())
	}
	sent := len(f.Requests())
	walkingUp := actions.EnvVariables(helloWorld, "review/../prod")
	if _, _, err := actions.ReadVariable(t.Context(), client, &walkingUp, "USERNAME"); asError(t, err).Code != forgeapi.CodeRepoRefInvalid {
		t.Errorf("ReadVariable(review/../prod) = %v, want %q", err, forgeapi.CodeRepoRefInvalid)
	}
	if got := f.Requests()[sent:]; len(got) != 0 {
		t.Errorf("the refused read sent %v, want nothing", got)
	}
}

func TestReadVariableAnswersAnOrganizationVariablesVisibility(t *testing.T) {
	client, f := dotCom(t)
	f.Actions.SetVariable("octo-org", &githubtest.Variable{
		Name: "USERNAME", Value: "octocat", Visibility: "selected",
		CreatedAt: stampAt(t, "2019-08-10T14:59:22Z"), UpdatedAt: stampAt(t, "2020-01-10T14:59:22Z"),
	})
	got, _, err := actions.ReadVariable(t.Context(), client, orgVars, "USERNAME")
	if err != nil || got.Visibility != actions.VisibilitySelected || got.Value != "octocat" {
		t.Errorf("ReadVariable = (%+v, %v), want the selected variable", got, err)
	}
}

func TestReadVariableAnswersAnUnsetVariableNotFound(t *testing.T) {
	client, f := dotCom(t)
	got, found, err := actions.ReadVariable(t.Context(), client, repoVars, "MISSING")
	if err != nil || found || got != (actions.Variable{}) {
		t.Errorf("ReadVariable = (%+v, %v, %v), want not found and no error", got, found, err)
	}
	if f.Sent("GET "+repoVariables+"/MISSING") != 1 {
		t.Errorf("sent %v, want one read", f.Requests())
	}
}

// TestListVariablesWalksThirtyRowPages holds the lists' "max 30" per_page:
// a full page holds 30, so the walk continues past it.
func TestListVariablesWalksThirtyRowPages(t *testing.T) {
	client, f := dotCom(t)
	for i := range 31 {
		f.Actions.SetVariable("octocat/Hello-World", &githubtest.Variable{Name: "V" + strconv.Itoa(i), Value: "x"})
	}
	all, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[actions.Variable], error) {
		return actions.ListVariables(ctx, client, repoVars, opts...)
	}, func(v actions.Variable) string { return v.Name })
	if err != nil || len(all) != 31 {
		t.Fatalf("ListAll = (%d rows, %v), want 31", len(all), err)
	}
	for _, r := range f.Requests() {
		if r.Route == "GET "+repoVariables {
			if q, _ := url.ParseQuery(r.Query); q.Get("per_page") != "30" {
				t.Errorf("per_page = %q, want 30", q.Get("per_page"))
			}
		}
	}
	if f.Sent("GET "+repoVariables) != 2 {
		t.Errorf("sent %d pages, want 2", f.Sent("GET "+repoVariables))
	}
}

func TestListVariablesAnswersTheDocumentedPage(t *testing.T) {
	client, f := dotCom(t)
	f.Actions.SetVariable("octocat/Hello-World", &githubtest.Variable{
		Name: "USERNAME", Value: "octocat", CreatedAt: stampAt(t, "2019-08-10T14:59:22Z"), UpdatedAt: stampAt(t, "2020-01-10T14:59:22Z"),
	})
	f.Actions.SetVariable("octocat/Hello-World", &githubtest.Variable{
		Name: "EMAIL", Value: "octocat@github.com", CreatedAt: stampAt(t, "2020-01-10T10:59:22Z"), UpdatedAt: stampAt(t, "2020-01-11T11:59:22Z"),
	})
	page, err := actions.ListVariables(t.Context(), client, repoVars)
	if err != nil || len(page.Items) != 2 || page.Total == nil || *page.Total != 2 || page.Next != "" {
		t.Fatalf("ListVariables = (%+v, %v), want the two documented variables", page, err)
	}
	if got := page.Items[1]; got.Name != "EMAIL" || got.Value != "octocat@github.com" || !got.CreatedAt.Equal(stampAt(t, "2020-01-10T10:59:22Z")) {
		t.Errorf("second = %+v, want EMAIL", got)
	}
}

// attempts records each attempt's operation and result.
type attempts struct{ before, after []string }

func (a *attempts) hook() forgeapi.Option {
	return forgeapi.WithAttemptHook(forgeapi.AttemptHook{
		Before: func(_ context.Context, at forgeapi.Attempt) error {
			a.before = append(a.before, at.Op)
			return nil
		},
		After: func(_ context.Context, at forgeapi.Attempt, _ forgeapi.Answer) { a.after = append(a.after, at.Op) },
	})
}

func TestSetVariableUpdatesAHeldVariableWithOnePatch(t *testing.T) {
	var seen attempts
	client, f := dotCom(t, seen.hook())
	f.Actions.SetVariable("octocat/Hello-World", &githubtest.Variable{Name: "USERNAME", Value: "old"})
	if err := actions.SetVariable(t.Context(), client, repoVars, &actions.VariableValue{Name: "USERNAME", Value: "octocat"}); err != nil {
		t.Fatalf("SetVariable = %v", err)
	}
	if v, _ := f.Actions.Variable("octocat/Hello-World", "USERNAME"); v.Value != "octocat" {
		t.Errorf("held = %+v, want octocat", v)
	}
	if got := body(t, f, "PATCH "+repoVariables+"/USERNAME"); mustJSON(t, got) != `{"name":"USERNAME","value":"octocat"}` {
		t.Errorf("PATCH body = %s", mustJSON(t, got))
	}
	if f.Sent("POST "+repoVariables) != 0 || f.Sent("PATCH "+repoVariables+"/USERNAME") != 1 || !once(&seen, f) {
		t.Errorf("sent %v, attempts %v, want one PATCH", f.Requests(), seen.after)
	}
}

// once reports whether every request f answered was one attempt seen
// once by both of seen's hooks.
func once(seen *attempts, f *githubtest.Fake) bool {
	return len(seen.before) == len(f.Requests()) && len(seen.after) == len(f.Requests())
}

func TestSetVariableCreatesAnUnsetVariableWithOnePost(t *testing.T) {
	var seen attempts
	client, f := dotCom(t, seen.hook())
	if err := actions.SetVariable(t.Context(), client, envVars, &actions.VariableValue{Name: "USERNAME", Value: "octocat"}); err != nil {
		t.Fatalf("SetVariable = %v", err)
	}
	if v, ok := f.Actions.Variable(githubtest.EnvScope("octocat/Hello-World", "production"), "USERNAME"); !ok || v.Value != "octocat" {
		t.Errorf("held = (%+v, %v), want created", v, ok)
	}
	if f.Sent("PATCH "+envVariables+"/USERNAME") != 1 || f.Sent("POST "+envVariables) != 1 {
		t.Errorf("sent %v, want the PATCH, then one POST", f.Requests())
	}
	if !once(&seen, f) {
		t.Errorf("attempts before %v after %v, want two writes each seen once", seen.before, seen.after)
	}
}

func TestSetVariableSendsAnOrganizationVariableWhole(t *testing.T) {
	client, f := dotCom(t)
	err := actions.SetVariable(t.Context(), client, orgVars, &actions.VariableValue{
		Name: "USERNAME", Value: "octocat", Visibility: actions.VisibilitySelected, RepoIDs: []int64{1296269},
	})
	if err != nil {
		t.Fatalf("SetVariable = %v", err)
	}
	want := `{"name":"USERNAME","selected_repository_ids":[1296269],"value":"octocat","visibility":"selected"}`
	if got := mustJSON(t, body(t, f, "POST "+orgVariables)); got != want {
		t.Errorf("POST body = %s, want %s", got, want)
	}
	if got := mustJSON(t, body(t, f, "PATCH "+orgVariables+"/USERNAME")); got != want {
		t.Errorf("PATCH body = %s, want %s", got, want)
	}
	err = actions.SetVariable(t.Context(), client, orgVars, &actions.VariableValue{Name: "USERNAME", Value: "x", Visibility: actions.VisibilitySelected})
	if got := mustJSON(t, body(t, f, "PATCH "+orgVariables+"/USERNAME")); err != nil || got != `{"name":"USERNAME","selected_repository_ids":[],"value":"x","visibility":"selected"}` {
		t.Errorf("PATCH body = (%s, %v), want an empty repository set", got, err)
	}
}

// TestSetVariableAnswersACreateRaceAsAConflict: GitHub refuses a POST for a
// name held, 409, which the call does not resend.
func TestSetVariableAnswersACreateRaceAsAConflict(t *testing.T) {
	client, f := dotCom(t)
	f.Answer("PATCH "+repoVariables+"/USERNAME", http.StatusNotFound, nil, `{"message":"Not Found"}`)
	f.Actions.SetVariable("octocat/Hello-World", &githubtest.Variable{Name: "USERNAME", Value: "raced"})
	err := actions.SetVariable(t.Context(), client, repoVars, &actions.VariableValue{Name: "USERNAME", Value: "octocat"})
	if e := asError(t, err); e.Kind != forgeapi.KindConflict || e.Status != http.StatusConflict {
		t.Errorf("SetVariable = (%v, %d), want conflict", e.Kind, e.Status)
	}
	if f.Sent("POST "+repoVariables) != 1 {
		t.Errorf("sent %v, want one POST", f.Requests())
	}
}

func TestDeleteVariableSendsOneDeleteAndReadsAGoneVariableAsDeleted(t *testing.T) {
	var seen attempts
	client, f := dotCom(t, seen.hook())
	f.Actions.SetVariable("octo-org", &githubtest.Variable{Name: "USERNAME", Value: "octocat", Visibility: "all"})
	for range 2 {
		if err := actions.DeleteVariable(t.Context(), client, orgVars, "USERNAME"); err != nil {
			t.Errorf("DeleteVariable = %v, want nil", err)
		}
	}
	if _, ok := f.Actions.Variable("octo-org", "USERNAME"); ok {
		t.Error("variable still held")
	}
	if f.Sent("DELETE "+orgVariables+"/USERNAME") != 2 || !once(&seen, f) || f.Sent("GET "+orgVariables+"/USERNAME") != 0 {
		t.Errorf("sent %v, want one DELETE a call and no read", f.Requests())
	}
}

func TestAnOrganizationVariablesRepositoriesAreReadAndSetWhole(t *testing.T) {
	client, f := dotCom(t)
	f.AddRepo(&githubtest.Repo{ID: 1296269, Name: "Hello-World", Owner: forgeapi.Owner{Login: "octocat", Kind: forgeapi.OwnerUser, ForgeID: 1}})
	f.Actions.SetVariable("octo-org", &githubtest.Variable{Name: "USERNAME", Value: "octocat", Visibility: "selected"})
	if err := actions.SetVariableRepos(t.Context(), client, orgVars, "USERNAME", []int64{1296269}); err != nil {
		t.Fatalf("SetVariableRepos = %v", err)
	}
	if got := mustJSON(t, body(t, f, "PUT "+orgVariables+"/USERNAME/repositories")); got != `{"selected_repository_ids":[1296269]}` {
		t.Errorf("PUT body = %s", got)
	}
	page, err := actions.ListVariableRepos(t.Context(), client, orgVars, "USERNAME")
	if err != nil || len(page.Items) != 1 || page.Items[0].ForgeID != 1296269 || page.Items[0].Ref.Selector != "octocat/Hello-World" {
		t.Errorf("ListVariableRepos = (%+v, %v), want Hello-World", page, err)
	}
	f.Actions.SetVariable("octo-org", &githubtest.Variable{Name: "OTHER", Value: "x", Visibility: "all"})
	_, err = actions.ListVariableRepos(t.Context(), client, orgVars, "OTHER")
	if e := asError(t, err); e.Kind != forgeapi.KindConflict {
		t.Errorf("ListVariableRepos on an all variable = %v, want GitHub's 409 as conflict", e.Kind)
	}
}

func TestTheVariableFunctionsRefuseAnInputTheyCannotSend(t *testing.T) {
	client, f := dotCom(t)
	value := func(v actions.Visibility, ids ...int64) *actions.VariableValue {
		return &actions.VariableValue{Name: "N", Value: "v", Visibility: v, RepoIDs: ids}
	}
	for name, call := range map[string]func() error{
		"no scope": func() error {
			_, err := actions.ListVariables(t.Context(), client, &actions.VariableScope{})
			return err
		},
		"no name": func() error {
			_, _, err := actions.ReadVariable(t.Context(), client, repoVars, "")
			return err
		},
		"no set name": func() error {
			return actions.SetVariable(t.Context(), client, repoVars, &actions.VariableValue{Value: "v"})
		},
		"repo visibility": func() error { return actions.SetVariable(t.Context(), client, repoVars, value(actions.VisibilityAll)) },
		"env repositories": func() error {
			return actions.SetVariable(t.Context(), client, envVars, value(actions.VisibilityUnknown, 1))
		},
		"org no visibility": func() error {
			return actions.SetVariable(t.Context(), client, orgVars, value(actions.VisibilityUnknown))
		},
		"org visibility out of range": func() error {
			return actions.SetVariable(t.Context(), client, orgVars, value(actions.Visibility(7)))
		},
		"nil scope": func() error {
			_, err := actions.ListVariables(t.Context(), client, nil)
			return err
		},
		"nil scope of repos": func() error { return actions.SetVariableRepos(t.Context(), client, nil, "N", nil) },
		"nil value":          func() error { return actions.SetVariable(t.Context(), client, repoVars, nil) },
		"org all repositories": func() error {
			return actions.SetVariable(t.Context(), client, orgVars, value(actions.VisibilityAll, 1))
		},
		"org bad id": func() error {
			return actions.SetVariable(t.Context(), client, orgVars, value(actions.VisibilitySelected, 0))
		},
		"repos of a repo variable": func() error {
			_, err := actions.ListVariableRepos(t.Context(), client, repoVars, "N")
			return err
		},
		"set repos of an env variable": func() error { return actions.SetVariableRepos(t.Context(), client, envVars, "N", nil) },
		"set repos bad id":             func() error { return actions.SetVariableRepos(t.Context(), client, orgVars, "N", []int64{-1}) },
		"delete no name":               func() error { return actions.DeleteVariable(t.Context(), client, orgVars, "") },
	} {
		t.Run(name, func(t *testing.T) {
			if e := asError(t, call()); e.Code != forgeapi.CodeRequestInvalid {
				t.Errorf("code = %q, want %q", e.Code, forgeapi.CodeRequestInvalid)
			}
		})
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("sent %v, want nothing", f.Requests())
	}
}
