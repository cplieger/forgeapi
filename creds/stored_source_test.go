//go:build !windows

package creds_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/internal/credtest"
	"github.com/cplieger/go/masked"
)

var _ forgeapi.BoundSource = (*creds.StoredSource)(nil)

// forge is a GitLab answering every API read with an empty list and its
// token endpoint with a rotation of its live refresh token, recording the
// Authorization of each read and counting each refresh.
type forge struct {
	srv *httptest.Server
	// answer replaces the token endpoint's rotation where set.
	answer    http.HandlerFunc
	auths     []string
	live      string
	refreshes int
	reused    int
	mu        sync.Mutex
}

func newForge(t *testing.T, tls bool) *forge {
	t.Helper()
	f := &forge{live: "refresh-1"}
	h := http.HandlerFunc(f.serve)
	if tls {
		f.srv = httptest.NewTLSServer(h)
	} else {
		f.srv = httptest.NewServer(h)
	}
	t.Cleanup(f.srv.Close)
	return f
}

func (f *forge) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/oauth/token" {
		_ = r.ParseForm()
		f.refreshes++
		if f.answer != nil {
			f.answer(w, r)
			return
		}
		if r.PostForm.Get("refresh_token") != f.live {
			f.reused++
			answer(w, http.StatusBadRequest, `{"error":"invalid_grant"}`)
			return
		}
		f.live = "refresh-" + strconv.Itoa(f.refreshes+1)
		answer(w, http.StatusOK, `{"access_token":"access-`+strconv.Itoa(f.refreshes+1)+`","refresh_token":"`+f.live+`","expires_in":28800,"token_type":"Bearer"}`)
		return
	}
	f.auths = append(f.auths, r.Header.Get("Authorization"))
	w.Header().Set("X-Gitlab-Meta", `{"version":"1"}`)
	answer(w, http.StatusOK, `[]`)
}

func answer(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

// seen answers the Authorization of each read and the refresh count.
func (f *forge) seen() ([]string, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.auths), f.refreshes
}

func (f *forge) requests() int {
	auths, refreshes := f.seen()
	return len(auths) + refreshes
}

func (f *forge) script(h http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answer = h
}

// conn is a GitLab connection to f, trusting its certificate where it has
// one.
func (f *forge) conn() forgeapi.Connection {
	c := forgeapi.Connection{WebBaseURL: f.srv.URL, Family: forgeapi.FamilyGitLab}
	if cert := f.srv.Certificate(); cert != nil {
		c.CABytes = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
	}
	return c
}

// loopback are the options reaching a fake on a loopback address, then
// more.
func loopback(more ...forgeapi.Option) []forgeapi.Option {
	return append([]forgeapi.Option{forgeapi.WithPrivateAddresses(true), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}, more...)
}

