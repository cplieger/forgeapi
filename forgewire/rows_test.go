package forgewire_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/forgewire"
	"github.com/cplieger/forgeapi/forgewire/internal/wirefixture"
	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/creds/credstest"
	"github.com/cplieger/forgeapi/v3/github/githubtest"
	"github.com/cplieger/go/core/errcode"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/httpwire/httpwiretest"
)

// hint is the fixture session's account hint, and expect the Account-Expect
// a session's write names it with.
const (
	hint   = "aGludGhpbnRoaW50aGludA"
	expect = `"` + hint + `"`
)

// rowsGuard admits a key where the request names X-Key, else a session
// named by X-Session, and asks a request naming neither on a row that is
// not public to sign in. step, when set, refuses every person action with
// the fixture's step-up code.
type rowsGuard struct{ step *atomic.Bool }

// signIn is the challenge the fixture guard's 401 carries.
const signIn = `APIKey realm="fixture"`

func (rowsGuard) Admit(r *http.Request, _ string, a httpwire.Access, _ bool) httpwire.Admission {
	if k := r.Header.Get("X-Key"); k != "" {
		return httpwire.Admitted(r.Context(), httpwire.KeyPrincipal("key:"+k, nil), wirefixture.KeyScheme)
	}
	switch s := r.Header.Get("X-Session"); {
	case a.Class == httpwire.Public:
		return httpwire.Admitted(r.Context(), httpwire.Anonymous(), "")
	case s == "":
		return httpwire.Refuse(httpwire.Anonymous(), &httpwire.Error{Code: wirefixture.CodeSignIn, Message: "sign in first"}, signIn)
	default:
		return httpwire.Admitted(r.Context(), httpwire.SessionPrincipal("session:"+s, hint, nil), wirefixture.SessionScheme)
	}
}

func (rowsGuard) Codes(a httpwire.Access) []errcode.Code { return wirefixture.GuardCodes(a) }

func (g rowsGuard) Person(context.Context, string) error {
	if g.step.Load() {
		return &httpwire.Error{Code: wirefixture.CodeStepUp, Message: "sign in again"}
	}
	return nil
}

type unlimited struct{}

func (unlimited) Take(string) (time.Duration, bool) { return 0, true }

// fixtureDoc is the committed fixture document, which TestWireFixture
// holds to what wiregen writes.
func fixtureDoc() ([]byte, error) { return os.ReadFile(fixturePath) }

// rowsFor answers the fixture's Rows: the caller from the admitted
// principal, the draft from a fixture Conn, and a GitHub OAuth application.
func rowsFor() forgewire.Rows[wirefixture.Conn] {
	return forgewire.Rows[wirefixture.Conn]{
		Access: wirefixture.Access, Change: wirefixture.Access,
		MayRetarget: func(context.Context) error { return nil },
		Caller: func(ctx context.Context) (forgewire.Caller, error) {
			p := httpwire.PrincipalOf(ctx)
			return forgewire.Caller{Principal: "owner", Session: p.Credential()}, nil
		},
		Draft: func(_ context.Context, _ string, c *wirefixture.Conn) (*forgewire.Draft, error) {
			fam := forgeapi.FamilyUnknown
			switch c.Family {
			case "github":
				fam = forgeapi.FamilyGitHub
			case "gitlab":
				fam = forgeapi.FamilyGitLab
			case "gitea":
				fam = forgeapi.FamilyGitea
			}
			return &forgewire.Draft{
				Connection: forgeapi.Connection{WebBaseURL: string(c.WebBaseURL), Family: fam},
				Keep:       forgewire.Keep{Credential: c.KeepToken},
				// The rows take no notice of it.
				OtherAccount: true,
			}, nil
		},
		Grant: func(_ context.Context, key string, _ *wirefixture.Conn) (creds.GrantRequest, error) {
			if key == "no-app" {
				return creds.GrantRequest{}, nil
			}
			return creds.GrantRequest{ClientID: "client-1", Scopes: []string{"repo"}}, nil
		},
		SaveCodes: []errcode.Code{wirefixture.CodeNameTaken}, DraftCodes: []errcode.Code{httpwire.CodeStoreFull},
		Save:   func(context.Context, *forgewire.Saving, *wirefixture.Conn) error { return nil },
		Remove: func(context.Context, *forgewire.Removing) error { return nil },
	}
}

// forgeOptions reach a githubtest GHES fake on the loopback over plain HTTP.
var forgeOptions = []forgeapi.Option{
	forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler)),
	forgeapi.WithPlaintextHTTP(true), forgeapi.WithPrivateAddresses(true),
}

// rowsCase is the fixture API over a Connector reaching a GHES fake, with the
// consumer's saves and removals counted.
type rowsCase struct {
	api   *httpwire.API
	c     *forgewire.Connector
	store credstest.Memory
	notes map[string]string
	fake  *githubtest.Fake
	// deny, where set, is what Config.Authorize answers.
	deny    error
	web     string
	commits atomic.Int32
	step    atomic.Bool
	// locked, where set, has the consumer's save refuse before it writes.
	locked atomic.Bool
	// endToken is what the last removal was asked for.
	endToken atomic.Bool
}

func newRowsCase(t *testing.T, mod func(*forgewire.Rows[wirefixture.Conn])) *rowsCase {
	t.Helper()
	f := githubtest.New(t, forgeapi.ProductGHES)
	f.SetUser(&githubtest.User{Login: "person", ID: 7, Scopes: []string{"repo", "read:org"}})
	return newRowsCaseOn(t, f, forgeOptions, nil, mod)
}

// newRowsCaseOn is the fixture API over a Connector whose clients reach f
// under opts, forgewire and httpwire logging to logger, or nowhere where it is
// nil.
func newRowsCaseOn(t *testing.T, f *githubtest.Fake, opts []forgeapi.Option, logger *slog.Logger, mod func(*forgewire.Rows[wirefixture.Conn])) *rowsCase {
	t.Helper()
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	rc := &rowsCase{fake: f, notes: map[string]string{}}
	rc.web = strings.TrimSuffix(rc.fake.APIURL(), "/api/v3")
	var err error
	rc.c, err = forgewire.New(forgewire.Config{
		Custody: creds.NewCustody(&rc.store, creds.WithLogger(slog.New(slog.DiscardHandler))), ClientOptions: opts, Logger: logger,
		Authorize: func(context.Context, string) error { return rc.deny }, Apps: true,
	})
	if err != nil {
		t.Fatalf("Setup: New = %v", err)
	}
	rows := rowsFor()
	rows.Save, rows.Remove = rc.save, rc.remove
	if mod != nil {
		mod(&rows)
	}
	a, err := forgewire.Adapter(rc.c, rows)
	if err != nil {
		t.Fatalf("Setup: Adapter = %v", err)
	}
	tb, err := wirefixture.Table(a)
	if err != nil {
		t.Fatalf("Setup: Table = %v", err)
	}
	doc, err := fixtureDoc()
	if err != nil {
		t.Fatalf("Setup: the fixture document = %v", err)
	}
	rc.api, err = httpwire.New(tb, nil,
		httpwire.WithSchema(doc), httpwire.WithGuard(rowsGuard{step: &rc.step}), httpwire.WithKeyRate(unlimited{}),
		httpwire.WithCursorOwner(func(p httpwire.Principal) string { return p.Credential() }),
		httpwire.WithLogger(logger))
	if err != nil {
		t.Fatalf("Setup: httpwire.New = %v", err)
	}
	return rc
}

