package creds

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/httpclient/v2"
)

var mintKey = sync.OnceValues(func() (*rsa.PrivateKey, error) { return rsa.GenerateKey(rand.Reader, 2048) })

func testAppKey(t *testing.T, issuer string) *AppKey {
	t.Helper()
	pk, err := mintKey()
	if err != nil {
		t.Fatalf("Setup: rsa.GenerateKey: %v", err)
	}
	k, err := NewAppKey(issuer, pk)
	if err != nil {
		t.Fatalf("Setup: NewAppKey = %v", err)
	}
	return k
}

const mintPath = "/api/v3/app/installations/42/access_tokens"

// appFake is a GitHub Enterprise Server over TLS answering an org's
// installation lookup with 42, the mint with mint and each scripted route
// with its handler, recording every request but the versions read.
type appFake struct {
	srv *httptest.Server
	// base is the fake's mount, from [FakeMount].
	base   string
	mint   http.HandlerFunc
	routes map[string]http.HandlerFunc
	seen   []string
	auth   []string
	bodies []string
	mu     sync.Mutex
}

func newAppFake(t *testing.T, mint http.HandlerFunc) *appFake {
	t.Helper()
	return newAppFakeOn(t, "127.0.0.1:0", mint)
}

// newAppFakeOn is newAppFake listening on addr.
func newAppFakeOn(t *testing.T, addr string, mint http.HandlerFunc) *appFake {
	t.Helper()
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("Setup: net.Listen(%q) = %v", addr, err)
	}
	f := &appFake{mint: mint, base: FakeMount()}
	f.srv = &httptest.Server{Listener: l, Config: &http.Server{Handler: http.StripPrefix(f.base, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		body, _ := io.ReadAll(r.Body)
		f.seen = append(f.seen, r.Method+" "+r.URL.Path)
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		f.bodies = append(f.bodies, string(body))
		mint, scripted := f.mint, f.routes[r.Method+" "+r.URL.Path]
		f.mu.Unlock()
		if scripted != nil {
			scripted(w, r)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "POST " + mintPath:
			mint(w, r)
		case "GET /api/v3/orgs/example/installation", "GET /api/v3/app/installations/42":
			answerJSON(http.StatusOK, `{"id":42,"app_id":7}`)(w, r)
		case "GET /api/v3/app/installations":
			answerJSON(http.StatusOK, `[{"id":42,"account":{"login":"example"}}]`)(w, r)
		default:
			answerJSON(http.StatusNotFound, `{"message":"Not Found"}`)(w, r)
		}
	}))}}
	f.srv.StartTLS()
	t.Cleanup(f.srv.Close)
	return f
}

// TestAFakeNeverInheritsAnotherFakesHold pins [FakeMount]: a fake on a
// closed fake's port does not find the hold that fake's throttle left.
func TestAFakeNeverInheritsAnotherFakesHold(t *testing.T) {
	held := newAppFake(t, answerJSON(http.StatusTooManyRequests, `{}`, "Retry-After", "1800"))
	if _, err := newApp(t, held, InstallationByID(42)).Token(t.Context()); err == nil {
		t.Fatal("Setup: Token = nil, want the throttle holding the App's account")
	}
	held.srv.Close()
	f := newAppFakeOn(t, held.srv.Listener.Addr().String(), mintedAnswer("ghs_one"))
	f.answer(revokeRoute, answerJSON(http.StatusForbidden, `{"message":"Forbidden"}`))
	s := newApp(t, f, InstallationByID(42))
	if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_one" {
		t.Fatalf("Setup: Token = %q, %v", tok, err)
	}
	f.script(mintedAnswer("ghs_two"))
	if err := s.Revoke(t.Context()); err == nil {
		t.Errorf("Revoke = nil, want the 403")
	}
	mintsAfresh(t, f, s)
}

