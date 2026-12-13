package forgeapi

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"
)

// repoAnswer is one route's answer on a [repoServer]: a status (200 where
// zero), a Location on the same server where set, and a body.
type repoAnswer struct {
	body     string
	location string
	status   int
}

// repoServer answers each route from routes and 404 elsewhere, recording
// every request it receives.
func repoServer(t *testing.T, routes map[string]repoAnswer) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var sent []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.EscapedPath()
		mu.Lock()
		sent = append(sent, key)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		a, ok := routes[key]
		if !ok {
			a = repoAnswer{status: http.StatusNotFound, body: `{"message":"Not Found"}`}
		}
		if a.location != "" {
			w.Header().Set("Location", srv.URL+a.location)
		}
		if a.status != 0 {
			w.WriteHeader(a.status)
		}
		if _, err := w.Write([]byte(a.body)); err != nil {
			t.Errorf("Setup: writing %s: %v", key, err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(sent)
	}
}

// repoClient is a client of family over a [repoServer]; a Gitea-family
// client reports version.
func repoClient(t *testing.T, family Family, version string, routes map[string]repoAnswer) (*Client, func() []string) {
	t.Helper()
	srv, sent := repoServer(t, routes)
	switch family {
	case FamilyGitHub:
		in := githubNewInstance()
		in.server = srv
		return githubNewHarnessOver(t, in).client, sent
	case FamilyGitLab:
		in := gitlabNewInstance()
		in.server = srv
		return gitlabNewHarnessOver(t, in).client, sent
	case FamilyUnknown, FamilyGitea:
	}
	in := giteaNewInstance()
	in.server = srv
	h := giteaNewHarnessOver(t, in, time.Now)
	h.driver.version, h.driver.forgejo = version, version != "" && version != "1.22.0" && version != "28.0.0"
	return h.client, sent
}

func readRepoRefused(t *testing.T, err error, code string, kind ErrorKind) {
	t.Helper()
	var fe *Error
	if !githubAsError(err, &fe) {
		t.Fatalf("ReadRepo = %v, want an *Error with code %q", err, code)
	}
	if fe.Code != code || fe.Kind != kind {
		t.Errorf("ReadRepo = code %q kind %v, want %q %v", fe.Code, fe.Kind, code, kind)
	}
	if fe.Moved != nil {
		t.Errorf("ReadRepo Moved = %+v, want none", fe.Moved)
	}
}

func ref(family Family, selector string) RepoRef {
	r := RepoRef{Family: family, Selector: selector, DisplayPath: selector}
	r.ID = r.Encode()
	return r
}

const (
	githubRepoA = `{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example","type":"Organization","html_url":"https://forge.example/example"}}`
	githubRepoB = `{"id":4,"full_name":"other/b","owner":{"id":8,"login":"other","type":"User"}}`
	gitlabRepoA = `{"id":3,"path_with_namespace":"example/a","namespace":{"id":7,"kind":"group","full_path":"example","web_url":"https://forge.example/groups/example"}}`
	gitlabRepoB = `{"id":4,"path_with_namespace":"other/b","namespace":{"id":8,"kind":"user","full_path":"other"}}`
	giteaRepoA  = `{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example","html_url":"https://forge.example/example"}}`
	giteaRepoB  = `{"id":4,"full_name":"other/b","owner":{"id":8,"login":"other"}}`
	giteaOrg    = `{"id":7,"name":"example"}`
)

