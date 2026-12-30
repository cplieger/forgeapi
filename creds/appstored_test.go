package creds_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/creds/credstest"
	"github.com/cplieger/go/core/masked"
)

// appRecord is the record of App 123456 at github.com.
func appRecord(t *testing.T) creds.Record {
	t.Helper()
	return appRecordFor(t, forgeapi.Connection{WebBaseURL: "https://github.com", Family: forgeapi.FamilyGitHub})
}

func appRecordFor(t *testing.T, conn forgeapi.Connection) creds.Record {
	t.Helper()
	rec, err := creds.NewAppRecord(conn, creds.AppCredential{
		ID: 123456, Slug: "an-app", ClientID: "Iv1.example", PEM: masked.NewSecret(string(pkcs1PEM(appPrivateKey(t)))),
	}, quiet()...)
	if err != nil {
		t.Fatalf("Setup: NewAppRecord = %v", err)
	}
	return rec
}

// storedApp is one App saved in an app's store.
type storedApp struct {
	*mintingFake
	store   *credstest.Memory
	custody *creds.Custody
	rec     creds.Record
	log     bytes.Buffer
}

func newStoredApp(t *testing.T) *storedApp {
	t.Helper()
	a := &storedApp{mintingFake: newMintingFake(t), store: &credstest.Memory{}}
	a.custody = creds.NewCustody(a.store, creds.WithLogger(slog.New(slog.NewTextHandler(&a.log, nil))))
	a.rec = appRecordFor(t, a.conn())
	a.save(t, &a.rec)
	return a
}

func (a *storedApp) save(t *testing.T, rec *creds.Record) {
	t.Helper()
	s, err := rec.Stored()
	if err != nil {
		t.Fatalf("Setup: Stored = %v", err)
	}
	a.store.Put("app", s)
}

func (a *storedApp) key(t *testing.T) *creds.AppKey {
	t.Helper()
	k, err := a.custody.AppKey(t.Context(), a.conn(), "app", a.rec.Binding, quiet()...)
	if err != nil {
		t.Fatalf("AppKey = %v", err)
	}
	return k
}

func (a *storedApp) installation(t *testing.T, id int64) *creds.AppSource {
	t.Helper()
	src, err := creds.NewAppSource(a.conn(), a.key(t), creds.AppSourceConfig{Installation: creds.InstallationByID(id), Grant: creds.FullGrant()}, quiet()...)
	if err != nil {
		t.Fatalf("NewAppSource = %v", err)
	}
	return src
}

func TestAStoredAppMintsForEachInstallation(t *testing.T) {
	a := newStoredApp(t)
	for id, want := range map[int64]string{42: "ghs_minted", 7: "ghs_minted_7"} {
		if tok, err := a.installation(t, id).Token(t.Context()); err != nil || tok != want {
			t.Errorf("Token of installation %d = %q, %v, want %q", id, tok, err, want)
		}
	}
	for _, auth := range a.minted() {
		if iss := issuerOf(t, auth); iss != "Iv1.example" {
			t.Errorf("a mint was signed as %q, want the stored client ID", iss)
		}
		signed, sig, _ := strings.Cut(strings.TrimPrefix(auth, "Bearer "), ".")
		claims, sig, _ := strings.Cut(sig, ".")
		raw, err := base64.RawURLEncoding.DecodeString(sig)
		digest := sha256.Sum256([]byte(signed + "." + claims))
		if err != nil || rsa.VerifyPKCS1v15(&appPrivateKey(t).PublicKey, crypto.SHA256, digest[:], raw) != nil {
			t.Error("a mint was not signed with the stored key")
		}
	}
	src := jwtSource(t, a.conn(), a.key(t), quiet()...)
	if tok, err := src.Token(t.Context()); err != nil || issuerOf(t, "Bearer "+tok) != "Iv1.example" || src.State() != forgeapi.CredValid {
		t.Errorf("the App's own source = %v in state %v, want a JWT of the stored App and CredValid", err, src.State())
	}
}

