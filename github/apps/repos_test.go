package apps_test

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/github/apps"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/go/core/masked/maskedtest"
)

const (
	inventoryRoute = "GET /installation/repositories"
	readCRoute     = "GET /repositories/3"
)

var (
	octoOrg = forgeapi.Owner{ForgeID: 7, Login: "octo-org", Kind: forgeapi.OwnerOrg}
	rsaKey  = sync.OnceValues(func() (*rsa.PrivateKey, error) { return rsa.GenerateKey(rand.Reader, 2048) })
)

// estate is a TLS fake answering as p holding octo-org's repositories A (1),
// B (2) and private C (3), with the App installed on the organization's
// every repository as installation 42.
func estate(t *testing.T, p forgeapi.Product) *githubtest.Fake {
	t.Helper()
	return estateOf(t, p, &githubtest.Installation{ID: 42, Account: octoOrg})
}

// estateOf is octo-org's A, B and private C on a TLS fake of p holding in.
func estateOf(t *testing.T, p forgeapi.Product, in *githubtest.Installation) *githubtest.Fake {
	t.Helper()
	f := githubtest.NewTLS(t, p)
	f.Owners.Add(octoOrg)
	for i, name := range []string{"a", "b", "c"} {
		f.AddRepo(&githubtest.Repo{ID: int64(i + 1), Name: name, Owner: octoOrg, DefaultBranch: "main", Private: name == "c"})
	}
	f.Apps.AddInstallation(in)
	return f
}

// installationClient is a client on f whose source is an App source of
// installation 42 under grant, the source opened with appOpts too.
func installationClient(t *testing.T, f *githubtest.Fake, grant creds.AppGrant, appOpts ...forgeapi.Option) *forgeapi.Client {
	t.Helper()
	pk, err := rsaKey()
	if err != nil {
		t.Fatalf("Setup: rsa.GenerateKey: %v", err)
	}
	key, err := creds.NewAppKey("123456", pk)
	if err != nil {
		t.Fatalf("Setup: NewAppKey: %v", err)
	}
	conn, reach := f.Connection()
	s, err := creds.NewAppSource(conn, key, creds.AppSourceConfig{Installation: creds.InstallationByID(42), Grant: grant}, slices.Concat(reach, appOpts)...)
	if err != nil {
		t.Fatalf("Setup: NewAppSource: %v", err)
	}
	conn.Credential = s
	c, err := forgeapi.Open(t.Context(), conn, append(reach, forgeapi.WithRetries(0))...)
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

func walk(t *testing.T, c *forgeapi.Client, opts ...forgeapi.ListOption) ([]forgeapi.Repository, error) {
	t.Helper()
	return forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Repository], error) {
		return apps.ListInstallationRepos(ctx, c, opts...)
	}, func(r forgeapi.Repository) int64 { return r.ForgeID }, opts...)
}

func ids(repos []forgeapi.Repository) []int64 {
	out := make([]int64, 0, len(repos))
	for i := range repos {
		out = append(out, repos[i].ForgeID)
	}
	return out
}