// TestASecondSourceForAHeldAppSendsNothing: a source spends its App's
// account from its first admission, so a hold another source of the App left
// answers its first lookup or mint reserve_held before Before runs.
func TestASecondSourceForAHeldAppSendsNothing(t *testing.T) {
	for name, in := range map[string]Installation{"by_id": InstallationByID(42), "of_an_org": InstallationOfOrg("example")} {
		t.Run(name, func(t *testing.T) {
			f := newAppFake(t, answerJSON(http.StatusTooManyRequests, `{}`, "Retry-After", "600"))
			if _, err := newApp(t, f, InstallationByID(42)).Token(t.Context()); err == nil {
				t.Fatal("Setup: Token = nil, want the 429 holding the App's account")
			}
			f.script(mintedAnswer("ghs_one"))
			var befores atomic.Int32
			hook := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(context.Context, forgeapi.Attempt) error {
				befores.Add(1)
				return nil
			}})
			_, err := newApp(t, f, in, hook).Token(t.Context())
			if fe := sourceRefusal(t, err, forgeapi.CodeReserveHeld, 0); fe.Kind != forgeapi.KindDeferred || fe.RetryAfter <= 590*time.Second || fe.RetryAfter > 600*time.Second {
				t.Errorf("the second source's Token = %v (Kind %v, RetryAfter %v), want deferred for the hold's 600s", err, fe.Kind, fe.RetryAfter)
			}
			f.mu.Lock()
			seen := len(f.seen)
			f.mu.Unlock()
			if seen != 1 || befores.Load() != 0 {
				t.Errorf("GitHub saw %d request(s) and Before ran %d time(s), want the first source's mint alone", seen, befores.Load())
			}
		})
	}
}

// answer scripts route, "METHOD /path", to h.
func (f *appFake) answer(route string, h http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.routes == nil {
		f.routes = map[string]http.HandlerFunc{}
	}
	f.routes[route] = h
}

// sent is what f saw for route, each request's Authorization and body in
// order.
func (f *appFake) sent(route string) (auth, bodies []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, s := range f.seen {
		if s == route {
			auth, bodies = append(auth, f.auth[i]), append(bodies, f.bodies[i])
		}
	}
	return auth, bodies
}

func (f *appFake) script(mint http.HandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mint = mint
}

// count is how many requests f saw for route, "METHOD /path".
func (f *appFake) count(route string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, s := range f.seen {
		if s == route {
			n++
		}
	}
	return n
}

func (f *appFake) mints() int { return f.count("POST " + mintPath) }

func (f *appFake) conn() forgeapi.Connection {
	return forgeapi.Connection{
		WebBaseURL: f.srv.URL + f.base, Family: forgeapi.FamilyGitHub,
		CABytes: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.srv.Certificate().Raw}),
	}
}

func appOptions(more ...forgeapi.Option) []forgeapi.Option {
	return append([]forgeapi.Option{forgeapi.WithPrivateAddresses(true), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}, more...)
}

func newApp(t *testing.T, f *appFake, in Installation, opts ...forgeapi.Option) *AppSource {
	t.Helper()
	s, err := NewAppSource(f.conn(), testAppKey(t, "123456"), AppSourceConfig{Installation: in, Grant: FullGrant()}, appOptions(opts...)...)
	if err != nil {
		t.Fatalf("Setup: NewAppSource = %v", err)
	}
	return s
}

// tokenAnswer answers a mint with token, expiring in an hour.
func mintedAnswer(token string) http.HandlerFunc {
	return answerJSON(http.StatusCreated, `{"token":"`+token+`","expires_at":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`)
}

// sourceRefusal is err's *forgeapi.Error, failing t where it is not code or
// not the source's own: Source true, and status, the status of GitHub's
// answer to the source's request, zero where the call sent none, and
// Anonymous false: no client built it.
func sourceRefusal(t *testing.T, err error, code string, status int) *forgeapi.Error {
	t.Helper()
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Errorf("error %v, want a *forgeapi.Error with %q", err, code)
		return &forgeapi.Error{}
	}
	if fe.Code != code || !fe.Source || fe.Status != status || fe.Anonymous {
		t.Errorf("error %v (code %q, Source %v, Status %d, Anonymous %v), want %q from the source with Status %d, Anonymous false", err, fe.Code, fe.Source, fe.Status, fe.Anonymous, code, status)
	}
	return fe
}

// endHold moves s's hold to have ended.
func endHold(s *AppSource) {
	s.mu.Lock()
	s.wait.until = time.Now().Add(-time.Second)
	s.mu.Unlock()
}