func (rc *rowsCase) save(_ context.Context, s *forgewire.Saving, c *wirefixture.Conn) error {
	rc.commits.Add(1)
	if rc.locked.Load() {
		return fmt.Errorf("%w: the app's locks are unavailable", forgewire.ErrNothingSaved)
	}
	if c.Note == "taken" {
		return &httpwire.Error{Code: wirefixture.CodeNameTaken, Message: "the name is taken"}
	}
	if s.Stored != nil {
		rc.store.Put(s.Key, *s.Stored)
	}
	rc.notes[s.Key] = string(c.Note)
	return nil
}

func (rc *rowsCase) remove(_ context.Context, r *forgewire.Removing) error {
	rc.commits.Add(1)
	rc.endToken.Store(r.EndToken)
	rc.store.Remove(r.Key)
	return nil
}

// answer is one row's answer: its status, header and decoded body and, for
// a refusal, its envelope.
type answer struct {
	header http.Header
	body   []byte
	env    httpwire.Envelope
	status int
}

// send answers one request as the session s, or as key k where s is "".
func (rc *rowsCase) send(t *testing.T, method, target, body, s, k string) answer {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	r := httptest.NewRequest(method, target, rd)
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	switch {
	case k != "":
		r.Header.Set("X-Key", k)
	case s != "":
		r.Header.Set("X-Session", s)
		if method != http.MethodGet {
			r.Header.Set("Account-Expect", expect)
		}
	}
	rec := httptest.NewRecorder()
	rc.api.ServeHTTP(rec, r)
	a := answer{status: rec.Code, header: rec.Header(), body: rec.Body.Bytes()}
	if rec.Code >= 400 {
		env, err := httpwire.DecodeEnvelope(a.body)
		if err != nil {
			t.Fatalf("%s %s answered %d with no envelope: %v (%s)", method, target, rec.Code, err, a.body)
		}
		if env.Message == "" {
			t.Errorf("%s %s answered %d %s with no message", method, target, rec.Code, env.Code)
		}
		a.env = env
	}
	return a
}

func (rc *rowsCase) conn(extra string) string {
	return `{"web_base_url":"` + rc.web + `","family":"github"` + extra + `}`
}

// checkAndSave checks and saves token under key "forge" as session s1 and
// answers the saved version's text.
func (rc *rowsCase) checkAndSave(t *testing.T, token string) string {
	t.Helper()
	draft := `"key":"forge","connection":` + rc.conn(`,"note":"n"`) + `,"token":"` + token + `"`
	ck := rc.send(t, http.MethodPost, "/api/forges/test", `{`+draft+`}`, "s1", "")
	if ck.status != http.StatusOK {
		t.Fatalf("forge.test = %d %s", ck.status, ck.body)
	}
	var res struct {
		Ticket string `json:"test_ticket"`
	}
	if err := json.Unmarshal(ck.body, &res); err != nil {
		t.Fatalf("forge.test body = %v", err)
	}
	sv := rc.send(t, http.MethodPost, "/api/forges/connect", `{`+draft+`,"test_ticket":"`+res.Ticket+`"}`, "s1", "")
	if sv.status != http.StatusOK {
		t.Fatalf("forge.connect = %d %s", sv.status, sv.body)
	}
	var saved struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(sv.body, &saved); err != nil || saved.Version == "" {
		t.Fatalf("forge.connect body = %s, %v", sv.body, err)
	}
	return saved.Version
}

func TestTheAdapterMountsSevenForgeRows(t *testing.T) {
	rc := newRowsCase(t, nil)
	var names []string
	for _, ep := range rc.api.Table().Endpoints {
		if ep.Adapter == "forgewire" {
			names = append(names, ep.Name)
		}
	}
	want := []string{forgewire.RowDetect, forgewire.RowTest, forgewire.RowConnect, forgewire.RowDelete, forgewire.RowDeviceBegin, forgewire.RowDeviceRead, forgewire.RowDeviceCancel}
	if !slices.Equal(names, want) {
		t.Errorf("rows = %q, want %q", names, want)
	}
	for _, ep := range rc.api.Table().Endpoints {
		if ep.IfMatch {
			t.Errorf("%s declares IfMatch; want none: the ticket and the version are the preconditions", ep.Name)
		}
	}
}

func TestTheAdapterCarriesItsCodes(t *testing.T) {
	rc := newRowsCase(t, nil)
	cat := rc.api.Table().Catalog
	for _, code := range []errcode.Code{
		"connection_changed", "connection_invalid", "reconnect_required", "store_failed",
		"grant_consumed", "forge_device_pending", "forge_device_busy", "forge_device_unsupported", "forge_device_expired",
		"forge_device_denied", "forge_caps_insufficient", "forge_token_invalid", "forge_app_key_invalid",
		"forge_unknown_product", "forge_unreachable", "forge_rate_limited", "forge_refused", "connection_forbidden",
		"connection_account_changed", "connection_refused",
	} {
		if _, ok := cat.Lookup(code); !ok || cat.Adapter(code) != "forgewire" {
			t.Errorf("catalog %s = %v from %q, want it from forgewire", code, ok, cat.Adapter(code))
		}
	}
}

