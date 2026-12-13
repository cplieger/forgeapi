package forgeapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// forgejoVersion is a Forgejo version body, whose marker witnesses a pinned
// Gitea family in one request.
const forgejoVersion = `{"version":"11.0.0+gitea-1.22.0"}`

// answeringVersion is h behind Open's version read, which it answers with
// [forgejoVersion] without reaching h.
func answeringVersion(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/version" {
			h(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, forgejoVersion)
	}
}

// giteaAnswering is a Gitea instance answering Open's version read with a
// Forgejo version body, and every other request with body and the remaining
// figure Forgejo's RateLimit header carries, counting those requests.
func giteaAnswering(t *testing.T, remaining int, body string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/version" {
			_, _ = io.WriteString(w, forgejoVersion)
			return
		}
		sent.Add(1)
		w.Header().Set("RateLimit", fmt.Sprintf("r=%d;t=60", remaining))
		if _, err := io.WriteString(w, body); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &sent
}

// afterOpen is h seeing only the attempts after Open's witness exchange.
func afterOpen(h forgeapi.AttemptHook) forgeapi.Option {
	before, after := h.Before, h.After
	return forgeapi.WithAttemptHook(forgeapi.AttemptHook{
		Before: func(ctx context.Context, a forgeapi.Attempt) error {
			if a.Op == "Open" || before == nil {
				return nil
			}
			return before(ctx, a)
		},
		After: func(ctx context.Context, a forgeapi.Attempt, ans forgeapi.Answer) {
			if a.Op != "Open" && after != nil {
				after(ctx, a, ans)
			}
		},
	})
}

func openGitea(t *testing.T, srv *httptest.Server, opts ...forgeapi.Option) *forgeapi.Client {
	t.Helper()
	return openGiteaWith(t, srv, nil, opts...)
}

// openGiteaWith is openGitea with src as the connection's credential.
func openGiteaWith(t *testing.T, srv *httptest.Server, src forgeapi.CredentialSource, opts ...forgeapi.Option) *forgeapi.Client {
	t.Helper()
	client, err := tryGitea(t, srv, src, opts...)
	if err != nil {
		t.Fatalf("Setup: forgeapi.Open(%q): %v", srv.URL, err)
	}
	return client
}

// tryGitea is [forgeapi.Open] on srv pinned to the Gitea family with src, or
// with a static source built for the connection where src is nil.
func tryGitea(t *testing.T, srv *httptest.Server, src forgeapi.CredentialSource, opts ...forgeapi.Option) (*forgeapi.Client, error) {
	t.Helper()
	opts = append([]forgeapi.Option{
		forgeapi.WithWireTransport(srv.Client().Transport),
		forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true),
		forgeapi.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	}, opts...)
	conn := pin(forgeapi.Connection{WebBaseURL: srv.URL, Credential: src}, forgeapi.FamilyGitea)
	if src == nil {
		conn = withStatic(t, conn, opts...)
	}
	client, err := forgeapi.Open(t.Context(), conn, opts...)
	if err == nil {
		t.Cleanup(client.Close)
	}
	return client, err
}

// A read past the mutation reserve reaches the caller as CodeReserveHeld, the
// deferred kind with no status, rendered with its code.
func TestAReserveHoldAnswersItsOwnCode(t *testing.T) {
	srv, sent := giteaAnswering(t, 10, `{"id":42,"login":"octo"}`)
	client := openGitea(t, srv, forgeapi.WithMutationReserve(50))
	if _, err := client.Whoami(t.Context()); err != nil {
		t.Fatalf("Setup: the first Whoami = %v, want the answer that publishes the pool's figure", err)
	}
	_, err := client.Whoami(t.Context())
	var fe *forgeapi.Error
	if !errors.As(err, &fe) {
		t.Fatalf("a Whoami past the reserve = %v, want a *forgeapi.Error", err)
	}
	if fe.Code != forgeapi.CodeReserveHeld || fe.Kind != forgeapi.KindDeferred || fe.Status != 0 || fe.Remaining != 10 || fe.Source {
		t.Errorf("a Whoami past the reserve = code %q kind %v status %d remaining %d source %t, want %q, %v, 0, 10, false",
			fe.Code, fe.Kind, fe.Status, fe.Remaining, fe.Source, forgeapi.CodeReserveHeld, forgeapi.KindDeferred)
	}
	if got, want := fe.Error(), "Whoami: reserve_held: this read was deferred: a rate-limit pool it draws on is at or under the mutation reserve"; got != want {
		t.Errorf("the hold renders as %q, want %q", got, want)
	}
	if n := sent.Load(); n != 1 {
		t.Errorf("the instance saw %d request(s), want 1: a held read sends nothing", n)
	}
}