// TestAnAppEndsWithItsRow ends the App's row in each way an app can, while
// each source holds everything it needs to go on without it.
func TestAnAppEndsWithItsRow(t *testing.T) {
	for name, end := range map[string]func(*testing.T, *storedApp){
		"removed": func(_ *testing.T, a *storedApp) { a.store.Remove("app") },
		"a new key": func(t *testing.T, a *storedApp) {
			rec := a.rec
			rec.Binding = creds.NewBinding()
			a.save(t, &rec)
		},
		"another address": func(t *testing.T, a *storedApp) {
			rec := appRecord(t)
			rec.Binding = a.rec.Binding
			a.save(t, &rec)
		},
		"another kind": func(t *testing.T, a *storedApp) {
			rec := a.rec
			rec.Kind, rec.AppKey, rec.Token = forgeapi.CredKindStatic, masked.Secret{}, masked.NewSecret("ghp_one")
			a.save(t, &rec)
		},
		"a text that does not open": func(_ *testing.T, a *storedApp) { a.store.Put("app", creds.Stored{Binding: a.rec.Binding}) },
	} {
		t.Run(name, func(t *testing.T) {
			a := newStoredApp(t)
			own, inst := jwtSource(t, a.conn(), a.key(t), quiet()...), a.installation(t, 42)
			if _, err := inst.Token(t.Context()); err != nil {
				t.Fatalf("Setup: Token = %v", err)
			}
			end(t, a)
			before := len(a.minted())
			for what, call := range map[string]func() (string, error){
				"the App's JWT":               func() (string, error) { return own.Token(t.Context()) },
				"the installation's token":    func() (string, error) { return inst.Token(t.Context()) },
				"a token minted for a caller": func() (string, error) { m, err := inst.Mint(t.Context()); return m.Token.Reveal(), err },
			} {
				tok, err := call()
				if fe := sourceErr(t, err, forgeapi.CodeReconnectRequired, 0); tok != "" || fe.Kind != forgeapi.KindUnauthorized || fe.Retryable {
					t.Errorf("%s = %q, %v, want nothing and a refusal a person repairs", what, tok, err)
				}
			}
			if acq, err := inst.Acquire(t.Context()); acq != nil || codeOf(err) != forgeapi.CodeReconnectRequired {
				t.Errorf("Acquire = %v, %v, want no acquisition", acq, err)
			}
			if own.State() != forgeapi.CredReconnectRequired || inst.State() != forgeapi.CredReconnectRequired {
				t.Errorf("states = %v and %v, want CredReconnectRequired", own.State(), inst.State())
			}
			if n := len(a.minted()); n != before {
				t.Errorf("GitHub was asked for %d token(s) after the row ended", n-before)
			}
		})
	}
}

func TestAStoreThatFailsHandsOutNoAppToken(t *testing.T) {
	a := newStoredApp(t)
	own, inst := jwtSource(t, a.conn(), a.key(t), quiet()...), a.installation(t, 42)
	if _, err := inst.Token(t.Context()); err != nil {
		t.Fatalf("Setup: Token = %v", err)
	}
	a.store.Close()
	for what, src := range map[string]forgeapi.CredentialSource{"the App's": own, "the installation's": inst} {
		tok, err := src.Token(t.Context())
		if fe := sourceErr(t, err, forgeapi.CodeStoreFailed, 0); tok != "" || !fe.Retryable || fe.DiagID == "" || !strings.Contains(a.log.String(), fe.DiagID) {
			t.Errorf("%s token = %q, %v, want nothing and a logged, retryable store failure", what, tok, err)
		}
		if s := src.State(); s != forgeapi.CredUnknown {
			t.Errorf("%s state = %v, want CredUnknown", what, s)
		}
	}
}

// gate is a Keeper whose next Load after arm runs before, then answers.
type gate struct {
	creds.Keeper
	before atomic.Pointer[func() error]
}

func (g *gate) arm(before func() error) { g.before.Store(&before) }

func (g *gate) Load(ctx context.Context, key string) (creds.Stored, bool, error) {
	if before := g.before.Swap(nil); before != nil {
		if err := (*before)(); err != nil {
			return creds.Stored{}, false, err
		}
	}
	return g.Keeper.Load(ctx, key)
}