func TestARowAnswersTheTypedRefusals(t *testing.T) {
	t.Run("another account", func(t *testing.T) {
		rc := newRowsCase(t, nil)
		rc.checkAndSave(t, "ghp_one")
		rc.fake.SetUser(&githubtest.User{Login: "somebody", ID: 8})
		a := rc.send(t, http.MethodPost, "/api/forges/test", `{"key":"forge","connection":`+rc.conn("")+`,"token":"ghp_two"}`, "s1", "")
		if a.status != http.StatusConflict || a.env.Code != "connection_account_changed" || !strings.Contains(string(a.body), `"saved":"person"`) || !strings.Contains(string(a.body), `"found":"somebody"`) {
			t.Errorf("forge.test = %d %s, want both logins", a.status, a.body)
		}
	})
	t.Run("the app's own refusal", func(t *testing.T) {
		rc := newRowsCase(t, func(r *forgewire.Rows[wirefixture.Conn]) {
			r.Draft = func(context.Context, string, *wirefixture.Conn) (*forgewire.Draft, error) {
				return nil, &forgewire.RefusedError{Reason: "one_host_only"}
			}
		})
		for _, target := range []string{"/api/forges/detect", "/api/forges/test", "/api/forges/devices/begin"} {
			body := `{"key":"forge","connection":` + rc.conn("") + `}`
			if strings.HasSuffix(target, "detect") {
				body = `{"connection":` + rc.conn("") + `}`
			}
			if a := rc.send(t, http.MethodPost, target, body, "s1", ""); a.status != http.StatusUnprocessableEntity || a.env.Code != "connection_refused" || a.env.Reason != "one_host_only" {
				t.Errorf("%s = %d %s, want the app's reason", target, a.status, a.body)
			}
		}
	})
	t.Run("a check's own refusal, on a save too", func(t *testing.T) {
		rc := newRowsCase(t, func(r *forgewire.Rows[wirefixture.Conn]) {
			own := r.Draft
			r.Draft = func(ctx context.Context, key string, c *wirefixture.Conn) (*forgewire.Draft, error) {
				if c.Note == "no" {
					return nil, fmt.Errorf("own: %w", &forgewire.RefusedError{Reason: "not_that_one"})
				}
				return own(ctx, key, c)
			}
		})
		body := `{"key":"forge","connection":` + rc.conn(`,"note":"no"`) + `,"token":"ghp_one","test_ticket":"x"}`
		if a := rc.send(t, http.MethodPost, "/api/forges/connect", body, "s1", ""); a.status != http.StatusUnprocessableEntity || a.env.Code != "connection_refused" || a.env.Reason != "not_that_one" {
			t.Errorf("forge.connect = %d %s, want the app's reason", a.status, a.body)
		}
	})
}

// TestAnAppGoesThroughTheRows checks and saves an App over the wire, and sends
// the save again as after a lost answer.
func TestAnAppGoesThroughTheRows(t *testing.T) {
	f := githubtest.NewTLS(t, forgeapi.ProductGHES)
	f.Apps.SetApp(&githubtest.App{ID: 123456, Slug: "an-app", Name: "An App"})
	conn, opts := f.Connection()
	rc := newRowsCaseOn(t, f, opts, nil, func(r *forgewire.Rows[wirefixture.Conn]) {
		r.Draft = func(context.Context, string, *wirefixture.Conn) (*forgewire.Draft, error) {
			c := conn
			c.Family = forgeapi.FamilyGitHub
			return &forgewire.Draft{Connection: c}, nil
		}
	})
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("Setup: rsa.GenerateKey = %v", err)
	}
	file, err := json.Marshal(string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	draft := `"key":"forge","connection":` + rc.conn("") + `,"app":{"issuer":"123456","private_key":` + string(file) + `}`
	ck := rc.send(t, http.MethodPost, "/api/forges/test", `{`+draft+`}`, "s1", "")
	var res struct {
		Ticket  string `json:"test_ticket"`
		Account string `json:"account"`
	}
	if err := json.Unmarshal(ck.body, &res); err != nil || ck.status != http.StatusOK || res.Account != "an-app" {
		t.Fatalf("forge.test = %d %s, want the App", ck.status, ck.body)
	}
	var first string
	for try := range 2 {
		sv := rc.send(t, http.MethodPost, "/api/forges/connect", `{`+draft+`,"test_ticket":"`+res.Ticket+`"}`, "s1", "")
		if sv.status != http.StatusOK || try == 1 && string(sv.body) != first {
			t.Fatalf("forge.connect, try %d = %d %s, want the same answer twice (%s)", try+1, sv.status, sv.body, first)
		}
		first = string(sv.body)
	}
	st, ok, err := rc.store.Load(t.Context(), "forge")
	if err != nil || !ok {
		t.Fatalf("Load = %v, %v", ok, err)
	}
	if rec, err := st.Record(); err != nil || rec.AccountID != 123456 || rec.Kind != forgeapi.CredKindAppJWT || rec.AppKey.Reveal() != string(x509.MarshalPKCS1PrivateKey(key)) {
		t.Errorf("the saved record = %+v, %v, want the App with its key", rec, err)
	}
	bad := rc.send(t, http.MethodPost, "/api/forges/test", `{"key":"forge","connection":`+rc.conn("")+`,"app":{"issuer":"1","private_key":"no key at all"}}`, "s1", "")
	if bad.status != http.StatusBadRequest || bad.env.Code != "forge_app_key_invalid" || bad.env.Reason != forgeapi.CodeAppKeyInvalid || strings.Contains(string(bad.body), "no key at all") {
		t.Errorf("forge.test of a bad key = %d %s, want forge_app_key_invalid without its text", bad.status, bad.body)
	}
}

func TestConnectsOwnerNamesEverySentinel(t *testing.T) {
	a, err := forgewire.Adapter(&forgewire.Connector{}, rowsFor())
	if err != nil {
		t.Fatalf("Adapter = %v", err)
	}
	httpwiretest.Sentinels(t, a.Owners[0])
}

func TestAdapterRefusesAMissingPart(t *testing.T) {
	for _, test := range []struct {
		edit func(*forgewire.Rows[wirefixture.Conn])
		name string
		c    *forgewire.Connector
	}{
		{name: "no_connector", edit: func(*forgewire.Rows[wirefixture.Conn]) {}},
		{name: "no_caller", c: &forgewire.Connector{}, edit: func(r *forgewire.Rows[wirefixture.Conn]) { r.Caller = nil }},
		{name: "no_draft", c: &forgewire.Connector{}, edit: func(r *forgewire.Rows[wirefixture.Conn]) { r.Draft = nil }},
		{name: "no_save", c: &forgewire.Connector{}, edit: func(r *forgewire.Rows[wirefixture.Conn]) { r.Save = nil }},
		{name: "no_remove", c: &forgewire.Connector{}, edit: func(r *forgewire.Rows[wirefixture.Conn]) { r.Remove = nil }},
		{name: "nobody_says_who_may_retarget", c: &forgewire.Connector{}, edit: func(r *forgewire.Rows[wirefixture.Conn]) { r.MayRetarget = nil }},
		{name: "an_access_of_its_own_without_Authorize", c: &forgewire.Connector{}, edit: func(r *forgewire.Rows[wirefixture.Conn]) { r.Access.Scope = "viewer" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			rows := rowsFor()
			test.edit(&rows)
			if _, err := forgewire.Adapter(test.c, rows); !errors.Is(err, forgewire.ErrConfigInvalid) {
				t.Errorf("Adapter = %v, want ErrConfigInvalid", err)
			}
		})
	}
}

