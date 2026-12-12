package creds_test

import (
	"context"
	"crypto"
	"crypto/rsa"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/masked"
)

const jwtRepo = `{"id":3,"full_name":"example/a","owner":{"id":7,"login":"example","type":"Organization","html_url":"https://forge.example/example"}}`

// githubFake is a GitHub Enterprise Server over TLS answering its versions
// read and one repository, recording the Authorization of each repository
// read.
type githubFake struct {
	srv *httptest.Server
	// base is the fake's mount, from [creds.FakeMount].
	base  string
	auths []string
	other atomic.Int32
	mu    sync.Mutex
}

func newGitHubFake(t *testing.T) *githubFake {
	t.Helper()
	f := &githubFake{}
	f.start(t, http.HandlerFunc(f.serve))
	return f
}

// start serves h over TLS under a mount of f's own.
func (f *githubFake) start(t *testing.T, h http.Handler) {
	t.Helper()
	f.base = creds.FakeMount()
	f.srv = httptest.NewTLSServer(http.StripPrefix(f.base, h))
	t.Cleanup(f.srv.Close)
}

func (f *githubFake) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-GitHub-Request-Id", "1")
	switch r.URL.Path {
	case "/api/v3/versions":
		answer(w, http.StatusOK, `["2026-03-10"]`)
	case "/api/v3/repos/example/a":
		f.mu.Lock()
		f.auths = append(f.auths, r.Header.Get("Authorization"))
		f.mu.Unlock()
		answer(w, http.StatusOK, jwtRepo)
	default:
		f.other.Add(1)
		answer(w, http.StatusNotFound, `{"message":"Not Found"}`)
	}
}

func (f *githubFake) conn() forgeapi.Connection {
	return forgeapi.Connection{
		WebBaseURL: f.srv.URL + f.base, Family: forgeapi.FamilyGitHub,
		CABytes: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.srv.Certificate().Raw}),
	}
}

func (f *githubFake) reads() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.auths...)
}

// counting is a server counting every request it is sent.
func counting(t *testing.T, tls bool) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	n := new(atomic.Int32)
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusNotFound)
	})
	srv := httptest.NewServer(h)
	if tls {
		srv.Close()
		srv = httptest.NewTLSServer(h)
	}
	t.Cleanup(srv.Close)
	return srv, n
}

func quiet(more ...forgeapi.Option) []forgeapi.Option {
	return append([]forgeapi.Option{forgeapi.WithPrivateAddresses(true), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}, more...)
}

func appKey(t *testing.T, issuer string) *creds.AppKey {
	t.Helper()
	k, err := creds.ParseAppKeyPEM(issuer, pkcs1PEM(appPrivateKey(t)))
	if err != nil {
		t.Fatalf("Setup: ParseAppKeyPEM = %v", err)
	}
	return k
}

func jwtSource(t *testing.T, conn forgeapi.Connection, key *creds.AppKey, opts ...forgeapi.Option) *creds.AppJWTSource {
	t.Helper()
	src, err := creds.NewAppJWTSource(conn, key, opts...)
	if err != nil {
		t.Fatalf("Setup: NewAppJWTSource = %v", err)
	}
	return src
}

func readRepo(t *testing.T, c *forgeapi.Client) error {
	t.Helper()
	ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: "example/a", DisplayPath: "example/a"}
	ref.ID = ref.Encode()
	_, err := c.ReadRepo(t.Context(), forgeapi.ByRef(ref))
	return err
}

func issuerOf(t *testing.T, auth string) string {
	t.Helper()
	jwt, ok := strings.CutPrefix(auth, "Bearer ")
	if !ok {
		t.Fatalf("Authorization %q is not a bearer token", auth)
	}
	_, claims, _ := jwtParts(t, jwt)
	var c struct {
		Issuer string `json:"iss"`
	}
	if err := json.Unmarshal(claims, &c); err != nil {
		t.Fatalf("claims %s do not decode: %v", claims, err)
	}
	return c.Issuer
}

// noToken is a consumer's own credential source.
type noToken struct{}

func (noToken) Token(context.Context) (string, error) { return "", errors.New("no token") }
func (noToken) Kind() forgeapi.CredKind               { return forgeapi.CredKindStatic }
func (noToken) State() forgeapi.CredState             { return forgeapi.CredValid }

