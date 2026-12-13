package forgeapi

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"
)

// resolveRefused asserts err is the *Error of code and kind, never retryable
// where it is an answer mismatch.
func resolveRefused(t *testing.T, err error, code string, kind ErrorKind) {
	t.Helper()
	var fe *Error
	if !githubAsError(err, &fe) {
		t.Fatalf("ResolveOwner = %v, want an *Error with code %q", err, code)
	}
	if fe.Code != code || fe.Kind != kind {
		t.Errorf("ResolveOwner = code %q kind %v, want %q %v", fe.Code, fe.Kind, code, kind)
	}
	if code == CodeAnswerMismatch && fe.Retryable {
		t.Errorf("ResolveOwner mismatch Retryable = true, want false: the same answer comes back")
	}
}

const githubVersionsBody = `["2026-03-10"]`

func TestGitHubResolveOwnerAnswersTheRecordsKind(t *testing.T) {
	for _, test := range []struct {
		name, body string
		want       Owner
	}{
		{
			"an_organization", `{"id":7,"login":"Example","type":"Organization","html_url":"https://forge.example/Example"}`,
			Owner{ForgeID: 7, Login: "Example", Kind: OwnerOrg, WebURL: "https://forge.example/Example"},
		},
		{
			"a_user", `{"id":9,"login":"example","type":"User","html_url":"https://forge.example/example"}`,
			Owner{ForgeID: 9, Login: "example", Kind: OwnerUser, WebURL: "https://forge.example/example"},
		},
		{"a_bot", `{"id":11,"login":"example","type":"Bot"}`, Owner{ForgeID: 11, Login: "example", Kind: OwnerUser}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{"GET /api/v3/versions": githubVersionsBody, "GET /api/v3/users/example": test.body})
			got, err := h.client.ResolveOwner(t.Context(), "example")
			if err != nil {
				t.Fatalf("ResolveOwner = %v, want nil", err)
			}
			if got != test.want {
				t.Errorf("ResolveOwner = %+v, want %+v", got, test.want)
			}
			if want := []string{"GET /api/v3/versions", "GET /api/v3/users/example"}; !slices.Equal(h.instance.arrived(), want) {
				t.Errorf("sent %v, want %v", h.instance.arrived(), want)
			}
		})
	}
}

func TestGitHubResolveOwnerRefusesAnotherOwnersRecord(t *testing.T) {
	for name, body := range map[string]string{
		"another_login": `{"id":7,"login":"other","type":"Organization"}`,
		"no_id":         `{"login":"example","type":"Organization"}`,
	} {
		t.Run(name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{"GET /api/v3/versions": githubVersionsBody, "GET /api/v3/users/example": body})
			_, err := h.client.ResolveOwner(t.Context(), "example")
			resolveRefused(t, err, CodeAnswerMismatch, KindUpstream)
		})
	}
}

// A login is ASCII on every forge, so a record whose login equals the one
// asked for only under Unicode folding (U+017F as "s", U+212A as "k") names
// another owner.
func TestGitHubResolveOwnerRefusesARecordEqualOnlyUnderUnicodeFolding(t *testing.T) {
	for login, answered := range map[string]string{"sam": "\u017Fam", "kiro": "\u212Airo"} {
		t.Run(login, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{
				"GET /api/v3/versions":       githubVersionsBody,
				"GET /api/v3/users/" + login: `{"id":7,"login":"` + answered + `","type":"User"}`,
			})
			_, err := h.client.ResolveOwner(t.Context(), login)
			resolveRefused(t, err, CodeAnswerMismatch, KindUpstream)
		})
	}
}

func TestGitHubResolveOwnerAnswersAnUnseenOwnerUnresolved(t *testing.T) {
	h := githubNewHarness(t, map[string]string{"GET /api/v3/versions": githubVersionsBody, "GET /api/v3/users/ghost": `{"message":"Not Found"}`})
	h.instance.statuses["GET /api/v3/users/ghost"] = http.StatusNotFound
	_, err := h.client.ResolveOwner(t.Context(), "ghost")
	resolveRefused(t, err, CodeOwnerUnresolved, KindNotFound)
}