// TestASecretOfARequestHasItsBounds sends a token and a key of no length and of one byte too
// many: each is refused at its place, before anything is asked of the forge.
func TestASecretOfARequestHasItsBounds(t *testing.T) {
	rc := newRowsCase(t, nil)
	for path, send := range map[string]struct {
		body func(secret string) string
		most int
	}{
		"token":           {body: func(s string) string { return `"token":"` + s + `"` }, most: 8 << 10},
		"app.private_key": {body: func(s string) string { return `"app":{"issuer":"Iv1.one","private_key":"` + s + `"}` }, most: 16 << 10},
	} {
		for _, n := range []int{0, send.most + 1} {
			a := rc.send(t, http.MethodPost, "/api/forges/test", `{"key":"forge","connection":`+rc.conn("")+`,`+send.body(strings.Repeat("a", n))+`}`, "s1", "")
			if a.status != http.StatusUnprocessableEntity && a.status != http.StatusBadRequest || len(a.env.Fields) != 1 || a.env.Fields[0].Path != path {
				t.Errorf("%s of %d bytes = %d %s, want it refused there", path, n, a.status, a.body)
			}
		}
	}
	if n := len(rc.fake.Requests()); n != 0 {
		t.Errorf("the forge saw %d request(s), want none", n)
	}
}

// TestRemoveTakesItsVersionFromTheQuery runs forge.delete's version cases:
// the binder refuses a missing, body-only or malformed version before the
// handler, a stale one answers connection_changed, and the current one
// removes.
func TestRemoveTakesItsVersionFromTheQuery(t *testing.T) {
	rc := newRowsCase(t, nil)
	v := rc.checkAndSave(t, "ghp_saved")
	commits := rc.commits.Load()
	refused := func(t *testing.T, a answer, path string, code errcode.Code) {
		t.Helper()
		if a.status != http.StatusBadRequest || a.env.Code != "bad_query" || len(a.env.Fields) != 1 ||
			a.env.Fields[0].Path != path || a.env.Fields[0].Code != code {
			t.Errorf("forge.delete = %d %s, want bad_query at %s, %s", a.status, a.body, path, code)
		}
		if rc.commits.Load() != commits {
			t.Errorf("the consumer's removal ran %d time(s), want none", rc.commits.Load()-commits)
		}
	}
	t.Run("no_query", func(t *testing.T) {
		refused(t, rc.send(t, http.MethodDelete, "/api/forges/forge", "", "s1", ""), "version", errcode.FieldRequired)
	})
	t.Run("in_a_body_only", func(t *testing.T) {
		refused(t, rc.send(t, http.MethodDelete, "/api/forges/forge", `{"version":"`+v+`"}`, "s1", ""), "version", errcode.FieldRequired)
	})
	t.Run("too_long", func(t *testing.T) {
		refused(t, rc.send(t, http.MethodDelete, "/api/forges/forge?version="+strings.Repeat("1", 20), "", "s1", ""), "version", errcode.FieldRange)
	})
	t.Run("malformed", func(t *testing.T) {
		bad := strings.Repeat("~", len(v))
		if _, err := forgewire.ParseVersion(bad); !errors.Is(err, forgewire.ErrVersionInvalid) {
			t.Fatalf("Setup: ParseVersion(%q) = %v, want ErrVersionInvalid", bad, err)
		}
		a := rc.send(t, http.MethodDelete, "/api/forges/forge?version="+bad, "", "s1", "")
		refused(t, a, "version", errcode.FieldMalformed)
		if strings.Contains(string(a.body), "forgewire:") {
			t.Errorf("forge.delete = %s, want no Go error text", a.body)
		}
	})
	t.Run("the_records", func(t *testing.T) {
		if rc.send(t, http.MethodDelete, "/api/forges/none?version=0&end_token=true", "", "s1", ""); !rc.endToken.Load() {
			t.Error("the removal is not told to end the token")
		}
		a := rc.send(t, http.MethodDelete, "/api/forges/forge?version="+v, "", "s1", "")
		if rc.endToken.Load() {
			t.Error("the removal is told to end the token, and nobody asked for it")
		}
		var got forgewire.RemoveResult
		if err := json.Unmarshal(a.body, &got); a.status != http.StatusOK || err != nil || got.Revoked {
			t.Errorf("forge.delete = %d %s, want removed, not revoked", a.status, a.body)
		}
		if _, ok, err := rc.c.Version(t.Context(), "forge"); ok || err != nil {
			t.Errorf("Version after forge.delete = %v, %v, want an absence", ok, err)
		}
	})
	t.Run("stale_after_a_replacement", func(t *testing.T) {
		later := rc.checkAndSave(t, "ghp_later")
		a := rc.send(t, http.MethodDelete, "/api/forges/forge?version="+v, "", "s1", "")
		if a.status != http.StatusConflict || a.env.Code != "connection_changed" {
			t.Errorf("forge.delete of a replaced version = %d %s, want connection_changed", a.status, a.body)
		}
		if got, ok, _ := rc.c.Version(t.Context(), "forge"); !ok || got.String() != later {
			t.Errorf("Version = %v, %v, want the replacement kept", got, ok)
		}
	})
}

func TestCheckAndSaveOverTheRows(t *testing.T) {
	rc := newRowsCase(t, nil)
	v := rc.checkAndSave(t, "ghp_one")
	got, ok, err := rc.c.Version(t.Context(), "forge")
	if err != nil || !ok || got.String() != v {
		t.Fatalf("Version = %v, %v, %v, want the answered %s", got, ok, err, v)
	}
	if note := rc.notes["forge"]; note != "n" {
		t.Errorf("the consumer saved the note %q, want the request's", note)
	}
	t.Run("a_ticket_for_another_token", func(t *testing.T) {
		draft := `"key":"forge","connection":` + rc.conn("") + `,"token":"ghp_one"`
		ck := rc.send(t, http.MethodPost, "/api/forges/test", `{`+draft+`}`, "s1", "")
		var res struct {
			Ticket string `json:"test_ticket"`
		}
		_ = json.Unmarshal(ck.body, &res)
		before, commits := len(rc.fake.Requests()), rc.commits.Load()
		other := `"key":"forge","connection":` + rc.conn("") + `,"token":"ghp_two"`
		a := rc.send(t, http.MethodPost, "/api/forges/connect", `{`+other+`,"test_ticket":"`+res.Ticket+`"}`, "s1", "")
		if a.status != http.StatusConflict || a.env.Code != "connection_changed" {
			t.Errorf("forge.connect = %d %s, want connection_changed", a.status, a.body)
		}
		if len(rc.fake.Requests()) != before || rc.commits.Load() != commits {
			t.Errorf("forge.connect sent %d request(s) and ran %d save(s), want none", len(rc.fake.Requests())-before, rc.commits.Load()-commits)
		}
	})
}

