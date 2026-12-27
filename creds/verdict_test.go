package creds

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/masked"
)

// sourceError is err's *forgeapi.Error, failing the test where it has none
// or where the refresh did not answer it as its own: Source true and status,
// the status the issuer answered the refresh, zero where none was read.
func sourceError(t *testing.T, err error, status int) *forgeapi.Error {
	t.Helper()
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Fatalf("the refresh answered %v, want a *forgeapi.Error", err)
	}
	if !fe.Source || fe.Status != status {
		t.Errorf("the refresh's error has Source %v and Status %d, want true and %d", fe.Source, fe.Status, status)
	}
	return fe
}

// assertKeptClaim fails where owed is not claim with mark u: a release or a
// mark changes nothing else.
func assertKeptClaim(t *testing.T, claim, owed *Record, u Usability) {
	t.Helper()
	want := *claim
	want.Usability = u
	if !owed.Equal(&want) {
		t.Errorf("owed %+v, want the claim marked %s", owed, u)
	}
}

func TestTheRefreshVerdict(t *testing.T) {
	gh, gl := forgeapi.FamilyGitHub, forgeapi.FamilyGitLab
	cases := []struct {
		answer   http.HandlerFunc
		name     string
		code     string
		member   string
		family   forgeapi.Family
		verdict  verdict
		mark     Usability
		waits    bool
		throttle bool
		status   int
	}{
		{name: "a 503 invalid_grant", family: gl, answer: answerJSON(503, `{"error":"invalid_grant"}`), status: 503, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "a 502 temporarily_unavailable", family: gl, answer: answerJSON(502, `{"error":"temporarily_unavailable"}`), status: 502, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "a 400 server_error", family: gl, answer: answerJSON(400, `{"error":"server_error"}`), status: 400, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "a GitLab 200 invalid_request", family: gl, answer: answerJSON(200, `{"error":"invalid_request"}`), status: 200, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "a 401 invalid_scope", family: gl, answer: answerJSON(401, `{"error":"invalid_scope"}`), status: 401, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "a 401 invalid_grant", family: gl, answer: answerJSON(401, `{"error":"invalid_grant"}`), status: 401, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "a 401 with no member", family: gl, answer: answerJSON(401, `{}`), status: 401, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "a 400 with an undocumented member", family: gl, answer: answerJSON(400, `{"error":"something_else"}`), status: 400, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "a 400 with no decodable member", family: gl, answer: answerJSON(400, `not json`), status: 400, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "a 404", family: gl, answer: answerJSON(404, `{"error":"invalid_request"}`), status: 404, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "a 302", family: gl, answer: func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusFound) }, status: 302, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "a GitHub 200 incorrect_client_credentials", family: gh, answer: answerJSON(200, `{"error":"incorrect_client_credentials"}`), status: 200, verdict: verdictDeclined, mark: UsabilityUnmarked, code: forgeapi.CodeValidation, member: "incorrect_client_credentials"},
		{name: "a GitHub 200 unsupported_grant_type", family: gh, answer: answerJSON(200, `{"error":"unsupported_grant_type"}`), status: 200, verdict: verdictDeclined, mark: UsabilityUnmarked, code: forgeapi.CodeValidation, member: "unsupported_grant_type"},
		{name: "a GitHub 400 invalid_client", family: gh, answer: answerJSON(400, `{"error":"invalid_client"}`), status: 400, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "a 200 repeating a member", family: gh, answer: answerJSON(200, `{"access_token":"a","access_token":"b","refresh_token":"r","expires_in":1,"token_type":"bearer"}`), status: 200, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "a 200 with no body", family: gh, answer: answerJSON(200, ``), status: 200, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "a 200 with an empty token", family: gh, answer: answerJSON(200, `{"access_token":"","token_type":"bearer"}`), status: 200, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "a 200 with a static token", family: gh, answer: answerJSON(200, `{"access_token":"a","token_type":"bearer"}`), status: 200, verdict: verdictSpent, mark: UsabilitySpent},
		{name: "a 200 with a zero expiry", family: gh, answer: answerJSON(200, `{"access_token":"a","refresh_token":"r","expires_in":0,"token_type":"bearer"}`), status: 200, verdict: verdictSpent, mark: UsabilitySpent},
		{name: "a 200 with a token the file cannot hold", family: gh, answer: answerJSON(200, `{"access_token":"a\nb","refresh_token":"r","expires_in":1,"token_type":"bearer"}`), status: 200, verdict: verdictSpent, mark: UsabilitySpent},
		{name: "both members at 200", family: gh, answer: answerJSON(200, `{"error":"bad_refresh_token","access_token":"a"}`), status: 200, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "both members at 400", family: gl, answer: answerJSON(400, `{"error":"invalid_grant","access_token":"a"}`), status: 400, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "both members at 401", family: gl, answer: answerJSON(401, `{"error":"invalid_client","access_token":"a"}`), status: 401, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "both members at 429", family: gl, answer: answerJSON(429, `{"error":"invalid_request","access_token":"a"}`, "Retry-After", "30"), status: 429, verdict: verdictUnanswered, mark: UsabilityUnmarked, waits: true, throttle: true},
		{name: "both members at 503", family: gl, answer: answerJSON(503, `{"error":"invalid_grant","access_token":"a"}`), status: 503, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "a 429 with Retry-After", family: gl, answer: answerJSON(429, `{}`, "Retry-After", "30"), status: 429, verdict: verdictUnanswered, mark: UsabilityUnmarked, waits: true, throttle: true},
		{name: "a 429 invalid_request", family: gl, answer: answerJSON(429, `{"error":"invalid_request"}`, "Retry-After", "30"), status: 429, verdict: verdictUnanswered, mark: UsabilityUnmarked, waits: true, throttle: true},
		{name: "a GitHub 403 at no remaining", family: gh, status: 403, answer: answerJSON(403, `{"message":"API rate limit exceeded"}`,
			"X-RateLimit-Remaining", "0", "X-RateLimit-Limit", "5000", "X-RateLimit-Reset", "4102444800"), verdict: verdictUnanswered, mark: UsabilityUnmarked, waits: true, throttle: true},
		{name: "a reset after the request was written", family: gl, answer: resetAfterRead, status: 0, verdict: verdictUnanswered, mark: UsabilityUnmarked},
		{name: "a 400 invalid_grant", family: gl, answer: answerJSON(400, `{"error":"invalid_grant"}`), status: 400, verdict: verdictRefused, mark: UsabilityReconnectRequired},
		{name: "a GitHub 400 invalid_grant", family: gh, answer: answerJSON(400, `{"error":"invalid_grant"}`), status: 400, verdict: verdictRefused, mark: UsabilityReconnectRequired},
		{name: "a GitHub 200 bad_refresh_token", family: gh, answer: answerJSON(200, `{"error":"bad_refresh_token"}`), status: 200, verdict: verdictRefused, mark: UsabilityReconnectRequired},
		{name: "a 400 invalid_client", family: gl, answer: answerJSON(400, `{"error":"invalid_client"}`), status: 400, verdict: verdictDeclined, mark: UsabilityUnmarked, code: forgeapi.CodeValidation, member: "invalid_client"},
		{name: "a 400 invalid_client with Retry-After", family: gl, answer: answerJSON(400, `{"error":"invalid_client"}`, "Retry-After", "30"), status: 400, verdict: verdictDeclined, mark: UsabilityUnmarked, code: forgeapi.CodeValidation, member: "invalid_client"},
		{name: "a 401 invalid_client", family: gl, answer: answerJSON(401, `{"error":"invalid_client"}`), status: 401, verdict: verdictDeclined, mark: UsabilityUnmarked, code: forgeapi.CodeValidation, member: "invalid_client"},
		{name: "a 400 invalid_request", family: gl, answer: answerJSON(400, `{"error":"invalid_request"}`), status: 400, verdict: verdictDeclined, mark: UsabilityUnmarked, code: forgeapi.CodeValidation, member: "invalid_request"},
		{name: "a 400 unauthorized_client", family: gl, answer: answerJSON(400, `{"error":"unauthorized_client"}`), status: 400, verdict: verdictDeclined, mark: UsabilityUnmarked, code: forgeapi.CodeValidation, member: "unauthorized_client"},
		{name: "a 400 unsupported_grant_type", family: gl, answer: answerJSON(400, `{"error":"unsupported_grant_type"}`), status: 400, verdict: verdictDeclined, mark: UsabilityUnmarked, code: forgeapi.CodeValidation, member: "unsupported_grant_type"},
		{name: "a 400 invalid_scope", family: gl, answer: answerJSON(400, `{"error":"invalid_scope"}`), status: 400, verdict: verdictDeclined, mark: UsabilityUnmarked, code: forgeapi.CodeValidation, member: "invalid_scope"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeIssuer(t, tc.answer)
			i := openIssuerAt(t, f.srv, tc.family)
			claim := refreshClaim(t, tc.family, f.srv.URL)
			got := i.refresh(t.Context(), &claim)
			if got.verdict != tc.verdict {
				t.Errorf("verdict %d, want %d", got.verdict, tc.verdict)
			}
			assertKeptClaim(t, &claim, &got.owed, tc.mark)
			if n := len(f.requests()); n != 1 {
				t.Errorf("the issuer saw %d request(s), want 1", n)
			}
			code := tc.code
			if code == "" && tc.verdict != verdictUnanswered {
				code = forgeapi.CodeReconnectRequired
			}
			fe := sourceError(t, got.err(), tc.status)
			if fe.Code != code {
				t.Errorf("code %q (%v), want %q", fe.Code, got.err(), code)
			}
			if fe.Retryable != (tc.verdict == verdictUnanswered) {
				t.Errorf("Retryable %v, want it for an unanswered refresh alone", fe.Retryable)
			}
			if (fe.RetryAfter > 0) != tc.waits {
				t.Errorf("RetryAfter %v, want a wait: %v", fe.RetryAfter, tc.waits)
			}
			if strings.Contains(fe.Message, "throttled") != tc.throttle {
				t.Errorf("message %q, want the throttled refresh's: %v", fe.Message, tc.throttle)
			}
			if strings.Contains(fe.Error(), "refresh-1") {
				t.Errorf("the error %q carries the refresh token", fe.Error())
			}
			if tc.verdict == verdictDeclined && fe.Message != "the issuer answered "+tc.member {
				t.Errorf("message %q, want the documented member %s", fe.Message, tc.member)
			}
		})
	}
}