// TestARowRemovedDuringAMintEndsTheMint removes the App while GitHub mints:
// the token GitHub answers goes to nobody.
func TestARowRemovedDuringAMintEndsTheMint(t *testing.T) {
	for name, call := range map[string]func(*testing.T, *creds.AppSource) (string, error){
		"Token": func(t *testing.T, s *creds.AppSource) (string, error) { return s.Token(t.Context()) },
		"Mint": func(t *testing.T, s *creds.AppSource) (string, error) {
			m, err := s.Mint(t.Context())
			return m.Token.Reveal(), err
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := newStoredApp(t)
			hook := forgeapi.WithAttemptHook(forgeapi.AttemptHook{After: func(context.Context, forgeapi.Attempt, forgeapi.Answer) { a.store.Remove("app") }})
			key := a.key(t)
			src, err := creds.NewAppSource(a.conn(), key, creds.AppSourceConfig{Installation: creds.InstallationByID(42), Grant: creds.FullGrant()}, quiet(hook)...)
			if err != nil {
				t.Fatalf("Setup: NewAppSource = %v", err)
			}
			tok, err := call(t, src)
			if len(a.minted()) != 1 {
				t.Fatalf("Setup: %d mint(s), want one", len(a.minted()))
			}
			if tok != "" || codeOf(err) != forgeapi.CodeReconnectRequired {
				t.Errorf("%s = %q, %v, want nothing for an App that is gone", name, tok, err)
			}
		})
	}
}

// TestAHoldDoesNotHideAGoneApp ends the App's row while GitHub's refusal
// holds the source.
func TestAHoldDoesNotHideAGoneApp(t *testing.T) {
	a := newStoredApp(t)
	src, err := creds.NewAppSource(a.conn(), a.key(t), creds.AppSourceConfig{Installation: creds.InstallationOfOrg("nobody"), Grant: creds.FullGrant()}, quiet()...)
	if err != nil {
		t.Fatalf("Setup: NewAppSource = %v", err)
	}
	_, err = src.Token(t.Context())
	if fe := sourceErr(t, err, forgeapi.CodeReconnectRequired, http.StatusNotFound); fe.Kind != forgeapi.KindNotFound {
		t.Fatalf("Setup: Token = %v, want GitHub's 404 to hold the source", err)
	}
	a.store.Close()
	for name, call := range map[string]func() error{
		"Token":   func() error { _, err := src.Token(t.Context()); return err },
		"Mint":    func() error { _, err := src.Mint(t.Context()); return err },
		"Resolve": func() error { _, err := src.Resolve(t.Context()); return err },
	} {
		if err := call(); codeOf(err) != forgeapi.CodeStoreFailed {
			t.Errorf("%s = %v, want the store's failure and not GitHub's old answer", name, err)
		}
	}
}

// TestAStoresOwnErrorStaysItsOwn answers from a store that fails with text an
// app must not see, wrapped around a deadline of the store's own.
func TestAStoresOwnErrorStaysItsOwn(t *testing.T) {
	a := newStoredApp(t)
	g := &gate{Keeper: a.store}
	custody := creds.NewCustody(g, creds.WithLogger(slog.New(slog.NewTextHandler(&a.log, nil))))
	const planted = "row text in clear"
	failing := func() error { return fmt.Errorf("read of %q: %w", planted, context.DeadlineExceeded) }
	key, err := custody.AppKey(t.Context(), a.conn(), "app", a.rec.Binding, quiet()...)
	if err != nil {
		t.Fatalf("Setup: AppKey = %v", err)
	}
	rec := storedRecord(t)
	st, err := rec.Stored()
	if err != nil {
		t.Fatalf("Setup: Stored = %v", err)
	}
	a.store.Put("token", st)
	token, err := custody.Source(forgeapi.Connection{WebBaseURL: rec.WebBaseURL, Family: rec.Family}, "token", rec.Binding)
	if err != nil {
		t.Fatalf("Setup: Source = %v", err)
	}
	for name, call := range map[string]func() error{
		"AppKey": func() error {
			_, err := custody.AppKey(t.Context(), a.conn(), "app", a.rec.Binding, quiet()...)
			return err
		},
		"JWT":              func() error { _, err := key.JWT(t.Context()); return err },
		"a stored token's": func() error { _, err := token.Token(t.Context()); return err },
	} {
		g.arm(failing)
		err := call()
		if codeOf(err) != forgeapi.CodeStoreFailed || errors.Is(err, context.Canceled) || shows(err, planted) {
			t.Errorf("%s = %v, want a store failure that shows nothing of the store's text", name, err)
		}
	}
	if strings.Contains(a.log.String(), planted) {
		t.Errorf("the log shows the store's text: %s", a.log.String())
	}
}