// An AttemptHook only reads: a Before and an After that write to their Attempt
// and Answer copies change neither the caller's answer nor the client's figures.
func TestAnAttemptHookCannotAlterWhatTheCallerReceives(t *testing.T) {
	srv, _ := giteaAnswering(t, 4000, `{"id":42,"login":"octo"}`)
	var limits []int
	client := openGitea(t, srv, afterOpen(forgeapi.AttemptHook{
		Before: func(_ context.Context, a forgeapi.Attempt) error {
			a.Op, a.Write, a.Try = "Forged", true, 99
			return nil
		},
		After: func(_ context.Context, a forgeapi.Attempt, ans forgeapi.Answer) {
			limits = append(limits, ans.Limit.Remaining)
			a.Op = "Forged"
			ans.Status, ans.Limit.Remaining, ans.Limit.Pool = http.StatusTeapot, 0, "forged"
		},
	}))
	for range 2 {
		account, err := client.Whoami(t.Context())
		if err != nil || account.Login != "octo" {
			t.Fatalf("Whoami behind a writing hook = %+v, %v, want the instance's account", account, err)
		}
	}
	if got := client.BudgetState().Remaining; got != 4000 {
		t.Errorf("BudgetState().Remaining behind a writing hook = %d, want the instance's 4000", got)
	}
	if len(limits) != 2 || limits[0] != 4000 || limits[1] != 4000 {
		t.Errorf("After was told remaining %v, want [4000 4000]: an earlier After's write reaches no later answer", limits)
	}
}

// The hook is told whether each attempt left and how it read: the witness
// exchange's version read too, which a refused dial ends Open on.
func TestTheHookIsToldWhetherEachAttemptLeftAndHowItRead(t *testing.T) {
	answered, _ := giteaAnswering(t, 4000, `{"id":42,"login":"octo"}`)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	t.Run("an_answered_read", func(t *testing.T) {
		var seen []forgeapi.Answer
		client := openGitea(t, answered, afterOpen(forgeapi.AttemptHook{
			After: func(_ context.Context, _ forgeapi.Attempt, ans forgeapi.Answer) { seen = append(seen, ans) },
		}))
		if _, err := client.Whoami(t.Context()); err != nil {
			t.Fatalf("Whoami = %v", err)
		}
		want := forgeapi.Answer{Dispatch: forgeapi.DispatchAnswered, Result: forgeapi.ResultOK, Status: http.StatusOK, Billed: true, Cost: 1, CostKnown: true}
		if len(seen) != 1 {
			t.Fatalf("After ran %d time(s), want 1", len(seen))
		}
		checkTold(t, seen[0], want)
	})
	t.Run("a_refused_dial", func(t *testing.T) {
		var seen []forgeapi.Answer
		_, err := tryGitea(t, closed, nil, forgeapi.WithRetries(0), forgeapi.WithAttemptHook(forgeapi.AttemptHook{
			After: func(_ context.Context, _ forgeapi.Attempt, ans forgeapi.Answer) { seen = append(seen, ans) },
		}))
		if err == nil {
			t.Fatal("Open on a closed instance = nil, want the dial's refusal")
		}
		if len(seen) != 1 {
			t.Fatalf("After ran %d time(s), want 1", len(seen))
		}
		checkTold(t, seen[0], forgeapi.Answer{Dispatch: forgeapi.DispatchUnsent, Result: forgeapi.ResultUnsent})
	})
}