func TestAMintIsSentOncePerCall(t *testing.T) {
	// A refused redirect and a lost answer report no status, as on any request.
	tests := []struct {
		answer http.HandlerFunc
		name   string
		status int
	}{
		{name: "a 504", answer: answerJSON(http.StatusGatewayTimeout, `{}`), status: http.StatusGatewayTimeout},
		{name: "a 500 after 200 ms", status: http.StatusInternalServerError, answer: func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(200 * time.Millisecond)
			answerJSON(http.StatusInternalServerError, `{}`)(w, r)
		}},
		{name: "a 201 with no token", answer: answerJSON(http.StatusCreated, `{"expires_at":"2099-01-01T00:00:00Z"}`), status: http.StatusCreated},
		{name: "a 201 already expired", answer: answerJSON(http.StatusCreated, `{"token":"ghs_old","expires_at":"2001-01-01T00:00:00Z"}`), status: http.StatusCreated},
		{name: "a 201 that is not JSON", answer: answerJSON(http.StatusCreated, `<html>`), status: http.StatusCreated},
		{name: "a 302", answer: func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, mintPath, http.StatusFound) }},
		{name: "a lost answer", answer: resetAfterRead},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newAppFake(t, test.answer)
			s := newApp(t, f, InstallationOfOrg("example"))
			tok, err := s.Token(t.Context())
			fe, _ := errors.AsType[*forgeapi.Error](err)
			if tok != "" || fe == nil || !fe.Source || fe.Status != test.status || fe.Kind != forgeapi.KindTransient || !fe.Retryable {
				t.Fatalf("Token = %q, %v, want a transient, retryable refusal of the source's own with Status %d", tok, err, test.status)
			}
			if n := f.mints(); n != 1 {
				t.Errorf("the call sent %d mint(s), want 1", n)
			}
			if got := s.State(); got != forgeapi.CredRefreshDue {
				t.Errorf("State = %v, want refresh_due", got)
			}
			_, _ = s.Token(t.Context())
			if n := f.mints(); n != 2 {
				t.Errorf("a second Token brought the mints to %d, want 2", n)
			}
		})
	}
}

// failingDials refuses the first n mint attempts as a dial would, before any
// byte of them is written.
type failingDials struct {
	next http.RoundTripper
	n    atomic.Int32
	left int32
}

func (d *failingDials) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPost && d.n.Add(1) <= d.left {
		return httpclient.WitnessSend(&http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
		}}).RoundTrip(r)
	}
	return d.next.RoundTrip(r)
}

func TestAnUnsentMintIsSentAgainInTheCall(t *testing.T) {
	f := newAppFake(t, mintedAnswer("ghs_one"))
	wire := &failingDials{next: f.srv.Client().Transport, left: 2}
	s := newApp(t, f, InstallationOfOrg("example"), forgeapi.WithWireTransport(wire))
	tok, err := s.Token(t.Context())
	if err != nil || tok != "ghs_one" {
		t.Fatalf("Token = %q, %v, want the token minted at the third attempt", tok, err)
	}
	if n, sent := wire.n.Load(), f.mints(); n != 3 || sent != 1 {
		t.Errorf("the call made %d mint attempts and GitHub saw %d, want 3 and 1", n, sent)
	}
}

func TestTheCallersOwnEndIsAnswered(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	f := newAppFake(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		mintedAnswer("ghs_late")(w, r)
	})
	s := newApp(t, f, InstallationByID(42))
	t.Run("a deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		if _, err := s.Token(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Token past its deadline = %v, want context.DeadlineExceeded", err)
		}
	})
	t.Run("a cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(300*time.Millisecond, cancel)
		if _, err := s.Token(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("Token cancelled = %v, want context.Canceled", err)
		}
	})
}

