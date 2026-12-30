package forgewire

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/go/core/masked"
)

// forgeOptions reach a githubtest GHES fake on the loopback over plain HTTP.
var forgeOptions = []forgeapi.Option{
	forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler)),
	forgeapi.WithPlaintextHTTP(true), forgeapi.WithPrivateAddresses(true),
}

// fakeForge is a GHES fake whose account is "person" with a classic token's
// scopes, reaching the organizations orgs names.
type fakeForge struct {
	*githubtest.Fake
	web string
}

func newForge(t *testing.T, orgs int) *fakeForge {
	t.Helper()
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.SetUser(&githubtest.User{Login: "person", ID: 7, Scopes: []string{"repo", "read:org"}})
	for i := range orgs {
		f.Owners.Add(forgeapi.Owner{Login: fmt.Sprintf("org%03d", i), ForgeID: int64(100 + i), Kind: forgeapi.OwnerOrg})
	}
	return &fakeForge{Fake: f, web: strings.TrimSuffix(f.APIURL(), "/api/v3")}
}

func (f *fakeForge) conn() forgeapi.Connection {
	return forgeapi.Connection{WebBaseURL: f.web, Family: forgeapi.FamilyGitHub}
}

// forgeConnector is a Connector over store whose clients reach the fakes.
func forgeConnector(t *testing.T, store *app, mod func(*Config)) *Connector {
	t.Helper()
	cfg := Config{Custody: store.custody, ClientOptions: forgeOptions, Logger: slog.New(slog.DiscardHandler)}
	if mod != nil {
		mod(&cfg)
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatalf("Setup: New = %v", err)
	}
	return c
}

var person = Caller{Principal: "owner", Session: "s1"}

func patDraft(f *fakeForge, token string) *Draft {
	return &Draft{Key: "forge", Connection: f.conn(), Credential: Credential{Token: masked.NewSecret(token)}}
}

func mustCheck(t *testing.T, c *Connector, caller Caller, d *Draft) Checked {
	t.Helper()
	ck, err := c.Check(t.Context(), caller, d)
	if err != nil {
		t.Fatalf("Check = %v", err)
	}
	return ck
}

func TestCheckAnswersTheGrantThroughTheAccessors(t *testing.T) {
	f := newForge(t, 101)
	c := forgeConnector(t, testStore(t), nil)
	d := patDraft(f, "ghp_one")
	d.Probe = &Probe{Owner: "org001", Needs: []string{"issues:write", "contents:read"}}
	ck := mustCheck(t, c, person, d)
	r := ck.Result()
	want, err := f.Client(t, "ghp_one", forgeOptions...).GrantCaps(t.Context(), forgeapi.WithProbe("org001", "issues:write", "contents:read"))
	if err != nil {
		t.Fatalf("Setup: GrantCaps = %v", err)
	}
	t.Run("one entry per grant key in order", func(t *testing.T) {
		keys := forgeapi.GrantCapabilities()
		if len(r.Grant) != len(keys) {
			t.Fatalf("Grant has %d entries; want %d", len(r.Grant), len(keys))
		}
		for i, k := range keys {
			s, e := want.Support(k)
			if g := r.Grant[i]; g.Key != string(k) || g.Support != Support(s.String()) || !reflect.DeepEqual(g.Evidence, evidenceOf(e)) {
				t.Errorf("Grant[%d] = %+v; want %s %v %q", i, g, k, s, e.Detail)
			}
		}
	})
	t.Run("the probed owner's reach", func(t *testing.T) {
		s, e := want.Reaches()
		if r.Reach == nil || r.Reach.Key != "org001" || r.Reach.Support != Support(s.String()) || r.Reach.Evidence.Detail != e.Detail {
			t.Errorf("Reach = %+v; want org001 %v %q", r.Reach, s, e.Detail)
		}
	})
	t.Run("one entry per permission in request order", func(t *testing.T) {
		var keys []string
		for _, p := range r.Permissions {
			s, e := want.Holds(p.Key)
			if p.Support != Support(s.String()) || p.Evidence.Detail != e.Detail {
				t.Errorf("Permissions %q = %v %q; want %v %q", p.Key, p.Support, p.Evidence.Detail, s, e.Detail)
			}
			keys = append(keys, p.Key)
		}
		if !slices.Equal(keys, []string{"issues:write", "contents:read"}) {
			t.Errorf("Permissions keys = %q; want issues:write, contents:read", keys)
		}
	})
	t.Run("the first owner page, marked partial", func(t *testing.T) {
		if len(r.Owners) != forgeapi.DefaultPageBound || !r.OwnersPartial || r.Owners[0].Login != "person" {
			t.Errorf("Owners = %d, partial %v; want %d led by person, partial", len(r.Owners), r.OwnersPartial, forgeapi.DefaultPageBound)
		}
	})
	t.Run("the token kind and a ticket", func(t *testing.T) {
		if r.Credential != "classic" || r.Ticket == "" {
			t.Errorf("Credential = %v, ticket %q; want classic and a ticket", r.Credential, r.Ticket)
		}
	})
	t.Run("the wire form carries every verdict", func(t *testing.T) {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatalf("Marshal = %v", err)
		}
		var got struct {
			Grant       []map[string]any `json:"grant"`
			Permissions []map[string]any `json:"permissions"`
		}
		if err := json.Unmarshal(b, &got); err != nil || len(got.Grant) != len(r.Grant) || len(got.Permissions) != 2 || got.Grant[0]["key"] == nil {
			t.Errorf("Unmarshal = %v, %d grant, %d permissions; want every entry keyed", err, len(got.Grant), len(got.Permissions))
		}
	})
}

