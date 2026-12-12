package githubtest_test

import (
	"crypto/rand"
	"crypto/rsa"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

const mintRoute = "POST /app/installations/42/access_tokens"

var appKey = sync.OnceValues(func() (*rsa.PrivateKey, error) { return rsa.GenerateKey(rand.Reader, 2048) })

// appSource is an App source of installation 42 on f under grant.
func appSource(t *testing.T, f *githubtest.Fake, grant creds.AppGrant) *creds.AppSource {
	t.Helper()
	pk, err := appKey()
	if err != nil {
		t.Fatalf("Setup: rsa.GenerateKey: %v", err)
	}
	key, err := creds.NewAppKey("123456", pk)
	if err != nil {
		t.Fatalf("Setup: NewAppKey: %v", err)
	}
	conn, reach := f.Connection()
	s, err := creds.NewAppSource(conn, key, creds.AppSourceConfig{Installation: creds.InstallationByID(42), Grant: grant}, reach...)
	if err != nil {
		t.Fatalf("Setup: NewAppSource: %v", err)
	}
	return s
}

// installed is a TLS fake answering as p with the canonical subject, a
// second repository of the organization's, and the App installed on the
// organization as installation 42.
func installed(t *testing.T, p forgeapi.Product, in githubtest.Installation) *githubtest.Fake {
	t.Helper()
	f := githubtest.NewTLS(t, p)
	f.SetUser(&user)
	f.Owners.Add(org)
	f.AddRepo(&repo)
	other := repo
	other.ID, other.Name = 4, "other"
	f.AddRepo(&other)
	in.ID, in.Account = 42, org
	f.Apps.AddInstallation(&in)
	return f
}

func TestATLSFakeServesTheBaseReads(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitHubCom, forgeapi.ProductGHES} {
		t.Run(p.String(), func(t *testing.T) {
			f := seededTLS(t, p)
			c := f.Client(t, "ghp_example")
			if a, err := c.Whoami(t.Context()); err != nil || a.Login != user.Login {
				t.Errorf("Whoami = (%+v, %v), want %s", a, err, user.Login)
			}
			if r, err := c.ReadRepo(t.Context(), forgeapi.ByForgeID(3)); err != nil || r.ForgeID != 3 {
				t.Errorf("ReadRepo = (%+v, %v), want the repository", r, err)
			}
			conn, _ := f.Connection()
			if p == forgeapi.ProductGHES && (len(conn.CABytes) == 0 || !strings.HasPrefix(conn.WebBaseURL, "https://")) {
				t.Errorf("Connection = %q with %d CA bytes, want an https base with the server's certificate", conn.WebBaseURL, len(conn.CABytes))
			}
		})
	}
}

func seededTLS(t *testing.T, p forgeapi.Product) *githubtest.Fake {
	t.Helper()
	f := githubtest.NewTLS(t, p)
	f.SetUser(&user)
	f.Owners.Add(org)
	f.AddRepo(&repo)
	return f
}

