package connect_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"html"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/connect"
	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/appsetup"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/go/api"
)

const (
	address = "https://scout.home.example"
	grave   = "sites.manage"
)

var (
	octo   = forgeapi.Owner{Login: "octo-org", ForgeID: 7, Kind: forgeapi.OwnerOrg}
	taken  = api.Code{Name: "site_taken", Status: 409, About: "This account has an App already."}
	newKey = sync.OnceValues(func() (string, error) {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return "", err
		}
		return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})), nil
	})
)

// app is a small app with the calls, beside a GitHub that turns "code-1" into
// an App of octo-org.
type app struct {
	hub     *githubtest.Fake
	site    forgeapi.Connection
	key     string
	url     string
	address string
	log     bytes.Buffer
	stored  []appsetup.App
	refuse  error
}

func open(t *testing.T) *app {
	t.Helper()
	return openWith(t, "/settings/sites")
}

func openWith(t *testing.T, page string) *app {
	t.Helper()
	key, err := newKey()
	if err != nil {
		t.Fatal(err)
	}
	f := githubtest.NewTLS(t, forgeapi.ProductGitHubCom)
	f.Owners.Add(octo)
	made := githubtest.App{ID: 11, Slug: "scout-home", Name: "scout-home", ClientID: "Iv23abc", Owner: octo, Permissions: map[string]string{"metadata": "read", "checks": "read"}}
	f.Apps.SetApp(&made)
	f.Apps.AddManifest("code-1", &githubtest.Manifest{PEM: key, ClientSecret: "client-secret", WebhookSecret: "hook-secret", App: made})
	site, opts := f.Connection()
	site.Credential, site.Anonymous = nil, false

	a := &app{hub: f, site: site, key: key, address: address}
	log := slog.New(slog.NewTextHandler(&a.log, nil))
	changes := api.NewChanges("1.0.0")
	calls, err := connect.Calls(connect.Config{
		Setups: appsetup.New(opts...), Needs: grave, Ask: a.ask, Store: a.store, Address: func() string { return a.address },
		Page: page, Codes: []api.Code{taken}, Changes: changes, Log: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	h, err := api.New(api.Config{
		Title: "scout", Version: "1.0", Calls: calls, Changes: changes, Log: log,
		Permissions: []api.Permission{{Name: grave, About: "Change the sites.", Grave: true}},
		Guard: func(r *http.Request, need string) (*api.Who, error) {
			if r.Header.Get("Authorization") == "" || need != grave {
				return nil, api.Refuse(api.SignInNeeded, "")
			}
			return &api.Who{Context: context.Background(), ID: "person:1", Name: "ann", Holds: []string{grave}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h.Bare())
	t.Cleanup(func() { h.Stop(); srv.Close() })
	a.url = srv.URL
	return a
}

func (a *app) ask(_ context.Context, want *connect.GitHubAppWant) (appsetup.Ask, error) {
	ask := appsetup.Ask{Site: a.site, Name: "scout-home", Homepage: "https://example.org", Permissions: map[string]string{"checks": "read"}}
	for _, wish := range want.Wishes {
		if wish != "merge" {
			return appsetup.Ask{}, api.Faulty("wishes", "not_allowed", "merge")
		}
		ask.Permissions["contents"] = "write"
	}
	return ask, nil
}

func (a *app) store(_ context.Context, got appsetup.App) error {
	if a.refuse != nil {
		return a.refuse
	}
	a.stored = append(a.stored, got)
	return nil
}

type answer struct {
	header http.Header
	body   string
	status int
}

// send sends a request, with the key of the app's person if signed, and does
// not follow a redirect.
func (a *app) send(t *testing.T, signed bool, method, path, body string) answer {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, a.url+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if signed {
		req.Header.Set("Authorization", "Bearer x")
	}
	res, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return answer{status: res.StatusCode, header: res.Header, body: string(b)}
}

func read[T any](t *testing.T, a answer) T {
	t.Helper()
	var out T
	if a.status != http.StatusOK {
		t.Fatalf("status %d: %s", a.status, a.body)
	}
	if err := json.Unmarshal([]byte(a.body), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func code(a answer) string {
	var out struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal([]byte(a.body), &out)
	return out.Code
}

// press opens link without a sign-in, as the person who got it, and answers
// the state its button sends to GitHub.
func (a *app) press(t *testing.T, link string) string {
	t.Helper()
	path, ok := strings.CutPrefix(link, address)
	if !ok {
		t.Fatalf("the link = %s", link)
	}
	page := a.send(t, false, "GET", path, "")
	to := regexp.MustCompile(`action="([^"]+)"`).FindStringSubmatch(page.body)
	if page.status != http.StatusOK || to == nil || !strings.Contains(page.body, "manifest") {
		t.Fatalf("the page = %d %s", page.status, page.body)
	}
	u, err := url.Parse(html.UnescapeString(to[1]))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u.String(), a.site.WebBaseURL+"/organizations/octo-org/settings/apps/new?") {
		t.Errorf("the button goes to %s", u)
	}
	return u.Query().Get("state")
}

func (a *app) start(t *testing.T, want string) string {
	t.Helper()
	return a.press(t, read[connect.GitHubAppLink](t, a.send(t, true, "POST", "/api/github-apps", want)).Link)
}

func (a *app) back(t *testing.T, query string) string {
	t.Helper()
	got := a.send(t, false, "GET", "/api/github-apps/return?"+query, "")
	if got.status != http.StatusSeeOther {
		t.Fatalf("the way back = %d %s", got.status, got.body)
	}
	return got.header.Get("Location")
}

func (a *app) waiting(t *testing.T) []connect.GitHubAppWaiting {
	t.Helper()
	got := a.send(t, true, "GET", "/api/github-apps/waiting", "")
	if strings.Contains(got.body, "PRIVATE KEY") {
		t.Error("the list shows a key")
	}
	return read[connect.GitHubAppList](t, got).Items
}

func TestTheWholeWay(t *testing.T) {
	a := open(t)
	state := a.start(t, `{"account":"octo-org","organization":true,"wishes":["merge"]}`)
	if got := a.waiting(t); len(got) != 0 {
		t.Fatalf("before GitHub answers = %+v", got)
	}
	if to := a.back(t, "code=code-1&state="+state); to != "/settings/sites?github_app=waiting" {
		t.Errorf("the person lands on %s", to)
	}
	got := a.waiting(t)
	if len(got) != 1 || got[0].Owner != "octo-org" || !got[0].OwnerIsOrg || got[0].Number != 11 || got[0].By != "ann" ||
		got[0].Server != a.site.WebBaseURL || !slices.Equal(got[0].Missing, []string{"contents: write"}) || len(got[0].Beyond) != 0 {
		t.Fatalf("what waits = %+v", got)
	}
	if len(a.stored) != 0 {
		t.Error("it was stored without a yes")
	}

	accept := "/api/github-apps/waiting/" + got[0].ID + "/accept"
	a.refuse = api.Refuse(taken, "")
	if no := a.send(t, true, "POST", accept, ""); no.status != 409 || code(no) != "site_taken" || len(a.waiting(t)) != 1 {
		t.Errorf("a store that refuses = %d %s", no.status, no.body)
	}
	a.refuse = nil
	if yes := a.send(t, true, "POST", accept, ""); yes.status != 200 || !strings.Contains(yes.body, `"owner":"octo-org"`) || len(a.stored) != 1 || a.stored[0].Key.Reveal() != a.key || len(a.waiting(t)) != 0 {
		t.Errorf("accept = %d %s", yes.status, yes.body)
	}
	if again := a.send(t, true, "POST", accept, ""); code(again) != "github_app_not_open" {
		t.Errorf("accept again = %d %s", again.status, again.body)
	}
	if strings.Contains(a.log.String(), state) || strings.Contains(a.log.String(), "PRIVATE KEY") {
		t.Errorf("the log holds a secret: %s", a.log.String())
	}
}

func TestOnlyThePermissionOpensTheCalls(t *testing.T) {
	a := open(t)
	for path, method := range map[string]string{
		"/api/github-apps": "POST", "/api/github-apps/by-hand": "POST", "/api/github-apps/bring": "POST",
		"/api/github-apps/waiting": "GET", "/api/github-apps/waiting/x/accept": "POST", "/api/github-apps/waiting/x": "DELETE",
	} {
		if got := a.send(t, false, method, path, ""); got.status != http.StatusUnauthorized {
			t.Errorf("%s %s = %d", method, path, got.status)
		}
	}
}

func TestAWayBackThatLeadsNowhere(t *testing.T) {
	a := open(t)
	const notOpen = "/settings/sites?github_app=github_app_not_open"
	state := a.start(t, `{"account":"octo-org","organization":true}`)
	for _, query := range []string{"", "code=code-1", "state=" + state, "code=code-1&state=other", "code=a&code=b&state=" + state, "code=code-1&state=x&state=" + state} {
		if to := a.back(t, query); to != notOpen {
			t.Errorf("?%s leads to %s", query, to)
		}
	}
	if to := a.back(t, "code=code-unknown&state="+state); to != "/settings/sites?github_app=github_failed" {
		t.Errorf("a code GitHub does not know leads to %s", to)
	}
	if to := a.back(t, "code=code-1&state="+state); to != notOpen {
		t.Errorf("a used state leads to %s", to)
	}
	if got := a.send(t, false, "GET", "/api/github-apps/page?link=other", ""); code(got) != "github_app_not_open" {
		t.Errorf("a link nobody gave = %d %s", got.status, got.body)
	}
	if got := a.waiting(t); len(got) != 0 {
		t.Errorf("what waits = %+v", got)
	}
	if n := strings.Count(a.log.String(), "no GitHub App came back"); n != 1 {
		t.Errorf("the log has %d lines about it, want the one of GitHub's refusal: %s", n, a.log.String())
	}
}

func TestAnAppWithoutAPage(t *testing.T) {
	a := openWith(t, "")
	state := a.start(t, `{"account":"octo-org","organization":true}`)
	for _, want := range []string{"<h1>The App is made</h1>", "<h1>No App was taken</h1><p>This was used already"} {
		got := a.send(t, false, "GET", "/api/github-apps/return?code=code-1&state="+state, "")
		if got.status != http.StatusOK || !strings.Contains(got.body, want) || strings.Contains(got.body, "<form") {
			t.Errorf("the person reads %d %s, want %s", got.status, got.body, want)
		}
	}
}

func TestAnAddressGitHubCannotUse(t *testing.T) {
	a := open(t)
	for _, address := range []string{"http://scout.example", "https://scout.example?x=", "https://scout.example/app", "https://me@scout.example", "scout.example"} {
		a.address = address
		if got := a.send(t, true, "POST", "/api/github-apps", `{"account":"ann"}`); got.status != http.StatusInternalServerError {
			t.Errorf("%s = %d %s", address, got.status, got.body)
		}
	}
}

func TestTheAppOfAnotherAccount(t *testing.T) {
	a := open(t)
	link := read[connect.GitHubAppLink](t, a.send(t, true, "POST", "/api/github-apps", `{"account":"ann"}`)).Link
	page := a.send(t, false, "GET", strings.TrimPrefix(link, address), "")
	state := regexp.MustCompile(`state=(\w+)`).FindStringSubmatch(page.body)[1]
	if to := a.back(t, "code=code-1&state="+state); to != "/settings/sites?github_app=github_app_other_account" || len(a.waiting(t)) != 0 {
		t.Errorf("it leads to %s", to)
	}
}

func TestAnAppMadeByHand(t *testing.T) {
	a := open(t)
	a.address = "" // nobody can come back
	if got := a.send(t, true, "POST", "/api/github-apps", `{"account":"octo-org","organization":true}`); code(got) != "github_app_no_address" {
		t.Errorf("start without an address = %d %s", got.status, got.body)
	}
	link := read[connect.GitHubAppLink](t, a.send(t, true, "POST", "/api/github-apps/by-hand", `{"account":"octo-org","organization":true}`))
	if link.Ends != nil || !strings.HasPrefix(link.Link, a.site.WebBaseURL+"/organizations/octo-org/settings/apps/new?") {
		t.Errorf("the link = %+v", link)
	}
	bring := func(account, number, key string) answer {
		body, err := json.Marshal(map[string]any{"account": account, "organization": true, "app": number, "key": key})
		if err != nil {
			t.Fatal(err)
		}
		return a.send(t, true, "POST", "/api/github-apps/bring", string(body))
	}
	for faulty, got := range map[string]answer{"key": bring("octo-org", "11", "no key"), "app": bring("octo-org", "1 1", a.key)} {
		if got.status/100 != 4 || !strings.Contains(got.body, `"path":"`+faulty+`"`) || strings.Contains(got.body, "no key") {
			t.Errorf("a faulty %s = %d %s", faulty, got.status, got.body)
		}
	}
	if got := bring("another-org", "11", a.key); code(got) != "github_app_other_account" {
		t.Errorf("another account = %d %s", got.status, got.body)
	}
	got := read[connect.GitHubAppWaiting](t, bring("octo-org", "11", a.key))
	if got.Owner != "octo-org" || got.Number != 11 || !maps.Equal(got.Permissions, map[string]string{"metadata": "read", "checks": "read"}) {
		t.Errorf("what waits = %+v", got)
	}
	if gone := a.send(t, true, "DELETE", "/api/github-apps/waiting/"+got.ID, ""); gone.status != 204 || len(a.waiting(t)) != 0 {
		t.Errorf("drop = %d %s", gone.status, gone.body)
	}
	if strings.Contains(a.log.String(), "PRIVATE KEY") {
		t.Error("the log holds the key")
	}
	a.hub.Answer("GET /app", http.StatusUnauthorized, nil, `{"message":"A JSON web token could not be decoded"}`)
	if got := bring("octo-org", "12", a.key); got.status != 422 || code(got) != "github_app_wrong_key" {
		t.Errorf("a key GitHub does not take = %d %s", got.status, got.body)
	}
}

func TestAFaultyWish(t *testing.T) {
	a := open(t)
	for body, path := range map[string]string{
		`{"account":"octo/org"}`:                 "account",
		`{"account":""}`:                         "account",
		`{"account":"ann","wishes":["destroy"]}`: "wishes",
		`{"account":"ann","any_account":true}`:   "any_account",
	} {
		got := a.send(t, true, "POST", "/api/github-apps", body)
		if got.status/100 != 4 || !strings.Contains(got.body, `"path":"`+path+`"`) {
			t.Errorf("%s = %d %s", body, got.status, got.body)
		}
	}
}

func TestAConfigThatLacksSomething(t *testing.T) {
	good := connect.Config{
		Setups: appsetup.New(), Needs: grave, Page: "/", Address: func() string { return "" },
		Ask: func(context.Context, *connect.GitHubAppWant) (appsetup.Ask, error) {
			return appsetup.Ask{}, errors.New("not asked")
		},
		Store: func(context.Context, appsetup.App) error { return nil },
	}
	if _, err := connect.Calls(good); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*connect.Config){
		"no setups":        func(c *connect.Config) { c.Setups = nil },
		"no store":         func(c *connect.Config) { c.Store = nil },
		"open to all":      func(c *connect.Config) { c.Needs = api.Public },
		"any signed in":    func(c *connect.Config) { c.Needs = api.SignedIn },
		"a page elsewhere": func(c *connect.Config) { c.Page = "https://example.org" },
		"another host":     func(c *connect.Config) { c.Page = "//example.org" },
	} {
		cfg := good
		change(&cfg)
		if _, err := connect.Calls(cfg); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