// failingAt is a Keeper whose nth Load fails, counted from arm.
type failingAt struct {
	creds.Keeper
	left atomic.Int32
}

func (k *failingAt) Load(ctx context.Context, key string) (creds.Stored, bool, error) {
	if k.left.Add(-1) == 0 {
		return creds.Stored{}, false, errors.New("disk")
	}
	return k.Keeper.Load(ctx, key)
}

// TestAStoreFailingAnywhereInAMintIsTheStores fails each read of the row a
// mint makes in turn. None may hand a token out, hold the source, or be told
// as anything but the store's failure.
func TestAStoreFailingAnywhereInAMintIsTheStores(t *testing.T) {
	a := newStoredApp(t)
	k := &failingAt{Keeper: a.store}
	custody := creds.NewCustody(k, creds.WithLogger(slog.New(slog.DiscardHandler)))
	key, err := custody.AppKey(t.Context(), a.conn(), "app", a.rec.Binding, quiet()...)
	if err != nil {
		t.Fatalf("Setup: AppKey = %v", err)
	}
	failed := int32(0)
	for n := int32(1); ; n++ {
		src, err := creds.NewAppSource(a.conn(), key, creds.AppSourceConfig{Installation: creds.InstallationByID(42), Grant: creds.FullGrant()}, quiet()...)
		if err != nil {
			t.Fatalf("Setup: NewAppSource = %v", err)
		}
		k.left.Store(n)
		tok, err := src.Token(t.Context())
		if k.left.Load() > 0 {
			break
		}
		failed++
		if tok != "" || codeOf(err) != forgeapi.CodeStoreFailed {
			t.Errorf("Token whose read %d of the row fails = %q, %v, want nothing and %s", n, tok, err, forgeapi.CodeStoreFailed)
		}
		if tok, err := src.Token(t.Context()); err != nil || tok != "ghs_minted" {
			t.Errorf("Token after read %d failed = %q, %v, want a token at once", n, tok, err)
		}
	}
	if failed < 3 {
		t.Errorf("a mint read the row %d time(s), want one before it, one to sign and one after it", failed)
	}
}

// TestAStoredAppNamesItself holds what an App's record says about the App to
// what the source vouches for it.
func TestAStoredAppNamesItself(t *testing.T) {
	a := newStoredApp(t)
	if a.rec.Account != "an-app" || a.rec.AccountID != 123456 || a.rec.ClientID != "Iv1.example" {
		t.Errorf("the record names %q, %d, %q, want what GitHub handed over", a.rec.Account, a.rec.AccountID, a.rec.ClientID)
	}
	acq, err := jwtSource(t, a.conn(), a.key(t), quiet()...).Acquire(t.Context())
	if err != nil || acq.Facts().App != 123456 {
		t.Errorf("Acquire = %v, %v, want the App's own quota account although it signs under its client ID", acq, err)
	}
}

