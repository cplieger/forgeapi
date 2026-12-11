package creds

import (
	"bytes"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/masked"
)

// fakeIssuer is an OAuth token endpoint over TLS whose answer a test
// scripts, recording each request it received.
type fakeIssuer struct {
	srv    *httptest.Server
	answer http.HandlerFunc
	seen   []issued
	mu     sync.Mutex
}

// issued is one request a fake issuer received.
type issued struct {
	form  url.Values
	path  string
	auth  string
	ctype string
}

func newFakeIssuer(t *testing.T, answer http.HandlerFunc) *fakeIssuer {
	t.Helper()
	f := &fakeIssuer{answer: answer}
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		form, _ := url.ParseQuery(string(body))
		f.mu.Lock()
		f.seen = append(f.seen, issued{form: form, path: r.URL.Path, auth: r.Header.Get("Authorization"), ctype: r.Header.Get("Content-Type")})
		answer := f.answer
		f.mu.Unlock()
		answer(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIssuer) requests() []issued {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]issued(nil), f.seen...)
}

func (f *fakeIssuer) script(answer http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answer = answer
}

// connection is a connection to srv, trusting its certificate.
func connection(srv *httptest.Server, family forgeapi.Family) forgeapi.Connection {
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	return forgeapi.Connection{WebBaseURL: srv.URL, Family: family, CABytes: ca}
}

// openIssuerAt opens an issuer over srv with private addresses allowed and
// opts after them.
func openIssuerAt(t *testing.T, srv *httptest.Server, family forgeapi.Family, opts ...forgeapi.Option) *issuer {
	t.Helper()
	conn := connection(srv, family)
	i, err := newIssuer(&conn, append([]forgeapi.Option{forgeapi.WithPrivateAddresses(true), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}, opts...))
	if err != nil {
		t.Fatalf("Setup: newIssuer = %v", err)
	}
	t.Cleanup(i.Close)
	return i
}

// answerJSON answers status with body as JSON, after header's lines.
func answerJSON(status int, body string, header ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(header); i += 2 {
			w.Header().Set(header[i], header[i+1])
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// resetAfterRead reads the request whole and closes the connection with no
// answer.
func resetAfterRead(w http.ResponseWriter, _ *http.Request) {
	conn, _, err := http.NewResponseController(w).Hijack()
	if err == nil {
		_ = conn.Close()
	}
}

// refreshClaim is a rotating record of family at web, claimed for its refresh.
func refreshClaim(t *testing.T, family forgeapi.Family, web string) Record {
	t.Helper()
	issued := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return Record{
		Family: family, WebBaseURL: web, Kind: forgeapi.CredKindRotatingOAuth,
		Token: masked.NewSecret("access-1"), RefreshToken: masked.NewSecret("refresh-1"),
		ClientID: "client-1", Scopes: []string{"repo"}, Account: "person",
		Issued: issued, Expiry: issued.Add(8 * time.Hour), RefreshExpiry: issued.Add(30 * 24 * time.Hour),
		Destination: DestinationDigest{sum: [32]byte{1}}, Settings: codecSettings(t, `{"slot":1}`),
		Usability: UsabilityRefreshing, Binding: 3, Revision: 5, SettingsRevision: 2,
	}
}

// rotation is a token endpoint's answer to a refresh that rotated the pair.
func rotation(tokenType string) string {
	member := ""
	if tokenType != "" {
		member = `,"token_type":"` + tokenType + `"`
	}
	return `{"access_token":"access-2","refresh_token":"refresh-2","expires_in":28800,"refresh_token_expires_in":15897600,"scope":"repo"` + member + `}`
}

// rotatingIssuer is an issuer that rotates its pair on each refresh with the
// live refresh token and counts each refresh sent with one it already
// rotated: the reuse an issuer that detects it answers by revoking the grant.
type rotatingIssuer struct {
	live    string
	rotated int
	reused  int
	mu      sync.Mutex
}

func (r *rotatingIssuer) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	_ = req.ParseForm()
	r.mu.Lock()
	defer r.mu.Unlock()
	if req.PostForm.Get("refresh_token") != r.live {
		r.reused++
		answerJSON(http.StatusBadRequest, `{"error":"invalid_grant"}`)(w, req)
		return
	}
	r.rotated++
	r.live = "refresh-" + strings.Repeat("n", r.rotated)
	answerJSON(http.StatusOK, `{"access_token":"access-n","refresh_token":"`+r.live+`","expires_in":7200,"token_type":"bearer"}`)(w, req)
}

func (r *rotatingIssuer) counts() (rotated, reused int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rotated, r.reused
}