func TestAThrottleHoldsTheNextRefresh(t *testing.T) {
	f := newFakeIssuer(t, answerJSON(http.StatusTooManyRequests, `{}`, "Retry-After", "60"))
	i := openIssuerAt(t, f.srv, forgeapi.FamilyGitLab)
	claim := refreshClaim(t, forgeapi.FamilyGitLab, f.srv.URL)
	if got := i.refresh(t.Context(), &claim); got.verdict != verdictUnanswered {
		t.Fatalf("Setup: the throttled refresh's verdict %d, want unanswered", got.verdict)
	}
	f.script(answerJSON(http.StatusOK, rotation("bearer")))
	got := i.refresh(t.Context(), &claim)
	if got.verdict != verdictUnsent {
		t.Errorf("verdict %d, want unsent", got.verdict)
	}
	assertKeptClaim(t, &claim, &got.owed, UsabilityUnmarked)
	if n := len(f.requests()); n != 1 {
		t.Errorf("the issuer saw %d request(s), want only the throttled one", n)
	}
	if fe := sourceError(t, got.err(), 0); fe.Code != forgeapi.CodeReserveHeld || fe.RetryAfter <= 0 || fe.RetryAfter > time.Minute {
		t.Errorf("the held refresh answered %q with RetryAfter %v, want %q within the stated minute", fe.Code, fe.RetryAfter, forgeapi.CodeReserveHeld)
	}
}

