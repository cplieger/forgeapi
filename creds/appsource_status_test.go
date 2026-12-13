package creds

import (
	"errors"
	"net/http"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// mintRefusals are GitHub's documented refusals of "Create an installation
// access token for an app" (401, 403, 404, 422), each with the error a
// source answers for it: the mint's own status and figures, marked the
// source's.
// https://docs.github.com/en/rest/apps/apps#create-an-installation-access-token-for-an-app
var mintRefusals = []struct {
	answer    http.HandlerFunc
	name      string
	code      string
	pool      string
	kind      forgeapi.ErrorKind
	status    int
	remaining int
}{
	{
		name: "a 401", answer: answerJSON(http.StatusUnauthorized, `{"message":"A JSON web token could not be decoded"}`),
		code: forgeapi.CodeReconnectRequired, kind: forgeapi.KindUnauthorized, status: http.StatusUnauthorized,
		remaining: forgeapi.BudgetRemainingUnknown,
	},
	{
		name: "a 403 whose body was read", answer: answerJSON(http.StatusForbidden, `{"message":"Resource not accessible by integration"}`),
		code: forgeapi.CodeReconnectRequired, kind: forgeapi.KindForbidden, status: http.StatusForbidden,
		remaining: forgeapi.BudgetRemainingUnknown,
	},
	{
		name: "a 403 whose body was cut off", answer: cutOff(http.StatusForbidden),
		code: forgeapi.CodeValidation, kind: forgeapi.KindUpstream, status: http.StatusForbidden,
		remaining: forgeapi.BudgetRemainingUnknown,
	},
	{
		name: "a 404", answer: answerJSON(http.StatusNotFound, `{"message":"Not Found"}`),
		code: forgeapi.CodeReconnectRequired, kind: forgeapi.KindNotFound, status: http.StatusNotFound,
		remaining: forgeapi.BudgetRemainingUnknown,
	},
	{
		name: "a 422", answer: answerJSON(http.StatusUnprocessableEntity, `{"message":"Validation Failed"}`),
		code: forgeapi.CodeReconnectRequired, kind: forgeapi.KindUpstream, status: http.StatusUnprocessableEntity,
		remaining: forgeapi.BudgetRemainingUnknown,
	},
	{
		name: "a 422 stating its pool's figures",
		answer: answerJSON(http.StatusUnprocessableEntity, `{"message":"Validation Failed"}`,
			"X-RateLimit-Resource", "core", "X-RateLimit-Limit", "5000", "X-RateLimit-Remaining", "4321"),
		code: forgeapi.CodeReconnectRequired, kind: forgeapi.KindUpstream, status: http.StatusUnprocessableEntity,
		pool: "core", remaining: 4321,
	},
}

func TestAMintRefusalKeepsGitHubsStatus(t *testing.T) {
	for _, test := range mintRefusals {
		t.Run(test.name, func(t *testing.T) {
			f := newAppFake(t, test.answer)
			_, err := newApp(t, f, InstallationByID(42)).Mint(t.Context())
			fe, ok := errors.AsType[*forgeapi.Error](err)
			if !ok {
				t.Fatalf("Mint = %v, want a *forgeapi.Error", err)
			}
			if !fe.Source || fe.Status != test.status || fe.Kind != test.kind || fe.Code != test.code || fe.Retryable {
				t.Errorf("Mint = %v (Source %t, Status %d, Kind %v, Code %q, Retryable %t), want Source true, Status %d, Kind %v, Code %q, not retryable",
					err, fe.Source, fe.Status, fe.Kind, fe.Code, fe.Retryable, test.status, test.kind, test.code)
			}
			if fe.Pool != test.pool || fe.Remaining != test.remaining {
				t.Errorf("Mint = %v (Pool %q, Remaining %d), want Pool %q, Remaining %d: the mint answer's own figures",
					err, fe.Pool, fe.Remaining, test.pool, test.remaining)
			}
		})
	}
}

// A client whose App source's mint GitHub refused answers that refusal with
// the mint's status, Source true, and sends nothing of its own operation.
func TestAClientAnswersTheMintRefusalsStatus(t *testing.T) {
	for _, test := range mintRefusals {
		t.Run(test.name, func(t *testing.T) {
			f := newAppFake(t, test.answer)
			conn := f.conn()
			conn.Credential = newApp(t, f, InstallationByID(42))
			c, err := forgeapi.Open(t.Context(), conn, appOptions()...)
			if err == nil {
				t.Cleanup(c.Close)
				_, err = c.Whoami(t.Context())
			}
			fe, ok := errors.AsType[*forgeapi.Error](err)
			if !ok {
				t.Fatalf("the client = %v, want a *forgeapi.Error", err)
			}
			if !fe.Source || fe.Status != test.status || fe.Kind != test.kind || fe.Code != test.code || fe.Retryable {
				t.Errorf("the client = %v (Source %t, Status %d, Kind %v, Code %q, Retryable %t), want Source true, Status %d, Kind %v, Code %q, not retryable",
					err, fe.Source, fe.Status, fe.Kind, fe.Code, fe.Retryable, test.status, test.kind, test.code)
			}
			if fe.Pool != test.pool || fe.Remaining != test.remaining {
				t.Errorf("the client = %v (Pool %q, Remaining %d), want Pool %q, Remaining %d: the mint answer's own figures",
					err, fe.Pool, fe.Remaining, test.pool, test.remaining)
			}
			if n := f.count("GET /api/v3/meta"); n != 0 {
				t.Errorf("GitHub saw %d metadata read(s), want none: the source failed first", n)
			}
		})
	}
}

// A mint call inside the hold a refusal set answers that refusal again: the
// mint answer's status and figures, with the time the hold has left.
func TestAHeldMintRefusalRepeatsItsAnswer(t *testing.T) {
	for _, test := range mintRefusals {
		t.Run(test.name, func(t *testing.T) {
			f := newAppFake(t, test.answer)
			s := newApp(t, f, InstallationByID(42))
			_, first := s.Mint(t.Context())
			_, again := s.Mint(t.Context())
			was := sourceRefusal(t, first, test.code, test.status)
			if fe := SameAnswer(t, first, again); fe.RetryAfter <= 0 || fe.RetryAfter >= was.RetryAfter {
				t.Errorf("the repeat's RetryAfter = %v, want under the first call's %v and above zero", fe.RetryAfter, was.RetryAfter)
			}
			if n := f.mints(); n != 1 {
				t.Errorf("the repeat brought the mints to %d, want 1", n)
			}
		})
	}
}