// The consumer's own refusal of a save reaches the page as itself.
func TestAConsumersOwnRefusalReachesThePage(t *testing.T) {
	rc := newRowsCase(t, nil)
	draft := `"key":"forge","connection":` + rc.conn(`,"note":"taken"`) + `,"token":"ghp_one"`
	ck := rc.send(t, http.MethodPost, "/api/forges/test", `{`+draft+`}`, "s1", "")
	var res struct {
		Ticket string `json:"test_ticket"`
	}
	if err := json.Unmarshal(ck.body, &res); ck.status != http.StatusOK || err != nil {
		t.Fatalf("Setup: forge.test = %d %s", ck.status, ck.body)
	}
	a := rc.send(t, http.MethodPost, "/api/forges/connect", `{`+draft+`,"test_ticket":"`+res.Ticket+`"}`, "s1", "")
	if a.status != http.StatusConflict || a.env.Code != wirefixture.CodeNameTaken {
		t.Errorf("forge.connect = %d %s, want the consumer's name_taken", a.status, a.body)
	}
}

// TestARetargetIsThePersonsAction keeps the saved token at another web
// base: a key is refused person_required, a session the guard asks to step
// up is refused, and a session that may act has the check run.
func TestARetargetIsThePersonsAction(t *testing.T) {
	var owner atomic.Bool
	rc := newRowsCase(t, func(r *forgewire.Rows[wirefixture.Conn]) {
		r.DraftCodes = []errcode.Code{wirefixture.CodeNameTaken}
		r.MayRetarget = func(context.Context) error {
			if owner.Load() {
				return nil
			}
			return &httpwire.Error{Code: wirefixture.CodeNameTaken, Message: "an owner does that"}
		}
	})
	rc.checkAndSave(t, "ghp_saved")
	other := githubtest.New(t, forgeapi.ProductGHES)
	other.SetUser(&githubtest.User{Login: "person", ID: 7, Scopes: []string{"repo"}})
	web := strings.TrimSuffix(other.APIURL(), "/api/v3")
	body := `{"key":"forge","connection":{"web_base_url":"` + web + `","family":"github","keep_token":true}}`
	t.Run("a_key", func(t *testing.T) {
		a := rc.send(t, http.MethodPost, "/api/forges/test", body, "", "k1")
		if a.status != http.StatusForbidden || a.env.Code != "person_required" || a.env.Reason != "secret_retarget" || len(other.Requests()) != 0 {
			t.Errorf("forge.test by a key = %d %s after %d request(s), want person_required for secret_retarget and none", a.status, a.body, len(other.Requests()))
		}
	})
	t.Run("a_session_asked_to_step_up", func(t *testing.T) {
		rc.step.Store(true)
		defer rc.step.Store(false)
		a := rc.send(t, http.MethodPost, "/api/forges/test", body, "s1", "")
		if a.status != http.StatusForbidden || a.env.Code != wirefixture.CodeStepUp || len(other.Requests()) != 0 {
			t.Errorf("forge.test = %d %s after %d request(s), want the step-up refusal and none", a.status, a.body, len(other.Requests()))
		}
	})
	t.Run("a_session_of_no_owner", func(t *testing.T) {
		a := rc.send(t, http.MethodPost, "/api/forges/test", body, "s1", "")
		if a.status != http.StatusConflict || a.env.Code != wirefixture.CodeNameTaken || len(other.Requests()) != 0 {
			t.Errorf("forge.test = %d %s after %d request(s), want the app's refusal and none", a.status, a.body, len(other.Requests()))
		}
	})
	owner.Store(true)
	t.Run("a_session_without_save_authority", func(t *testing.T) {
		rc.deny = fmt.Errorf("%w: a viewer", forgewire.ErrNotAuthorized)
		defer func() { rc.deny = nil }()
		a := rc.send(t, http.MethodPost, "/api/forges/test", body, "s1", "")
		if a.status != http.StatusForbidden || a.env.Code != "connection_forbidden" || len(other.Requests()) != 0 {
			t.Errorf("forge.test = %d %s after %d request(s), want connection_forbidden and none", a.status, a.body, len(other.Requests()))
		}
	})
	for name, deny := range map[string]error{
		"an_Authorize_error_that_is_no_refusal": errors.New("the role table is unavailable"),
		"an_Authorize_error_carrying_a_forge_code": &forgeapi.Error{
			Code: forgeapi.CodeConnectionInvalid, Kind: forgeapi.KindUnauthorized, Message: "role lookup failed",
		},
	} {
		t.Run(name, func(t *testing.T) {
			rc.deny = deny
			defer func() { rc.deny = nil }()
			a := rc.send(t, http.MethodPost, "/api/forges/test", body, "s1", "")
			if a.status != http.StatusInternalServerError || a.env.Code != "internal_error" || len(other.Requests()) != 0 {
				t.Errorf("forge.test = %d %s after %d request(s), want internal_error and none", a.status, a.body, len(other.Requests()))
			}
		})
	}
	t.Run("a_session_that_may_act", func(t *testing.T) {
		a := rc.send(t, http.MethodPost, "/api/forges/test", body, "s1", "")
		if a.status != http.StatusOK || len(other.Requests()) == 0 {
			t.Errorf("forge.test = %d %s after %d request(s), want the check at the new base", a.status, a.body, len(other.Requests()))
		}
	})
	t.Run("a_session_of_no_owner_any_more_at_the_save", func(t *testing.T) {
		owner.Store(true)
		a := rc.send(t, http.MethodPost, "/api/forges/test", body, "s1", "")
		owner.Store(false)
		var did struct {
			Ticket string `json:"test_ticket"`
		}
		if err := json.Unmarshal([]byte(a.body), &did); err != nil || did.Ticket == "" {
			t.Fatalf("forge.test by an owner = %d %s", a.status, a.body)
		}
		a = rc.send(t, http.MethodPost, "/api/forges/connect", strings.TrimSuffix(body, "}")+`,"test_ticket":"`+did.Ticket+`"}`, "s1", "")
		if a.status != http.StatusConflict || a.env.Code != wirefixture.CodeNameTaken {
			t.Errorf("forge.connect = %d %s, want the app's refusal", a.status, a.body)
		}
	})
}