func checkTold(t *testing.T, got, want forgeapi.Answer) {
	t.Helper()
	if got.Dispatch != want.Dispatch || got.Result != want.Result || got.Status != want.Status {
		t.Errorf("After was told dispatch %d, result %d, status %d, want %d, %d, %d",
			got.Dispatch, got.Result, got.Status, want.Dispatch, want.Result, want.Status)
	}
	if got.Billed != want.Billed || got.Cost != want.Cost || got.CostKnown != want.CostKnown {
		t.Errorf("After was told billed %t, cost %d, known %t, want %t, %d, %t",
			got.Billed, got.Cost, got.CostKnown, want.Billed, want.Cost, want.CostKnown)
	}
}

// consumerDetail is a consumer's own error type with an exported field, nested
// in the refusal it hands back.
type consumerDetail struct {
	err   error
	Token string
}

func (d consumerDetail) Error() string { return "detail " + d.Token }
func (d consumerDetail) Unwrap() error { return d.err }

// hookDetail is a consumer's attempt-hook error holding a private field.
type hookDetail struct {
	err    error
	secret string
}

func (d hookDetail) Error() string { return "hook " + d.secret }
func (d hookDetail) Unwrap() error { return d.err }

type answeringSource struct{ err error }

func (s answeringSource) Token(context.Context) (string, error) { return "", s.err }
func (answeringSource) Kind() forgeapi.CredKind                 { return forgeapi.CredKindStatic }
func (answeringSource) State() forgeapi.CredState               { return forgeapi.CredValid }

var errRefusalSentinel = errors.New("refusal sentinel")

// renderings is every way a consumer may print or encode err, the library's own
// log lines in logged included.
func renderings(t *testing.T, err error, logged *bytes.Buffer) []string {
	t.Helper()
	js, marshalErr := json.Marshal(err)
	if marshalErr != nil {
		t.Fatalf("json.Marshal(the answered error) = %v", marshalErr)
	}
	var text, jsonLine bytes.Buffer
	slog.New(slog.NewTextHandler(&text, nil)).Error("failed", "err", err)
	slog.New(slog.NewJSONHandler(&jsonLine, nil)).Error("failed", "err", err)
	return []string{
		err.Error(), fmt.Sprintf("%v", err), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err),
		string(js), text.String(), jsonLine.String(), logged.String(),
	}
}

// A consumer's own *Error from its source keeps its listed code, kind and wait,
// takes fixed text and a fresh id, and carries nothing the consumer wrote into
// its text fields or a nested refusal to any rendering; errors.Is still reaches
// a sentinel it wraps, while errors.As finds no consumer type behind it.
func TestAConsumersSourceRefusalCarriesOnlyItsMachineFields(t *testing.T) {
	const planted = "planted-credential-0123"
	srv, sent := giteaAnswering(t, 4000, `{"id":42,"login":"octo"}`)
	refusal := &forgeapi.Error{
		Code: forgeapi.CodeReconnectRequired, Kind: forgeapi.KindUnauthorized, Message: planted, DiagID: planted,
		Refusal: consumerDetail{err: errRefusalSentinel, Token: planted},
	}
	var logged bytes.Buffer
	_, err := tryGitea(t, srv, answeringSource{err: refusal},
		forgeapi.WithLogger(slog.New(slog.NewJSONHandler(&logged, nil))))
	var fe *forgeapi.Error
	if !errors.As(err, &fe) || fe == refusal {
		t.Fatalf("Open whose source refused its witness read = %v, want the library's own *forgeapi.Error", err)
	}
	if fe.Code != forgeapi.CodeReconnectRequired || fe.Kind != forgeapi.KindUnauthorized || fe.Message != "the credential source refused" || fe.DiagID == "" || fe.DiagID == planted {
		t.Errorf("the answered refusal = code %q kind %v message %q diag %q, want the source's code and kind, the fixed text and a fresh id",
			fe.Code, fe.Kind, fe.Message, fe.DiagID)
	}
	for _, said := range renderings(t, err, &logged) {
		if strings.Contains(said, planted) {
			t.Errorf("a rendering of the answered refusal carries the planted value: %s", said)
		}
	}
	if !errors.Is(err, errRefusalSentinel) {
		t.Error("errors.Is(the answered refusal, the sentinel it wraps) = false, want true")
	}
	if _, ok := errors.AsType[consumerDetail](err); ok {
		t.Error("errors.As reaches the consumer's nested type, want only the library's wrapper")
	}
	for e := errors.Unwrap(err); e != nil; e = errors.Unwrap(e) {
		if strings.Contains(fmt.Sprintf("%#v", e), planted) {
			t.Errorf("an errors.Unwrap step %T carries the planted value", e)
		}
	}
	if n := sent.Load(); n != 0 {
		t.Errorf("the instance saw %d request(s), want 0: a refused token sends nothing", n)
	}
}