func TestADeclinedRefreshWithRetryAfterHoldsNothing(t *testing.T) {
	f := newFakeIssuer(t, answerJSON(http.StatusBadRequest, `{"error":"invalid_client"}`, "Retry-After", "60"))
	i := openIssuerAt(t, f.srv, forgeapi.FamilyGitLab)
	claim := refreshClaim(t, forgeapi.FamilyGitLab, f.srv.URL)
	if got := i.refresh(t.Context(), &claim); got.verdict != verdictDeclined {
		t.Fatalf("Setup: verdict %d, want declined", got.verdict)
	}
	f.script(answerJSON(http.StatusOK, rotation("Bearer")))
	if got := i.refresh(t.Context(), &claim); got.verdict != verdictRotated {
		t.Errorf("the next refresh's verdict %d (%v), want rotated", got.verdict, got.err())
	}
	if n := len(f.requests()); n != 2 {
		t.Errorf("the issuer saw %d request(s), want 2", n)
	}
}

func TestAnUnsentRefreshReleasesTheClaim(t *testing.T) {
	t.Run("a refused connection", func(t *testing.T) {
		f := newFakeIssuer(t, answerJSON(http.StatusOK, rotation("bearer")))
		i := openIssuerAt(t, f.srv, forgeapi.FamilyGitLab)
		claim := refreshClaim(t, forgeapi.FamilyGitLab, f.srv.URL)
		f.srv.Close()
		got := i.refresh(t.Context(), &claim)
		if got.verdict != verdictUnsent {
			t.Errorf("verdict %d, want unsent", got.verdict)
		}
		assertKeptClaim(t, &claim, &got.owed, UsabilityUnmarked)
		if fe := sourceError(t, got.err(), 0); fe.Code != forgeapi.CodeUnreachable {
			t.Errorf("code %q, want %q", fe.Code, forgeapi.CodeUnreachable)
		}
		if n := len(f.requests()); n != 0 {
			t.Errorf("the issuer saw %d request(s), want none", n)
		}
	})
	t.Run("a Before refusal", func(t *testing.T) {
		f := newFakeIssuer(t, answerJSON(http.StatusOK, rotation("bearer")))
		hookErr := errors.New("held by the consumer")
		i := openIssuerAt(t, f.srv, forgeapi.FamilyGitHub, forgeapi.WithAttemptHook(forgeapi.AttemptHook{
			Before: func(context.Context, forgeapi.Attempt) error { return hookErr },
		}))
		claim := refreshClaim(t, forgeapi.FamilyGitHub, f.srv.URL)
		got := i.refresh(t.Context(), &claim)
		if got.verdict != verdictUnsent {
			t.Errorf("verdict %d, want unsent", got.verdict)
		}
		if fe := sourceError(t, got.err(), 0); fe.Code != forgeapi.CodeAttemptRefused || !errors.Is(got.err(), hookErr) {
			t.Errorf("the refused refresh = %q (%v), want %q with the hook's error", fe.Code, got.err(), forgeapi.CodeAttemptRefused)
		}
		if n := len(f.requests()); n != 0 {
			t.Errorf("the issuer saw %d request(s), want none", n)
		}
	})
}