func TestAnAnswerAResendWouldMeetIsHeld(t *testing.T) {
	expires := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	over := strings.Repeat(" ", 32<<20)
	tests := []struct {
		answer http.HandlerFunc
		name   string
		code   string
		status int
	}{
		{
			name: "a 201 repeating its token", code: forgeapi.CodeValidation, status: http.StatusCreated,
			answer: answerJSON(http.StatusCreated, `{"token":"ghs_a","token":"ghs_b","expires_at":"`+expires+`"}`),
		},
		{
			name: "a 201 over the answer bound", code: forgeapi.CodeResponseTooLarge, status: http.StatusCreated,
			answer: answerJSON(http.StatusCreated, `{"token":"ghs_a","expires_at":"`+expires+`"}`+over),
		},
		{name: "a 403 cut off", code: forgeapi.CodeValidation, status: http.StatusForbidden, answer: cutOff(http.StatusForbidden)},
		{
			name: "a 403 repeating its message", code: forgeapi.CodeValidation, status: http.StatusForbidden,
			answer: answerJSON(http.StatusForbidden, `{"message":"a","message":"b"}`),
		},
		{
			name: "a 403 over the answer bound", code: forgeapi.CodeResponseTooLarge, status: http.StatusForbidden,
			answer: answerJSON(http.StatusForbidden, `{"message":"x"}`+over),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newAppFake(t, test.answer)
			s := newApp(t, f, InstallationByID(42))
			_, first := s.Token(t.Context())
			fe := sourceRefusal(t, first, test.code, test.status)
			if fe.Retryable || fe.Kind != forgeapi.KindUpstream || fe.RetryAfter <= 0 || fe.RetryAfter > limitFirst {
				t.Errorf("the first refusal = %v (Retryable %v, Kind %v, RetryAfter %v), want an upstream refusal held up to a minute", first, fe.Retryable, fe.Kind, fe.RetryAfter)
			}
			_, err := s.Token(t.Context())
			if held := SameAnswer(t, first, err); held.RetryAfter <= 0 || held.RetryAfter >= fe.RetryAfter || f.mints() != 1 {
				t.Errorf("a Token inside the hold = %v (RetryAfter %v) with %d mint(s), want the held refusal with less of its wait left and no request", err, held.RetryAfter, f.mints())
			}
			endHold(s)
			f.script(mintedAnswer("ghs_after"))
			if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_after" || f.mints() != 2 {
				t.Errorf("Token after the hold = %q, %v with %d mint(s), want one more mint", tok, err, f.mints())
			}
		})
	}
	t.Run("the hold doubles", func(t *testing.T) {
		f := newAppFake(t, tests[0].answer)
		s := newApp(t, f, InstallationByID(42))
		_, _ = s.Token(t.Context())
		endHold(s)
		_, err := s.Token(t.Context())
		if fe := sourceRefusal(t, err, forgeapi.CodeValidation, http.StatusCreated); fe.RetryAfter <= limitFirst {
			t.Errorf("the second hold = %v, want past a minute", fe.RetryAfter)
		}
	})
}

