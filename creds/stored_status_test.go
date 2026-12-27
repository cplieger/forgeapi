package creds_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/internal/credtest"
)

// refreshRefusals are a GitLab token endpoint's refusals of a refresh, in
// RFC 6749 section 5.2's shape (an error member at 400, invalid_client at
// 401), and the answers that settle nothing (a throttle, a 5xx),
// each with the error a stored source answers for it: the refresh's own
// status and figures, marked the source's.
var refreshRefusals = []struct {
	answer    http.HandlerFunc
	name      string
	code      string
	pool      string
	kind      forgeapi.ErrorKind
	status    int
	remaining int
	retryable bool
}{
	{
		name: "a 400 invalid_grant", answer: status(http.StatusBadRequest, `{"error":"invalid_grant"}`),
		code: forgeapi.CodeReconnectRequired, kind: forgeapi.KindUnauthorized, status: http.StatusBadRequest,
		remaining: forgeapi.BudgetRemainingUnknown,
	},
	{
		name: "a 400 invalid_grant stating its pool's figures", answer: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("RateLimit-Name", "throttle_authenticated_api")
			w.Header().Set("RateLimit-Limit", "600")
			w.Header().Set("RateLimit-Remaining", "598")
			answer(w, http.StatusBadRequest, `{"error":"invalid_grant"}`)
		},
		code: forgeapi.CodeReconnectRequired, kind: forgeapi.KindUnauthorized, status: http.StatusBadRequest,
		pool: "throttle_authenticated_api", remaining: 598,
	},
	{
		name: "a 400 invalid_request", answer: status(http.StatusBadRequest, `{"error":"invalid_request"}`),
		code: forgeapi.CodeValidation, kind: forgeapi.KindUpstream, status: http.StatusBadRequest,
		remaining: forgeapi.BudgetRemainingUnknown,
	},
	{
		name: "a 401 invalid_client", answer: status(http.StatusUnauthorized, `{"error":"invalid_client"}`),
		code: forgeapi.CodeValidation, kind: forgeapi.KindUpstream, status: http.StatusUnauthorized,
		remaining: forgeapi.BudgetRemainingUnknown,
	},
	{
		name: "a 429", answer: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "30")
			answer(w, http.StatusTooManyRequests, `{}`)
		},
		kind: forgeapi.KindRateLimited, status: http.StatusTooManyRequests,
		remaining: forgeapi.BudgetRemainingUnknown, retryable: true,
	},
	{
		name: "a 503", answer: status(http.StatusServiceUnavailable, `{}`),
		kind: forgeapi.KindTransient, status: http.StatusServiceUnavailable,
		remaining: forgeapi.BudgetRemainingUnknown, retryable: true,
	},
}

func TestARefreshRefusalKeepsTheIssuersStatus(t *testing.T) {
	for _, test := range refreshRefusals {
		t.Run(test.name, func(t *testing.T) {
			f := newForge(t, true)
			f.script(test.answer)
			s := openStore(t)
			made := credtest.Seed(t, s, "k", pastExpiry(t, f.conn(), loopback()...))
			_, err := source(t, f.conn(), s, made.Binding, loopback()...).Token(t.Context())
			assertRefreshRefusal(t, "Token", err, test.code, test.kind, test.status, test.retryable)
			assertFigures(t, "Token", err, test.pool, test.remaining)
		})
	}
}

// A client whose stored source's refresh the issuer refused answers that
// refusal with the refresh's status, Source true, and sends nothing of its
// own operation.
func TestAClientAnswersTheRefreshRefusalsStatus(t *testing.T) {
	for _, test := range refreshRefusals {
		t.Run(test.name, func(t *testing.T) {
			f := newForge(t, true)
			f.script(test.answer)
			s := openStore(t)
			made := credtest.Seed(t, s, "k", pastExpiry(t, f.conn(), loopback()...))
			src := source(t, f.conn(), s, made.Binding, loopback()...)
			c, err := forgeapi.Open(t.Context(), withCredential(f.conn(), src), loopback()...)
			if err == nil {
				t.Cleanup(c.Close)
				err = read(t, c)
			}
			assertRefreshRefusal(t, "the client", err, test.code, test.kind, test.status, test.retryable)
			assertFigures(t, "the client", err, test.pool, test.remaining)
			if auths, _ := f.seen(); len(auths) != 0 {
				t.Errorf("the forge saw %d read(s), want none: the source failed first", len(auths))
			}
		})
	}
}

func withCredential(conn forgeapi.Connection, src *creds.StoredSource) forgeapi.Connection {
	conn.Credential = src
	return conn
}

func assertRefreshRefusal(t *testing.T, call string, err error, code string, kind forgeapi.ErrorKind, status int, retryable bool) {
	t.Helper()
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Fatalf("%s = %v, want a *forgeapi.Error", call, err)
	}
	if !fe.Source || fe.Status != status || fe.Kind != kind || fe.Code != code || fe.Retryable != retryable {
		t.Errorf("%s = %v (Source %t, Status %d, Kind %v, Code %q, Retryable %t), want Source true, Status %d, Kind %v, Code %q, Retryable %t",
			call, err, fe.Source, fe.Status, fe.Kind, fe.Code, fe.Retryable, status, kind, code, retryable)
	}
}

func assertFigures(t *testing.T, call string, err error, pool string, remaining int) {
	t.Helper()
	if fe, ok := errors.AsType[*forgeapi.Error](err); ok && (fe.Pool != pool || fe.Remaining != remaining) {
		t.Errorf("%s = %v (Pool %q, Remaining %d), want Pool %q, Remaining %d: the answer's own figures", call, err, fe.Pool, fe.Remaining, pool, remaining)
	}
}