// TestADeviceStartRetargetAsksTheSaveAuthority keeps a saved gateway
// header for another web base: a session whose Authorize refuses is
// answered connection_forbidden, with nothing sent.
func TestADeviceStartRetargetAsksTheSaveAuthority(t *testing.T) {
	rc := newRowsCase(t, func(r *forgewire.Rows[wirefixture.Conn]) {
		draft := r.Draft
		r.Draft = func(ctx context.Context, key string, c *wirefixture.Conn) (*forgewire.Draft, error) {
			d, err := draft(ctx, key, c)
			if err == nil && c.Note == "gw" {
				d.Connection.Headers = []forgeapi.Header{{Name: "X-Gateway", Value: masked.NewSecret("gw")}}
				d.Keep.Headers = []string{"X-Gateway"}
			}
			return d, err
		}
	})
	rc.checkAndSave(t, "ghp_saved")
	other := githubtest.New(t, forgeapi.ProductGHES)
	web := strings.TrimSuffix(other.APIURL(), "/api/v3")
	rc.deny = forgewire.ErrNotAuthorized
	body := `{"key":"forge","connection":{"web_base_url":"` + web + `","family":"github","note":"gw"}}`
	a := rc.send(t, http.MethodPost, "/api/forges/devices/begin", body, "s1", "")
	if a.status != http.StatusForbidden || a.env.Code != "connection_forbidden" || len(other.Requests()) != 0 {
		t.Errorf("forge.device.begin = %d %s after %d request(s), want connection_forbidden and none", a.status, a.body, len(other.Requests()))
	}
}

// TestSaveAndRemoveAnswerAnAuthorizeRefusal refuses a session the save
// authority after a check: forge.connect and forge.delete answer
// connection_forbidden with nothing sent, committed or removed.
func TestSaveAndRemoveAnswerAnAuthorizeRefusal(t *testing.T) {
	rc := newRowsCase(t, nil)
	v := rc.checkAndSave(t, "ghp_saved")
	draft := `"key":"forge","connection":` + rc.conn(`,"note":"n"`) + `,"token":"ghp_next"`
	ck := rc.send(t, http.MethodPost, "/api/forges/test", `{`+draft+`}`, "s1", "")
	var res struct {
		Ticket string `json:"test_ticket"`
	}
	if err := json.Unmarshal(ck.body, &res); ck.status != http.StatusOK || err != nil {
		t.Fatalf("Setup: forge.test = %d %s", ck.status, ck.body)
	}
	rc.deny = fmt.Errorf("%w: a viewer", forgewire.ErrNotAuthorized)
	before, commits := len(rc.fake.Requests()), rc.commits.Load()
	for row, send := range map[string]func() answer{
		"forge.connect": func() answer {
			return rc.send(t, http.MethodPost, "/api/forges/connect", `{`+draft+`,"test_ticket":"`+res.Ticket+`"}`, "s1", "")
		},
		"forge.delete": func() answer {
			return rc.send(t, http.MethodDelete, "/api/forges/forge?version="+v, "", "s1", "")
		},
	} {
		t.Run(row, func(t *testing.T) {
			if a := send(); a.status != http.StatusForbidden || a.env.Code != "connection_forbidden" {
				t.Errorf("%s = %d %s, want connection_forbidden", row, a.status, a.body)
			}
		})
	}
	if len(rc.fake.Requests()) != before || rc.commits.Load() != commits {
		t.Errorf("the rows sent %d request(s) and ran %d save(s) and removal(s), want none", len(rc.fake.Requests())-before, rc.commits.Load()-commits)
	}
	if got, ok, err := rc.c.Version(t.Context(), "forge"); err != nil || !ok || got.String() != v {
		t.Errorf("Version = %v, %v, %v, want the saved %s kept", got, ok, err, v)
	}
}

// TestAKeyTheStoreRefusesIsTheDrafts sends a key with a control character,
// which the wire's bounds admit and the store refuses.
func TestAKeyTheStoreRefusesIsTheDrafts(t *testing.T) {
	rc := newRowsCase(t, nil)
	for row, extra := range map[string]string{"/api/forges/test": `,"token":"ghp_one"`, "/api/forges/devices/begin": ""} {
		t.Run(strings.ReplaceAll(row, "/", "_"), func(t *testing.T) {
			a := rc.send(t, http.MethodPost, row, `{"key":"a\u0001b","connection":`+rc.conn("")+extra+`}`, "s1", "")
			if a.status != http.StatusUnprocessableEntity || a.env.Code != "connection_invalid" || a.env.Reason != "draft" {
				t.Errorf("%s = %d %s, want connection_invalid for the draft", row, a.status, a.body)
			}
		})
	}
	if n := len(rc.fake.Requests()); n != 0 {
		t.Errorf("the forge saw %d requests; want none", n)
	}
}

func TestTheDeviceRows(t *testing.T) {
	t.Run("an_unknown_handle", func(t *testing.T) {
		rc := newRowsCase(t, nil)
		a := rc.send(t, http.MethodGet, "/api/forges/devices/nope/read", "", "s1", "")
		if a.status != http.StatusNotFound || a.env.Code != "not_found" {
			t.Errorf("forge.device.read = %d %s, want not_found", a.status, a.body)
		}
	})
	t.Run("cancelling_an_unknown_handle", func(t *testing.T) {
		rc := newRowsCase(t, nil)
		a := rc.send(t, http.MethodPost, "/api/forges/devices/nope/cancel", "", "s1", "")
		if a.status != http.StatusNotFound || a.env.Code != "not_found" {
			t.Errorf("forge.device.cancel = %d %s, want not_found", a.status, a.body)
		}
	})
	t.Run("no_oauth_application", func(t *testing.T) {
		rc := newRowsCase(t, func(r *forgewire.Rows[wirefixture.Conn]) { r.Grant = nil })
		a := rc.send(t, http.MethodPost, "/api/forges/devices/begin", `{"key":"forge","connection":`+rc.conn("")+`}`, "s1", "")
		if a.status != http.StatusBadRequest || a.env.Code != "forge_device_unsupported" {
			t.Errorf("forge.device.begin = %d %s, want forge_device_unsupported", a.status, a.body)
		}
	})
	t.Run("a_site_without_an_application", func(t *testing.T) {
		rc := newRowsCase(t, nil)
		a := rc.send(t, http.MethodPost, "/api/forges/devices/begin", `{"key":"no-app","connection":`+rc.conn("")+`}`, "s1", "")
		if a.status != http.StatusBadRequest || a.env.Code != "forge_device_unsupported" {
			t.Errorf("forge.device.begin = %d %s, want forge_device_unsupported", a.status, a.body)
		}
	})
	t.Run("plain_http_is_refused", func(t *testing.T) {
		rc := newRowsCase(t, nil)
		a := rc.send(t, http.MethodPost, "/api/forges/devices/begin", `{"key":"forge","connection":`+rc.conn("")+`}`, "s1", "")
		if a.status != http.StatusUnprocessableEntity || a.env.Code != "connection_invalid" || a.env.Reason != forgeapi.CodePlaintextRefused {
			t.Errorf("forge.device.begin = %d %s, want connection_invalid for plaintext_refused", a.status, a.body)
		}
	})
}