// cutOff answers status with a body shorter than its Content-Length, then
// closes the connection.
func cutOff(status int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"message":`)
		if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
			_ = conn.Close()
		}
	}
}

func TestAStatusVerdictStandsWhateverTheBody(t *testing.T) {
	over := strings.Repeat(" ", 32<<20)
	t.Run("a 401 over the answer bound", func(t *testing.T) {
		f := newAppFake(t, answerJSON(http.StatusUnauthorized, `{}`+over, "Retry-After", "7"))
		_, err := newApp(t, f, InstallationByID(42)).Token(t.Context())
		sourceRefusal(t, err, forgeapi.CodeReconnectRequired, http.StatusUnauthorized)
	})
	t.Run("a 429 over the answer bound", func(t *testing.T) {
		f := newAppFake(t, answerJSON(http.StatusTooManyRequests, `{}`+over, "Retry-After", "7"))
		s := newApp(t, f, InstallationByID(42))
		_, err := s.Token(t.Context())
		fe, _ := errors.AsType[*forgeapi.Error](err)
		if fe == nil || fe.Kind != forgeapi.KindRateLimited || !fe.Source || fe.Status != http.StatusTooManyRequests || fe.RetryAfter <= 6*time.Second || fe.RetryAfter > 7*time.Second {
			t.Fatalf("Token = %v, want the source's rate limit at Status 429 holding about 7s", err)
		}
		if _, err := s.Token(t.Context()); f.mints() != 1 {
			t.Errorf("a Token inside the throttle = %v with %d mint(s), want no request", err, f.mints())
		}
	})
}

func TestARefusalOnlyAPersonRepairsIsHeld(t *testing.T) {
	for name, status := range map[string]int{
		"401":                     http.StatusUnauthorized,
		"404":                     http.StatusNotFound,
		"422":                     http.StatusUnprocessableEntity,
		"a 403 with no rate sign": http.StatusForbidden,
	} {
		t.Run(name, func(t *testing.T) {
			f := newAppFake(t, answerJSON(status, `{"message":"Resource not accessible by integration"}`))
			s := newApp(t, f, InstallationByID(42))
			_, first := s.Token(t.Context())
			if fe := sourceRefusal(t, first, forgeapi.CodeReconnectRequired, status); fe.Retryable || fe.RetryAfter <= limitFirst || fe.RetryAfter > reprobeFirst {
				t.Errorf("the refusal = %v (Retryable %v, RetryAfter %v), want one held 5 minutes", first, fe.Retryable, fe.RetryAfter)
			}
			if got := s.State(); got != forgeapi.CredReconnectRequired {
				t.Errorf("State = %v, want reconnect_required", got)
			}
			for _, call := range []func() error{
				func() error { _, err := s.Token(t.Context()); return err },
				func() error { _, err := s.Mint(t.Context()); return err },
			} {
				SameAnswer(t, first, call())
			}
			if n := f.mints(); n != 1 {
				t.Errorf("calls inside the hold brought the mints to %d, want 1", n)
			}
			endHold(s)
			f.script(mintedAnswer("ghs_back"))
			if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_back" || f.mints() != 2 || s.State() != forgeapi.CredValid {
				t.Errorf("Token after the hold = %q, %v, %d mint(s), %v, want one mint and valid", tok, err, f.mints(), s.State())
			}
		})
	}
}

func TestAFailureWhileARefusalStandsKeepsItsWait(t *testing.T) {
	f := newAppFake(t, answerJSON(http.StatusNotFound, `{}`))
	s := newApp(t, f, InstallationByID(42))
	_, first := s.Token(t.Context())
	endHold(s)
	f.script(answerJSON(http.StatusBadGateway, `{}`))
	if _, err := s.Token(t.Context()); codeOfErr(err) == forgeapi.CodeReconnectRequired {
		t.Errorf("the failed try = %v, want its own transient refusal", err)
	}
	_, err := s.Token(t.Context())
	if fe := SameAnswer(t, first, err); fe.RetryAfter <= limitFirst || f.mints() != 2 {
		t.Errorf("the next Token = %v with %d mint(s), want the standing refusal held again and no request", err, f.mints())
	}
}

func TestAThrottleWhileARefusalStandsAnswersTheRefusal(t *testing.T) {
	f := newAppFake(t, answerJSON(http.StatusNotFound, `{}`))
	s := newApp(t, f, InstallationByID(42))
	_, first := s.Token(t.Context())
	endHold(s)
	f.script(answerJSON(http.StatusTooManyRequests, `{}`, "Retry-After", "1800"))
	if _, err := s.Token(t.Context()); codeOfErr(err) == forgeapi.CodeReconnectRequired {
		t.Errorf("the throttled try = %v, want the throttle", err)
	}
	_, err := s.Token(t.Context())
	if fe := SameAnswer(t, first, err); fe.RetryAfter <= reprobeFirst || f.mints() != 2 {
		t.Errorf("a Token inside the throttle = %v with %d mint(s), want the standing refusal held for the throttle's wait", err, f.mints())
	}
}

func codeOfErr(err error) string {
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok {
		return fe.Code
	}
	return ""
}

func TestAMintedTokenIsCachedUntilItsLead(t *testing.T) {
	f := newAppFake(t, mintedAnswer("ghs_one"))
	s := newApp(t, f, InstallationOfOrg("example"))
	for range 3 {
		if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_one" {
			t.Fatalf("Token = %q, %v, want the cached token", tok, err)
		}
	}
	if n, looked := f.mints(), f.count("GET /api/v3/orgs/example/installation"); n != 1 || looked != 1 {
		t.Errorf("three Tokens sent %d mint(s) and %d lookup(s), want 1 and 1", n, looked)
	}
	if got := s.State(); got != forgeapi.CredValid {
		t.Errorf("State = %v, want valid", got)
	}
	SetRefreshLead(t, 2*time.Hour)
	s.mu.Lock()
	s.cached.sent = time.Now().Add(-10 * time.Hour)
	s.mu.Unlock()
	if got := s.State(); got != forgeapi.CredRefreshDue {
		t.Errorf("State inside the lead = %v, want refresh_due", got)
	}
	f.script(mintedAnswer("ghs_two"))
	if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_two" || f.mints() != 2 {
		t.Errorf("Token inside the lead = %q, %v with %d mint(s), want a second mint", tok, err, f.mints())
	}
	s.mu.Lock()
	s.cached.sent = time.Now().Add(-10 * time.Hour)
	s.mu.Unlock()
	f.script(answerJSON(http.StatusBadGateway, `{}`))
	if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_two" || f.mints() != 3 {
		t.Errorf("Token after a failed mint = %q, %v with %d mint(s), want the unexpired token after a third mint", tok, err, f.mints())
	}
}

// slowMint is a GitHub that answers each mint after takes, on the clock of a
// bubble, with a token named for its number.
type slowMint struct {
	takes atomic.Int64
	sent  atomic.Int32
}

func (m *slowMint) RoundTrip(r *http.Request) (*http.Response, error) {
	n := m.sent.Add(1)
	select {
	case <-time.After(time.Duration(m.takes.Load())):
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	rec := httptest.NewRecorder()
	mintedAnswer("ghs_"+strconv.Itoa(int(n)))(rec, r)
	return rec.Result(), nil
}

// TestAHangingMintKeepsNoGoodTokenBack asks a source whose token is due and
// good, while GitHub takes each mint and stays silent.
func TestAHangingMintKeepsNoGoodTokenBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var github slowMint
		conn := forgeapi.Connection{WebBaseURL: "https://github.com", Family: forgeapi.FamilyGitHub}
		s, err := NewAppSource(conn, testAppKey(t, "123456"), AppSourceConfig{Installation: InstallationByID(42), Grant: FullGrant()}, appOptions(forgeapi.WithWireTransport(&github))...)
		if err != nil {
			t.Fatalf("Setup: NewAppSource = %v", err)
		}
		if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_1" {
			t.Fatalf("Setup: Token = %q, %v", tok, err)
		}
		time.Sleep(59 * time.Minute)
		github.takes.Store(int64(time.Hour))
		began := time.Now()
		var callers sync.WaitGroup
		for range 4 {
			callers.Go(func() {
				for range 3 {
					if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_1" {
						t.Errorf("Token = %q, %v, want the cached token, good for a minute more", tok, err)
					}
				}
			})
		}
		callers.Wait()
		if took := time.Since(began); took != goodWait || github.sent.Load() != 2 {
			t.Errorf("four callers of three calls took %v and %d mint(s), want %v once and one more mint", took, github.sent.Load(), goodWait)
		}
		time.Sleep(time.Minute)
		ctx, cancel := context.WithTimeout(t.Context(), 2*goodWait)
		defer cancel()
		if tok, err := s.Token(ctx); tok != "" || err == nil || github.sent.Load() != 3 {
			t.Errorf("Token once it expired = %q, %v after %d mint(s), want none and a third mint", tok, err, github.sent.Load())
		}
		github.takes.Store(0)
		if tok, err := s.Token(t.Context()); err != nil || tok != "ghs_4" {
			t.Errorf("Token once GitHub answers = %q, %v, want the new one", tok, err)
		}
	})
}

func TestMintNeverReplacesTheCache(t *testing.T) {
	f := newAppFake(t, mintedAnswer("ghs_cached"))
	s := newApp(t, f, InstallationByID(42))
	if _, err := s.Token(t.Context()); err != nil {
		t.Fatalf("Setup: Token = %v", err)
	}
	f.script(mintedAnswer("ghs_handed"))
	it, err := s.Mint(t.Context())
	if err != nil || it.Token.Reveal() != "ghs_handed" || !it.Expiry.After(time.Now()) {
		t.Fatalf("Mint = %v, %v, want a fresh token with its expiry", it.Token.Reveal(), err)
	}
	if tok, _ := s.Token(t.Context()); tok != "ghs_cached" || f.mints() != 2 {
		t.Errorf("Token after Mint = %q with %d mint(s), want the cached token and no third mint", tok, f.mints())
	}
}

func TestResolve(t *testing.T) {
	t.Run("by ID sends nothing", func(t *testing.T) {
		f := newAppFake(t, mintedAnswer("ghs_x"))
		if id, err := newApp(t, f, InstallationByID(42)).Resolve(t.Context()); id != 42 || err != nil || len(f.seen) != 0 {
			t.Errorf("Resolve = %d, %v after %v, want 42 and no request", id, err, f.seen)
		}
	})
	for name, in := range map[string]Installation{"an org": InstallationOfOrg("example"), "the only one": OnlyInstallation()} {
		t.Run(name, func(t *testing.T) {
			f := newAppFake(t, mintedAnswer("ghs_x"))
			s := newApp(t, f, in)
			for range 2 {
				if id, err := s.Resolve(t.Context()); id != 42 || err != nil {
					t.Fatalf("Resolve = %d, %v, want 42", id, err)
				}
			}
			if _, err := s.Token(t.Context()); err != nil || len(f.seen) != 2 {
				t.Errorf("Token = %v after %v, want one lookup and one mint", err, f.seen)
			}
		})
	}
	t.Run("an org with no installation", func(t *testing.T) {
		f := newAppFake(t, mintedAnswer("ghs_x"))
		s := newApp(t, f, InstallationOfOrg("absent"))
		_, first := s.Resolve(t.Context())
		sourceRefusal(t, first, forgeapi.CodeReconnectRequired, http.StatusNotFound)
		_, err := s.Token(t.Context())
		if SameAnswer(t, first, err); len(f.seen) != 1 {
			t.Errorf("a Token inside the lookup's hold sent %v, want nothing more", f.seen)
		}
	})
}

func TestOnlyInstallationNeedsExactlyOne(t *testing.T) {
	for name, list := range map[string]string{"none": `[]`, "two": `[{"id":1},{"id":2}]`} {
		t.Run(name, func(t *testing.T) {
			base := FakeMount()
			srv := httptest.NewTLSServer(http.StripPrefix(base, answerJSON(http.StatusOK, list)))
			t.Cleanup(srv.Close)
			f := &appFake{srv: srv, base: base}
			_, err := newApp(t, f, OnlyInstallation()).Resolve(t.Context())
			if fe := sourceRefusal(t, err, forgeapi.CodeReconnectRequired, http.StatusOK); fe.Kind != forgeapi.KindNotFound {
				t.Errorf("Resolve = %v, want KindNotFound", err)
			}
		})
	}
}

func TestDiscardResendsAfterReplicationDelay(t *testing.T) {
	f := newAppFake(t, mintedAnswer("ghs_one"))
	s := newApp(t, f, InstallationByID(42))
	tok, err := s.Token(t.Context())
	if err != nil {
		t.Fatalf("Setup: Token = %v", err)
	}
	if !s.Discard(tok) {
		t.Error("Discard of a token minted just now = false, want a resend inside GitHub's replication delay")
	}
	if s.Discard("ghs_other") {
		t.Error("Discard of a token the source never answered = true, want false")
	}
	if again, _ := s.Token(t.Context()); again != tok || f.mints() != 1 {
		t.Errorf("Token after a replication-delay Discard = %q with %d mint(s), want the same token", again, f.mints())
	}
	s.mu.Lock()
	s.cached.answered = time.Now().Add(-10 * time.Second)
	s.mu.Unlock()
	if s.Discard(tok) {
		t.Error("Discard of a 10-second-old token = true, want false")
	}
	_, err = s.Token(t.Context())
	if fe, _ := errors.AsType[*forgeapi.Error](err); fe == nil || fe.Kind != forgeapi.KindUnauthorized || fe.RetryAfter <= 0 || f.mints() != 1 {
		t.Errorf("Token after an early rejection = %v with %d mint(s), want KindUnauthorized held and no mint", err, f.mints())
	}
	endHold(s)
	if again, err := s.Token(t.Context()); err != nil || f.mints() != 2 {
		t.Errorf("Token after the early rejection's hold = %q, %v with %d mint(s), want one mint", again, err, f.mints())
	}
}

func TestEveryAppSourceFailureIsTheSources(t *testing.T) {
	refuse := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(context.Context, forgeapi.Attempt) error { return errHookRefused }})
	// held is a source whose next call the hold answers with nothing sent:
	// the first call's answer again, its status and figures included.
	tests := []struct {
		answer http.HandlerFunc
		name   string
		code   string
		opts   []forgeapi.Option
		status int
		held   bool
	}{
		{name: "a refusal only a person repairs", answer: answerJSON(http.StatusUnauthorized, `{}`, "X-RateLimit-Resource", "core", "X-RateLimit-Remaining", "4321", "X-RateLimit-Reset", "4102444800"), code: forgeapi.CodeReconnectRequired, status: http.StatusUnauthorized, held: true},
		{name: "a held throttle", answer: answerJSON(http.StatusTooManyRequests, `{}`, "Retry-After", "60"), status: http.StatusTooManyRequests, held: true},
		{name: "a held answer", answer: answerJSON(http.StatusCreated, `{"token":"a","token":"b"}`), code: forgeapi.CodeValidation, status: http.StatusCreated, held: true},
		{name: "a possibly processed mint", answer: answerJSON(http.StatusBadGateway, `{}`), status: http.StatusBadGateway},
		{name: "an unreadable 201", answer: answerJSON(http.StatusCreated, `{}`), code: forgeapi.CodeValidation, status: http.StatusCreated},
		{name: "a refused attempt", answer: mintedAnswer("ghs_x"), code: forgeapi.CodeAttemptRefused, opts: []forgeapi.Option{refuse}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newAppFake(t, test.answer)
			s := newApp(t, f, InstallationByID(42), test.opts...)
			_, first := s.Token(t.Context())
			fe, ok := errors.AsType[*forgeapi.Error](first)
			if !ok || !fe.Source || fe.Status != test.status || (test.code != "" && fe.Code != test.code) {
				t.Fatalf("Token = %v, want the source's own refusal %q with Status %d", first, test.code, test.status)
			}
			if test.status == 0 && (fe.Pool != "" || fe.Remaining != 0 || !fe.Reset.IsZero()) {
				t.Errorf("Token = %v (Pool %q, Remaining %d, Reset %v), want no figures: nothing was sent", first, fe.Pool, fe.Remaining, fe.Reset)
			}
			if test.held {
				_, again := s.Token(t.Context())
				SameAnswer(t, first, again)
			}
		})
	}
}

var errHookRefused = errors.New("the hook refused the mint")

func TestNoGetAppIsEverSent(t *testing.T) {
	for name, in := range map[string]Installation{"by ID": InstallationByID(42), "an org": InstallationOfOrg("example"), "the only one": OnlyInstallation()} {
		t.Run(name, func(t *testing.T) {
			f := newAppFake(t, mintedAnswer("ghs_x"))
			s := newApp(t, f, in)
			_, _ = s.Resolve(t.Context())
			_, _ = s.Token(t.Context())
			_, _ = s.Mint(t.Context())
			if n := f.count("GET /api/v3/app"); n != 0 {
				t.Errorf("the source sent GET /app %d time(s), want none", n)
			}
		})
	}
}

func TestAMintCarriesTheAppJWT(t *testing.T) {
	f := newAppFake(t, mintedAnswer("ghs_x"))
	if _, err := newApp(t, f, InstallationOfOrg("example")).Token(t.Context()); err != nil {
		t.Fatalf("Setup: Token = %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, auth := range f.auth {
		if !strings.HasPrefix(auth, "Bearer ") || strings.Count(auth, ".") != 2 {
			t.Errorf("request %s carried %q, want the App JWT", f.seen[i], auth)
		}
	}
}

func TestAMintsObserversRunAfterItsLock(t *testing.T) {
	var s *AppSource
	ran := 0
	counters := forgeapi.Counters{RefreshOutcome: func(family forgeapi.Family, state forgeapi.CredState) {
		ran++
		if family != forgeapi.FamilyGitHub || state != forgeapi.CredValid {
			t.Errorf("RefreshOutcome(%v, %v), want github and valid", family, state)
		}
		_ = s.State()
		if ran == 1 {
			_, _ = s.Mint(context.Background())
		}
	}}
	f := newAppFake(t, mintedAnswer("ghs_x"))
	s = newApp(t, f, InstallationByID(42), forgeapi.WithCounters(counters))
	var tok string
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		tok, err = s.Token(t.Context())
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Token did not return: an observer ran under the source's minter")
	}
	if err != nil || tok != "ghs_x" || ran != 2 {
		t.Errorf("Token = %q, %v with RefreshOutcome run %d times, want the token and two outcomes (the nested Mint's included)", tok, err, ran)
	}
}

// A member beside "token" in another case is another member: the token handed
// out is the one GitHub's name carries.
func TestAMintReadsTheTokenByItsExactName(t *testing.T) {
	expires := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	f := newAppFake(t, answerJSON(http.StatusCreated, `{"TOKEN":"ghs_other","token":"ghs_real","Token":"ghs_late","expires_at":"`+expires+`"}`))
	s := newApp(t, f, InstallationByID(42))
	for range 2 {
		got, err := s.Token(t.Context())
		if err != nil || got != "ghs_real" {
			t.Fatalf("Token = %v, want the one named token", err)
		}
	}
}