func TestCheckAnswersAWholeOwnerListAsWhole(t *testing.T) {
	f := newForge(t, 2)
	ck := mustCheck(t, forgeConnector(t, testStore(t), nil), person, patDraft(f, "ghp_one"))
	r := ck.Result()
	if len(r.Owners) != 3 || r.OwnersPartial || r.Reach != nil || len(r.Permissions) != 0 {
		t.Errorf("Result = %d owners, partial %v, reach %v, %d permissions; want 3 whole, no probe", len(r.Owners), r.OwnersPartial, r.Reach, len(r.Permissions))
	}
	b, err := json.Marshal(r)
	if err != nil || !strings.Contains(string(b), `"permissions":[]`) || !strings.Contains(string(b), `"checks":[]`) {
		t.Errorf("Marshal = %s, %v; want empty lists, never null", b, err)
	}
}

func TestResultAnswersEmptyListsForNothingRead(t *testing.T) {
	r := (&Checked{}).Result()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("Marshal = %v", err)
	}
	for _, member := range []string{`"owners":[]`, `"permissions":[]`, `"checks":[]`} {
		if !strings.Contains(string(b), member) {
			t.Errorf("Marshal = %s; want %s", b, member)
		}
	}
	if strings.Contains(string(b), `"reach"`) || len(r.Grant) != len(forgeapi.GrantCapabilities()) {
		t.Errorf("Marshal = %s; want no reach and every grant key", b)
	}
}

func TestCheckRunsTheConsumerChecksInOrder(t *testing.T) {
	f := newForge(t, 1)
	answer := func(v any) func(context.Context, *forgeapi.Client, Caps) (any, error) {
		return func(_ context.Context, _ *forgeapi.Client, caps Caps) (any, error) {
			caps.Owners[0].Login = "changed"
			return v, nil
		}
	}
	checks := []Check{
		{Name: "first", Run: answer(map[string]int{"n": 1})},
		{Name: "absent", Run: answer(nil)},
		{Name: "last", Run: answer("two")},
	}
	t.Run("each non-nil value encoded, in order", func(t *testing.T) {
		c := forgeConnector(t, testStore(t), func(cfg *Config) { cfg.Checks = checks })
		ck := mustCheck(t, c, person, patDraft(f, "ghp_one"))
		got := make([]string, 0, len(ck.Checks))
		for _, a := range ck.Checks {
			got = append(got, a.Check+"="+string(a.Value))
		}
		if !slices.Equal(got, []string{`first={"n":1}`, `last="two"`}) {
			t.Errorf("Checks = %q; want first and last encoded", got)
		}
		if ck.Caps.Owners[0].Login != "person" {
			t.Errorf("Owners[0] = %q; a check's edit reached the answer", ck.Caps.Owners[0].Login)
		}
	})
	t.Run("a check's error is the check's refusal", func(t *testing.T) {
		refused := errors.New("not installed")
		c := forgeConnector(t, testStore(t), func(cfg *Config) {
			cfg.Checks = []Check{{Name: "app", Run: func(context.Context, *forgeapi.Client, Caps) (any, error) { return nil, refused }}}
		})
		if _, err := c.Check(t.Context(), person, patDraft(f, "ghp_one")); !errors.Is(err, refused) {
			t.Errorf("Check = %v; want the check's error", err)
		}
	})
	t.Run("a value that does not encode", func(t *testing.T) {
		c := forgeConnector(t, testStore(t), func(cfg *Config) { cfg.Checks = []Check{{Name: "bad", Run: answer(func() {})}} })
		if _, err := c.Check(t.Context(), person, patDraft(f, "ghp_one")); err == nil || !strings.Contains(err.Error(), `"bad"`) {
			t.Errorf("Check = %v; want a refusal naming the check", err)
		}
	})
}

