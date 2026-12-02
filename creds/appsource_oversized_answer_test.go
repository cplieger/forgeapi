package creds_test

import (
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// An answer whose body passes the transport's byte bound is cut off before any
// decode, and a resend is answered with the same body again: on the token
// endpoint that resend is a second credential minted for nothing, so the source
// holds after the first one rather than asking again.
func TestAppSource_an_oversized_token_answer_is_requested_once(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const mint = `{"token":"ghs_one","expires_at":"2099-01-01T00:00:00Z"}`
		// One byte past the transport's 8 MiB answer bound, padded with JSON
		// whitespace so the body would decode were it read whole.
		body := mint + strings.Repeat(" ", 8<<20+1-len(mint))
		g := newFakeGitHub(t, answering(appReply{status: http.StatusCreated, body: body}))
		s := appSource(t, g, creds.InstallationByID(42), forgeapi.WithRetries(3))
		_, err := s.Token(t.Context())
		fe := forgeError(t, err)
		if fe.Code != forgeapi.CodeResponseTooLarge || fe.Status != http.StatusCreated || fe.Retryable {
			t.Errorf("Token() = code %q, status %d, retryable %t, want %q, 201, not retryable",
				fe.Code, fe.Status, fe.Retryable, forgeapi.CodeResponseTooLarge)
		}
		if got := s.State(); got == forgeapi.CredReconnectRequired {
			t.Errorf("State() = %v, want no reconnect: nothing a human can repair was said", got)
		}
		if _, err := s.Token(t.Context()); err == nil {
			t.Error("a second Token() = nil error, want the refusal's wait")
		}
		if n := g.mints(); n != 1 {
			t.Errorf("GitHub received %d token requests, want 1: every resend mints another credential", n)
		}
	})
}

// The wait a held call answers carries the same cause as the call that installed
// it: a consumer branching on the code gets the refusal's own code, not a bare
// upstream failure, and the wait left to run.
func TestAppSource_a_held_call_answers_the_refusals_own_code(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const mint = `{"token":"ghs_one","expires_at":"2099-01-01T00:00:00Z"}`
		body := mint + strings.Repeat(" ", 8<<20+1-len(mint))
		g := newFakeGitHub(t, answering(appReply{status: http.StatusCreated, body: body}))
		s := appSource(t, g, creds.InstallationByID(42), forgeapi.WithRetries(3))
		if _, err := s.Token(t.Context()); err == nil {
			t.Fatal("Token() = nil error, want the size refusal")
		}
		_, err := s.Token(t.Context())
		held := forgeError(t, err)
		if held.Code != forgeapi.CodeResponseTooLarge || held.Status != http.StatusCreated || held.RetryAfter <= 0 {
			t.Errorf("a second Token() = code %q, status %d, retry after %v, want %q, 201, a positive wait",
				held.Code, held.Status, held.RetryAfter, forgeapi.CodeResponseTooLarge)
		}
	})
}

// An answer over the byte bound still carries the status and headers GitHub sent
// it with, which are evidence no body can hold: a 429's own Retry-After settles
// the wait, so the source holds for the window GitHub stated instead of resending
// within seconds.
func TestAppSource_an_oversized_429_takes_the_stated_wait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const mint = `{"token":"ghs_one","expires_at":"2099-01-01T00:00:00Z"}`
		body := mint + strings.Repeat(" ", 8<<20+1-len(mint))
		g := newFakeGitHub(t, answering(appReply{
			status: http.StatusTooManyRequests, body: body,
			header: http.Header{"Retry-After": {"600"}},
		}))
		s := appSource(t, g, creds.InstallationByID(42), forgeapi.WithRetries(3))
		_, err := s.Token(t.Context())
		fe := forgeError(t, err)
		if fe.Code != forgeapi.CodeResponseTooLarge || fe.Status != http.StatusTooManyRequests {
			t.Errorf("Token() = code %q, status %d, want %q, 429", fe.Code, fe.Status, forgeapi.CodeResponseTooLarge)
		}
		if n := g.mints(); n != 1 {
			t.Errorf("GitHub received %d token requests, want 1: the stated wait stops the resends", n)
		}
		_, err = s.Token(t.Context())
		held := forgeError(t, err)
		if held.Kind != forgeapi.KindRateLimited || held.RetryAfter <= 9*time.Minute {
			t.Errorf("a second Token() = kind %v, retry after %v, want rate-limited and the stated 10 minutes",
				held.Kind, held.RetryAfter)
		}
		if n := g.mints(); n != 1 {
			t.Errorf("a second Token() left %d token requests sent, want 1: nothing is sent before the wait passes", n)
		}
	})
}

