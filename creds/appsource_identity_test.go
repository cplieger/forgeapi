package creds

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

const lookupRoute = "GET /api/v3/orgs/example/installation"

// mintsInTurn answers each mint with the next of ghs_1, ghs_2, ..., GitHub's
// answer for a whole grant.
func mintsInTurn() http.HandlerFunc {
	var n atomic.Int32
	return func(w http.ResponseWriter, r *http.Request) {
		token := "ghs_" + strconv.Itoa(int(n.Add(1)))
		answerJSON(http.StatusCreated, `{"token":"`+token+`","expires_at":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+
			`","repository_selection":"all"}`)(w, r)
	}
}

// expire moves s's cached token inside its refresh lead and short of its
// expiry, so its next Token mints again.
func expire(s *AppSource) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cached.sent, s.cached.expiry = time.Now().Add(-time.Hour), time.Now().Add(time.Minute)
}

// readSent is one read a [validated] route answered.
type readSent struct {
	route, auth, inm string
	status           int
}

// validated answers its routes with an ETag over the body and a 304 to a
// replayed one, as GitHub does, recording each read.
type validated struct {
	sent []readSent
	mu   sync.Mutex
}

// route answers path's pages in order, calling before ahead of each answer,
// with a Link to the next page.
func (v *validated) route(path string, before func(page int), pages ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		page := 1
		if q := r.URL.Query().Get("page"); q != "" {
			page, _ = strconv.Atoi(q)
		}
		if page < 1 || page > len(pages) {
			answerJSON(http.StatusInternalServerError, `{}`)(w, r)
			return
		}
		if before != nil {
			before(page)
		}
		body := pages[page-1]
		sum := sha256.Sum256([]byte(body))
		tag := `W/"` + hex.EncodeToString(sum[:8]) + `"`
		s := readSent{route: path, auth: r.Header.Get("Authorization"), inm: r.Header.Get("If-None-Match"), status: http.StatusOK}
		w.Header().Set("ETag", tag)
		w.Header().Set("X-GitHub-Request-Id", "1")
		if page < len(pages) {
			w.Header().Set("Link", `<https://forge.example/next?page=`+strconv.Itoa(page+1)+`>; rel="next"`)
		}
		if s.inm == tag {
			s.status = http.StatusNotModified
		}
		v.mu.Lock()
		v.sent = append(v.sent, s)
		v.mu.Unlock()
		if s.status == http.StatusNotModified {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		answerJSON(http.StatusOK, body)(w, r)
	}
}

func (v *validated) reads(route string) []readSent {
	v.mu.Lock()
	defer v.mu.Unlock()
	var out []readSent
	for _, s := range v.sent {
		if s.route == route {
			out = append(out, s)
		}
	}
	return out
}

// quotas records the Quota of every attempt a client's hook saw, and each
// attempt that completed unsent.
type quotas struct {
	befores []forgeapi.Quota
	afters  []forgeapi.Quota
	unsent  int
	mu      sync.Mutex
}

func (q *quotas) hook() forgeapi.Option {
	return forgeapi.WithAttemptHook(forgeapi.AttemptHook{
		Before: func(_ context.Context, a forgeapi.Attempt) error {
			q.mu.Lock()
			defer q.mu.Unlock()
			q.befores = append(q.befores, a.Quota)
			return nil
		},
		After: func(_ context.Context, at forgeapi.Attempt, a forgeapi.Answer) {
			q.mu.Lock()
			defer q.mu.Unlock()
			q.afters = append(q.afters, at.Quota)
			if a.Result == forgeapi.ResultUnsent {
				q.unsent++
			}
		},
	})
}

// onInstallation42 fails t unless every attempt after the first, which is
// admitted before any acquisition names the quota, spends installation 42's,
// and no attempt completed unsent.
func (q *quotas) onInstallation42(t *testing.T) {
	t.Helper()
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.befores) < 3 || len(q.afters) != len(q.befores) {
		t.Fatalf("the hook saw %d Before and %d After, want the same three or more", len(q.befores), len(q.afters))
	}
	for i := 1; i < len(q.befores); i++ {
		if b, a := q.befores[i], q.afters[i]; b.Kind != forgeapi.QuotaInstallation || b.ID != 42 || a != b {
			t.Errorf("attempt %d was admitted on %+v and settled on %+v, want installation 42 for both", i, b, a)
		}
	}
	if q.unsent != 0 {
		t.Errorf("%d attempt(s) completed unsent, want none", q.unsent)
	}
}