// TestWhoamiAsksNoStoreForItsKind reads the account over a stored token whose
// store answers no more than the token's own read.
func TestWhoamiAsksNoStoreForItsKind(t *testing.T) {
	f := &githubFake{}
	f.start(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/user" {
			w.Header().Set("X-GitHub-Request-Id", "1")
			answer(w, http.StatusOK, `{"id":7,"login":"person","type":"User"}`)
			return
		}
		f.serve(w, r)
	}))
	dest, err := creds.DigestDestination(f.conn(), quiet()...)
	if err != nil {
		t.Fatalf("Setup: DigestDestination = %v", err)
	}
	rec := creds.Record{
		Family: forgeapi.FamilyGitHub, WebBaseURL: f.conn().WebBaseURL, Kind: forgeapi.CredKindStatic, Token: masked.NewSecret("ghp_one"),
		Destination: dest, Binding: 5,
	}
	st, err := rec.Stored()
	if err != nil {
		t.Fatalf("Setup: Stored = %v", err)
	}
	store := &credstest.Memory{}
	store.Put("k", st)
	k := &failingAt{Keeper: store}
	src, err := creds.NewCustody(k).Source(f.conn(), "k", 5, quiet()...)
	if err != nil {
		t.Fatalf("Setup: Source = %v", err)
	}
	conn := f.conn()
	conn.Credential = src
	c, err := forgeapi.Open(t.Context(), conn, quiet()...)
	if err != nil {
		t.Fatalf("Setup: Open = %v", err)
	}
	t.Cleanup(c.Close)
	if _, err := c.Whoami(t.Context()); err != nil {
		t.Fatalf("Setup: Whoami = %v", err)
	}
	k.left.Store(1 << 20)
	if got, err := c.Whoami(t.Context()); err != nil || got.Login != "person" {
		t.Fatalf("Whoami = %+v, %v", got, err)
	}
	if n := 1<<20 - k.left.Load(); n != 1 {
		t.Errorf("Whoami read the row %d times, want once, for the token it sends", n)
	}
}

// TestAnOpenClientEndsWithTheApp reads through a client opened before the
// App was removed.
func TestAnOpenClientEndsWithTheApp(t *testing.T) {
	a := newStoredApp(t)
	conn := a.conn()
	conn.Credential = a.installation(t, 42)
	c, err := forgeapi.Open(t.Context(), conn, quiet()...)
	if err != nil {
		t.Fatalf("Setup: Open = %v", err)
	}
	t.Cleanup(c.Close)
	if err := readRepo(t, c); err != nil {
		t.Fatalf("Setup: ReadRepo = %v", err)
	}
	a.store.Remove("app")
	before := len(a.reads())
	if err := readRepo(t, c); codeOf(err) != forgeapi.CodeReconnectRequired || len(a.reads()) != before {
		t.Errorf("ReadRepo = %v after %d more read(s), want a refusal and nothing sent", err, len(a.reads())-before)
	}
}

// TestTheLastTokenCanBeEndedAfterItsApp revokes what a removed App minted.
func TestTheLastTokenCanBeEndedAfterItsApp(t *testing.T) {
	a := newStoredApp(t)
	src := a.installation(t, 42)
	if _, err := src.Token(t.Context()); err != nil {
		t.Fatalf("Setup: Token = %v", err)
	}
	a.store.Remove("app")
	before := a.other.Load()
	_ = src.Revoke(t.Context())
	if a.other.Load() != before+1 {
		t.Error("Revoke sent nothing, want the token ended although its App's row is gone")
	}
}

