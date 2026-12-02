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

// A 2xx body the decode refuses is refused again on every resend, and on the
// token endpoint a resend is a second credential minted: the source answers
// the refusal at once, a validation failure no retry repeats, and the next
// call waits out the refusal instead of asking again.
func TestAppSource_a_refused_answer_body_is_requested_once(t *testing.T) {
	const twoTokens = `{"token":"ghs_one","Token":"ghs_two","expires_at":"2099-01-01T00:00:00Z"}`
	// 500,001 array elements, one past transport's element bound, well inside
	// its byte cap.
	overBound := `{"token":"ghs_one","expires_at":"2099-01-01T00:00:00Z","pad":[0` + strings.Repeat(",0", 500_000) + `]}`
	for _, tc := range []struct {
		name       string
		in         creds.Installation
		reply      appReply
		lookups    int
		wantMints  int
		wantStatus int
	}{
		{
			"a token answer repeating its token", creds.InstallationByID(42),
			appReply{status: http.StatusCreated, body: twoTokens},
			0, 1, http.StatusCreated,
		},
		{
			"a token answer with data after its value", creds.InstallationByID(42),
			appReply{status: http.StatusCreated, body: `{"token":"ghs_one","expires_at":"2099-01-01T00:00:00Z"} x`},
			0, 1, http.StatusCreated,
		},
		{
			"a token answer over the element bound", creds.InstallationByID(42),
			appReply{status: http.StatusCreated, body: overBound},
			0, 1, http.StatusCreated,
		},
		{
			"an installation lookup repeating its id", creds.InstallationOfOrg("example"),
			appReply{status: http.StatusOK, body: `{"id":42,"ID":43}`},
			1, 0, http.StatusOK,
		},
		{
			"an installation list whose one entry repeats its id", creds.OnlyInstallation(),
			appReply{status: http.StatusOK, body: `[{"id":42,"Id":43}]`},
			1, 0, http.StatusOK,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := newFakeGitHub(t, answering(tc.reply))
				s := appSource(t, g, tc.in, forgeapi.WithRetries(3))
				_, err := s.Token(t.Context())
				fe := forgeError(t, err)
				if fe.Code != forgeapi.CodeValidation || fe.Kind != forgeapi.KindUpstream || fe.Retryable {
					t.Errorf("Token() = code %q, kind %v, retryable %t, want validation, upstream, not retryable", fe.Code, fe.Kind, fe.Retryable)
				}
				if strings.Contains(err.Error(), "ghs_") {
					t.Errorf("Token() = %v, which quotes the answer's body", err)
				}
				if n := g.mints(); n != tc.wantMints {
					t.Errorf("GitHub received %d token requests, want %d", n, tc.wantMints)
				}
				if n := len(g.calls()) - g.mints(); n != tc.lookups {
					t.Errorf("GitHub received %d installation lookups, want %d", n, tc.lookups)
				}
				if got := s.State(); got == forgeapi.CredReconnectRequired {
					t.Errorf("State() = %v, want no reconnect: nothing a human can repair was said", got)
				}
				sent := len(g.calls())
				_, err = s.Token(t.Context())
				held := forgeError(t, err)
				if held.Code != forgeapi.CodeValidation || held.Status != tc.wantStatus || held.RetryAfter <= 0 {
					t.Errorf("a second Token() = code %q, status %d, retry after %v, want validation, %d, a positive wait",
						held.Code, held.Status, held.RetryAfter, tc.wantStatus)
				}
				if n := len(g.calls()); n != sent {
					t.Errorf("a second Token() sent %d more requests, want none before the refusal's wait passes", n-sent)
				}
			})
		})
	}
}

// A 403 whose body the decode refuses may be a secondary rate limit as easily
// as a missing permission, so with no status or header evidence to settle it
// the source does not ask a human to reconnect a working App.
func TestAppSource_an_unreadable_403_is_not_a_reconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const body = `{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again.",` +
			`"errors":[{"field":"a","FIELD":"b"}]}`
		g := newFakeGitHub(t, answering(appReply{status: http.StatusForbidden, body: body}))
		s := appSource(t, g, creds.InstallationByID(42))
		_, err := s.Token(t.Context())
		fe := forgeError(t, err)
		if fe.Code == forgeapi.CodeReconnectRequired || fe.Code != forgeapi.CodeValidation || fe.Kind != forgeapi.KindUpstream {
			t.Errorf("Token() = code %q, kind %v, want validation, upstream", fe.Code, fe.Kind)
		}
		if got := s.State(); got == forgeapi.CredReconnectRequired {
			t.Errorf("State() = %v, want no reconnect", got)
		}
		time.Sleep(time.Hour)
		if _, err := s.Token(t.Context()); codeOf(err) == forgeapi.CodeReconnectRequired {
			t.Errorf("Token() an hour later = %v, want no reconnect standing", err)
		}
	})
}