func TestReadRepoAnswersTheRepositoryWithItsOwner(t *testing.T) {
	wantOwner := Owner{ForgeID: 7, Login: "example", Kind: OwnerOrg}
	for _, test := range []struct {
		name    string
		family  Family
		version string
		sel     RepoSelector
		routes  map[string]repoAnswer
		sent    []string
		webURL  string
	}{
		{
			"github_by_path", FamilyGitHub, "", ByRef(ref(FamilyGitHub, "example/a")),
			map[string]repoAnswer{"GET /api/v3/versions": {body: githubVersionsBody}, "GET /api/v3/repos/example/a": {body: githubRepoA}},
			[]string{"GET /api/v3/versions", "GET /api/v3/repos/example/a"},
			"https://forge.example/example",
		},
		{
			"github_by_id", FamilyGitHub, "", ByForgeID(3),
			map[string]repoAnswer{"GET /api/v3/versions": {body: githubVersionsBody}, "GET /api/v3/repositories/3": {body: githubRepoA}},
			[]string{"GET /api/v3/versions", "GET /api/v3/repositories/3"},
			"https://forge.example/example",
		},
		{
			"gitlab_by_path", FamilyGitLab, "", ByRef(ref(FamilyGitLab, "example/a")),
			map[string]repoAnswer{"GET /api/v4/projects/example%2Fa": {body: gitlabRepoA}},
			[]string{"GET /api/v4/projects/example%2Fa"},
			"https://forge.example/groups/example",
		},
		{
			"gitlab_by_id", FamilyGitLab, "", ByForgeID(3),
			map[string]repoAnswer{"GET /api/v4/projects/3": {body: gitlabRepoA}},
			[]string{"GET /api/v4/projects/3"},
			"https://forge.example/groups/example",
		},
		{
			"gitea_28_by_path", FamilyGitea, "28.0.0", ByRef(ref(FamilyGitea, "example/a")),
			map[string]repoAnswer{"GET /api/v1/repos/example/a": {body: `{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example","type":"Organization","html_url":"https://forge.example/example"}}`}},
			[]string{"GET /api/v1/repos/example/a"},
			"https://forge.example/example",
		},
		{
			"gitea_1.22_by_id", FamilyGitea, "1.22.0", ByForgeID(3),
			map[string]repoAnswer{"GET /api/v1/repositories/3": {body: giteaRepoA}, "GET /api/v1/orgs/example": {body: giteaOrg}},
			[]string{"GET /api/v1/repositories/3", "GET /api/v1/orgs/example"},
			"https://forge.example/example",
		},
		{
			"forgejo_by_path", FamilyGitea, "16.0.5+gitea-1.22.0", ByRef(ref(FamilyGitea, "example/a")),
			map[string]repoAnswer{"GET /api/v1/repos/example/a": {body: giteaRepoA}, "GET /api/v1/orgs/example": {body: giteaOrg}},
			[]string{"GET /api/v1/repos/example/a", "GET /api/v1/orgs/example"},
			"https://forge.example/example",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, sent := repoClient(t, test.family, test.version, test.routes)
			got, err := client.ReadRepo(t.Context(), test.sel)
			if err != nil {
				t.Fatalf("ReadRepo = %v, want nil", err)
			}
			want := wantOwner
			want.WebURL = test.webURL
			if got.ForgeID != 3 || got.Owner != want || got.Ref != ref(test.family, "example/a") {
				t.Errorf("ReadRepo = ForgeID %d, Owner %+v, Ref %+v, want 3, %+v, example/a", got.ForgeID, got.Owner, got.Ref, want)
			}
			if !slices.Equal(sent(), test.sent) {
				t.Errorf("sent %v, want %v", sent(), test.sent)
			}
		})
	}
}

// TestGiteaFamilyReadRepoReadsAUsersKindByRelease holds the price of a
// user-owned repository's owner kind: none on Gitea 28, whose record states
// it, and the organization read's 404 then the user read before.
func TestGiteaFamilyReadRepoReadsAUsersKindByRelease(t *testing.T) {
	user := `{"id":9,"login":"example","html_url":"https://forge.example/example"}`
	for _, test := range []struct {
		version string
		repo    string
		sent    []string
	}{
		{"28.0.0", `{"id":3,"full_name":"example/a","owner":{"id":9,"login":"example","type":"User"}}`, []string{"GET /api/v1/repos/example/a"}},
		{"1.22.0", `{"id":3,"full_name":"example/a","owner":{"id":9,"login":"example"}}`, []string{"GET /api/v1/repos/example/a", "GET /api/v1/orgs/example", "GET /api/v1/users/example"}},
		{"16.0.5+gitea-1.22.0", `{"id":3,"full_name":"example/a","owner":{"id":9,"login":"example"}}`, []string{"GET /api/v1/repos/example/a", "GET /api/v1/orgs/example", "GET /api/v1/users/example"}},
	} {
		t.Run(test.version, func(t *testing.T) {
			client, sent := repoClient(t, FamilyGitea, test.version, map[string]repoAnswer{
				"GET /api/v1/repos/example/a": {body: test.repo}, "GET /api/v1/users/example": {body: user},
			})
			got, err := client.ReadRepo(t.Context(), ByRef(ref(FamilyGitea, "example/a")))
			if err != nil {
				t.Fatalf("ReadRepo = %v, want nil", err)
			}
			if got.Owner.Kind != OwnerUser || got.Owner.ForgeID != 9 {
				t.Errorf("ReadRepo Owner = %+v, want the user 9", got.Owner)
			}
			if !slices.Equal(sent(), test.sent) {
				t.Errorf("sent %v, want %v", sent(), test.sent)
			}
		})
	}
}