// The budget figures of an answer over the byte bound reach the refusal beside its
// size code, because the headers arrived even though the body was cut off.
func TestAppSource_an_oversized_answer_carries_its_budget_figures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const mint = `{"token":"ghs_one","expires_at":"2099-01-01T00:00:00Z"}`
		body := mint + strings.Repeat(" ", 8<<20+1-len(mint))
		header := http.Header{}
		header.Set("X-RateLimit-Remaining", "4000")
		header.Set("X-RateLimit-Resource", "core")
		g := newFakeGitHub(t, answering(appReply{status: http.StatusCreated, body: body, header: header}))
		s := appSource(t, g, creds.InstallationByID(42), forgeapi.WithRetries(3))
		_, err := s.Token(t.Context())
		fe := forgeError(t, err)
		if fe.Code != forgeapi.CodeResponseTooLarge || fe.Remaining != 4000 || fe.Pool != "core" {
			t.Errorf("Token() = code %q, remaining %d, pool %q, want %q, 4000, core",
				fe.Code, fe.Remaining, fe.Pool, forgeapi.CodeResponseTooLarge)
		}
	})
}

// A status that states its own refusal settles the standing whatever became of
// the body: a 401 says GitHub rejected the App's key, so the source asks for a
// human instead of holding and retrying a credential nothing will accept.
func TestAppSource_an_oversized_401_still_needs_a_human(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const said = `{"message":"A JSON web token could not be decoded"}`
		body := said + strings.Repeat(" ", 8<<20+1-len(said))
		g := newFakeGitHub(t, answering(appReply{status: http.StatusUnauthorized, body: body}))
		s := appSource(t, g, creds.InstallationByID(42), forgeapi.WithRetries(3))
		_, err := s.Token(t.Context())
		fe := forgeError(t, err)
		if fe.Code != forgeapi.CodeReconnectRequired || fe.Kind != forgeapi.KindUnauthorized || fe.Status != http.StatusUnauthorized || fe.Retryable {
			t.Errorf("Token() = code %q, kind %v, status %d, retryable %t, want %q, unauthorized, 401, not retryable",
				fe.Code, fe.Kind, fe.Status, fe.Retryable, forgeapi.CodeReconnectRequired)
		}
		if !strings.Contains(fe.Message, "rejected the App JWT") {
			t.Errorf("Token() message = %q, want it to name the rejected key", fe.Message)
		}
		if got := s.State(); got != forgeapi.CredReconnectRequired {
			t.Errorf("State() = %v, want %v", got, forgeapi.CredReconnectRequired)
		}
		time.Sleep(time.Minute)
		if _, err := s.Mint(t.Context()); codeOf(err) != forgeapi.CodeReconnectRequired || g.mints() != 1 {
			t.Errorf("Mint() a minute later = %v after %d token requests, want the terminal refusal and no new request", err, g.mints())
		}
	})
}

// A 404 says the installation is gone whatever became of the body, so the
// oversized one reaches the same terminal standing and forgets the remembered
// installation ID, which the re-probe looks up again for a reinstall.
func TestAppSource_an_oversized_404_forgets_the_installation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const said = `{"message":"Not Found"}`
		body := said + strings.Repeat(" ", 8<<20+1-len(said))
		g := newFakeGitHub(t, func(_ int, c appCall) appReply {
			if strings.HasSuffix(c.path, "/access_tokens") {
				return appReply{status: http.StatusNotFound, body: body}
			}
			return appReply{status: http.StatusOK, body: `{"id":42}`}
		})
		s := appSource(t, g, creds.InstallationOfOrg("example"), forgeapi.WithRetries(3))
		_, err := s.Token(t.Context())
		fe := forgeError(t, err)
		if fe.Code != forgeapi.CodeReconnectRequired || fe.Kind != forgeapi.KindNotFound || fe.Status != http.StatusNotFound {
			t.Errorf("Token() = code %q, kind %v, status %d, want %q, not-found, 404",
				fe.Code, fe.Kind, fe.Status, forgeapi.CodeReconnectRequired)
		}
		if got := s.State(); got != forgeapi.CredReconnectRequired {
			t.Errorf("State() = %v, want %v", got, forgeapi.CredReconnectRequired)
		}
		if lookups := len(g.calls()) - g.mints(); lookups != 1 || g.mints() != 1 {
			t.Fatalf("GitHub received %d installation lookups and %d token requests, want 1 and 1", lookups, g.mints())
		}
		time.Sleep(5 * time.Minute)
		if _, err := s.Token(t.Context()); codeOf(err) != forgeapi.CodeReconnectRequired {
			t.Errorf("Token() after the re-probe wait = %v, want the terminal refusal again", err)
		}
		if lookups := len(g.calls()) - g.mints(); lookups != 2 {
			t.Errorf("the re-probe sent %d installation lookups in all, want 2: the 404 forgot the ID", lookups)
		}
	})
}