func TestResolveOwnerRefusesALoginOutsideTheFormUnsent(t *testing.T) {
	for _, login := range []string{"", "a/b", "a b", "../x"} {
		t.Run("github", func(t *testing.T) {
			h := githubNewHarness(t, nil)
			_, err := h.client.ResolveOwner(t.Context(), login)
			resolveRefused(t, err, CodeListOwnerInvalid, KindUnknown)
			if n := h.instance.count(); n != 0 {
				t.Errorf("ResolveOwner(%q) sent %d requests, want none", login, n)
			}
		})
	}
	h := gitlabNewHarness(t, nil)
	_, err := h.client.ResolveOwner(t.Context(), "group/../x")
	resolveRefused(t, err, CodeListOwnerInvalid, KindUnknown)
	if n := h.instance.count(); n != 0 {
		t.Errorf("GitLab ResolveOwner sent %d requests, want none", n)
	}
}

const gitlabLookupRoute = gitlabDocumentRoute + " OwnerLookup"

func TestGitLabResolveOwnerReadsALetterLoginsNamespace(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{
		"GET /api/v4/namespaces/Group%2FSub": `{"id":5,"kind":"group","full_path":"group/sub","web_url":"https://forge.example/groups/group/sub"}`,
	})
	got, err := h.client.ResolveOwner(t.Context(), "Group/Sub")
	if err != nil {
		t.Fatalf("ResolveOwner = %v, want nil", err)
	}
	if want := (Owner{ForgeID: 5, Login: "group/sub", Kind: OwnerOrg, WebURL: "https://forge.example/groups/group/sub"}); got != want {
		t.Errorf("ResolveOwner = %+v, want %+v", got, want)
	}
	if want := []string{"GET /api/v4/namespaces/Group%2FSub"}; !slices.Equal(h.instance.requests, want) {
		t.Errorf("sent %v, want %v", h.instance.requests, want)
	}
}

func TestGitLabResolveOwnerRefusesANamespaceOfAnotherKindOrPath(t *testing.T) {
	for name, body := range map[string]string{
		"a_project_namespace": `{"id":5,"kind":"project","full_path":"example"}`,
		"another_path":        `{"id":5,"kind":"group","full_path":"other"}`,
	} {
		t.Run(name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{"GET /api/v4/namespaces/example": body})
			_, err := h.client.ResolveOwner(t.Context(), "example")
			resolveRefused(t, err, CodeAnswerMismatch, KindUpstream)
		})
	}
}

// A login of digits alone is resolved by name: GitLab's namespace route would
// read "123" as namespace id 123, here another group.
func TestGitLabResolveOwnerNeverSendsADigitLoginAsAnID(t *testing.T) {
	for _, test := range []struct {
		name, body string
		want       Owner
	}{
		{
			"a_user_named_123", `{"data":{"group":null,"user":{"id":"gid://gitlab/User/9","username":"123","webUrl":"https://forge.example/123","namespace":{"id":"gid://gitlab/Namespaces::UserNamespace/31"}}}}`,
			Owner{ForgeID: 31, Login: "123", Kind: OwnerUser, WebURL: "https://forge.example/123"},
		},
		{
			"a_group_named_123", `{"data":{"group":{"id":"gid://gitlab/Group/4","fullPath":"123","webUrl":"https://forge.example/groups/123"},"user":null}}`,
			Owner{ForgeID: 4, Login: "123", Kind: OwnerOrg, WebURL: "https://forge.example/groups/123"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{
				gitlabLookupRoute:            test.body,
				"GET /api/v4/namespaces/123": `{"id":123,"kind":"group","full_path":"someone-else"}`,
			})
			got, err := h.client.ResolveOwner(t.Context(), "123")
			if err != nil {
				t.Fatalf("ResolveOwner = %v, want nil", err)
			}
			if got != test.want {
				t.Errorf("ResolveOwner = %+v, want %+v", got, test.want)
			}
			if want := []string{gitlabLookupRoute}; !slices.Equal(h.instance.requests, want) {
				t.Errorf("sent %v, want the one document and no REST request", h.instance.requests)
			}
		})
	}
}

func TestGitLabResolveOwnerRefusesADocumentNamingAnotherOwner(t *testing.T) {
	for _, test := range []struct{ name, body, code string }{
		{"another_path", `{"data":{"group":{"id":"gid://gitlab/Group/4","fullPath":"1234"},"user":null}}`, CodeAnswerMismatch},
		{"both_nodes", `{"data":{"group":{"id":"gid://gitlab/Group/4","fullPath":"123"},"user":{"id":"gid://gitlab/User/9","username":"123"}}}`, CodeAnswerMismatch},
		{"no_node", `{"data":{"group":null,"user":null}}`, CodeOwnerUnresolved},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := gitlabNewHarness(t, map[string]string{gitlabLookupRoute: test.body})
			_, err := h.client.ResolveOwner(t.Context(), "123")
			kind := KindUpstream
			if test.code == CodeOwnerUnresolved {
				kind = KindNotFound
			}
			resolveRefused(t, err, test.code, kind)
		})
	}
}

