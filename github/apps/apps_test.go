package apps_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/apps"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

// Expected values: GitHub's REST pages "GitHub Apps" and "GitHub App
// installations" and the examples GitHub's REST description gives them
// (https://docs.github.com/en/rest/apps/apps,
// https://docs.github.com/en/rest/apps/installations); the testdata files
// are those examples as the description holds them.

// appJWT is a token of three parts, the shape GitHub's App routes take.
const appJWT = "header.claims.signature"

// asError is err as a *forgeapi.Error. Any other error, nil included, is
// reported and answers a zero Error, so the case's later checks still run.
func asError(t *testing.T, err error) *forgeapi.Error {
	t.Helper()
	e, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Errorf("error %v (%T), want a *forgeapi.Error", err, err)
		return &forgeapi.Error{}
	}
	return e
}

func example(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	return string(b)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("Setup: json.Marshal: %v", err)
	}
	return string(b)
}

// at is a timestamp of GitHub's examples.
func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	return v
}

// appClient is a github.com fake and a client on it under the App's JWT.
func appClient(t *testing.T, opts ...forgeapi.Option) (*forgeapi.Client, *githubtest.Fake) {
	t.Helper()
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	return f.Client(t, appJWT, opts...), f
}

func TestReadAppDecodesTheDocumentedApp(t *testing.T) {
	c, f := appClient(t)
	f.Answer("GET /app", http.StatusOK, nil, example(t, "app.json"))
	got, err := apps.ReadApp(t.Context(), c)
	stamp := at(t, "2017-07-08T16:18:44-04:00")
	want := apps.App{
		CreatedAt: stamp, UpdatedAt: stamp,
		Permissions: map[string]string{"metadata": "read", "contents": "read", "issues": "write", "single_file": "write"},
		Owner:       forgeapi.Owner{Login: "octocat", WebURL: "https://github.com/octocat", ForgeID: 1, Kind: forgeapi.OwnerUser},
		Slug:        "octoapp", Name: "Octocat App", ClientID: "Iv1.ab1112223334445c", ExternalURL: "https://example.com",
		WebURL: "https://github.com/apps/octoapp", InstallURL: "https://github.com/apps/octoapp/installations/new",
		Events: []string{"push", "pull_request"}, ID: 1,
	}
	if err != nil || mustJSON(t, got) != mustJSON(t, want) || !got.CreatedAt.Equal(stamp) {
		t.Errorf("ReadApp = (%+v, %v), want %+v", got, err, want)
	}
}

func TestReadAppAnswersTheAppTheFakeHolds(t *testing.T) {
	c, f := appClient(t)
	owner := forgeapi.Owner{ForgeID: 7, Login: "example", Kind: forgeapi.OwnerOrg}
	f.Owners.Add(owner)
	f.Apps.SetApp(&githubtest.App{ID: 9, Slug: "deployer", Name: "Deployer", Owner: owner, Events: []string{"push"}})
	f.Apps.AddInstallation(&githubtest.Installation{ID: 42, Account: owner})
	got, err := apps.ReadApp(t.Context(), c)
	if err != nil || got.ID != 9 || got.Owner.Kind != forgeapi.OwnerOrg || got.InstallationsCount != 1 ||
		got.InstallURL != "https://github.com/apps/deployer/installations/new" {
		t.Errorf("ReadApp = (%+v, %v), want App 9 owned by the organization, one installation", got, err)
	}
	if n := f.Sent("GET /app"); n != 1 {
		t.Errorf("GET /app sent %d times, want 1", n)
	}
}

// documentedInstallation is the installation of GitHub's "Get an
// installation for the authenticated app" example.
func documentedInstallation(t *testing.T, selected bool) apps.Installation {
	t.Helper()
	stamp := at(t, "2017-07-08T16:18:44-04:00")
	return apps.Installation{
		CreatedAt: stamp, UpdatedAt: stamp,
		Permissions:     map[string]string{"checks": "write", "metadata": "read", "contents": "read"},
		Owner:           forgeapi.Owner{Login: "octocat", WebURL: "https://github.com/octocat", ForgeID: 1, Kind: forgeapi.OwnerUser},
		AppSlug:         "github-actions",
		WebURL:          "https://github.com/organizations/github/settings/installations/1",
		TargetType:      "Organization",
		SingleFileName:  "config.yaml",
		Events:          []string{"push", "pull_request"},
		SingleFilePaths: []string{"config.yml", ".github/issue_TEMPLATE.md"},
		ID:              1, AppID: 1, TargetID: 1, AllRepositories: !selected, HasMultipleSingleFiles: true,
	}
}

