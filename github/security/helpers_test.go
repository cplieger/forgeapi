package security_test

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
)

const repoName = "octo/widgets"

var (
	owner     = forgeapi.Owner{ForgeID: 9, Login: "octo", Kind: forgeapi.OwnerOrg}
	widgetRef = forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: repoName, DisplayPath: repoName}
)

// role is the account's role a fake's repository answers.
type role int

const (
	roleRead role = iota
	roleWrite
	roleAdmin
)

// estate is a fake of product p holding repoName, the token's account
// holding r on it.
func estate(t *testing.T, p forgeapi.Product, r role) *githubtest.Fake {
	t.Helper()
	f := githubtest.New(t, p)
	f.SetUser(&githubtest.User{ID: 42, Login: "octo-user", Scopes: []string{"repo", "security_events"}})
	f.AddRepo(&githubtest.Repo{ID: 4242, Owner: owner, Name: "widgets", DefaultBranch: "main", Push: r >= roleWrite, Admin: r == roleAdmin, Private: true})
	return f
}

// records are the alert records in testdata file name, GitHub's own
// examples from its REST description.
func records(t *testing.T, name string) []map[string]any {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	var out []map[string]any
	if body[0] == '{' {
		var one map[string]any
		err = json.Unmarshal(body, &one)
		out = append(out, one)
	} else {
		err = json.Unmarshal(body, &out)
	}
	if err != nil {
		t.Fatalf("Setup: %s: %v", name, err)
	}
	return out
}

// numbered is n records cloned from r, numbered 1 to n, each open.
func numbered(r map[string]any, n int) []map[string]any {
	out := make([]map[string]any, 0, n)
	for i := 1; i <= n; i++ {
		c := maps.Clone(r)
		c["number"], c["state"] = i, "open"
		out = append(out, c)
	}
	return out
}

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

// sent is the requests f answered after its first n, the connection's own
// API version read left out.
func sent(f *githubtest.Fake, n int) []githubtest.Request {
	var out []githubtest.Request
	for _, r := range f.Requests()[n:] {
		if r.Route != "GET /versions" {
			out = append(out, r)
		}
	}
	return out
}

// routes are the routes of [sent].
func routes(f *githubtest.Fake, n int) []string {
	var out []string
	for _, r := range sent(f, n) {
		out = append(out, r.Route)
	}
	return out
}

func itoa(n int) string { return strconv.Itoa(n) }