// A token minted naming no repository reaches every one the installation
// does, and one naming repositories reaches only those
// (https://docs.github.com/en/rest/apps/apps#create-an-installation-access-token-for-an-app),
// so only the first lists the installation's inventory
// (https://docs.github.com/en/rest/apps/installations#list-repositories-accessible-to-the-app-installation).
func TestTheInventoryAnswersOnlyOnASourceReportingTheWholeGrant(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitHubCom, forgeapi.ProductGHES} {
		t.Run(p.String(), func(t *testing.T) {
			t.Run("the_whole_grant", func(t *testing.T) {
				f := estate(t, p)
				c := installationClient(t, f, creds.FullGrant())
				all, err := walk(t, c)
				if err != nil || !slices.Equal(ids(all), []int64{1, 2, 3}) {
					t.Errorf("the walk = (%v, %v), want A, B and private C", ids(all), err)
				}
				if r, err := apps.ReadInstallationRepo(t.Context(), c, 3); err != nil || r.ForgeID != 3 || r.Visibility != forgeapi.VisibilityPrivate || r.Ref.Selector != "octo-org/c" {
					t.Errorf("ReadInstallationRepo(C) = (%+v, %v), want private C", r, err)
				}
			})
			t.Run("the_whole_grant_on_a_selected_installation", func(t *testing.T) {
				f := estateOf(t, p, &githubtest.Installation{ID: 42, Account: octoOrg, Selected: true, Repos: []int64{1, 2, 3}})
				c := installationClient(t, f, creds.FullGrant())
				all, err := walk(t, c)
				if err != nil || !slices.Equal(ids(all), []int64{1, 2, 3}) {
					t.Errorf("the walk = (%v, %v), want A, B and private C", ids(all), err)
				}
				if r, err := apps.ReadInstallationRepo(t.Context(), c, 3); err != nil || r.ForgeID != 3 || r.Visibility != forgeapi.VisibilityPrivate {
					t.Errorf("ReadInstallationRepo(C) = (%+v, %v), want private C", r, err)
				}
			})
			t.Run("a_grant_narrowed_to_a_and_b", func(t *testing.T) {
				f := estate(t, p)
				c := installationClient(t, f, creds.AppGrant{Permissions: map[string]string{"metadata": "read"}, Repositories: []string{"a", "b"}})
				_, err := walk(t, c)
				if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid {
					t.Errorf("the walk = %v, want %q", err, forgeapi.CodeRequestInvalid)
				}
				_, err = apps.ReadInstallationRepo(t.Context(), c, 3)
				if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid || e.Kind == forgeapi.KindNotFound {
					t.Errorf("ReadInstallationRepo(C) = %v, want %q and not C gone", err, forgeapi.CodeRequestInvalid)
				}
				if n, m := f.Sent(inventoryRoute), f.Sent(readCRoute); n != 0 || m != 0 {
					t.Errorf("the fake saw %d inventory and %d C reads, want none", n, m)
				}
			})
			t.Run("a_source_reporting_nothing", func(t *testing.T) {
				f := estate(t, p)
				c := f.Client(t, "ghs_consumer_source")
				_, err := walk(t, c)
				if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid {
					t.Errorf("the walk = %v, want %q", err, forgeapi.CodeRequestInvalid)
				}
				_, err = apps.ReadInstallationRepo(t.Context(), c, 3)
				if e := asError(t, err); e.Code != forgeapi.CodeRequestInvalid {
					t.Errorf("ReadInstallationRepo(C) = %v, want %q", err, forgeapi.CodeRequestInvalid)
				}
				if n, m := f.Sent(inventoryRoute), f.Sent(readCRoute); n != 0 || m != 0 {
					t.Errorf("the fake saw %d inventory and %d C reads, want none", n, m)
				}
			})
		})
	}
}

func TestTheInventoryIsRefusedToAnAnonymousClient(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom)
	c := f.Client(t, "")
	if _, err := apps.ListInstallationRepos(t.Context(), c); asError(t, err).Code != forgeapi.CodeAnonymousRefused {
		t.Errorf("ListInstallationRepos = %v, want %q", err, forgeapi.CodeAnonymousRefused)
	}
	if got := f.Requests(); len(got) != 0 {
		t.Errorf("the fake saw %v, want nothing sent", got)
	}
}

// pageOf is a repository page of GitHub's shape answering row ids of
// octo-org's under total.
func pageOf(total int, ids ...int64) string {
	body := `{"total_count":` + strconv.Itoa(total) + `,"repositories":[`
	for i, id := range ids {
		if i > 0 {
			body += ","
		}
		n := strconv.FormatInt(id, 10)
		body += `{"id":` + n + `,"name":"r` + n + `","full_name":"octo-org/r` + n + `","private":false,` +
			`"owner":{"login":"octo-org","id":7,"type":"Organization"},"html_url":"https://github.com/octo-org/r` + n + `"}`
	}
	return body + "]}"
}