func TestReadInstallationDecodesTheDocumentedInstallation(t *testing.T) {
	c, f := appClient(t)
	f.Answer("GET /app/installations/1", http.StatusOK, nil, example(t, "installation.json"))
	got, err := apps.ReadInstallation(t.Context(), c, 1)
	if want := documentedInstallation(t, true); err != nil || mustJSON(t, got) != mustJSON(t, want) || !got.SuspendedAt.IsZero() {
		t.Errorf("ReadInstallation = (%+v, %v), want %+v", got, err, want)
	}
}

func TestListInstallationsAnswersTheDocumentedPage(t *testing.T) {
	c, f := appClient(t)
	f.Answer("GET /app/installations", http.StatusOK, nil, "["+example(t, "installation.json")+"]")
	page, err := apps.ListInstallations(t.Context(), c)
	if err != nil || len(page.Items) != 1 || page.Next != "" {
		t.Fatalf("ListInstallations = (%+v, %v), want the one documented installation and no next page", page, err)
	}
	if want := documentedInstallation(t, true); mustJSON(t, page.Items[0]) != mustJSON(t, want) {
		t.Errorf("installation = %+v, want %+v", page.Items[0], want)
	}
}

func TestListUserInstallationsAnswersTheDocumentedPage(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	c := f.Client(t, "ghu_example")
	f.Answer("GET /user/installations", http.StatusOK, nil, example(t, "user-installations.json"))
	page, err := apps.ListUserInstallations(t.Context(), c)
	if err != nil || len(page.Items) != 2 || page.Total == nil || *page.Total != 2 {
		t.Fatalf("ListUserInstallations = (%+v, %v), want the two documented installations of a total of 2", page, err)
	}
	second := documentedInstallation(t, false)
	second.ID, second.Owner.ForgeID = 3, 2
	if first := documentedInstallation(t, false); mustJSON(t, page.Items[0]) != mustJSON(t, first) || mustJSON(t, page.Items[1]) != mustJSON(t, second) {
		t.Errorf("installations = %+v, want %+v and %+v", page.Items, first, second)
	}
}

func TestAnEnterpriseAccountIsAnInstallationOfNoOwnerKind(t *testing.T) {
	c, f := appClient(t)
	f.Answer("GET /app/installations/5", http.StatusOK, nil,
		`{"id":5,"account":{"id":11,"slug":"octo-business","name":"Octo Business","html_url":"https://github.com/enterprises/octo-business"},`+
			`"repository_selection":"all","target_type":"Enterprise","suspended_by":{"login":"monalisa","id":3,"type":"User"},`+
			`"suspended_at":"2018-02-09T20:51:14Z"}`)
	got, err := apps.ReadInstallation(t.Context(), c, 5)
	if err != nil || !got.Enterprise || got.Owner.Kind != forgeapi.OwnerUnknown || got.Owner.ForgeID != 11 || got.Owner.Login != "" ||
		got.SuspendedBy.Login != "monalisa" || got.SuspendedBy.Kind != forgeapi.OwnerUser || !got.SuspendedAt.Equal(at(t, "2018-02-09T20:51:14Z")) {
		t.Errorf("ReadInstallation = (%+v, %v), want an enterprise installation suspended by monalisa", got, err)
	}
}

func TestARepositorySelectionOutsideTheTableIsCounted(t *testing.T) {
	var fields []string
	c, f := appClient(t, forgeapi.WithCounters(forgeapi.Counters{UnknownEnumValue: func(_ forgeapi.Family, field string) {
		fields = append(fields, field)
	}}))
	f.Answer("GET /app/installations/5", http.StatusOK, nil, `{"id":5,"repository_selection":"some","account":{"login":"octocat","id":1,"type":"User"}}`)
	got, err := apps.ReadInstallation(t.Context(), c, 5)
	if err != nil || got.AllRepositories {
		t.Errorf("ReadInstallation = (%+v, %v), want an installation not on every repository", got, err)
	}
	if strings.Join(fields, ",") != "installation repository selection (rest)" {
		t.Errorf("counted %q, want the repository selection once", fields)
	}
}

func TestReadInstallationAnswersARemovedInstallationGone(t *testing.T) {
	c, _ := appClient(t)
	_, err := apps.ReadInstallation(t.Context(), c, 43)
	if e := asError(t, err); e.Kind != forgeapi.KindNotFound || e.Code != forgeapi.CodeGone {
		t.Errorf("ReadInstallation = %v, want %s with %q", err, forgeapi.KindNotFound, forgeapi.CodeGone)
	}
}