func openStore(t *testing.T, opts ...creds.Option) *creds.FileStore {
	t.Helper()
	s, err := creds.OpenFileStore(filepath.Join(t.TempDir(), "credentials"),
		append([]creds.Option{creds.WithSealer(credtest.Sealer()), creds.WithLogger(slog.New(slog.DiscardHandler))}, opts...)...)
	if err != nil {
		t.Fatalf("Setup: OpenFileStore = %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// fresh is a rotating record for conn under opts, issued ten hours ago and
// valid for one more: outside the shipped lead, inside a lead of two hours.
func fresh(t *testing.T, conn forgeapi.Connection, opts ...forgeapi.Option) creds.Record {
	t.Helper()
	rec := credtest.Record(t, forgeapi.FamilyGitLab, conn, forgeapi.CredKindRotatingOAuth, opts...)
	rec.Issued, rec.Expiry = time.Now().Add(-10*time.Hour), time.Now().Add(time.Hour)
	return rec
}

// due is a rotating record for conn under opts inside the shipped lead.
func due(t *testing.T, conn forgeapi.Connection, opts ...forgeapi.Option) creds.Record {
	t.Helper()
	rec := fresh(t, conn, opts...)
	rec.Expiry = time.Now().Add(time.Minute)
	return rec
}

func source(t *testing.T, conn forgeapi.Connection, s creds.Store, binding uint64, opts ...forgeapi.Option) *creds.StoredSource {
	t.Helper()
	src, err := creds.NewStoredSource(conn, s, "k", binding, opts...)
	if err != nil {
		t.Fatalf("Setup: NewStoredSource = %v", err)
	}
	return src
}

// sourceErr is err's *forgeapi.Error, failing t where it is not code or not
// the source's own: Source true and no status.
func sourceErr(t *testing.T, err error, code string) *forgeapi.Error {
	t.Helper()
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Errorf("error %v, want a *forgeapi.Error with %q", err, code)
		return &forgeapi.Error{}
	}
	if fe.Code != code || !fe.Source || fe.Status != 0 {
		t.Errorf("error %v with Source %v and Status %d, want %q from the source with no status", err, fe.Source, fe.Status, code)
	}
	return fe
}

// open opens a client on conn with cred as its credential.
func open(t *testing.T, conn forgeapi.Connection, cred forgeapi.CredentialSource, opts ...forgeapi.Option) (*forgeapi.Client, error) {
	t.Helper()
	conn.Credential = cred
	c, err := forgeapi.Open(t.Context(), conn, opts...)
	if err == nil {
		t.Cleanup(c.Close)
	}
	return c, err
}

func mustOpen(t *testing.T, conn forgeapi.Connection, cred forgeapi.CredentialSource, opts ...forgeapi.Option) *forgeapi.Client {
	t.Helper()
	c, err := open(t, conn, cred, opts...)
	if err != nil {
		t.Fatalf("Setup: Open = %v", err)
	}
	return c
}

func read(t *testing.T, c *forgeapi.Client) error {
	t.Helper()
	_, err := c.ListRepos(t.Context(), forgeapi.WithPageBound(1))
	return err
}

// unsent records each attempt the hook saw complete unsent.
type unsent struct {
	n  int
	mu sync.Mutex
}

func (u *unsent) hook() forgeapi.Option {
	return forgeapi.WithAttemptHook(forgeapi.AttemptHook{After: func(_ context.Context, _ forgeapi.Attempt, a forgeapi.Answer) {
		if a.Result == forgeapi.ResultUnsent {
			u.mu.Lock()
			u.n++
			u.mu.Unlock()
		}
	}})
}

func (u *unsent) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.n
}

// passing is a consumer's source passing a stored source's acquisitions
// through, declaring no Destination.
type passing struct{ src *creds.StoredSource }

func (p passing) Acquire(ctx context.Context) (forgeapi.Acquisition, error) {
	return p.src.Acquire(ctx)
}

func (passing) Token(context.Context) (string, error) {
	return "", errors.New("an Acquirer is asked through Acquire alone")
}

func (p passing) Kind() forgeapi.CredKind   { return p.src.Kind() }
func (p passing) State() forgeapi.CredState { return p.src.State() }

// bound reveals a stored source's token through Token and forwards
// Destination.
type bound struct{ src *creds.StoredSource }

var _ forgeapi.BoundSource = bound{}

func (b bound) Token(ctx context.Context) (string, error) { return b.src.Token(ctx) }
func (b bound) Kind() forgeapi.CredKind                   { return b.src.Kind() }
func (b bound) State() forgeapi.CredState                 { return b.src.State() }
func (b bound) Destination() forgeapi.Destination         { return b.src.Destination() }

// unbound reveals a stored source's token through Token alone.
type unbound struct{ src *creds.StoredSource }

func (u unbound) Token(ctx context.Context) (string, error) { return u.src.Token(ctx) }
func (u unbound) Kind() forgeapi.CredKind                   { return u.src.Kind() }
func (u unbound) State() forgeapi.CredState                 { return u.src.State() }

func TestAStoredSourceRefusesAnotherDestination(t *testing.T) {
	public := forgeapi.Connection{WebBaseURL: "https://gitlab.example.com", Family: forgeapi.FamilyGitLab}
	cases := []struct {
		edit    func(c *forgeapi.Connection, r *creds.Record, other *forge)
		saved   *forgeapi.Connection
		name    string
		saveOpt []forgeapi.Option
		shift   uint64
	}{
		{name: "another API base", edit: func(c *forgeapi.Connection, _ *creds.Record, other *forge) { c.APIBaseURL = other.srv.URL + "/api/v4" }},
		{name: "private addresses widened on both sides", saved: &public, saveOpt: []forgeapi.Option{forgeapi.WithLogger(slog.New(slog.DiscardHandler))}},
		{name: "a proxy", edit: func(c *forgeapi.Connection, _ *creds.Record, _ *forge) { c.Proxy = "http://127.0.0.1:9" }},
		{name: "a header", edit: func(c *forgeapi.Connection, _ *creds.Record, _ *forge) {
			c.Headers = []forgeapi.Header{{Name: "X-Gateway", Value: masked.NewSecret("gateway")}}
		}},
		{name: "another CA", edit: func(c *forgeapi.Connection, _ *creds.Record, _ *forge) { c.CABytes = anotherCA(t) }},
		{name: "another binding", shift: 1},
		{name: "a record naming another web base", edit: func(_ *forgeapi.Connection, r *creds.Record, other *forge) { r.WebBaseURL = other.srv.URL }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, other := newForge(t, true), newForge(t, true)
			saved, saveOpt := f.conn(), loopback()
			if tc.saved != nil {
				saved, saveOpt = *tc.saved, tc.saveOpt
			}
			s := openStore(t)
			draft := due(t, saved, saveOpt...)
			conn := saved
			if tc.edit != nil {
				tc.edit(&conn, &draft, other)
			}
			made := credtest.Seed(t, s, "k", draft)
			src := source(t, conn, s, made.Binding+tc.shift, loopback()...)

			tok, err := src.Token(t.Context())
			if fe := sourceErr(t, err, forgeapi.CodeReconnectRequired); tok != "" || !strings.Contains(fe.Message, "for another connection") {
				t.Errorf("Token = %q, %v, want no token and the stored record for another connection", tok, err)
			}
			if got, state, err := src.StoredToken(); !got.IsZero() || state != forgeapi.CredReconnectRequired || err == nil {
				t.Errorf("StoredToken = %v, %v, %v, want the zero token, reconnect_required and a refusal", got, state, err)
			}
			if got := src.State(); got != forgeapi.CredReconnectRequired {
				t.Errorf("State = %v, want reconnect_required", got)
			}
			if n, m := f.requests(), other.requests(); n != 0 || m != 0 {
				t.Errorf("the forges saw %d and %d request(s), want none", n, m)
			}
			if e, _ := s.Load("k"); !e.Record.Equal(&made) {
				t.Errorf("the record = %+v, want it unchanged", e.Record)
			}
		})
	}
}