const identityRepo = `{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example","type":"Organization","html_url":"https://forge.example/example"}}`

// identityClient is a client of s on f with a read cache.
func identityClient(t *testing.T, f *appFake, s forgeapi.CredentialSource, q *quotas) *forgeapi.Client {
	t.Helper()
	f.answer("GET /api/v3/versions", answerJSON(http.StatusOK, `["2026-03-10"]`, "X-GitHub-Request-Id", "1"))
	conn := f.conn()
	conn.Credential = s
	c, err := forgeapi.Open(t.Context(), conn, appOptions(forgeapi.WithReadCache(1<<20), q.hook())...)
	if err != nil {
		t.Fatalf("Setup: Open = %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

// countedSigner is an RSA key as an opaque crypto.Signer, counting its
// signatures.
type countedSigner struct {
	key *rsa.PrivateKey
	n   *atomic.Int32
}

func (s countedSigner) Public() crypto.PublicKey { return s.key.Public() }

func (s countedSigner) Sign(r io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	s.n.Add(1)
	return s.key.Sign(r, digest, opts)
}

// TestAClientOfAHeldAccountSendsNothing: a client whose source names its
// account before any token, an installation by its ID or an App JWT source's
// App, sends and signs nothing from Open on under that account's hold and runs
// no Before; nor does its App source send a mint under a hold on the App.
func TestAClientOfAHeldAccountSendsNothing(t *testing.T) {
	var signs atomic.Int32
	throttle := answerJSON(http.StatusTooManyRequests, `{}`, "Retry-After", "600")
	holdApp := func(t *testing.T) *appFake {
		f := newAppFake(t, throttle)
		if _, err := newApp(t, f, InstallationByID(42)).Token(t.Context()); err == nil {
			t.Fatal("Setup: Token = nil, want the 429 holding the App's account")
		}
		f.script(mintedAnswer("ghs_one"))
		return f
	}
	byID := func(t *testing.T, f *appFake) forgeapi.CredentialSource { return newApp(t, f, InstallationByID(42)) }
	tests := []struct {
		hold    func(t *testing.T) *appFake
		source  func(t *testing.T, f *appFake) forgeapi.CredentialSource
		name    string
		befores int
		bySrc   bool
	}{
		{name: "the_installation_held", source: byID, hold: func(t *testing.T) *appFake {
			f, s := revoked(t, throttle)
			if err := s.Revoke(t.Context()); err == nil {
				t.Fatal("Setup: Revoke = nil, want the 429 holding installation 42")
			}
			return f
		}},
		{name: "the_app_held", source: byID, hold: holdApp, befores: 1, bySrc: true},
		{name: "the_app_held_under_its_jwt", hold: holdApp, source: func(t *testing.T, f *appFake) forgeapi.CredentialSource {
			pk, err := mintKey()
			if err != nil {
				t.Fatalf("Setup: rsa.GenerateKey: %v", err)
			}
			key, err := NewAppKey("123456", countedSigner{key: pk, n: &signs})
			if err != nil {
				t.Fatalf("Setup: NewAppKey = %v", err)
			}
			s, err := NewAppJWTSource(f.conn(), key, appOptions()...)
			if err != nil {
				t.Fatalf("Setup: NewAppJWTSource = %v", err)
			}
			return s
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := test.hold(t)
			f.mu.Lock()
			before := len(f.seen)
			f.mu.Unlock()
			var q quotas
			c := identityClient(t, f, test.source(t, f), &q)
			ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/a", DisplayPath: "example/a"}
			_, err := c.ReadRepo(t.Context(), forgeapi.ByRef(ref))
			if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeReserveHeld || fe.Kind != forgeapi.KindDeferred || fe.Source != test.bySrc {
				t.Errorf("ReadRepo under the hold = %v, want %q deferred with Source %v", err, forgeapi.CodeReserveHeld, test.bySrc)
			}
			f.mu.Lock()
			sent := slices.Clone(f.seen[before:])
			f.mu.Unlock()
			if len(sent) != 0 {
				t.Errorf("GitHub saw %q, want nothing", sent)
			}
			if n := signs.Load(); n != 0 {
				t.Errorf("the App key signed %d time(s), want none", n)
			}
			q.mu.Lock()
			defer q.mu.Unlock()
			if len(q.befores) != test.befores {
				t.Errorf("Before ran %d time(s), want %d", len(q.befores), test.befores)
			}
		})
	}
}

func identityRead(t *testing.T, c *forgeapi.Client) {
	t.Helper()
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/a", DisplayPath: "example/a"}
	ref.ID = ref.Encode()
	if _, err := c.ReadRepo(t.Context(), forgeapi.ByRef(ref)); err != nil {
		t.Fatalf("ReadRepo = %v", err)
	}
}

func TestATokenChangeInsideOneIdentityKeepsTheQuota(t *testing.T) {
	t.Run("a cached read", func(t *testing.T) {
		f := newAppFake(t, mintsInTurn())
		var v validated
		f.answer("GET /api/v3/repos/example/a", v.route("repo", nil, identityRepo))
		s := newApp(t, f, InstallationOfOrg("example"))
		var q quotas
		c := identityClient(t, f, s, &q)
		identityRead(t, c)
		expire(s)
		identityRead(t, c)
		identityRead(t, c)
		want := []readSent{
			{route: "repo", auth: "Bearer ghs_1", status: http.StatusOK},
			{route: "repo", auth: "Bearer ghs_2", status: http.StatusOK},
			{route: "repo", auth: "Bearer ghs_2", status: http.StatusNotModified},
		}
		got := v.reads("repo")
		if len(got) != len(want) {
			t.Fatalf("the reads were %+v, want %d", got, len(want))
		}
		for i := range want {
			if got[i].auth != want[i].auth || got[i].status != want[i].status || (got[i].inm != "") != (want[i].status == http.StatusNotModified) {
				t.Errorf("read %d = %+v, want %s answered %d, revalidated only where 304", i, got[i], want[i].auth, want[i].status)
			}
		}
		if f.mints() != 2 {
			t.Errorf("%d mints, want 2", f.mints())
		}
		q.onInstallation42(t)
	})
	t.Run("a walk across the mint", func(t *testing.T) {
		f := newAppFake(t, mintsInTurn())
		var v validated
		var s *AppSource
		expireAt := func(page int) {
			if page == 1 {
				expire(s)
			}
		}
		f.answer("GET /api/v3/user/repos", v.route("repos", expireAt,
			`[{"id":1,"full_name":"example/r1","owner":{"id":7,"login":"example","type":"Organization"}},`+
				`{"id":2,"full_name":"example/r2","owner":{"id":7,"login":"example","type":"Organization"}}]`,
			`[{"id":3,"full_name":"example/r3","owner":{"id":7,"login":"example","type":"Organization"}}]`))
		s = newApp(t, f, InstallationOfOrg("example"))
		var q quotas
		c := identityClient(t, f, s, &q)
		rows, err := forgeapi.ListAll(t.Context(), c.ListRepos, func(r forgeapi.Repository) int64 { return r.ForgeID }, forgeapi.WithPageBound(2))
		if err != nil || len(rows) != 3 {
			t.Fatalf("ListAll = %d rows, %v, want all 3", len(rows), err)
		}
		got := v.reads("repos")
		if len(got) != 2 || got[0].auth != "Bearer ghs_1" || got[1].auth != "Bearer ghs_2" {
			t.Errorf("the walk's pages carried %+v, want ghs_1 then ghs_2", got)
		}
		q.onInstallation42(t)
	})
}

// A credential that expires between two exchanges of one call is minted again
// for the second, and both are charged to the installation.
func TestOneCallAcrossAMint(t *testing.T) {
	f := newAppFake(t, mintsInTurn())
	var v validated
	var s *AppSource
	f.answer("GET /api/v3/repos/example/repo/labels", v.route("labels", func(int) { expire(s) }, `[{"id":1,"name":"bug"}]`))
	f.answer("POST /api/v3/repos/example/repo/issues/7/labels", v.route("add", nil, `[{"id":1,"name":"bug"}]`))
	s = newApp(t, f, InstallationOfOrg("example"))
	var q quotas
	c := identityClient(t, f, s, &q)
	repo := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/repo"}
	if err := c.AddLabels(t.Context(), repo, forgeapi.LabelTarget{Issue: forgeapi.IssueRef{Number: 7}}, []string{"bug"}); err != nil {
		t.Fatalf("AddLabels = %v, want nil", err)
	}
	labels, add := v.reads("labels"), v.reads("add")
	if len(labels) != 1 || len(add) != 1 || labels[0].auth != "Bearer ghs_1" || add[0].auth != "Bearer ghs_2" {
		t.Errorf("the call's exchanges carried %+v and %+v, want ghs_1 then ghs_2", labels, add)
	}
	if f.mints() != 2 {
		t.Errorf("%d mints for installation 42, want 2", f.mints())
	}
	q.onInstallation42(t)
}

// warnLines is a handler keeping each Warn record's attributes.
type warnLines struct {
	lines []map[string]string
	mu    sync.Mutex
}

func (*warnLines) Enabled(context.Context, slog.Level) bool { return true }
func (*warnLines) WithAttrs([]slog.Attr) slog.Handler       { panic("unused") }
func (*warnLines) WithGroup(string) slog.Handler            { panic("unused") }

func (h *warnLines) Handle(_ context.Context, r slog.Record) error {
	if r.Level != slog.LevelWarn {
		return nil
	}
	line := map[string]string{"msg": r.Message}
	r.Attrs(func(a slog.Attr) bool {
		line[a.Key] = a.Value.String()
		return true
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lines = append(h.lines, line)
	return nil
}

func (h *warnLines) withID() []map[string]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []map[string]string
	for _, l := range h.lines {
		if l["found"] != "" {
			out = append(out, l)
		}
	}
	return out
}

// refusedMint scripts f's mint to answer 404 once and then mint, answering
// a source of in over f whose first Token met the 404 and whose hold ended.
func refusedMint(t *testing.T, f *appFake, in Installation, opts ...forgeapi.Option) *AppSource {
	t.Helper()
	f.script(answerJSON(http.StatusNotFound, `{"message":"Not Found"}`))
	s := newApp(t, f, in, opts...)
	if _, err := s.Token(t.Context()); codeOfErr(err) != forgeapi.CodeReconnectRequired {
		t.Fatalf("Setup: Token over a 404 = %v, want CodeReconnectRequired", err)
	}
	f.script(mintsInTurn())
	endHold(s)
	return s
}

func TestAReinstallEndsASelectorSource(t *testing.T) {
	t.Run("another installation", func(t *testing.T) {
		f := newAppFake(t, nil)
		w := &warnLines{}
		s := refusedMint(t, f, InstallationOfOrg("example"), forgeapi.WithLogger(slog.New(w)))
		f.answer(lookupRoute, answerJSON(http.StatusOK, `{"id":43,"app_id":7}`))
		_, changed := s.Token(t.Context())
		fe := sourceRefusal(t, changed, forgeapi.CodeCredentialChanged, http.StatusOK)
		if fe.Kind != forgeapi.KindConflict || fe.Retryable {
			t.Errorf("the reinstall answered Kind %v, Retryable %v, want a conflict not retried", fe.Kind, fe.Retryable)
		}
		if f.mints() != 1 || f.count("POST /api/v3/app/installations/43/access_tokens") != 0 || f.count(lookupRoute) != 2 {
			t.Errorf("%d mints for 42, %d for 43 and %d lookups, want the first mint and a second lookup alone",
				f.mints(), f.count("POST /api/v3/app/installations/43/access_tokens"), f.count(lookupRoute))
		}
		f.mu.Lock()
		sent := len(f.seen)
		f.mu.Unlock()
		endHold(s)
		calls := map[string]func() error{
			"Token":   func() error { _, err := s.Token(t.Context()); return err },
			"Acquire": func() error { _, err := s.Acquire(t.Context()); return err },
			"Resolve": func() error { _, err := s.Resolve(t.Context()); return err },
			"Mint":    func() error { _, err := s.Mint(t.Context()); return err },
		}
		for name, call := range calls {
			for range 2 {
				if fe := SameAnswer(t, changed, call()); fe.RetryAfter != 0 {
					t.Errorf("%s = RetryAfter %v, want zero: a reinstall's refusal never passes", name, fe.RetryAfter)
				}
			}
		}
		f.mu.Lock()
		after := len(f.seen)
		f.mu.Unlock()
		if after != sent {
			t.Errorf("the ended source sent %d more request(s), want none", after-sent)
		}
		if got := s.State(); got != forgeapi.CredReconnectRequired {
			t.Errorf("State = %v, want reconnect_required", got)
		}
		lines := w.withID()
		if len(lines) != 1 || lines[0]["installation"] != "42" || lines[0]["found"] != "43" || lines[0]["family"] != "github" || lines[0]["instance"] == "" {
			t.Errorf("the reinstall logged %v, want one Warn naming family, instance, 42 and 43", lines)
		}
	})
	t.Run("another installation while a token is cached", func(t *testing.T) {
		f := newAppFake(t, mintsInTurn())
		s := newApp(t, f, InstallationOfOrg("example"))
		if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_1" {
			t.Fatalf("Setup: Token = %q, %v", tok, err)
		}
		expire(s)
		f.script(answerJSON(http.StatusNotFound, `{"message":"Not Found"}`))
		if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_1" {
			t.Fatalf("Setup: Token over a 404 = %q, %v, want the unexpired token", tok, err)
		}
		endHold(s)
		f.answer(lookupRoute, answerJSON(http.StatusOK, `{"id":43,"app_id":7}`))
		for range 2 {
			if tok, err := s.Token(t.Context()); tok != "" || codeOfErr(err) != forgeapi.CodeCredentialChanged {
				t.Errorf("Token after the reinstall = %q, %v, want no token and CodeCredentialChanged", tok, err)
			}
		}
	})
	t.Run("the same installation", func(t *testing.T) {
		f := newAppFake(t, nil)
		s := refusedMint(t, f, InstallationOfOrg("example"))
		tok, err := s.Token(t.Context())
		if err != nil || tok != "ghs_1" || f.mints() != 2 || f.count(lookupRoute) != 2 {
			t.Errorf("Token = %q, %v after %d mints and %d lookups, want ghs_1 after a second lookup and one more mint",
				tok, err, f.mints(), f.count(lookupRoute))
		}
		if _, err := s.Token(t.Context()); err != nil || f.count(lookupRoute) != 2 {
			t.Errorf("a cached Token = %v after %d lookups, want no third lookup", err, f.count(lookupRoute))
		}
	})
	t.Run("no installation", func(t *testing.T) {
		f := newAppFake(t, nil)
		s := refusedMint(t, f, InstallationOfOrg("example"))
		f.answer(lookupRoute, answerJSON(http.StatusNotFound, `{"message":"Not Found"}`))
		fe := sourceRefusal(t, func() error { _, err := s.Token(t.Context()); return err }(), forgeapi.CodeReconnectRequired, http.StatusNotFound)
		if fe.RetryAfter <= 0 {
			t.Errorf("the lookup's 404 answered RetryAfter %v, want its hold", fe.RetryAfter)
		}
		lookups := f.count(lookupRoute)
		if _, err := s.Token(t.Context()); codeOfErr(err) != forgeapi.CodeReconnectRequired || f.count(lookupRoute) != lookups {
			t.Errorf("Token inside the hold = %v after %d lookups, want the refusal with nothing sent", err, f.count(lookupRoute)-lookups)
		}
	})
	t.Run("by id", func(t *testing.T) {
		f := newAppFake(t, nil)
		s := refusedMint(t, f, InstallationByID(42))
		tok, err := s.Token(t.Context())
		if err != nil || tok != "ghs_1" || f.mints() != 2 {
			t.Errorf("Token = %q, %v after %d mints, want ghs_1 after one more mint", tok, err, f.mints())
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, route := range f.seen {
			if strings.HasPrefix(route, "GET ") {
				t.Errorf("an InstallationByID source sent %s, want no lookup", route)
			}
		}
	})
}

func TestAppIdentityCoversIssuerInstallationGrantAndDestination(t *testing.T) {
	grant, dest := DigestGrant(InstallationOfOrg("example"), FullGrant()), string(make([]byte, 32))
	base := appIdentity("123456", 42, grant, dest)
	if appIdentity("123456", 42, grant, dest) != base || len(base) != sha256.Size {
		t.Fatalf("the identity is not one SHA-256 for one set of inputs")
	}
	other := sha256.Sum256([]byte("another"))
	for name, got := range map[string]string{
		"another issuer":       appIdentity("654321", 42, grant, dest),
		"another installation": appIdentity("123456", 43, grant, dest),
		"another grant":        appIdentity("123456", 42, DigestGrant(InstallationOfOrg("example"), AppGrant{Permissions: map[string]string{"contents": "read"}}), dest),
		"another selector":     appIdentity("123456", 42, DigestGrant(InstallationByID(42), FullGrant()), dest),
		"another destination":  appIdentity("123456", 42, grant, string(other[:])),
		"the App JWT's label":  jwtIdentity("123456", [32]byte{}),
	} {
		if got == base {
			t.Errorf("%s answered the same identity", name)
		}
	}

	a, b := newAppFake(t, mintsInTurn()), newAppFake(t, mintsInTurn())
	sa, sb := newApp(t, a, InstallationByID(42)), newApp(t, b, InstallationByID(42))
	first, err := sa.Acquire(t.Context())
	if err != nil {
		t.Fatalf("Acquire = %v", err)
	}
	onB, err := sb.Acquire(t.Context())
	if err != nil {
		t.Fatalf("Acquire on the second destination = %v", err)
	}
	if first.Facts().Identity == onB.Facts().Identity {
		t.Errorf("two sources of one issuer and installation on two destinations vouch one identity")
	}
	expire(sa)
	second, err := sa.Acquire(t.Context())
	if err != nil {
		t.Fatalf("Acquire after a re-mint = %v", err)
	}
	if second.Token().Equal(first.Token()) || second.Facts() != first.Facts() {
		t.Errorf("a re-mint answered facts %+v (token changed %v), want %+v under a new token",
			second.Facts(), !second.Token().Equal(first.Token()), first.Facts())
	}
	jwt, err := NewAppJWTSource(a.conn(), testAppKey(t, "123456"), appOptions()...)
	if err != nil {
		t.Fatalf("Setup: NewAppJWTSource = %v", err)
	}
	if jwt.facts().Identity == first.Facts().Identity {
		t.Errorf("the App JWT source and the installation source vouch one identity")
	}
}

func TestTheAppSourcesFactsAreItsGrants(t *testing.T) {
	read := map[string]string{"contents": "read"}
	selected := grantAnswer(`"repository_selection":"selected"`)
	byID, ofOrg := InstallationByID(42), InstallationOfOrg("example")
	for name, tc := range map[string]struct {
		mint   http.HandlerFunc
		grant  AppGrant
		in     Installation
		issuer string
		target string
		app    int64
		whole  bool
	}{
		"a whole grant answered all":      {mint: mintsInTurn(), grant: FullGrant(), in: byID, issuer: "123456", app: 123456, whole: true},
		"permissions alone answered all":  {mint: mintsInTurn(), grant: AppGrant{Permissions: read}, in: byID, issuer: "123456", app: 123456, whole: true},
		"a whole grant answered selected": {mint: selected, grant: FullGrant(), in: byID, issuer: "123456", app: 123456, whole: true},
		"a whole grant answered neither":  {mint: grantAnswer(`"permissions":{}`), grant: FullGrant(), in: byID, issuer: "123456", app: 123456, whole: true},
		"named repositories":              {mint: mintsInTurn(), grant: AppGrant{Permissions: read, Repositories: []string{"a"}}, in: byID, issuer: "123456", app: 123456},
		"repository ids":                  {mint: mintsInTurn(), grant: AppGrant{Permissions: read, RepositoryIDs: []int64{1}}, in: byID, issuer: "123456", app: 123456},
		"a client ID issuer looked up":    {mint: mintsInTurn(), grant: FullGrant(), in: ofOrg, issuer: "Iv1.client", target: "Organization", app: 7, whole: true},
		"an enterprise installation":      {mint: selected, grant: FullGrant(), in: ofOrg, issuer: "Iv1.client", target: "Enterprise", app: 7, whole: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAppFake(t, tc.mint)
			f.answer(lookupRoute, answerJSON(http.StatusOK, `{"id":42,"app_id":7,"target_type":"`+tc.target+`"}`))
			s, err := NewAppSource(f.conn(), testAppKey(t, tc.issuer), AppSourceConfig{Installation: tc.in, Grant: tc.grant}, appOptions()...)
			if err != nil {
				t.Fatalf("Setup: NewAppSource = %v", err)
			}
			acq, err := s.Acquire(t.Context())
			if err != nil {
				t.Fatalf("Acquire = %v", err)
			}
			got := acq.Facts()
			if got.WholeGrant != tc.whole || got.Installation != 42 || got.App != tc.app || got.Identity == "" {
				t.Errorf("facts = %+v, want WholeGrant %v, installation 42, App %d and an identity", got, tc.whole, tc.app)
			}
			if sum := s.Destination().Digest(); got.Destination != string(sum[:]) {
				t.Errorf("the facts' destination is not the source's")
			}
		})
	}
}

func TestAFailedAcquireAnswersNoAcquisition(t *testing.T) {
	f := newAppFake(t, answerJSON(http.StatusUnauthorized, `{"message":"Bad credentials"}`))
	s := newApp(t, f, InstallationByID(42))
	acq, err := s.Acquire(t.Context())
	if acq != nil || codeOfErr(err) != forgeapi.CodeReconnectRequired {
		t.Errorf("Acquire = %v, %v, want no acquisition and CodeReconnectRequired", acq, err)
	}
}