func TestARotationBehindAThrottleEndsAtTheNextRefresh(t *testing.T) {
	iss := &rotatingIssuer{live: "refresh-1"}
	upstream := newFakeIssuer(t, iss.ServeHTTP)
	client := upstream.srv.Client()
	gateway := newFakeIssuer(t, func(w http.ResponseWriter, r *http.Request) {
		req, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, upstream.srv.URL+r.URL.Path, r.Body)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if resp, err := client.Do(req); err == nil {
			_ = resp.Body.Close()
		}
		answerJSON(http.StatusTooManyRequests, `{}`, "Retry-After", "1")(w, r)
	})
	i := openIssuerAt(t, gateway.srv, forgeapi.FamilyGitLab)
	claim := refreshClaim(t, forgeapi.FamilyGitLab, gateway.srv.URL)
	got := i.refresh(t.Context(), &claim)
	if got.verdict != verdictUnanswered {
		t.Errorf("verdict %d, want unanswered", got.verdict)
	}
	assertKeptClaim(t, &claim, &got.owed, UsabilityUnmarked)

	direct := openIssuerAt(t, upstream.srv, forgeapi.FamilyGitLab)
	if got = direct.refresh(t.Context(), &claim); got.verdict != verdictRefused {
		t.Errorf("the next refresh's verdict %d (%v), want refused", got.verdict, got.err())
	}
	if rotated, reused := iss.counts(); rotated != 1 || reused != 1 {
		t.Errorf("the issuer rotated %d time(s) and saw %d reuse(s), want 1 and 1", rotated, reused)
	}
}