// The mint's answer, and which grant it reports, are GitHub's
// (https://docs.github.com/en/rest/apps/apps#create-an-installation-access-token-for-an-app):
// a token over the repositories named reaches only those, "selected", and
// one naming none reaches every repository the installation does.
func TestAnAppSourceMintsOnATLSFake(t *testing.T) {
	readMetadata := map[string]string{"metadata": "read"}
	tests := []struct {
		grant     creds.AppGrant
		name      string
		body      string
		repos     []string
		in        githubtest.Installation
		selection creds.RepositorySelection
		whole     bool
	}{
		{name: "the full grant of an installation on every repository", grant: creds.FullGrant(), selection: creds.RepositoriesAll, whole: true},
		{
			name: "the full grant of an installation on selected repositories", grant: creds.FullGrant(),
			in: githubtest.Installation{Selected: true, Repos: []int64{3}}, selection: creds.RepositoriesSelected, whole: true,
		},
		{
			name: "a grant naming one repository", grant: creds.AppGrant{Permissions: readMetadata, Repositories: []string{"example"}},
			body: `{"permissions":{"metadata":"read"},"repositories":["example"]}`, selection: creds.RepositoriesSelected,
			repos: []string{"example/example"},
		},
		{
			name: "a grant naming one repository by id", grant: creds.AppGrant{Permissions: readMetadata, RepositoryIDs: []int64{4}},
			body: `{"permissions":{"metadata":"read"},"repository_ids":[4]}`, selection: creds.RepositoriesSelected,
			repos: []string{"example/other"},
		},
	}
	for _, p := range []forgeapi.Product{forgeapi.ProductGitHubCom, forgeapi.ProductGHES} {
		for _, test := range tests {
			t.Run(p.String()+" "+test.name, func(t *testing.T) {
				f := installed(t, p, test.in)
				s := appSource(t, f, test.grant)
				tok, err := s.Mint(t.Context())
				if err != nil || tok.RepositorySelection != test.selection || !slices.Equal(tok.Repositories, test.repos) {
					t.Fatalf("Mint = (%v, %v, %v), want %v over %v", tok.RepositorySelection, tok.Repositories, err, test.selection, test.repos)
				}
				if tok.Permissions["metadata"] != "read" {
					t.Errorf("Mint permissions = %v, want metadata read", tok.Permissions)
				}
				acq, err := s.Acquire(t.Context())
				if err != nil || acq.Facts().WholeGrant != test.whole {
					t.Errorf("Acquire = %v, want WholeGrant %v", err, test.whole)
				}
				var bodies []string
				for _, r := range f.Requests() {
					if r.Route == mintRoute {
						bodies = append(bodies, r.Body)
					}
				}
				if len(bodies) != 2 || bodies[0] != test.body || f.Apps.Minted() != 2 {
					t.Errorf("the mints carried %q (%d minted), want two carrying %q", bodies, f.Apps.Minted(), test.body)
				}
				conn, reach := f.Connection()
				conn.Credential = s
				c, err := forgeapi.Open(t.Context(), conn, reach...)
				if err != nil {
					t.Fatalf("Open on the App source = %v", err)
				}
				defer c.Close()
				if r, err := c.ReadRepo(t.Context(), forgeapi.ByForgeID(3)); err != nil || r.ForgeID != 3 {
					t.Errorf("ReadRepo on the App source = (%+v, %v), want the repository", r, err)
				}
			})
		}
	}
}

func TestTheMintRefusesARepositoryOutsideTheInstallation(t *testing.T) {
	f := installed(t, forgeapi.ProductGHES, githubtest.Installation{Selected: true, Repos: []int64{3}})
	s := appSource(t, f, creds.AppGrant{Permissions: map[string]string{"metadata": "read"}, Repositories: []string{"other"}})
	if _, err := s.Mint(t.Context()); err == nil {
		t.Fatal("Mint naming a repository the installation does not reach succeeded, want GitHub's 422")
	}
	if n := f.Apps.Minted(); n != 0 || f.Sent(mintRoute) != 1 {
		t.Errorf("the fake minted %d after %d request(s), want none after one", n, f.Sent(mintRoute))
	}
}