func TestAnAppKeyIsRefused(t *testing.T) {
	a := newStoredApp(t)
	other, _ := counting(t, true)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	static := a.rec
	static.Kind, static.AppKey, static.Token = forgeapi.CredKindStatic, masked.Secret{}, masked.NewSecret("ghp_one")
	st, err := static.Stored()
	if err != nil {
		t.Fatalf("Setup: Stored = %v", err)
	}
	a.store.Put("static", st)
	for name, tc := range map[string]struct {
		ctx     context.Context
		edit    func(*forgeapi.Connection)
		key     string
		want    string
		binding int64
	}{
		"no such row":        {ctx: t.Context(), key: "none", binding: a.rec.Binding, want: forgeapi.CodeReconnectRequired},
		"a token's row":      {ctx: t.Context(), key: "static", binding: a.rec.Binding, want: forgeapi.CodeReconnectRequired},
		"an earlier binding": {ctx: t.Context(), key: "app", binding: a.rec.Binding - 1, want: forgeapi.CodeReconnectRequired},
		"another address": {
			ctx: t.Context(), key: "app", binding: a.rec.Binding, want: forgeapi.CodeReconnectRequired,
			edit: func(c *forgeapi.Connection) { c.WebBaseURL = other.URL },
		},
		"a credential on the connection": {
			ctx: t.Context(), key: "app", binding: a.rec.Binding, want: forgeapi.CodeConnectionInvalid,
			edit: func(c *forgeapi.Connection) { c.Credential = noToken{} },
		},
		"another family": {
			ctx: t.Context(), key: "app", binding: a.rec.Binding, want: forgeapi.CodeConnectionInvalid,
			edit: func(c *forgeapi.Connection) { c.Family = forgeapi.FamilyGitLab },
		},
	} {
		t.Run(name, func(t *testing.T) {
			conn := a.conn()
			if tc.edit != nil {
				tc.edit(&conn)
			}
			if k, err := a.custody.AppKey(tc.ctx, conn, tc.key, tc.binding, quiet()...); k != nil || codeOf(err) != tc.want {
				t.Errorf("AppKey = %v, %v, want no key and %s", k, err, tc.want)
			}
		})
	}
	if k, err := a.custody.AppKey(ctx, a.conn(), "app", a.rec.Binding, quiet()...); k != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("AppKey under an ended context = %v, %v, want its error", k, err)
	}
	for _, b := range []int64{0, -1} {
		if k, err := a.custody.AppKey(t.Context(), a.conn(), "app", b, quiet()...); k != nil || !errors.Is(err, creds.ErrRecordInvalid) {
			t.Errorf("AppKey under binding %d = %v, %v, want ErrRecordInvalid", b, k, err)
		}
	}
}

// TestAStoredKeyServesItsOwnConnectionAlone holds a key read for one
// connection back from a source for another.
func TestAStoredKeyServesItsOwnConnectionAlone(t *testing.T) {
	a := newStoredApp(t)
	other, sent := counting(t, true)
	conn := a.conn()
	conn.WebBaseURL = other.URL
	key := a.key(t)
	if src, err := creds.NewAppJWTSource(conn, key, quiet()...); src != nil || codeOf(err) != forgeapi.CodeConnectionInvalid {
		t.Errorf("NewAppJWTSource = %v, %v, want %s", src, err, forgeapi.CodeConnectionInvalid)
	}
	cfg := creds.AppSourceConfig{Installation: creds.InstallationByID(42), Grant: creds.FullGrant()}
	if src, err := creds.NewAppSource(conn, key, cfg, quiet()...); src != nil || codeOf(err) != forgeapi.CodeConnectionInvalid {
		t.Errorf("NewAppSource = %v, %v, want %s", src, err, forgeapi.CodeConnectionInvalid)
	}
	if sent.Load() != 0 {
		t.Error("the other host was sent a request")
	}
}

func TestNewAppRecordRefusals(t *testing.T) {
	good := creds.AppCredential{ID: 1, PEM: masked.NewSecret(string(pkcs1PEM(appPrivateKey(t))))}
	github := forgeapi.Connection{WebBaseURL: "https://github.com", Family: forgeapi.FamilyGitHub}
	rec, err := creds.NewAppRecord(github, good)
	if err != nil || rec.ClientID != "1" || rec.AccountID != 1 || rec.Binding <= 0 {
		t.Fatalf("NewAppRecord without a client ID = %+v, %v, want the App's ID as its issuer", rec, err)
	}
	for name, tc := range map[string]struct {
		edit func(*creds.AppCredential, *forgeapi.Connection)
		code string
	}{
		"no ID":            {func(a *creds.AppCredential, _ *forgeapi.Connection) { a.ID = 0 }, forgeapi.CodeAppKeyInvalid},
		"no key":           {func(a *creds.AppCredential, _ *forgeapi.Connection) { a.PEM = masked.Secret{} }, forgeapi.CodeAppKeyInvalid},
		"a bad client ID":  {func(a *creds.AppCredential, _ *forgeapi.Connection) { a.ClientID = "a b" }, forgeapi.CodeAppKeyInvalid},
		"a plain address":  {func(_ *creds.AppCredential, c *forgeapi.Connection) { c.WebBaseURL = "http://github.example" }, forgeapi.CodePlaintextRefused},
		"a GitLab address": {func(_ *creds.AppCredential, c *forgeapi.Connection) { c.Family = forgeapi.FamilyGitLab }, forgeapi.CodeConnectionInvalid},
		"an anonymous one": {func(_ *creds.AppCredential, c *forgeapi.Connection) { c.Anonymous = true }, forgeapi.CodeConnectionInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			app, conn := good, github
			tc.edit(&app, &conn)
			if rec, err := creds.NewAppRecord(conn, app); !rec.AppKey.IsZero() || codeOf(err) != tc.code {
				t.Errorf("NewAppRecord = %v, want no record and %s", err, tc.code)
			}
		})
	}
}