// anotherCA is a self-signed certificate no fake serves.
func anotherCA(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("Setup: GenerateKey = %v", err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("Setup: CreateCertificate = %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestOpenRefusesASourceForAnotherDestination(t *testing.T) {
	f, other := newForge(t, true), newForge(t, true)
	s := openStore(t)
	made := credtest.Seed(t, s, "k", fresh(t, f.conn(), loopback()...))
	src := source(t, f.conn(), s, made.Binding, loopback()...)
	elsewhere := f.conn()
	elsewhere.APIBaseURL = other.srv.URL + "/api/v4"
	for name, cred := range map[string]forgeapi.CredentialSource{"the source": src, "a wrapper forwarding Destination": bound{src}} {
		t.Run(name, func(t *testing.T) {
			if _, err := open(t, elsewhere, cred, loopback()...); codeOf(err) != forgeapi.CodeConnectionInvalid {
				t.Errorf("Open on another API base = %v, want CodeConnectionInvalid", err)
			}
		})
	}
	if n, m := f.requests(), other.requests(); n != 0 || m != 0 {
		t.Errorf("the forges saw %d and %d request(s), want none", n, m)
	}
}

func codeOf(err error) string {
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok {
		return fe.Code
	}
	return ""
}

func TestNewStoredSourceRefuses(t *testing.T) {
	f := newForge(t, true)
	s := openStore(t)
	anonymous, unpinned, invalid := f.conn(), f.conn(), f.conn()
	anonymous.Anonymous = true
	unpinned.Family = forgeapi.FamilyUnknown
	invalid.APIBaseURL = f.srv.URL + "/api/v3"
	cases := []struct {
		conn    forgeapi.Connection
		sent    error
		name    string
		key     string
		code    string
		binding uint64
	}{
		{name: "an anonymous connection", conn: anonymous, key: "k", binding: 1, code: forgeapi.CodeConnectionInvalid},
		{name: "a connection with a credential", conn: forgeapi.Connection{WebBaseURL: f.srv.URL, Family: forgeapi.FamilyGitLab, Credential: unbound{}}, key: "k", binding: 1, code: forgeapi.CodeConnectionInvalid},
		{name: "a connection naming no family", conn: unpinned, key: "k", binding: 1, code: forgeapi.CodeConnectionInvalid},
		{name: "a GitLab API base not under /api/v4", conn: invalid, key: "k", binding: 1, code: forgeapi.CodeConnectionInvalid},
		{name: "an empty key", conn: f.conn(), key: "", binding: 1, sent: creds.ErrRecordInvalid},
		{name: "a zero binding", conn: f.conn(), key: "k", binding: 0, sent: creds.ErrRecordInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src, err := creds.NewStoredSource(tc.conn, s, tc.key, tc.binding, loopback()...)
			if src != nil {
				t.Errorf("NewStoredSource built a source")
			}
			if tc.sent != nil && !errors.Is(err, tc.sent) || tc.code != "" && codeOf(err) != tc.code {
				t.Errorf("NewStoredSource = %v, want %v%s", err, tc.sent, tc.code)
			}
		})
	}
	if n := f.requests(); n != 0 {
		t.Errorf("the forge saw %d request(s), want none", n)
	}
}

func TestARotationIsSentAndSettled(t *testing.T) {
	f := newForge(t, true)
	s := openStore(t)
	made := credtest.Seed(t, s, "k", fresh(t, f.conn(), loopback()...))
	src := source(t, f.conn(), s, made.Binding, loopback()...)
	var u unsent
	c := mustOpen(t, f.conn(), src, loopback(u.hook())...)
	if err := read(t, c); err != nil {
		t.Fatalf("the first read = %v", err)
	}
	creds.SetRefreshLead(t, 2*time.Hour)
	if err := read(t, c); err != nil {
		t.Fatalf("the read after the record turned due = %v", err)
	}
	auths, refreshes := f.seen()
	if want := []string{"Bearer access-1", "Bearer access-2"}; !slices.Equal(auths, want) || refreshes != 1 {
		t.Errorf("the forge saw reads %q and %d refresh(es), want %q and one", auths, refreshes, want)
	}
	if n := u.count(); n != 0 {
		t.Errorf("%d attempt(s) completed unsent, want none", n)
	}
	e, _ := s.Load("k")
	if r := e.Record; r.Revision != made.Revision+2 || r.Binding != made.Binding || r.Usability != creds.UsabilityUnmarked || r.Token.Reveal() != "access-2" {
		t.Errorf("the stored record = %+v, want the successor unmarked at revision %d under binding %d", r, made.Revision+2, made.Binding)
	}
}

func TestACommittedSourcePassesTheBoundaryAcrossARefresh(t *testing.T) {
	f := newForge(t, true)
	s := openStore(t)
	made := credtest.Seed(t, s, "k", fresh(t, f.conn(), loopback()...))
	src := source(t, f.conn(), s, made.Binding, loopback()...)
	var u unsent
	c := mustOpen(t, f.conn(), src.Committed(), loopback(u.hook())...)
	if err := read(t, c); err != nil {
		t.Fatalf("the first read = %v", err)
	}
	creds.SetRefreshLead(t, 2*time.Hour)
	if tok, err := src.Token(t.Context()); err != nil || tok != "access-2" {
		t.Fatalf("Setup: the stored source's refresh = %q, %v", tok, err)
	}
	if err := read(t, c); err != nil {
		t.Fatalf("the read after the refresh = %v", err)
	}
	if auths, _ := f.seen(); !slices.Equal(auths, []string{"Bearer access-1", "Bearer access-2"}) {
		t.Errorf("the forge saw %q, want the committed token, then its successor", auths)
	}
	if n := u.count(); n != 0 {
		t.Errorf("%d attempt(s) completed unsent, want none", n)
	}
}

func TestAWrapperWithoutDestinationIsRefusedAtItsFirstAcquisition(t *testing.T) {
	f, other := newForge(t, true), newForge(t, true)
	s := openStore(t)
	made := credtest.Seed(t, s, "k", fresh(t, f.conn(), loopback()...))
	src := source(t, f.conn(), s, made.Binding, loopback()...)

	t.Run("a wrapper passing acquisitions through", func(t *testing.T) {
		c := mustOpen(t, other.conn(), passing{src}, loopback()...)
		for i := range 2 {
			if err := read(t, c); codeOf(err) != forgeapi.CodeConnectionInvalid {
				t.Errorf("read %d = %v, want CodeConnectionInvalid", i+1, err)
			}
		}
		if n, m := f.requests(), other.requests(); n != 0 || m != 0 {
			t.Errorf("the forges saw %d and %d request(s), want none", n, m)
		}
	})
	t.Run("a wrapper revealing the token through Token", func(t *testing.T) {
		c := mustOpen(t, other.conn(), unbound{src}, loopback()...)
		if err := read(t, c); err != nil {
			t.Fatalf("the read = %v", err)
		}
		if auths, _ := other.seen(); !slices.Equal(auths, []string{"Bearer access-1"}) {
			t.Errorf("the other forge saw %q, want the stored token: an unbound wrapper skips every destination check", auths)
		}
	})
}

func TestTheOptionWidenedSourceSends(t *testing.T) {
	for name, tls := range map[string]bool{"over plain HTTP": false, "over TLS": true} {
		t.Run(name, func(t *testing.T) {
			f := newForge(t, tls)
			both := loopback(forgeapi.WithPlaintextHTTP(true))
			for wrapper, wrap := range map[string]func(*creds.StoredSource) forgeapi.CredentialSource{
				"the source":             func(s *creds.StoredSource) forgeapi.CredentialSource { return s },
				"a pass-through wrapper": func(s *creds.StoredSource) forgeapi.CredentialSource { return passing{s} },
			} {
				t.Run(wrapper, func(t *testing.T) {
					s := openStore(t)
					rec := credtest.Record(t, forgeapi.FamilyGitLab, f.conn(), forgeapi.CredKindStatic, both...)
					made := credtest.Seed(t, s, "k", rec)
					c := mustOpen(t, f.conn(), wrap(source(t, f.conn(), s, made.Binding, both...)), both...)
					if err := read(t, c); err != nil {
						t.Errorf("the read = %v, want it sent", err)
					}
				})
			}
			if auths, _ := f.seen(); !slices.Equal(auths, []string{"Bearer access-1", "Bearer access-1"}) {
				t.Errorf("the forge saw %q, want the stored token from each source", auths)
			}
		})
	}
}

func TestTheOptionNarrowedClientRefuses(t *testing.T) {
	f := newForge(t, true)
	both := loopback(forgeapi.WithPlaintextHTTP(true))
	s := openStore(t)
	made := credtest.Seed(t, s, "k", fresh(t, f.conn(), both...))
	src := source(t, f.conn(), s, made.Binding, both...)

	if _, err := open(t, f.conn(), src, loopback()...); codeOf(err) != forgeapi.CodeConnectionInvalid {
		t.Errorf("Open on the source with the plaintext option dropped = %v, want CodeConnectionInvalid", err)
	}
	c := mustOpen(t, f.conn(), passing{src}, loopback()...)
	for i := range 2 {
		if err := read(t, c); codeOf(err) != forgeapi.CodeConnectionInvalid {
			t.Errorf("read %d through a pass-through wrapper = %v, want CodeConnectionInvalid", i+1, err)
		}
	}
	if n := f.requests(); n != 0 {
		t.Errorf("the forge saw %d request(s), want none", n)
	}
}

func TestARotatingRecordOnPlainHTTPIsRefused(t *testing.T) {
	f := newForge(t, false)
	opts := loopback(forgeapi.WithPlaintextHTTP(true))
	s := openStore(t)
	made := credtest.Seed(t, s, "k", due(t, f.conn(), opts...))
	src := source(t, f.conn(), s, made.Binding, opts...)
	tok, err := src.Token(t.Context())
	sourceErr(t, err, forgeapi.CodePlaintextRefused)
	if tok != "" {
		t.Errorf("Token answered %q, want no token", tok)
	}
	if n := f.requests(); n != 0 {
		t.Errorf("the forge saw %d request(s), want none", n)
	}
	if e, _ := s.Load("k"); !e.Record.Equal(&made) {
		t.Errorf("the record = %+v, want it unclaimed", e.Record)
	}
}

// overriding is a consumer's store whose own Load and Scope answer what it
// likes.
type overriding struct {
	*creds.FileStore
	forged creds.Record
}

func (o overriding) Load(string) (creds.Entry, error) {
	return creds.Entry{Record: o.forged, Present: true}, nil
}

func (overriding) Scope() [16]byte { return [16]byte{9} }

func TestAStoredSourceReadsThroughTheCustody(t *testing.T) {
	f := newForge(t, true)
	s := openStore(t)
	made := credtest.Seed(t, s, "k", fresh(t, f.conn(), loopback()...))
	forged := made
	forged.Token = masked.NewSecret("forged")
	w := overriding{FileStore: s, forged: forged}
	over := source(t, f.conn(), w, made.Binding, loopback()...)
	bare := source(t, f.conn(), s, made.Binding, loopback()...)
	if tok, err := over.Token(t.Context()); err != nil || tok != "access-1" {
		t.Errorf("Token over the wrapper = %q, %v, want the committed token", tok, err)
	}
	a, errA := over.Acquire(t.Context())
	b, errB := bare.Acquire(t.Context())
	if errA != nil || errB != nil || a.Facts() != b.Facts() {
		t.Errorf("Acquire over the wrapper vouches %+v (%v), want the bare store's %+v (%v)", a, errA, b, errB)
	}
}

func TestEveryStoredSourceFailureIsTheSources(t *testing.T) {
	t.Run("a record removed", func(t *testing.T) {
		f := newForge(t, true)
		s := openStore(t)
		made := credtest.Seed(t, s, "k", fresh(t, f.conn(), loopback()...))
		if ok, err := s.Remove("k", made); err != nil || !ok {
			t.Fatalf("Setup: Remove = %v, %v", ok, err)
		}
		_, err := source(t, f.conn(), s, made.Binding, loopback()...).Token(t.Context())
		sourceErr(t, err, forgeapi.CodeReconnectRequired)
	})
	for name, tc := range map[string]struct {
		answer http.HandlerFunc
		code   string
		again  string
	}{
		"refused":            {answer: status(http.StatusBadRequest, `{"error":"invalid_grant"}`), code: forgeapi.CodeReconnectRequired, again: forgeapi.CodeReconnectRequired},
		"possibly processed": {answer: status(http.StatusServiceUnavailable, `{}`), code: forgeapi.CodeReconnectRequired, again: forgeapi.CodeReconnectRequired},
		"declined":           {answer: status(http.StatusBadRequest, `{"error":"invalid_client"}`), code: forgeapi.CodeValidation, again: forgeapi.CodeValidation},
	} {
		t.Run(name, func(t *testing.T) {
			f := newForge(t, true)
			f.script(tc.answer)
			s := openStore(t)
			made := credtest.Seed(t, s, "k", due(t, f.conn(), loopback()...))
			src := source(t, f.conn(), s, made.Binding, loopback()...)
			_, err := src.Token(t.Context())
			sourceErr(t, err, tc.code)
			_, err = src.Token(t.Context())
			sourceErr(t, err, tc.again)
		})
	}
	t.Run("a closed store", func(t *testing.T) {
		f := newForge(t, true)
		s := openStore(t)
		made := credtest.Seed(t, s, "k", fresh(t, f.conn(), loopback()...))
		src := source(t, f.conn(), s, made.Binding, loopback()...)
		if err := s.Close(); err != nil {
			t.Fatalf("Setup: Close = %v", err)
		}
		_, err := src.Token(t.Context())
		fe := sourceErr(t, err, forgeapi.CodeStoreFailed)
		if !errors.Is(err, creds.ErrClosed) || !fe.Retryable || len(fe.DiagID) != forgeapi.DiagIDLength || fe.Message != "the credential store failed" {
			t.Errorf("Token over a closed store = %+v, want a retryable failure with a DiagID and the fixed text, reaching ErrClosed", fe)
		}
		_, _, err = src.StoredToken()
		if again := sourceErr(t, err, forgeapi.CodeStoreFailed); again.DiagID == fe.DiagID {
			t.Errorf("two failures carried one DiagID %q, want a fresh one each", fe.DiagID)
		}
	})
	t.Run("a held throttle", func(t *testing.T) {
		f := newForge(t, true)
		reset := strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10)
		f.script(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("RateLimit-Remaining", "0")
			w.Header().Set("RateLimit-Reset", reset)
			answer(w, http.StatusOK, `{"access_token":"access-2","refresh_token":"refresh-2","expires_in":1,"token_type":"Bearer"}`)
		})
		s := openStore(t)
		made := credtest.Seed(t, s, "k", due(t, f.conn(), loopback()...))
		src := source(t, f.conn(), s, made.Binding, loopback()...)
		if tok, err := src.Token(t.Context()); err != nil || tok != "access-2" {
			t.Fatalf("Setup: the rotation = %q, %v", tok, err)
		}
		time.Sleep(1100 * time.Millisecond) // the successor's whole one-second lifetime
		_, err := src.Token(t.Context())
		if fe := sourceErr(t, err, forgeapi.CodeReserveHeld); fe.RetryAfter <= 0 {
			t.Errorf("the held refresh's RetryAfter = %v, want the pool's wait", fe.RetryAfter)
		}
		if _, refreshes := f.seen(); refreshes != 1 {
			t.Errorf("the forge saw %d refresh(es), want only the one before the hold", refreshes)
		}
	})
}

func status(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { answer(w, code, body) }
}