func TestTheMintAnswersOnlyTheAppsJWTForAnInstallationItHolds(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.Owners.Add(org)
	f.Apps.AddInstallation(&githubtest.Installation{ID: 42, Account: org})
	for _, test := range []struct {
		name, path, auth string
		status           int
	}{
		{name: "no authorization", path: "/app/installations/42/access_tokens", status: http.StatusUnauthorized},
		{name: "a token", path: "/app/installations/42/access_tokens", auth: "Bearer ghp_example", status: http.StatusUnauthorized},
		{name: "an empty JWT part", path: "/app/installations/42/access_tokens", auth: "Bearer a..c", status: http.StatusUnauthorized},
		{name: "another installation", path: "/app/installations/43/access_tokens", auth: "Bearer a.b.c", status: http.StatusNotFound},
		{name: "the JWT", path: "/app/installations/42/access_tokens", auth: "Bearer a.b.c", status: http.StatusCreated},
	} {
		t.Run(test.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.APIURL()+test.path, http.NoBody)
			if err != nil {
				t.Fatalf("Setup: NewRequest: %v", err)
			}
			if test.auth != "" {
				req.Header.Set("Authorization", test.auth)
			}
			resp, err := http.DefaultTransport.RoundTrip(req)
			if err != nil {
				t.Fatalf("POST %s: %v", test.path, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != test.status {
				t.Errorf("POST %s = %d, want %d", test.path, resp.StatusCode, test.status)
			}
		})
	}
	if n := f.Apps.Minted(); n != 1 {
		t.Errorf("the fake minted %d, want 1", n)
	}
}

func TestTheRepositoryInstallationAnswersTheAppsJWTWithTheInstallationThatReachesIt(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.Owners.Add(org)
	elsewhere := forgeapi.Owner{ForgeID: 8, Login: "elsewhere", Kind: forgeapi.OwnerOrg}
	f.Owners.Add(elsewhere)
	f.AddRepo(&repo)
	outside := repo
	outside.ID, outside.Name = 4, "outside"
	f.AddRepo(&outside)
	theirs := repo
	theirs.ID, theirs.Owner = 9, elsewhere
	f.AddRepo(&theirs)
	f.Apps.AddInstallation(&githubtest.Installation{ID: 42, Account: org, Selected: true, Repos: []int64{3}})
	f.Apps.AddInstallation(&githubtest.Installation{ID: 43, Account: elsewhere})
	for _, test := range []struct {
		name, path, auth, body string
		status                 int
	}{
		{name: "no authorization", path: "/repos/example/example/installation", status: http.StatusUnauthorized},
		{name: "a token", path: "/repos/example/example/installation", auth: "Bearer ghs_example", status: http.StatusUnauthorized},
		{name: "an installed repository", path: "/repos/example/example/installation", auth: "Bearer a.b.c", status: http.StatusOK, body: `"id":42,`},
		{name: "another installation's", path: "/repos/elsewhere/example/installation", auth: "Bearer a.b.c", status: http.StatusOK, body: `"id":43,`},
		{name: "a repository not installed", path: "/repos/example/outside/installation", auth: "Bearer a.b.c", status: http.StatusNotFound},
		{name: "no such repository", path: "/repos/example/missing/installation", auth: "Bearer a.b.c", status: http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.APIURL()+test.path, http.NoBody)
			if err != nil {
				t.Fatalf("Setup: NewRequest: %v", err)
			}
			if test.auth != "" {
				req.Header.Set("Authorization", test.auth)
			}
			resp, err := http.DefaultTransport.RoundTrip(req)
			if err != nil {
				t.Fatalf("GET %s: %v", test.path, err)
			}
			defer resp.Body.Close()
			got, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != test.status || !strings.Contains(string(got), test.body) {
				t.Errorf("GET %s = %d %s, want %d holding %s", test.path, resp.StatusCode, got, test.status, test.body)
			}
		})
	}
}

func TestAnAppSourceRefusesAPlaintextFake(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGHES)
	pk, err := appKey()
	if err != nil {
		t.Fatalf("Setup: rsa.GenerateKey: %v", err)
	}
	key, err := creds.NewAppKey("123456", pk)
	if err != nil {
		t.Fatalf("Setup: NewAppKey: %v", err)
	}
	conn, reach := f.Connection()
	_, err = creds.NewAppSource(conn, key, creds.AppSourceConfig{Installation: creds.InstallationByID(42), Grant: creds.FullGrant()}, reach...)
	if e := asError(t, err); e.Code != forgeapi.CodePlaintextRefused {
		t.Errorf("NewAppSource on a plaintext fake = %v, want %q", err, forgeapi.CodePlaintextRefused)
	}
}