// A source passing on an inner client's CodeAttemptRefused keeps the inner code,
// kind and id, and the inner hook's error only for errors.Is.
func TestASourcePassingOnAnInnerRefusalKeepsItBehindTheWrapper(t *testing.T) {
	const planted = "planted-credential-4567"
	srv, sent := giteaAnswering(t, 4000, `{"id":42,"login":"octo"}`)
	_, innerErr := tryGitea(t, srv, nil, forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(context.Context, forgeapi.Attempt) error {
		return hookDetail{err: errRefusalSentinel, secret: planted}
	}}))
	var innerFE *forgeapi.Error
	if !errors.As(innerErr, &innerFE) || innerFE.Code != forgeapi.CodeAttemptRefused {
		t.Fatalf("Setup: the inner Open = %v, want %q", innerErr, forgeapi.CodeAttemptRefused)
	}
	var logged bytes.Buffer
	_, err := tryGitea(t, srv, answeringSource{err: innerErr},
		forgeapi.WithLogger(slog.New(slog.NewJSONHandler(&logged, nil))))
	var fe *forgeapi.Error
	if !errors.As(err, &fe) {
		t.Fatalf("Open whose source passed on a refusal = %v, want a *forgeapi.Error", err)
	}
	if fe.Code != forgeapi.CodeAttemptRefused || fe.Kind != innerFE.Kind || fe.DiagID != innerFE.DiagID {
		t.Errorf("the answered refusal = code %q kind %v diag %q, want the inner %q, %v, %q",
			fe.Code, fe.Kind, fe.DiagID, innerFE.Code, innerFE.Kind, innerFE.DiagID)
	}
	if !errors.Is(err, errRefusalSentinel) {
		t.Error("errors.Is(the answered refusal, the hook's sentinel) = false, want true")
	}
	if _, ok := errors.AsType[hookDetail](err); ok {
		t.Error("errors.As reaches the inner hook's type, want only the library's wrapper")
	}
	for _, said := range renderings(t, err, &logged) {
		if strings.Contains(said, planted) {
			t.Errorf("a rendering of the answered refusal carries the planted value: %s", said)
		}
	}
	if n := sent.Load(); n != 0 {
		t.Errorf("the instance saw %d request(s), want 0", n)
	}
}

// TestEveryAttemptNamesTheQuotaItSpends holds Attempt.Quota and
// Attempt.Instance on Before and After: a client whose account is unknown
// spends a pending quota of its own on its instance.
func TestEveryAttemptNamesTheQuotaItSpends(t *testing.T) {
	srv, _ := giteaAnswering(t, 4000, `{"id":42,"login":"octo"}`)
	var befores, afters []forgeapi.Attempt
	open := func() *forgeapi.Client {
		return openGitea(t, srv, afterOpen(forgeapi.AttemptHook{
			Before: func(_ context.Context, a forgeapi.Attempt) error { befores = append(befores, a); return nil },
			After:  func(_ context.Context, a forgeapi.Attempt, _ forgeapi.Answer) { afters = append(afters, a) },
		}))
	}
	for _, client := range []*forgeapi.Client{open(), open()} {
		if _, err := client.Whoami(t.Context()); err != nil {
			t.Fatalf("Whoami = %v", err)
		}
	}
	if len(befores) != 2 || len(afters) != 2 {
		t.Fatalf("Before ran %d and After %d time(s), want 2 each", len(befores), len(afters))
	}
	for i, a := range befores {
		if a.Quota.Kind != forgeapi.QuotaPending || a.Quota.ID == 0 || a.Quota.Instance != srv.URL || a.Instance != srv.URL {
			t.Errorf("attempt %d = quota %+v instance %q, want a pending quota with a serial on %q", i, a.Quota, a.Instance, srv.URL)
		}
		if afters[i].Quota != a.Quota {
			t.Errorf("attempt %d's After quota = %+v, want its Before's %+v", i, afters[i].Quota, a.Quota)
		}
	}
	if befores[0].Quota == befores[1].Quota {
		t.Errorf("two clients' attempts both spend %+v, want a pending quota each", befores[0].Quota)
	}
}