func TestA2xxOverTheBoundsSpends(t *testing.T) {
	long := strings.Repeat("a", maxTokenBytes+1)
	scopes := strings.Repeat("s ", maxScopeBytes) + "s"
	for name, body := range map[string]string{
		"an access token over 8192 bytes": `{"access_token":"` + long + `","refresh_token":"r","expires_in":60,"token_type":"bearer"}`,
		"a refresh token over 8192 bytes": `{"access_token":"a","refresh_token":"` + long + `","expires_in":60,"token_type":"bearer"}`,
		"scopes over 4 KiB":               `{"access_token":"a","refresh_token":"r","expires_in":60,"token_type":"bearer","scope":"` + scopes + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeIssuer(t, answerJSON(http.StatusOK, body))
			i := openIssuerAt(t, f.srv, forgeapi.FamilyGitLab)
			claim := refreshClaim(t, forgeapi.FamilyGitLab, f.srv.URL)
			got := i.refresh(t.Context(), &claim)
			if got.verdict != verdictSpent {
				t.Errorf("verdict %d, want spent", got.verdict)
			}
			assertKeptClaim(t, &claim, &got.owed, UsabilitySpent)
			if fe := sourceError(t, got.err(), http.StatusOK); fe.Code != forgeapi.CodeReconnectRequired || fe.Message != textOversized {
				t.Errorf("the refresh answered %q %q, want %q %q", fe.Code, fe.Message, forgeapi.CodeReconnectRequired, textOversized)
			}
		})
	}
	t.Run("exactly at the bounds", func(t *testing.T) {
		at := strings.Repeat("a", maxTokenBytes)
		f := newFakeIssuer(t, answerJSON(http.StatusOK, `{"access_token":"`+at+`","refresh_token":"`+at+`","expires_in":60,"token_type":"bearer","scope":"`+strings.Repeat("s", maxScopeBytes)+`"}`))
		i := openIssuerAt(t, f.srv, forgeapi.FamilyGitLab)
		claim := refreshClaim(t, forgeapi.FamilyGitLab, f.srv.URL)
		if got := i.refresh(t.Context(), &claim); got.verdict != verdictRotated {
			t.Errorf("verdict %d (%v), want rotated", got.verdict, got.err())
		}
	})
}

func TestARefreshReadsTokenType(t *testing.T) {
	cases := []struct {
		name      string
		tokenType string
		family    forgeapi.Family
		rotates   bool
	}{
		{name: "GitHub bearer", family: forgeapi.FamilyGitHub, tokenType: "bearer", rotates: true},
		{name: "GitLab Bearer", family: forgeapi.FamilyGitLab, tokenType: "Bearer", rotates: true},
		{name: "mac", family: forgeapi.FamilyGitLab, tokenType: "mac"},
		{name: "absent", family: forgeapi.FamilyGitHub},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeIssuer(t, answerJSON(http.StatusOK, rotation(tc.tokenType)))
			i := openIssuerAt(t, f.srv, tc.family)
			claim := refreshClaim(t, tc.family, f.srv.URL)
			got := i.refresh(t.Context(), &claim)
			if !tc.rotates {
				if got.verdict != verdictSpent {
					t.Errorf("verdict %d, want spent", got.verdict)
				}
				assertKeptClaim(t, &claim, &got.owed, UsabilitySpent)
				return
			}
			if got.verdict != verdictRotated || got.err() != nil {
				t.Fatalf("verdict %d (%v), want rotated", got.verdict, got.err())
			}
			if !got.owed.Token.Equal(masked.NewSecret("access-2")) || !got.owed.RefreshToken.Equal(masked.NewSecret("refresh-2")) || got.owed.Usability != UsabilityUnmarked {
				t.Errorf("owed %+v, want the pair access-2, refresh-2, unmarked", got.owed)
			}
			if !custodial(&claim, &got.owed) {
				t.Errorf("owed %+v is not a write the custody may make over the claim", got.owed)
			}
		})
	}
}