func TestAStoredAppPrintsNoKey(t *testing.T) {
	a := newStoredApp(t)
	der := x509.MarshalPKCS1PrivateKey(appPrivateKey(t))
	secrets := []string{base64.StdEncoding.EncodeToString(der)[100:140], fmt.Sprintf("%x", appPrivateKey(t).D.Bytes())[:40], string(der[40:80])}
	stored, err := a.rec.Stored()
	if err != nil {
		t.Fatalf("Setup: Stored = %v", err)
	}
	if !strings.Contains(stored.Text.Reveal(), secrets[0]) {
		t.Fatal("Setup: the stored text does not hold the planted part, so the leak checks prove nothing")
	}
	app := creds.AppCredential{ID: 1, PEM: masked.NewSecret(string(pkcs1PEM(appPrivateKey(t))))}
	for name, v := range map[string]any{"record": a.rec, "stored": stored, "key": a.key(t), "source": a.installation(t, 42), "credential": app} {
		checkPrintsNone(t, name, v, secrets...)
	}
}

// shows reports whether err, or what it keeps of its cause, prints text.
func shows(err error, text string) bool {
	fe, ok := errors.AsType[*forgeapi.Error](err)
	return strings.Contains(fmt.Sprintf("%v %+v %#v", err, err, err), text) || ok && strings.Contains(fmt.Sprintf("%v %+v %#v", fe.Refusal, *fe, fe.Refusal), text)
}

// TestAnAppIsWhoItSaysItIs reads the App under its own JWT, as GitHub documents
// the record: https://docs.github.com/en/rest/apps/apps#get-the-authenticated-app
func TestAnAppIsWhoItSaysItIs(t *testing.T) {
	var users atomic.Int32
	f := &githubFake{}
	f.start(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/app":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ey") {
				answer(w, http.StatusUnauthorized, `{"message":"A JSON web token could not be decoded"}`)
				return
			}
			w.Header().Set("X-GitHub-Request-Id", "1")
			answer(w, http.StatusOK, `{"id":123456,"slug":"an-app","client_id":"Iv1.example","name":"An App",`+
				`"owner":{"login":"github","id":1,"type":"Organization"},"html_url":"https://github.com/apps/an-app","created_at":"2017-07-08T16:18:44-04:00"}`)
		case "/api/v3/user":
			users.Add(1)
			answer(w, http.StatusForbidden, `{"message":"Resource not accessible by integration"}`)
		default:
			f.serve(w, r)
		}
	}))
	conn := f.conn()
	conn.Credential = jwtSource(t, f.conn(), appKey(t, "Iv1.example"), quiet()...)
	c, err := forgeapi.Open(t.Context(), conn, quiet()...)
	if err != nil {
		t.Fatalf("Setup: Open = %v", err)
	}
	t.Cleanup(c.Close)
	got, err := c.Whoami(t.Context())
	if err != nil || got.ID != 123456 || got.Login != "an-app" || got.Name != "An App" || got.WebURL != "https://github.com/apps/an-app" ||
		got.Kind != forgeapi.AccountKindApp || got.Kind.String() != "app" || got.CreatedAt.IsZero() {
		t.Errorf("Whoami = %+v, %v, want the App", got, err)
	}
	if users.Load() != 0 {
		t.Error("the App asked for a user record, which GitHub refuses it")
	}
}