func TestAnInstallationIsSuspendedUnsuspendedAndDeleted(t *testing.T) {
	c, f := appClient(t)
	owner := forgeapi.Owner{ForgeID: 7, Login: "example", Kind: forgeapi.OwnerOrg}
	f.Owners.Add(owner)
	f.Apps.AddInstallation(&githubtest.Installation{ID: 42, Account: owner, CreatedAt: at(t, "2018-02-09T20:51:14Z")})
	if err := apps.SuspendInstallation(t.Context(), c, 42); err != nil {
		t.Fatalf("SuspendInstallation = %v", err)
	}
	if got, err := apps.ReadInstallation(t.Context(), c, 42); err != nil || got.SuspendedAt.IsZero() {
		t.Errorf("ReadInstallation after the suspension = (%+v, %v), want it suspended", got, err)
	}
	if err := apps.UnsuspendInstallation(t.Context(), c, 42); err != nil {
		t.Fatalf("UnsuspendInstallation = %v", err)
	}
	if got, err := apps.ReadInstallation(t.Context(), c, 42); err != nil || !got.SuspendedAt.IsZero() {
		t.Errorf("ReadInstallation after the unsuspension = (%+v, %v), want it not suspended", got, err)
	}
	for range 2 {
		if err := apps.DeleteInstallation(t.Context(), c, 42); err != nil {
			t.Errorf("DeleteInstallation = %v, want nil, an installation already deleted included", err)
		}
	}
	if _, ok := f.Apps.Installation(42); ok || f.Sent("DELETE /app/installations/42") != 2 {
		t.Errorf("the fake holds installation 42 %t after %d deletes, want none after 2", ok, f.Sent("DELETE /app/installations/42"))
	}
	if err := apps.SuspendInstallation(t.Context(), c, 42); asError(t, err).Kind != forgeapi.KindNotFound {
		t.Errorf("SuspendInstallation of a deleted installation = %v, want %s", err, forgeapi.KindNotFound)
	}
}

func TestAnInstallationWriteAnswered5xxIsSentOnce(t *testing.T) {
	c, f := appClient(t, forgeapi.WithRetries(2))
	f.Answer("PUT /app/installations/42/suspended", http.StatusBadGateway, nil, `{"message":"Bad Gateway"}`)
	err := apps.SuspendInstallation(t.Context(), c, 42)
	if e := asError(t, err); e.Kind == forgeapi.KindNotFound || f.Sent("PUT /app/installations/42/suspended") != 1 {
		t.Errorf("SuspendInstallation = %v after %d sends, want a refusal after one", err, f.Sent("PUT /app/installations/42/suspended"))
	}
}

func TestTheAppFunctionsRefuseAnInputTheyCannotSend(t *testing.T) {
	c, f := appClient(t)
	for name, call := range map[string]func() error{
		"read_installation_no_id":   func() error { _, err := apps.ReadInstallation(t.Context(), c, 0); return err },
		"delete_installation_no_id": func() error { return apps.DeleteInstallation(t.Context(), c, -1) },
		"suspend_no_id":             func() error { return apps.SuspendInstallation(t.Context(), c, 0) },
		"unsuspend_no_id":           func() error { return apps.UnsuspendInstallation(t.Context(), c, 0) },
		"read_repo_no_id":           func() error { _, err := apps.ReadInstallationRepo(t.Context(), c, 0); return err },
		"user_repos_no_id": func() error {
			_, err := apps.ListUserInstallationRepos(t.Context(), c, 0)
			return err
		},
		"add_user_repo_no_repo": func() error {
			return apps.AddUserInstallationRepo(t.Context(), c, apps.InstallationRepo{Installation: 42})
		},
		"remove_user_repo_no_installation": func() error {
			return apps.RemoveUserInstallationRepo(t.Context(), c, apps.InstallationRepo{Repo: 3})
		},
	} {
		t.Run(name, func(t *testing.T) {
			if e := asError(t, call()); e.Code != forgeapi.CodeRequestInvalid {
				t.Errorf("code = %q, want %q", e.Code, forgeapi.CodeRequestInvalid)
			}
		})
	}
	if got := f.Requests(); len(got) != 0 {
		t.Errorf("the fake saw %v, want nothing sent", got)
	}
}