// The whole walk's rules are the base's (forgeapi.ListAll): a key met twice
// is a list that moved, and equal counts do not show a replacement, which
// only the by-id read settles.
func TestAWholeWalkOfTheInventoryHoldsItsKeysAndTotal(t *testing.T) {
	t.Run("an_id_met_twice", func(t *testing.T) {
		f := estate(t, forgeapi.ProductGitHubCom)
		c := installationClient(t, f, creds.FullGrant())
		var pages atomic.Int32
		_, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Repository], error) {
			if pages.Add(1) == 2 {
				f.Answer(inventoryRoute, http.StatusOK, nil, pageOf(3, 2))
			}
			return apps.ListInstallationRepos(ctx, c, opts...)
		}, func(r forgeapi.Repository) int64 { return r.ForgeID }, forgeapi.WithPageBound(2))
		if e := asError(t, err); e.Code != forgeapi.CodeListChanged {
			t.Errorf("the walk = %v, want %q", err, forgeapi.CodeListChanged)
		}
	})
	t.Run("a_replacement_of_one_repository", func(t *testing.T) {
		f := estate(t, forgeapi.ProductGitHubCom)
		c := installationClient(t, f, creds.FullGrant())
		var pages atomic.Int32
		all, err := forgeapi.ListAll(t.Context(), func(ctx context.Context, opts ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Repository], error) {
			if pages.Add(1) == 2 {
				f.Answer(inventoryRoute, http.StatusOK, nil, pageOf(3, 4))
			}
			return apps.ListInstallationRepos(ctx, c, opts...)
		}, func(r forgeapi.Repository) int64 { return r.ForgeID }, forgeapi.WithPageBound(2))
		if err != nil || !slices.Equal(ids(all), []int64{1, 2, 4}) {
			t.Fatalf("the walk = (%v, %v), want A, B and D", ids(all), err)
		}
		if r, err := apps.ReadInstallationRepo(t.Context(), c, 3); err != nil || r.ForgeID != 3 {
			t.Errorf("ReadInstallationRepo(C) = (%+v, %v), want C, still the installation's", r, err)
		}
	})
}

func TestReadInstallationRepoAnswersARepositoryOutsideTheInstallationGone(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom)
	other := forgeapi.Owner{ForgeID: 8, Login: "elsewhere", Kind: forgeapi.OwnerOrg}
	f.Owners.Add(other)
	f.AddRepo(&githubtest.Repo{ID: 9, Name: "private", Owner: other, Private: true})
	c := installationClient(t, f, creds.FullGrant())
	for _, id := range []int64{9, 99} {
		_, err := apps.ReadInstallationRepo(t.Context(), c, id)
		if e := asError(t, err); e.Kind != forgeapi.KindNotFound || e.Code != forgeapi.CodeGone {
			t.Errorf("ReadInstallationRepo(%d) = %v, want %s with %q", id, err, forgeapi.KindNotFound, forgeapi.CodeGone)
		}
	}
}

// An installation's permissions bound its private resources, and some
// endpoints serve public resources without them
// (https://docs.github.com/en/rest/authentication/permissions-required-for-github-apps),
// a public repository's record among them, so only the App's installation
// lookup
// (https://docs.github.com/en/rest/apps/apps#get-a-repository-installation-for-the-authenticated-app)
// tells whether the installation holds a public one. The fake answers that
// lookup only under the App's JWT.
func TestReadInstallationRepoAsksTheAppWhetherTheInstallationHoldsAPublicRepository(t *testing.T) {
	elsewhere := forgeapi.Owner{ForgeID: 8, Login: "elsewhere", Kind: forgeapi.OwnerOrg}
	for _, test := range []struct {
		answer, name, code string
		repos              []int64
		id                 int64
		status             int
		kind               forgeapi.ErrorKind
	}{
		{name: "an_installed_repository", repos: []int64{1, 3}, id: 1},
		{name: "a_repository_not_installed", repos: []int64{2, 3}, id: 1, kind: forgeapi.KindNotFound, code: forgeapi.CodeGone},
		{name: "another_installations_repository", repos: []int64{2, 3}, id: 9, kind: forgeapi.KindNotFound, code: forgeapi.CodeGone},
		{name: "a_lookup_naming_no_installation", repos: []int64{1, 3}, id: 1, answer: `{"account":{"login":"octo-org"}}`, kind: forgeapi.KindUpstream, code: forgeapi.CodeAnswerMismatch},
		{name: "a_refused_lookup", repos: []int64{1, 3}, id: 1, status: http.StatusForbidden, answer: `{"message":"Forbidden"}`, kind: forgeapi.KindForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := estateOf(t, forgeapi.ProductGitHubCom, &githubtest.Installation{ID: 42, Account: octoOrg, Selected: true, Repos: test.repos})
			f.Owners.Add(elsewhere)
			f.AddRepo(&githubtest.Repo{ID: 9, Name: "public", Owner: elsewhere})
			f.Apps.AddInstallation(&githubtest.Installation{ID: 43, Account: elsewhere})
			lookup := "GET /repos/octo-org/a/installation"
			if test.id == 9 {
				lookup = "GET /repos/elsewhere/public/installation"
			}
			if test.answer != "" {
				f.Answer(lookup, cmp.Or(test.status, http.StatusOK), nil, test.answer)
			}
			var logs bytes.Buffer
			c := installationClient(t, f, creds.FullGrant(), forgeapi.WithLogger(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))))
			n := len(f.Requests())
			r, err := apps.ReadInstallationRepo(t.Context(), c, test.id)
			if test.kind == forgeapi.KindUnknown {
				if err != nil || r.ForgeID != test.id || r.Visibility != forgeapi.VisibilityPublic {
					t.Errorf("ReadInstallationRepo(%d) = (%+v, %v), want the public repository", test.id, r, err)
				}
			} else if e := asError(t, err); e.Kind != test.kind || e.Code != test.code || r.ForgeID != 0 {
				t.Errorf("ReadInstallationRepo(%d) = (%+v, %v), want no repository, %s with %q", test.id, r, err, test.kind, test.code)
			}
			if got, want := own(f, n), []string{"GET /repositories/" + strconv.FormatInt(test.id, 10), lookup}; !slices.Equal(got, want) {
				t.Errorf("the read sent %v, want %v", got, want)
			}
			if got := lookupCache(t, &logs); !slices.Equal(got, []string{"off"}) {
				t.Errorf("the lookup's record lines read the cache %v, want one line reading off", got)
			}
		})
	}
}