func TestEveryDraftRowRefusesANilDraft(t *testing.T) {
	rc := newRowsCase(t, func(r *forgewire.Rows[wirefixture.Conn]) {
		r.Draft = func(context.Context, string, *wirefixture.Conn) (*forgewire.Draft, error) { return nil, nil }
	})
	for row, body := range map[string]string{
		"/api/forges/detect":        `{"connection":` + rc.conn("") + `}`,
		"/api/forges/test":          `{"key":"forge","connection":` + rc.conn("") + `,"token":"ghp_one"}`,
		"/api/forges/devices/begin": `{"key":"forge","connection":` + rc.conn("") + `}`,
	} {
		t.Run(strings.ReplaceAll(row, "/", "_"), func(t *testing.T) {
			a := rc.send(t, http.MethodPost, row, body, "s1", "")
			if a.status != http.StatusUnprocessableEntity || a.env.Code != "connection_invalid" || a.env.Reason != "draft" {
				t.Errorf("%s = %d %s, want connection_invalid for the draft", row, a.status, a.body)
			}
		})
	}
}

func TestARequestWithNoCredentialIsAskedToSignIn(t *testing.T) {
	rc := newRowsCase(t, nil)
	a := rc.send(t, http.MethodPost, "/api/forges/detect", `{"connection":{"web_base_url":"`+rc.web+`","family":"unknown"}}`, "", "")
	if a.status != http.StatusUnauthorized || a.env.Code != wirefixture.CodeSignIn || a.header.Get("WWW-Authenticate") != signIn {
		t.Errorf("forge.detect with no credential = %d %s, WWW-Authenticate %q, want the guard's 401 and its challenge", a.status, a.body, a.header.Get("WWW-Authenticate"))
	}
}

func TestDetectOverTheRow(t *testing.T) {
	rc := newRowsCase(t, nil)
	a := rc.send(t, http.MethodPost, "/api/forges/detect", `{"connection":{"web_base_url":"`+rc.web+`","family":"unknown"}}`, "s1", "")
	var got forgewire.DetectResult
	if err := json.Unmarshal(a.body, &got); a.status != http.StatusOK || err != nil || got.Family != "github" || got.Product != "ghes" {
		t.Errorf("forge.detect = %d %s, want a GHES github", a.status, a.body)
	}
}

// TestDetectReachesWhatTheConnectionMay detects a forge of the home network
// through the row, which only the connection's own reach allows.
func TestDetectReachesWhatTheConnectionMay(t *testing.T) {
	for reach, status := range map[forgewire.Reach]int{
		{PrivateAddresses: true, PlaintextHTTP: true}: http.StatusOK,
		{}: http.StatusUnprocessableEntity,
	} {
		f := githubtest.New(t, forgeapi.ProductGHES)
		opts := []forgeapi.Option{forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}
		rc := newRowsCaseOn(t, f, opts, nil, func(r *forgewire.Rows[wirefixture.Conn]) {
			own := r.Draft
			r.Draft = func(ctx context.Context, key string, c *wirefixture.Conn) (*forgewire.Draft, error) {
				d, err := own(ctx, key, c)
				d.Reach = reach
				return d, err
			}
		})
		if a := rc.send(t, http.MethodPost, "/api/forges/detect", `{"connection":`+rc.conn("")+`}`, "s1", ""); a.status != status {
			t.Errorf("forge.detect under %+v = %d %s, want %d", reach, a.status, a.body, status)
		}
	}
}

// TestARemovalTheAppRefuses answers the consumer's own refusal of a removal.
func TestARemovalTheAppRefuses(t *testing.T) {
	rc := newRowsCase(t, func(r *forgewire.Rows[wirefixture.Conn]) {
		r.Remove = func(context.Context, *forgewire.Removing) error { return &forgewire.RefusedError{Reason: "still_used"} }
	})
	v := rc.checkAndSave(t, "ghp_one")
	if a := rc.send(t, http.MethodDelete, "/api/forges/forge?version="+v, "", "s1", ""); a.status != http.StatusUnprocessableEntity || a.env.Code != "connection_refused" || a.env.Reason != "still_used" {
		t.Errorf("forge.delete = %d %s, want the app's reason", a.status, a.body)
	}
}