// TestReadRepoRefusesAnAnswerNamingAnotherRepository: a 200 by id carrying
// another id, a followed in-boundary redirect whose final answer is repository
// B, and a zero id each answer CodeAnswerMismatch with no repository and no
// owner read sent.
func TestReadRepoRefusesAnAnswerNamingAnotherRepository(t *testing.T) {
	type family struct {
		name, version, path, byID, repoB string
		family                           Family
	}
	families := []family{
		{"github", "", "/api/v3/repos/example/a", "/api/v3/repositories/3", githubRepoB, FamilyGitHub},
		{"gitlab", "", "/api/v4/projects/example%2Fa", "/api/v4/projects/3", gitlabRepoB, FamilyGitLab},
		{"gitea_1.22", "1.22.0", "/api/v1/repos/example/a", "/api/v1/repositories/3", giteaRepoB, FamilyGitea},
		{"forgejo", "16.0.5+gitea-1.22.0", "/api/v1/repos/example/a", "/api/v1/repositories/3", giteaRepoB, FamilyGitea},
	}
	for _, f := range families {
		cases := map[string]struct {
			routes map[string]repoAnswer
			sel    RepoSelector
		}{
			"another_id": {map[string]repoAnswer{"GET " + f.byID: {body: f.repoB}}, ByForgeID(3)},
			"redirected_to_b": {map[string]repoAnswer{
				"GET " + f.byID:       {status: http.StatusMovedPermanently, location: f.byID + "x"},
				"GET " + f.byID + "x": {body: f.repoB},
			}, ByForgeID(3)},
			"zero_id_by_path": {map[string]repoAnswer{"GET " + f.path: {body: `{"full_name":"example/a","path_with_namespace":"example/a","owner":{"login":"example"}}`}}, ByRef(ref(f.family, "example/a"))},
			"zero_id_by_id":   {map[string]repoAnswer{"GET " + f.byID: {body: `{"id":0,"full_name":"example/a","path_with_namespace":"example/a","owner":{"login":"example"}}`}}, ByForgeID(3)},
		}
		for name, c := range cases {
			t.Run(f.name+"/"+name, func(t *testing.T) {
				if f.family == FamilyGitHub {
					c.routes["GET /api/v3/versions"] = repoAnswer{body: githubVersionsBody}
				}
				client, sent := repoClient(t, f.family, f.version, c.routes)
				got, err := client.ReadRepo(t.Context(), c.sel)
				readRepoRefused(t, err, CodeAnswerMismatch, KindUpstream)
				if got.ForgeID != 0 || got.Ref != (RepoRef{}) {
					t.Errorf("ReadRepo = %+v, want no repository", got)
				}
				for _, key := range sent() {
					if _, ok := c.routes[key]; !ok {
						t.Errorf("sent %s, want no request past the repository read", key)
					}
				}
			})
		}
	}
}

// TestReadRepoServesARenamedRepositoryFromItsNewPath holds that a read
// whose redirect lands on the same repository is served from its new home,
// by path and by id, never [KindMoved].
func TestReadRepoServesARenamedRepositoryFromItsNewPath(t *testing.T) {
	for _, test := range []struct {
		name, version, from, to, body string
		family                        Family
		sel                           RepoSelector
	}{
		{"github_by_path", "", "/api/v3/repos/example/old", "/api/v3/repositories/3", githubRepoA, FamilyGitHub, ByRef(ref(FamilyGitHub, "example/old"))},
		{"github_by_id", "", "/api/v3/repositories/3", "/api/v3/repositories/3x", githubRepoA, FamilyGitHub, ByForgeID(3)},
		{"gitlab_by_path", "", "/api/v4/projects/example%2Fold", "/api/v4/projects/3", gitlabRepoA, FamilyGitLab, ByRef(ref(FamilyGitLab, "example/old"))},
		{"gitea_by_path", "28.0.0", "/api/v1/repos/example/old", "/api/v1/repos/example/a", `{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example","type":"Organization"}}`, FamilyGitea, ByRef(ref(FamilyGitea, "example/old"))},
		{"gitea_by_id", "28.0.0", "/api/v1/repositories/3", "/api/v1/repos/example/a", `{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example","type":"Organization"}}`, FamilyGitea, ByForgeID(3)},
	} {
		t.Run(test.name, func(t *testing.T) {
			routes := map[string]repoAnswer{
				"GET " + test.from: {status: http.StatusMovedPermanently, location: test.to},
				"GET " + test.to:   {body: test.body},
			}
			if test.family == FamilyGitHub {
				routes["GET /api/v3/versions"] = repoAnswer{body: githubVersionsBody}
			}
			client, _ := repoClient(t, test.family, test.version, routes)
			got, err := client.ReadRepo(t.Context(), test.sel)
			if err != nil {
				t.Fatalf("ReadRepo = %v, want the repository at its new path", err)
			}
			if got.Ref != ref(test.family, "example/a") || got.ForgeID != 3 {
				t.Errorf("ReadRepo = Ref %+v ForgeID %d, want example/a and 3", got.Ref, got.ForgeID)
			}
		})
	}
}