func TestARefreshKeepsGitLabsCreatedAt(t *testing.T) {
	cases := []struct {
		created time.Time
		name    string
		body    string
		family  forgeapi.Family
	}{
		{
			name: "GitLab", family: forgeapi.FamilyGitLab, created: time.Unix(1607635748, 0).UTC(),
			body: `{"access_token":"access-2","refresh_token":"refresh-2","expires_in":7200,"token_type":"Bearer","scope":"api read_user","created_at":1607635748}`,
		},
		{name: "GitHub", family: forgeapi.FamilyGitHub, body: rotation("bearer")},
		{
			name: "past the instants the file holds", family: forgeapi.FamilyGitLab,
			body: `{"access_token":"access-2","refresh_token":"refresh-2","expires_in":7200,"token_type":"Bearer","created_at":253402300800}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeIssuer(t, answerJSON(http.StatusOK, tc.body))
			i := openIssuerAt(t, f.srv, tc.family)
			claim := refreshClaim(t, tc.family, f.srv.URL)
			before := time.Now()
			got := i.refresh(t.Context(), &claim)
			after := time.Now()
			if got.verdict != verdictRotated {
				t.Fatalf("verdict %d (%v), want rotated", got.verdict, got.err())
			}
			if !got.owed.IssuerCreated.Equal(tc.created) {
				t.Errorf("IssuerCreated %v, want %v", got.owed.IssuerCreated, tc.created)
			}
			lifetime := 28800 * time.Second
			if tc.family == forgeapi.FamilyGitLab {
				lifetime = 7200 * time.Second
			}
			if got.owed.Issued.Before(before) || got.owed.Issued.After(after) || !got.owed.Expiry.Equal(got.owed.Issued.Add(lifetime)) {
				t.Errorf("Issued %v, Expiry %v, want the receipt instant in [%v, %v] and it plus %v", got.owed.Issued, got.owed.Expiry, before, after, lifetime)
			}
		})
	}
}

func TestARotationKeepsTheScopesItStatesNone(t *testing.T) {
	cases := map[string]struct {
		body   string
		scopes []string
	}{
		"GitHub's comma list": {body: `{"access_token":"a","refresh_token":"r","expires_in":60,"token_type":"bearer","scope":"repo,workflow"}`, scopes: []string{"repo", "workflow"}},
		"GitLab's space list": {body: `{"access_token":"a","refresh_token":"r","expires_in":60,"token_type":"Bearer","scope":"api read_user"}`, scopes: []string{"api", "read_user"}},
		"none stated":         {body: `{"access_token":"a","refresh_token":"r","expires_in":60,"token_type":"bearer","scope":""}`, scopes: []string{"repo"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeIssuer(t, answerJSON(http.StatusOK, tc.body))
			i := openIssuerAt(t, f.srv, forgeapi.FamilyGitHub)
			claim := refreshClaim(t, forgeapi.FamilyGitHub, f.srv.URL)
			got := i.refresh(t.Context(), &claim)
			if got.verdict != verdictRotated || !slices.Equal(got.owed.Scopes, tc.scopes) {
				t.Errorf("verdict %d, scopes %q, want rotated with %q", got.verdict, got.owed.Scopes, tc.scopes)
			}
			if !got.owed.RefreshExpiry.IsZero() {
				t.Errorf("RefreshExpiry %v, want zero where the answer states none", got.owed.RefreshExpiry)
			}
		})
	}
}

func TestTheRefreshSendsTheDeviceClientsForm(t *testing.T) {
	for family, path := range map[forgeapi.Family]string{
		forgeapi.FamilyGitHub: "/login/oauth/access_token",
		forgeapi.FamilyGitLab: "/oauth/token",
	} {
		t.Run(family.String(), func(t *testing.T) {
			f := newFakeIssuer(t, answerJSON(http.StatusOK, rotation("bearer")))
			i := openIssuerAt(t, f.srv, family)
			claim := refreshClaim(t, family, f.srv.URL)
			i.refresh(t.Context(), &claim)
			seen := f.requests()
			if len(seen) != 1 {
				t.Fatalf("the issuer saw %d request(s), want 1", len(seen))
			}
			r := seen[0]
			want := map[string]string{"client_id": "client-1", "grant_type": "refresh_token", "refresh_token": "refresh-1"}
			if r.path != path || r.auth != "" || r.ctype != "application/x-www-form-urlencoded" || len(r.form) != len(want) {
				t.Errorf("the request %+v, want a form to %s with no Authorization", r, path)
			}
			for k, v := range want {
				if r.form.Get(k) != v {
					t.Errorf("form %s = %q, want %q", k, r.form.Get(k), v)
				}
			}
		})
	}
}

func TestTheRefreshGoesToTheSourcesDestination(t *testing.T) {
	f := newFakeIssuer(t, answerJSON(http.StatusOK, rotation("bearer")))
	other := newFakeIssuer(t, answerJSON(http.StatusOK, rotation("bearer")))
	i := openIssuerAt(t, f.srv, forgeapi.FamilyGitHub)
	claim := refreshClaim(t, forgeapi.FamilyGitHub, other.srv.URL)
	if got := i.refresh(t.Context(), &claim); got.verdict != verdictRotated {
		t.Fatalf("verdict %d (%v), want rotated", got.verdict, got.err())
	}
	if len(f.requests()) != 1 || len(other.requests()) != 0 {
		t.Errorf("the source's issuer saw %d request(s) and the record's web base %d, want 1 and 0", len(f.requests()), len(other.requests()))
	}
}

func TestTheRefreshIgnoresTheCallersCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	f := newFakeIssuer(t, func(w http.ResponseWriter, r *http.Request) {
		cancel()
		answerJSON(http.StatusOK, rotation("bearer"))(w, r)
	})
	i := openIssuerAt(t, f.srv, forgeapi.FamilyGitHub)
	claim := refreshClaim(t, forgeapi.FamilyGitHub, f.srv.URL)
	if got := i.refresh(ctx, &claim); got.verdict != verdictRotated {
		t.Errorf("verdict %d (%v), want the rotation the issuer answered after the caller cancelled", got.verdict, got.err())
	}
}

func TestNewIssuerRefuses(t *testing.T) {
	f := newFakeIssuer(t, answerJSON(http.StatusOK, rotation("bearer")))
	plain := connection(f.srv, forgeapi.FamilyGitLab)
	plain.WebBaseURL = strings.Replace(plain.WebBaseURL, "https://", "http://", 1)
	gitea := connection(f.srv, forgeapi.FamilyGitea)
	held := connection(f.srv, forgeapi.FamilyGitHub)
	held.Anonymous = true
	cases := []struct {
		conn forgeapi.Connection
		name string
		code string
	}{
		{name: "a plaintext web base", conn: plain, code: forgeapi.CodePlaintextRefused},
		{name: "the Gitea family", conn: gitea, code: forgeapi.CodeGrantUnsupported},
		{name: "an anonymous connection", conn: held, code: forgeapi.CodeConnectionInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			i, err := newIssuer(&tc.conn, []forgeapi.Option{forgeapi.WithPrivateAddresses(true), forgeapi.WithPlaintextHTTP(true)})
			if i != nil {
				i.Close()
			}
			if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != tc.code {
				t.Errorf("newIssuer = %v, want %q", err, tc.code)
			}
		})
	}
	if n := len(f.requests()); n != 0 {
		t.Errorf("the issuer saw %d request(s), want none", n)
	}
}