func TestNewAppJWTSourceRefusals(t *testing.T) {
	plain, plainSent := counting(t, false)
	tlsSrv, tlsSent := counting(t, true)
	https := tlsSrv.URL
	key := appKey(t, "123456")
	static := noToken{}
	cases := map[string]struct {
		key  *creds.AppKey
		conn forgeapi.Connection
		code string
	}{
		"a_nil_key":            {nil, forgeapi.Connection{WebBaseURL: https, Family: forgeapi.FamilyGitHub}, forgeapi.CodeAppKeyInvalid},
		"a_zero_key":           {&creds.AppKey{}, forgeapi.Connection{WebBaseURL: https, Family: forgeapi.FamilyGitHub}, forgeapi.CodeAppKeyInvalid},
		"a_credential":         {key, forgeapi.Connection{WebBaseURL: https, Family: forgeapi.FamilyGitHub, Credential: static}, forgeapi.CodeConnectionInvalid},
		"anonymous":            {key, forgeapi.Connection{WebBaseURL: https, Family: forgeapi.FamilyGitHub, Anonymous: true}, forgeapi.CodeConnectionInvalid},
		"no_family":            {key, forgeapi.Connection{WebBaseURL: https}, forgeapi.CodeConnectionInvalid},
		"gitlab":               {key, forgeapi.Connection{WebBaseURL: https, Family: forgeapi.FamilyGitLab}, forgeapi.CodeConnectionInvalid},
		"another_api_base":     {key, forgeapi.Connection{WebBaseURL: https, APIBaseURL: https + "/other/api/v3", Family: forgeapi.FamilyGitHub}, forgeapi.CodeConnectionInvalid},
		"a_plaintext_web_base": {key, forgeapi.Connection{WebBaseURL: plain.URL, Family: forgeapi.FamilyGitHub}, forgeapi.CodePlaintextRefused},
		"a_plaintext_api_base": {key, forgeapi.Connection{WebBaseURL: https, APIBaseURL: plain.URL + "/api/v3", Family: forgeapi.FamilyGitHub}, forgeapi.CodePlaintextRefused},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			src, err := creds.NewAppJWTSource(tc.conn, tc.key, quiet(forgeapi.WithPlaintextHTTP(true))...)
			if src != nil {
				t.Errorf("NewAppJWTSource answered a source beside its refusal")
			}
			if got := codeOf(err); got != tc.code {
				t.Errorf("NewAppJWTSource = %v, want %q", err, tc.code)
			}
		})
	}
	if n, m := plainSent.Load(), tlsSent.Load(); n != 0 || m != 0 {
		t.Errorf("the servers saw %d and %d request(s), want none", n, m)
	}
}

// distinctSigner signs as its key does and appends a count, so JWTs signed
// inside one second, whose claims are equal, still differ.
type distinctSigner struct {
	n   *atomic.Int64
	key *rsa.PrivateKey
}

func (s distinctSigner) Public() crypto.PublicKey { return s.key.Public() }

func (s distinctSigner) Sign(r io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	sig, err := s.key.Sign(r, digest, opts)
	return binary.BigEndian.AppendUint64(sig, uint64(s.n.Add(1))), err
}