// giteaOwnerInstance answers routes, and 404 to any GET it does not hold,
// recording what arrived.
func giteaOwnerInstance(t *testing.T, routes map[string]string) (*giteaInstance, *[]string) {
	t.Helper()
	in := giteaNewInstance()
	var mu sync.Mutex
	var sent []string
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.EscapedPath()
		mu.Lock()
		sent = append(sent, key)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		body, ok := routes[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			body = `{"message":"Not Found"}`
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Errorf("Setup: writing %s: %v", key, err)
		}
	}))
	t.Cleanup(in.server.Close)
	return in, &sent
}

func TestGiteaFamilyResolveOwnerByRelease(t *testing.T) {
	org := `{"id":7,"name":"example"}`
	typedOrg := `{"id":7,"login":"example","type":"Organization","html_url":"https://forge.example/example"}`
	user := `{"id":9,"login":"example","html_url":"https://forge.example/example"}`
	for _, test := range []struct {
		name, version string
		forgejo       bool
		routes        map[string]string
		want          Owner
		sent          []string
	}{
		{
			"gitea_1.22_organization", "1.22.0", false,
			map[string]string{"GET /api/v1/orgs/example": org},
			Owner{ForgeID: 7, Login: "example", Kind: OwnerOrg},
			[]string{"GET /api/v1/orgs/example"},
		},
		{
			"gitea_1.22_user", "1.22.0", false,
			map[string]string{"GET /api/v1/users/example": user},
			Owner{ForgeID: 9, Login: "example", Kind: OwnerUser, WebURL: "https://forge.example/example"},
			[]string{"GET /api/v1/orgs/example", "GET /api/v1/users/example"},
		},
		{
			"gitea_28_organization", "28.0.0", false,
			map[string]string{"GET /api/v1/users/example": typedOrg},
			Owner{ForgeID: 7, Login: "example", Kind: OwnerOrg, WebURL: "https://forge.example/example"},
			[]string{"GET /api/v1/users/example"},
		},
		{
			"forgejo_user", "16.0.5+gitea-1.22.0", true,
			map[string]string{"GET /api/v1/users/example": user},
			Owner{ForgeID: 9, Login: "example", Kind: OwnerUser, WebURL: "https://forge.example/example"},
			[]string{"GET /api/v1/orgs/example", "GET /api/v1/users/example"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			in, sent := giteaOwnerInstance(t, test.routes)
			h := giteaNewHarnessOver(t, in, time.Now)
			h.driver.version, h.driver.forgejo = test.version, test.forgejo
			got, err := h.client.ResolveOwner(t.Context(), "example")
			if err != nil {
				t.Fatalf("ResolveOwner = %v, want nil", err)
			}
			if test.want.WebURL == "" {
				test.want.WebURL = in.server.URL + "/example"
			}
			if got != test.want {
				t.Errorf("ResolveOwner = %+v, want %+v", got, test.want)
			}
			if !slices.Equal(*sent, test.sent) {
				t.Errorf("sent %v, want %v", *sent, test.sent)
			}
		})
	}
}

func TestGiteaFamilyResolveOwnerAnswersAnUnseenOwnerUnresolved(t *testing.T) {
	for _, version := range []string{"1.22.0", "28.0.0"} {
		t.Run(version, func(t *testing.T) {
			in, _ := giteaOwnerInstance(t, nil)
			h := giteaNewHarnessOver(t, in, time.Now)
			h.driver.version = version
			_, err := h.client.ResolveOwner(t.Context(), "ghost")
			resolveRefused(t, err, CodeOwnerUnresolved, KindNotFound)
		})
	}
}

func TestGiteaMajorReadsTheReleasesFirstNumber(t *testing.T) {
	for version, want := range map[string]int{"28.0.0": 28, "1.22.3": 1, "16.0.5+gitea-1.22.0": 16, "": 0, "dev": 0} {
		if got := giteaMajor(version); got != want {
			t.Errorf("giteaMajor(%q) = %d, want %d", version, got, want)
		}
	}
}