// TestATestSaysWhatWentWrong tests connections that fail before a forge has
// judged the credential, and holds each to the code and the sentence that lead a
// person to the cause.
func TestATestSaysWhatWentWrong(t *testing.T) {
	site := func(status int, header ...string) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			for i := 0; i+1 < len(header); i += 2 {
				w.Header().Set(header[i], header[i+1])
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"message":"words of the site"}`)
		}))
		t.Cleanup(s.Close)
		return s.URL
	}
	untrusted := httptest.NewUnstartedServer(http.NotFoundHandler())
	untrusted.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)
	untrusted.StartTLS()
	t.Cleanup(untrusted.Close)
	silent := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	t.Cleanup(silent.Close)
	for name, c := range map[string]struct {
		web, proxy, code, message string
		status                    int
	}{
		"a_site_that_is_down":        {web: site(http.StatusServiceUnavailable), status: http.StatusBadGateway, code: "forge_unreachable", message: "The server is not available at the moment."},
		"a_site_that_never_answers":  {web: silent.URL, status: http.StatusBadGateway, code: "forge_unreachable", message: "No answer came in time."},
		"a_certificate_nobody_knows": {web: untrusted.URL, status: http.StatusUnprocessableEntity, code: "connection_invalid", message: "The server's certificate comes from an authority that this app does not trust."},
		"an_address_that_leads_on":   {web: site(http.StatusFound, "Location", "http://other.example/x"), status: http.StatusUnprocessableEntity, code: "connection_invalid", message: "The address leads to another address, which this app does not follow."},
		"a_proxy_that_wants_a_login": {web: untrusted.URL, proxy: site(http.StatusProxyAuthRequired), status: http.StatusUnprocessableEntity, code: "connection_invalid", message: "The proxy wants a login, or did not accept the one it got."},
	} {
		t.Run(name, func(t *testing.T) {
			opts := append(slices.Clone(forgeOptions), forgeapi.WithRetries(0), forgeapi.WithOperationTimeout(3*time.Second))
			rc := newRowsCaseOn(t, githubtest.New(t, forgeapi.ProductGHES), opts, nil, func(r *forgewire.Rows[wirefixture.Conn]) {
				draft := r.Draft
				r.Draft = func(ctx context.Context, key string, conn *wirefixture.Conn) (*forgewire.Draft, error) {
					d, err := draft(ctx, key, conn)
					if d != nil {
						d.Connection.Proxy = c.proxy
					}
					return d, err
				}
			})
			a := rc.send(t, http.MethodPost, "/api/forges/test", `{"key":"forge","connection":{"web_base_url":"`+c.web+`","family":"gitea"},"token":"made-up"}`, "s1", "")
			if a.status != c.status || string(a.env.Code) != c.code || a.env.Message != c.message {
				t.Errorf("forge.test = %d %s, want %d %s with %q", a.status, a.body, c.status, c.code, c.message)
			}
		})
	}
}

// pendingGrant answers github.com's device-code endpoint and every poll as
// pending, so each sign-in it starts stays polling.
type pendingGrant struct{}

func (pendingGrant) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		_, _ = io.Copy(io.Discard, r.Body)
	}
	status, body := http.StatusNotFound, `{"message":"Not Found"}`
	switch r.URL.Path {
	case "/login/device/code":
		status, body = http.StatusOK, `{"device_code":"device-1","user_code":"WDJB-MJHT","verification_uri":"https://github.com/login/device","expires_in":900,"interval":5}`
	case "/login/oauth/access_token":
		status, body = http.StatusBadRequest, `{"error":"authorization_pending"}`
	}
	return &http.Response{
		StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)), Request: r, ContentLength: -1,
	}, nil
}

// TestCancelOverTheRowFreesAPlace fills the principal's sign-ins, then
// cancels one: another session's cancel is not_found, the starter's
// answers 204 with no body, the handle then reads not_found, and the
// freed place takes a new start.
func TestCancelOverTheRowFreesAPlace(t *testing.T) {
	opts := []forgeapi.Option{forgeapi.WithWireTransport(pendingGrant{}), forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}
	rc := newRowsCaseOn(t, githubtest.New(t, forgeapi.ProductGHES), opts, nil, nil)
	t.Cleanup(rc.c.Close)
	body := `{"key":"forge","connection":{"web_base_url":"https://github.com","family":"github"}}`
	start := func() answer { return rc.send(t, http.MethodPost, "/api/forges/devices/begin", body, "s1", "") }
	var handles []string
	for range 16 {
		a := start()
		var dev forgewire.DeviceResult
		if err := json.Unmarshal(a.body, &dev); a.status != http.StatusOK || err != nil {
			t.Fatalf("Setup: forge.device.begin = %d %s", a.status, a.body)
		}
		handles = append(handles, dev.Handle)
	}
	if a := start(); a.status != http.StatusTooManyRequests || a.env.Code != "forge_device_busy" {
		t.Fatalf("Setup: a 17th forge.device.begin = %d %s, want forge_device_busy", a.status, a.body)
	}
	path := "/api/forges/devices/" + handles[0]
	if a := rc.send(t, http.MethodPost, path+"/cancel", "", "s2", ""); a.status != http.StatusNotFound || a.env.Code != "not_found" {
		t.Errorf("forge.device.cancel by another session = %d %s, want not_found", a.status, a.body)
	}
	if a := rc.send(t, http.MethodGet, path+"/read", "", "s1", ""); a.status != http.StatusOK {
		t.Errorf("forge.device.read after another session's cancel = %d %s, want the sign-in kept", a.status, a.body)
	}
	if a := rc.send(t, http.MethodPost, path+"/cancel", "", "s1", ""); a.status != http.StatusNoContent || len(a.body) != 0 {
		t.Errorf("forge.device.cancel = %d %q, want 204 with no body", a.status, a.body)
	}
	for method, target := range map[string]string{http.MethodGet: path + "/read", http.MethodPost: path + "/cancel"} {
		if a := rc.send(t, method, target, "", "s1", ""); a.status != http.StatusNotFound || a.env.Code != "not_found" {
			t.Errorf("%s %s after the cancel = %d %s, want not_found", method, target, a.status, a.body)
		}
	}
	if a := start(); a.status != http.StatusOK {
		t.Errorf("forge.device.begin after the cancel = %d %s, want the freed place taken", a.status, a.body)
	}
}

// TestCancelHasTheStartsAccess builds the rows with a distinct Change, so
// forge.device.cancel answers to Access as forge.device.begin does.
func TestCancelHasTheStartsAccess(t *testing.T) {
	rows := rowsFor()
	rows.Change = httpwire.Access{Class: httpwire.Scoped, Scope: "owner", Schemes: wirefixture.Access.Schemes}
	c, err := forgewire.New(forgewire.Config{
		Custody: creds.NewCustody(&credstest.Memory{}), Authorize: func(context.Context, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("Setup: New = %v", err)
	}
	a, err := forgewire.Adapter(c, rows)
	if err != nil {
		t.Fatalf("Adapter = %v", err)
	}
	access := map[string]httpwire.Access{}
	for _, ep := range a.Endpoints {
		access[ep.Name] = ep.Access
	}
	if got, want := access[forgewire.RowDeviceCancel], access[forgewire.RowDeviceBegin]; got.Scope != want.Scope || got.Class != want.Class {
		t.Errorf("forge.device.cancel's access = %+v, want forge.device.begin's %+v", got, want)
	}
}

// TestADraftsOwnCodesStandAtItsRows holds the codes that a consumer's draft
// answers to the rows that have one.
func TestADraftsOwnCodesStandAtItsRows(t *testing.T) {
	a, err := forgewire.Adapter(&forgewire.Connector{}, rowsFor())
	if err != nil {
		t.Fatal(err)
	}
	drafts := []string{forgewire.RowDetect, forgewire.RowTest, forgewire.RowConnect, forgewire.RowDeviceBegin}
	for i := range a.Endpoints {
		e := &a.Endpoints[i]
		if got, want := slices.Contains(e.Codes, httpwire.CodeStoreFull), slices.Contains(drafts, e.Name); got != want {
			t.Errorf("%s lists the draft's code: %v, want %v", e.Name, got, want)
		}
	}
}