func TestCheckRefusesAnInvalidDraftBeforeAnyRequest(t *testing.T) {
	f := newForge(t, 0)
	c := forgeConnector(t, testStore(t), nil)
	key := appPEM(t)
	cases := map[string]func(d *Draft){
		"no key":                  func(d *Draft) { d.Key = "" },
		"an anonymous connection": func(d *Draft) { d.Connection.Anonymous = true },
		"its own credential":      func(d *Draft) { d.Connection.Credential = staticToken("ghp_two") },
		"no credential":           func(d *Draft) { d.Credential = Credential{} },
		"a token and a kept one":  func(d *Draft) { d.Keep.Credential = true },
		"a token and an App key":  func(d *Draft) { d.Credential.App = &AppKey{PEM: key, Issuer: "Iv1"} },
		"an App key, no issuer":   func(d *Draft) { d.Credential = Credential{App: &AppKey{PEM: key}} },
		"an App key and a kept one": func(d *Draft) {
			d.Credential, d.Keep.Credential = Credential{App: &AppKey{PEM: key, Issuer: "Iv1"}}, true
		},
		"an App with no key":    func(d *Draft) { d.Credential = Credential{App: &AppKey{Issuer: "Iv1"}} },
		"a probe with no owner": func(d *Draft) { d.Probe = &Probe{Needs: []string{"contents:read"}} },
		"no family":             func(d *Draft) { d.Connection.Family = forgeapi.FamilyUnknown },
	}
	for name, mod := range cases {
		t.Run(name, func(t *testing.T) {
			d := patDraft(f, "ghp_one")
			mod(d)
			if _, err := c.Check(t.Context(), person, d); !errors.Is(err, ErrDraftInvalid) {
				t.Errorf("Check = %v; want ErrDraftInvalid", err)
			}
		})
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("the forge saw %d requests; want none", n)
	}
}

// staticToken is a credential source the consumer set on its own connection.
type staticToken string

func (s staticToken) Token(context.Context) (string, error) { return string(s), nil }
func (staticToken) Kind() forgeapi.CredKind                 { return forgeapi.CredKindStatic }
func (staticToken) State() forgeapi.CredState               { return forgeapi.CredValid }