// TestClientsOfOneAccountShareItsQuotaAfterWhoami: a Whoami answering the
// account's id binds the client to that account, and every client of it
// spends one ledger.
func TestClientsOfOneAccountShareItsQuotaAfterWhoami(t *testing.T) {
	t.Run("both_clients_name_the_account", func(t *testing.T) {
		srv, _ := giteaAnswering(t, 4000, `{"id":42,"login":"octo"}`)
		var last []forgeapi.Attempt
		hook := afterOpen(forgeapi.AttemptHook{
			Before: func(_ context.Context, a forgeapi.Attempt) error { last = append(last, a); return nil },
		})
		for _, client := range []*forgeapi.Client{openGitea(t, srv, hook), openGitea(t, srv, hook)} {
			for range 2 {
				if _, err := client.Whoami(t.Context()); err != nil {
					t.Fatalf("Whoami = %v", err)
				}
			}
		}
		want := forgeapi.Quota{Instance: srv.URL, Kind: forgeapi.QuotaAccount, ID: 42}
		if len(last) != 4 || last[1].Quota != want || last[3].Quota != want {
			t.Errorf("the attempts after each client's Whoami = %+v, want each on %+v", last, want)
		}
	})
	t.Run("one_client_at_51_admits_a_read_two_do_not", func(t *testing.T) {
		srv, sent := giteaAnswering(t, 51, `{"id":42,"login":"octo"}`)
		alone := openGitea(t, srv, forgeapi.WithMutationReserve(50))
		for range 2 {
			if _, err := alone.Whoami(t.Context()); err != nil {
				t.Fatalf("a lone client's Whoami at 51 = %v, want admitted", err)
			}
		}
		other, _ := giteaAnswering(t, 51, `{"id":42,"login":"octo"}`)
		first := openGitea(t, other, forgeapi.WithMutationReserve(50))
		second := openGitea(t, other, forgeapi.WithMutationReserve(50))
		for _, client := range []*forgeapi.Client{first, second} {
			if _, err := client.Whoami(t.Context()); err != nil {
				t.Fatalf("Setup: Whoami = %v", err)
			}
		}
		_, err := first.Whoami(t.Context())
		if fe := (*forgeapi.Error)(nil); !errors.As(err, &fe) || fe.Code != forgeapi.CodeReserveHeld {
			t.Errorf("a read at 51 after another client of the account spent a unit = %v, want %q", err, forgeapi.CodeReserveHeld)
		}
		if n := sent.Load(); n != 2 {
			t.Errorf("the lone client's instance saw %d request(s), want 2", n)
		}
	})
}