func TestAFreshJWTClientSendsEveryRead(t *testing.T) {
	f := newGitHubFake(t)
	key, err := creds.NewAppKey("123456", distinctSigner{n: new(atomic.Int64), key: appPrivateKey(t)})
	if err != nil {
		t.Fatalf("Setup: NewAppKey = %v", err)
	}
	src := jwtSource(t, f.conn(), key, quiet()...)
	if src.Kind() != forgeapi.CredKindAppJWT || src.State() != forgeapi.CredValid {
		t.Errorf("Kind, State = %v, %v, want app_jwt and valid", src.Kind(), src.State())
	}
	var (
		mu       sync.Mutex
		attempts []forgeapi.Attempt
		unsent   int
	)
	hook := forgeapi.WithAttemptHook(forgeapi.AttemptHook{
		Before: func(_ context.Context, a forgeapi.Attempt) error {
			mu.Lock()
			defer mu.Unlock()
			attempts = append(attempts, a)
			return nil
		},
		After: func(_ context.Context, _ forgeapi.Attempt, ans forgeapi.Answer) {
			mu.Lock()
			defer mu.Unlock()
			if ans.Result == forgeapi.ResultUnsent {
				unsent++
			}
		},
	})
	conn := f.conn()
	conn.Credential = src
	client, err := forgeapi.Open(t.Context(), conn, quiet(hook)...)
	if err != nil {
		t.Fatalf("Setup: Open = %v", err)
	}
	t.Cleanup(client.Close)
	const reads = 50
	for i := range reads {
		if err := readRepo(t, client); err != nil {
			t.Fatalf("read %d = %v", i+1, err)
		}
	}
	auths := f.reads()
	distinct := map[string]bool{}
	for _, a := range auths {
		distinct[a] = true
		if iss := issuerOf(t, a); iss != "123456" {
			t.Errorf("a read carried a JWT of issuer %q, want 123456", iss)
		}
	}
	if len(auths) != reads || len(distinct) != reads {
		t.Errorf("the forge saw %d read(s) carrying %d distinct JWT(s), want %d of each", len(auths), len(distinct), reads)
	}
	if n := f.other.Load(); n != 0 {
		t.Errorf("the forge saw %d request(s) on other routes", n)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(attempts) != reads+1 || unsent != 0 {
		t.Fatalf("%d attempt(s), %d unsent, want the versions read and %d reads, none unsent", len(attempts), unsent, reads)
	}
	// The versions read is admitted on the pending account its own JWT then
	// joins; every attempt after it spends the App's.
	pending, app := attempts[0].Quota, forgeapi.Quota{Instance: attempts[0].Instance, Kind: forgeapi.QuotaApp, ID: 123456}
	if pending.Kind != forgeapi.QuotaPending || attempts[1].Joined != pending {
		t.Errorf("first attempt on %+v, second joining %+v, want a pending account joined by the second", pending, attempts[1].Joined)
	}
	for i, a := range attempts[1:] {
		if a.Quota != app {
			t.Errorf("attempt %d spent %+v, want %+v", i+2, a.Quota, app)
		}
	}
}

func TestAClientIDIssuerNamesNoApp(t *testing.T) {
	f := newGitHubFake(t)
	acq, err := jwtSource(t, f.conn(), appKey(t, "Iv23liAbCdEf012345"), quiet()...).Acquire(t.Context())
	if err != nil {
		t.Fatalf("Acquire = %v", err)
	}
	if got := acq.Facts(); got.App != 0 || got.Installation != 0 || got.WholeGrant {
		t.Errorf("facts = App %d, Installation %d, WholeGrant %v, want none of them", got.App, got.Installation, got.WholeGrant)
	}
	if got := issuerOf(t, "Bearer "+acq.Token().Reveal()); got != "Iv23liAbCdEf012345" {
		t.Errorf("the JWT's issuer = %q, want the client ID", got)
	}
}

func TestAnAppJWTSourcesIdentityCoversTheIssuerAndTheDestination(t *testing.T) {
	f := newGitHubFake(t)
	key := appKey(t, "123456")
	facts := func(key *creds.AppKey, headers ...forgeapi.Header) forgeapi.SourceFacts {
		t.Helper()
		conn := f.conn()
		conn.Headers = headers
		acq, err := jwtSource(t, conn, key, quiet()...).Acquire(t.Context())
		if err != nil {
			t.Fatalf("Setup: Acquire = %v", err)
		}
		return acq.Facts()
	}
	base := facts(key)
	if again := facts(appKey(t, "123456")); again.Identity != base.Identity || again.Destination != base.Destination {
		t.Errorf("a second source of one App at one destination vouches another identity or destination")
	}
	if len(base.Identity) != 32 {
		t.Errorf("the identity is %d bytes, want a SHA-256's 32", len(base.Identity))
	}
	header := forgeapi.Header{Name: "X-Gateway", Value: masked.NewSecret("test-header")}
	for name, got := range map[string]forgeapi.SourceFacts{
		"another_issuer":      facts(appKey(t, "654321")),
		"another_destination": facts(key, header),
	} {
		if got.Identity == base.Identity {
			t.Errorf("%s vouches the same identity", name)
		}
	}
}

func TestTheJWTSourcesFailuresAreTheSources(t *testing.T) {
	f := newGitHubFake(t)
	const leak = "kms said: secret-key-material"
	k, err := creds.NewAppKey("123456", opaqueSigner{key: appPrivateKey(t), err: errors.New(leak)})
	if err != nil {
		t.Fatalf("Setup: NewAppKey = %v", err)
	}
	src := jwtSource(t, f.conn(), k, quiet()...)
	t.Run("token", func(t *testing.T) {
		jwt, err := src.Token(t.Context())
		if fe := sourceErr(t, err, "", 0); jwt != "" || fe.Kind != forgeapi.KindTransient || !fe.Retryable {
			t.Errorf("Token = %q, %v, want no token and a transient, retryable failure", jwt, err)
		}
	})
	t.Run("acquire", func(t *testing.T) {
		acq, err := src.Acquire(t.Context())
		if fe := sourceErr(t, err, "", 0); acq != nil || fe.Kind != forgeapi.KindTransient {
			t.Errorf("Acquire = %v, %v, want no acquisition and a transient failure", acq, err)
		}
		if err != nil && strings.Contains(err.Error(), leak) {
			t.Errorf("the failure %q quotes the signer", err)
		}
	})
	t.Run("an_ended_context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := src.Acquire(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("Acquire under a cancelled context = %v, want context.Canceled", err)
		}
	})
	t.Run("through_a_client", func(t *testing.T) {
		conn := f.conn()
		conn.Credential = src
		client, err := forgeapi.Open(t.Context(), conn, quiet()...)
		if err != nil {
			t.Fatalf("Setup: Open = %v", err)
		}
		t.Cleanup(client.Close)
		err = readRepo(t, client)
		if fe := sourceErr(t, err, codeOf(err), 0); fe.Kind != forgeapi.KindTransient || strings.Contains(err.Error(), leak) {
			t.Errorf("read = %v, want the source's transient failure, the signer's text unquoted", err)
		}
		if n := len(f.reads()); n != 0 {
			t.Errorf("the forge saw %d read(s), want none", n)
		}
	})
}