func TestReadRepoRefusesABadSelectorUnsent(t *testing.T) {
	other := map[Family]Family{FamilyGitHub: FamilyGitLab, FamilyGitLab: FamilyGitea, FamilyGitea: FamilyGitHub}
	for _, family := range []Family{FamilyGitHub, FamilyGitLab, FamilyGitea} {
		for name, test := range map[string]struct {
			sel  RepoSelector
			code string
		}{
			"zero_selector":  {RepoSelector{}, CodeRepoRefInvalid},
			"bad_path":       {ByRef(ref(family, "../x")), CodeRepoRefInvalid},
			"no_owner":       {ByRef(ref(family, "123")), CodeRepoRefInvalid},
			"another_family": {ByRef(ref(other[family], "example/a")), CodeRepoRefInvalid},
			"zero_id":        {ByForgeID(0), CodeRequestInvalid},
			"negative_id":    {ByForgeID(-1), CodeRequestInvalid},
		} {
			t.Run(family.String()+"/"+name, func(t *testing.T) {
				client, sent := repoClient(t, family, "28.0.0", nil)
				_, err := client.ReadRepo(t.Context(), test.sel)
				readRepoRefused(t, err, test.code, KindUnknown)
				if n := len(sent()); n != 0 {
					t.Errorf("ReadRepo sent %d requests, want none", n)
				}
			})
		}
	}
}

// TestRepoAffordancesRefusesAnotherFamilysRefUnsent holds that a reference
// another family minted never addresses a same-named repository here.
func TestRepoAffordancesRefusesAnotherFamilysRefUnsent(t *testing.T) {
	other := map[Family]Family{FamilyGitHub: FamilyGitea, FamilyGitLab: FamilyGitHub, FamilyGitea: FamilyGitLab}
	for _, family := range []Family{FamilyGitHub, FamilyGitLab, FamilyGitea} {
		t.Run(family.String(), func(t *testing.T) {
			client, sent := repoClient(t, family, "28.0.0", nil)
			_, err := client.RepoAffordances(t.Context(), ref(other[family], "example/a"))
			readRepoRefused(t, err, CodeRepoRefInvalid, KindUnknown)
			if n := len(sent()); n != 0 {
				t.Errorf("RepoAffordances sent %d requests, want none", n)
			}
		})
	}
}

func TestReadRepoAnswersAnUnseenRepositoryNotFound(t *testing.T) {
	for _, test := range []struct {
		family Family
		sel    RepoSelector
	}{
		{FamilyGitHub, ByRef(ref(FamilyGitHub, "example/gone"))},
		{FamilyGitHub, ByForgeID(5)},
		{FamilyGitLab, ByForgeID(5)},
		{FamilyGitea, ByRef(ref(FamilyGitea, "example/gone"))},
		{FamilyGitea, ByForgeID(5)},
	} {
		t.Run(test.family.String(), func(t *testing.T) {
			client, _ := repoClient(t, test.family, "28.0.0", map[string]repoAnswer{"GET /api/v3/versions": {body: githubVersionsBody}})
			_, err := client.ReadRepo(t.Context(), test.sel)
			readRepoRefused(t, err, CodeRepoOrPRNotVisible, KindNotFound)
		})
	}
}

// TestGiteaFamilyReadRepoRefusesAnOwnerNoLoginAddresses holds that the owner
// read before Gitea 28 never sends a record's owner login that is no login.
func TestGiteaFamilyReadRepoRefusesAnOwnerNoLoginAddresses(t *testing.T) {
	client, sent := repoClient(t, FamilyGitea, "1.22.0", map[string]repoAnswer{
		"GET /api/v1/repos/example/a": {body: `{"id":3,"full_name":"example/a","owner":{"id":7,"login":"../admin"}}`},
	})
	_, err := client.ReadRepo(t.Context(), ByRef(ref(FamilyGitea, "example/a")))
	readRepoRefused(t, err, CodeAnswerMismatch, KindUpstream)
	if want := []string{"GET /api/v1/repos/example/a"}; !slices.Equal(sent(), want) {
		t.Errorf("sent %v, want %v", sent(), want)
	}
}

func TestGitLabReadRepoReadsTheOwnersKindFromItsNamespace(t *testing.T) {
	client, _ := repoClient(t, FamilyGitLab, "", map[string]repoAnswer{
		"GET /api/v4/projects/someone%2Fa": {body: `{"id":3,"path_with_namespace":"someone/a","namespace":{"id":9,"kind":"user","full_path":"someone"}}`},
	})
	got, err := client.ReadRepo(t.Context(), ByRef(ref(FamilyGitLab, "someone/a")))
	if err != nil {
		t.Fatalf("ReadRepo = %v, want nil", err)
	}
	if want := (Owner{ForgeID: 9, Login: "someone", Kind: OwnerUser}); got.Owner != want {
		t.Errorf("ReadRepo Owner = %+v, want %+v", got.Owner, want)
	}
}