// lookupCache is the cache attribute of each record line in logs of a GET the
// App source sent for apps.ReadInstallationRepo.
func lookupCache(t *testing.T, logs *bytes.Buffer) []string {
	t.Helper()
	var out []string
	for line := range bytes.Lines(logs.Bytes()) {
		var rec struct{ Msg, Op, Method, Cache string }
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatalf("a log line = %q: %v", line, err)
		}
		if rec.Msg == "forgeapi.request.ended" && rec.Op == "apps.ReadInstallationRepo" && rec.Method == http.MethodGet {
			out = append(out, rec.Cache)
		}
	}
	return out
}

func TestReadInstallationRepoAsksNothingMoreOfAPrivateRepository(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom)
	c := installationClient(t, f, creds.FullGrant())
	n := len(f.Requests())
	if r, err := apps.ReadInstallationRepo(t.Context(), c, 3); err != nil || r.ForgeID != 3 || r.Visibility != forgeapi.VisibilityPrivate {
		t.Errorf("ReadInstallationRepo(C) = (%+v, %v), want private C", r, err)
	}
	if got := own(f, n); !slices.Equal(got, []string{readCRoute}) {
		t.Errorf("the read sent %v, want only %s", got, readCRoute)
	}
}

// An internal repository is one its enterprise's members see
// (https://docs.github.com/en/repositories/creating-and-managing-repositories/about-repositories#about-internal-repositories),
// never served to any token, so it needs no App lookup either.
func TestReadInstallationRepoAsksNothingMoreOfAnInternalRepository(t *testing.T) {
	f := estateOf(t, forgeapi.ProductGitHubCom, &githubtest.Installation{ID: 42, Account: octoOrg, Selected: true, Repos: []int64{4}})
	f.AddRepo(&githubtest.Repo{ID: 4, Name: "d", Owner: octoOrg, DefaultBranch: "main", Private: true, Internal: true})
	c := installationClient(t, f, creds.FullGrant())
	n := len(f.Requests())
	if r, err := apps.ReadInstallationRepo(t.Context(), c, 4); err != nil || r.ForgeID != 4 || r.Visibility != forgeapi.VisibilityInternal {
		t.Errorf("ReadInstallationRepo(D) = (%+v, %v), want internal D", r, err)
	}
	if got := own(f, n); !slices.Equal(got, []string{"GET /repositories/4"}) {
		t.Errorf("the read sent %v, want only GET /repositories/4", got)
	}
}

func TestReadInstallationRepoRefusesAnAnswerNamingAnotherRepository(t *testing.T) {
	f := estate(t, forgeapi.ProductGitHubCom)
	c := installationClient(t, f, creds.FullGrant())
	f.Answer(readCRoute, http.StatusOK, nil, `{"id":4,"name":"d","full_name":"octo-org/d","owner":{"login":"octo-org","id":7,"type":"Organization"}}`)
	if _, err := apps.ReadInstallationRepo(t.Context(), c, 3); asError(t, err).Code != forgeapi.CodeAnswerMismatch {
		t.Errorf("ReadInstallationRepo(3) answered 4 = %v, want %q", err, forgeapi.CodeAnswerMismatch)
	}
}