// A check that moves a saved token waits for a refresh of it, and sends the token
// that came of that.
func TestACheckOfAMoveWaitsForTheRefresh(t *testing.T) {
	saved := newRefreshingForge(t)
	moved := newForge(t, 0)
	a := testStore(t)
	rec := dueToken(t, a, saved)
	c := forgeConnector(t, a, nil)
	saved.reached, saved.stall = make(chan struct{}, 1), make(chan struct{})
	src, err := a.custody.Source(saved.conn(), "forge", rec.Binding, forgeOptions...)
	if err != nil {
		t.Fatalf("Setup: Source = %v", err)
	}
	refresh := make(chan struct{})
	go func() { defer close(refresh); _, _ = src.Token(context.Background()) }()
	<-saved.reached
	retarget := person
	retarget.Retarget = true
	done := make(chan error, 1)
	go func() {
		_, err := c.Check(context.Background(), retarget, &Draft{Key: "forge", Connection: moved.conn(), Keep: Keep{Credential: true}})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("Check = %v during the refresh; want it to wait", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(saved.stall)
	<-refresh
	if err := <-done; err != nil {
		t.Errorf("Check after the refresh = %v", err)
	}
}

// TestATokenThatMayNotListOrganizationsSignsIn has GitHub refuse that one list, as it
// does for a token that holds none of the scopes it accepts there.
func TestATokenThatMayNotListOrganizationsSignsIn(t *testing.T) {
	f := newForge(t, 2)
	f.Answer("GET /user/orgs", http.StatusForbidden, http.Header{"X-Oauth-Scopes": {"gist"}, "X-Accepted-Oauth-Scopes": {"admin:org, read:org, repo, user, write:org"}},
		`{"message":"You need at least read:org scope or user scope to list your organizations."}`)
	c := forgeConnector(t, testStore(t), nil)
	ck := mustCheck(t, c, person, patDraft(f, "ghp_one"))
	if r := ck.Result(); r.Account != "person" || len(r.Owners) != 1 || r.Owners[0].Login != "person" || !r.OwnersPartial {
		t.Errorf("Result = %+v, want person alone, in part", r)
	}
}

// TestATestNamesItsServerInTheLog tests connections that work, that the forge
// refuses, and that wait for the person: each that asks leaves one line.
func TestATestNamesItsServerInTheLog(t *testing.T) {
	a := newAppForge(t)
	var logs strings.Builder
	a.c.cfg.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	line := func(d *Draft) string {
		t.Helper()
		logs.Reset()
		_, _ = a.c.Check(t.Context(), person, d)
		_, text, _ := strings.Cut(strings.TrimSpace(logs.String()), "msg=")
		return text
	}
	at, err := url.Parse(a.conn.WebBaseURL)
	if err != nil {
		t.Fatal(err)
	}
	server := at.Scheme + "://" + at.Host
	good := a.draft(Credential{Token: masked.NewSecret("ghp_a-token")})
	if got, want := line(good), "forgewire.connection.tested server="+server+" ok=true code=\"\""; got != want {
		t.Errorf("a test that works logs %q, want %q", got, want)
	}
	a.connect(t, good)
	a.SetUser(&githubtest.User{Login: "somebody", ID: 8})
	if got := line(good); got != "forgewire.connection.tested server="+server+" ok=false code=connection_account_changed" {
		t.Errorf("a test of another account logs %q, want one line with its code", got)
	}
	moved := a.draft(Credential{})
	moved.Keep.Credential, moved.Connection.WebBaseURL = true, "https://git.example"
	if got := line(moved); got != "" {
		t.Errorf("a test that waits for the person logs %q", got)
	}
	bad := a.draft(Credential{Token: masked.NewSecret("ghp_a-token")})
	for _, address := range []string{"https://user:a-password@git.example:8443/a-secret-path?token=x#a-word", "https://ghp_a-token?x@git.example", "//git.example/a-secret-path", "a-secret-word"} {
		bad.Connection.WebBaseURL = address
		if got, want := line(bad), `forgewire.connection.tested server="" ok=false code=connection_invalid`; got != want {
			t.Errorf("a test of %s logs %q, want %q", address, got, want)
		}
	}
	good.Connection.APIBaseURL = strings.Replace(a.conn.WebBaseURL, "127.0.0.1", "localhost", 1) + "/api/v3"
	if got := line(good); !strings.Contains(got, " server="+server+" ") || !strings.HasSuffix(got, " api_server="+strings.Replace(server, "127.0.0.1", "localhost", 1)) {
		t.Errorf("a test with an address for programs logs %q, want both servers", got)
	}
	good.Connection.APIBaseURL = ""
	a.Answer("GET /user", http.StatusUnauthorized, nil, `{"message":"Bad credentials"}`)
	if got, want := line(good), "forgewire.connection.tested server="+server+" ok=false code=unauthorized"; got != want {
		t.Errorf("a refused token logs %q, want %q", got, want)
	}
	if got := codeOf(&authorityError{err: &forgeapi.Error{Code: "a_word_of_the_app"}}); got != "connection_forbidden" {
		t.Errorf("what the app does not allow has the code %q", got)
	}
}