// TestTheAttemptAfterWhoamiCarriesThePendingQuotaInJoined holds
// Attempt.Joined: the first Before after Whoami bound the account names the
// pending quota it was bound from, and no later one does.
func TestTheAttemptAfterWhoamiCarriesThePendingQuotaInJoined(t *testing.T) {
	srv, _ := giteaAnswering(t, 4000, `{"id":42,"login":"octo"}`)
	var befores []forgeapi.Attempt
	client := openGitea(t, srv, afterOpen(forgeapi.AttemptHook{
		Before: func(_ context.Context, a forgeapi.Attempt) error { befores = append(befores, a); return nil },
	}))
	for range 3 {
		if _, err := client.Whoami(t.Context()); err != nil {
			t.Fatalf("Whoami = %v", err)
		}
	}
	account := forgeapi.Quota{Instance: srv.URL, Kind: forgeapi.QuotaAccount, ID: 42}
	if len(befores) != 3 {
		t.Fatalf("Before ran %d time(s), want 3", len(befores))
	}
	if befores[0].Joined != (forgeapi.Quota{}) || befores[1].Joined != befores[0].Quota || befores[1].Quota != account || befores[2].Joined != (forgeapi.Quota{}) {
		t.Errorf("Joined on each Before = %+v, %+v, %+v, want none, %+v on %+v, none", befores[0].Joined, befores[1].Joined, befores[2].Joined, befores[0].Quota, account)
	}
}

// TestAWhoamiAnsweringNoIDIsRefused holds Account.ID: a user record with no
// positive id is no answer, and the client's quota stays pending.
func TestAWhoamiAnsweringNoIDIsRefused(t *testing.T) {
	for _, body := range []string{`{"login":"octo"}`, `{"id":0,"login":"octo"}`, `{"id":-1,"login":"octo"}`} {
		srv, _ := giteaAnswering(t, 4000, body)
		var quotas []forgeapi.Quota
		client := openGitea(t, srv, afterOpen(forgeapi.AttemptHook{
			Before: func(_ context.Context, a forgeapi.Attempt) error { quotas = append(quotas, a.Quota); return nil },
		}))
		_, err := client.Whoami(t.Context())
		if fe := (*forgeapi.Error)(nil); !errors.As(err, &fe) || fe.Code != forgeapi.CodeValidation {
			t.Errorf("Whoami answering %s = %v, want %q", body, err, forgeapi.CodeValidation)
		}
		_, _ = client.Whoami(t.Context())
		if len(quotas) != 2 || quotas[1].Kind != forgeapi.QuotaPending {
			t.Errorf("the quota after Whoami answered %s = %+v, want pending", body, quotas)
		}
	}
}

// The root converts the transport's attempt members by number, so each root
// member must carry its transport member's value or a hook reads another.
func TestTheAttemptMembersAreNumberedAsTheTransports(t *testing.T) {
	for _, test := range []struct {
		name      string
		got, want int
	}{
		{"dispatch_possible", int(forgeapi.DispatchPossible), int(transport.DispatchPossible)},
		{"dispatch_unsent", int(forgeapi.DispatchUnsent), int(transport.DispatchUnsent)},
		{"dispatch_answered", int(forgeapi.DispatchAnswered), int(transport.DispatchAnswered)},
		{"result_unknown", int(forgeapi.ResultUnknown), int(transport.ResultUnknown)},
		{"result_ok", int(forgeapi.ResultOK), int(transport.ResultOK)},
		{"result_error", int(forgeapi.ResultError), int(transport.ResultError)},
		{"result_limited", int(forgeapi.ResultLimited), int(transport.ResultLimited)},
		{"result_lost", int(forgeapi.ResultLost), int(transport.ResultLost)},
		{"result_unsent", int(forgeapi.ResultUnsent), int(transport.ResultUnsent)},
		{"quota_pending", int(forgeapi.QuotaPending), int(transport.QuotaPending)},
		{"quota_account", int(forgeapi.QuotaAccount), int(transport.QuotaAccount)},
		{"quota_installation", int(forgeapi.QuotaInstallation), int(transport.QuotaInstallation)},
		{"quota_app", int(forgeapi.QuotaApp), int(transport.QuotaApp)},
		{"quota_anonymous", int(forgeapi.QuotaAnonymous), int(transport.QuotaAnonymous)},
		{"max_redirect_hops", forgeapi.MaxRedirectHops, transport.MaxRedirectHops},
	} {
		if test.got != test.want {
			t.Errorf("the root's %s = %d, want the transport's %d", test.name, test.got, test.want)
		}
	}
}