// The user-token routes' rules are GitHub's
// (https://docs.github.com/en/rest/apps/installations#add-a-repository-to-an-app-installation,
// https://docs.github.com/en/rest/apps/installations#remove-a-repository-from-an-app-installation):
// 204 on success, 422 for an installation on every repository or the last
// repository's removal.
func TestAUserAddsAndRemovesAnInstallationsRepositories(t *testing.T) {
	f := githubtest.New(t, forgeapi.ProductGitHubCom)
	f.Owners.Add(octoOrg)
	for i, name := range []string{"a", "b"} {
		f.AddRepo(&githubtest.Repo{ID: int64(i + 1), Name: name, Owner: octoOrg})
	}
	f.Apps.AddInstallation(&githubtest.Installation{ID: 42, Account: octoOrg, Selected: true, Repos: []int64{1}})
	f.Apps.AddInstallation(&githubtest.Installation{ID: 43, Account: octoOrg})
	c := f.Client(t, "ghu_example")
	listed := func(id int64) []int64 {
		t.Helper()
		page, err := apps.ListUserInstallationRepos(t.Context(), c, id)
		if err != nil {
			t.Fatalf("ListUserInstallationRepos(%d) = %v", id, err)
		}
		return ids(page.Items)
	}
	if got := listed(42); !slices.Equal(got, []int64{1}) {
		t.Errorf("installation 42 lists %v, want A", got)
	}
	if err := apps.AddUserInstallationRepo(t.Context(), c, apps.InstallationRepo{Installation: 42, Repo: 2}); err != nil {
		t.Fatalf("AddUserInstallationRepo = %v", err)
	}
	if got := listed(42); !slices.Equal(got, []int64{1, 2}) {
		t.Errorf("installation 42 lists %v after the add, want A and B", got)
	}
	if err := apps.RemoveUserInstallationRepo(t.Context(), c, apps.InstallationRepo{Installation: 42, Repo: 1}); err != nil {
		t.Fatalf("RemoveUserInstallationRepo = %v", err)
	}
	if got := listed(42); !slices.Equal(got, []int64{2}) {
		t.Errorf("installation 42 lists %v after the removal, want B", got)
	}
	for _, r := range []apps.InstallationRepo{{Installation: 42, Repo: 2}, {Installation: 43, Repo: 1}} {
		err := apps.RemoveUserInstallationRepo(t.Context(), c, r)
		if e := asError(t, err); e.Code != forgeapi.CodeValidation {
			t.Errorf("RemoveUserInstallationRepo(%+v) = %v, want %q", r, err, forgeapi.CodeValidation)
		}
	}
	page, err := apps.ListUserInstallations(t.Context(), c)
	if err != nil || len(page.Items) != 2 || page.Items[0].AllRepositories || !page.Items[1].AllRepositories {
		t.Errorf("ListUserInstallations = (%+v, %v), want 42 on selected repositories and 43 on all", page, err)
	}
}

// plantedToken is the clone token GitHub sends a caller with push access
// in a repository record's temp_clone_token, which no output may carry.
const plantedToken = "planted-clone-token"

func TestARepositorysCloneTokenReachesNoOutput(t *testing.T) {
	record := `{"id":3,"name":"c","full_name":"octo-org/c","private":true,"temp_clone_token":"` + plantedToken + `",` +
		`"owner":{"login":"octo-org","id":7,"type":"Organization"}}`
	f := estate(t, forgeapi.ProductGitHubCom)
	var out outputs
	c := installationClient(t, f, creds.FullGrant())
	user := f.Client(t, "ghu_example", out.options()...)
	f.Answer(inventoryRoute, http.StatusOK, nil, `{"total_count":1,"repositories":[`+record+`]}`)
	f.Answer(readCRoute, http.StatusOK, nil, record)
	f.Answer("GET /user/installations/42/repositories", http.StatusOK, nil, `{"total_count":1,"repositories":[`+record+`]}`)
	var got []any
	listed, err := apps.ListInstallationRepos(t.Context(), c)
	got = append(got, listed, err)
	read, err := apps.ReadInstallationRepo(t.Context(), c, 3)
	got = append(got, read, err)
	mine, err := apps.ListUserInstallationRepos(t.Context(), user, 42)
	got = append(got, mine, err)
	if len(listed.Items) != 1 || read.ForgeID != 3 || len(mine.Items) != 1 {
		t.Fatalf("Setup: the reads answered %+v, want repository C three times", got)
	}
	value, _ := json.Marshal(got)
	out.mu.Lock()
	defer out.mu.Unlock()
	if text := fmt.Sprintf("%+v", got) + string(value) + out.logs.String(); maskedtest.Leak(text, plantedToken) {
		t.Errorf("an output carries the clone token:\n%s", text)
	}
}
