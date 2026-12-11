package forgeapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

const planted = "planted-secret-0123"

func TestLinkErrorOfAnswersANilErrorForANilFailure(t *testing.T) {
	if err := link.ErrorOf(nil); err != nil {
		t.Errorf("link.ErrorOf(nil) = %#v, want a nil error", err)
	}
	f := &transport.Failure{Op: "ReadRepo", Code: codes.Validation, Kind: codes.KindUpstream, Message: transport.Own("refused")}
	var fe *Error
	if err := link.ErrorOf(f); !errors.As(err, &fe) || fe.Op != "ReadRepo" || fe.Code != CodeValidation || fe.Kind != KindUpstream || fe.Message != "refused" {
		t.Errorf("link.ErrorOf(failure) = %v, want the *Error errorOf builds", err)
	}
}

func TestErrorOfCopiesEveryField(t *testing.T) {
	reset := time.Unix(1_700_000_000, 0).UTC()
	refusal := errors.New("hook")
	f := &transport.Failure{
		Op: "ListRepos", Code: codes.ScopeInsufficient, Family: transport.ProductGitLab, Status: 403, Source: true,
		Kind: codes.KindForbidden, Message: transport.Own("m"), RetryAfter: time.Second,
		Pool: transport.Own("core"), Remaining: 4, Reset: reset, Secondary: true, DiagID: "d",
		Moved:      &transport.Move{ForgeID: 7},
		Capability: "cap", Evidence: transport.Evidence{Source: "metadata", Detail: transport.Own("why")},
		Needs: []transport.Quoted{transport.Own("read_api")}, Refusal: refusal,
	}
	e := errorOf(f, nil)
	if e.Op != "ListRepos" || e.Code != CodeScopeInsufficient || e.Family != FamilyGitLab || e.Status != 403 || !e.Source ||
		e.Kind != KindForbidden || e.Message != "m" || e.RetryAfter != time.Second || e.Pool != "core" ||
		e.Remaining != 4 || !e.Reset.Equal(reset) || !e.Secondary || e.DiagID != "d" ||
		e.Moved == nil || e.Moved.ForgeID != 7 || e.Moved.To != nil || e.Capability != "cap" ||
		e.Evidence.Source != "metadata" || e.Evidence.Detail != "why" ||
		len(e.Needs) != 1 || e.Needs[0] != "read_api" || !errors.Is(e, refusal) {
		t.Errorf("errorOf = %+v, want every field of %+v", e, f)
	}
	f.Needs[0] = transport.Own("edited")
	if e.origin.Needs[0].String() != "read_api" {
		t.Errorf("errorOf's held copy shares the failure's Needs: %q", e.origin.Needs[0])
	}
}

type failingSource struct{ err error }

func (s failingSource) Token(context.Context) (string, error) { return "", s.err }
func (failingSource) Kind() CredKind                          { return CredKindStatic }
func (failingSource) State() CredState                        { return CredValid }

var errSentinel = errors.New("sentinel")

// adapted is src as a GitHub client's credential.
func adapted(t *testing.T, src CredentialSource) transport.Credential {
	t.Helper()
	cred, err := adapt(&Connection{WebBaseURL: "https://example.com", Credential: src}, nil, transport.ProductGitHub)
	if err != nil {
		t.Fatalf("Setup: adapt = %v", err)
	}
	return cred
}

func refusalOf(t *testing.T, err error) *transport.SourceRefusal {
	t.Helper()
	_, got := adapted(t, failingSource{err: err}).Token(t.Context())
	var refusal *transport.SourceRefusal
	if !errors.As(got, &refusal) {
		t.Fatalf("Token answered %v, want a *transport.SourceRefusal", got)
	}
	return refusal
}

func TestAPlainSourceErrorIsSourceFailedAndNeverRendered(t *testing.T) {
	r := refusalOf(t, fmt.Errorf("backend said %s: %w", planted, errSentinel))
	if r.Failure.Code != CodeSourceFailed || r.Failure.Kind != codes.KindTransient || !r.Failure.Retryable || r.Failure.Message.String() != textSourceFailed {
		t.Errorf("plain error = %+v, want CodeSourceFailed, transient, retryable, fixed text", r.Failure)
	}
	if !errors.Is(r.Refusal, errSentinel) {
		t.Error("errors.Is does not reach the source's sentinel through the kept cause")
	}
	var unwrapped interface{ Unwrap() error }
	if errors.As(r.Refusal, &unwrapped) {
		t.Error("the kept cause answers Unwrap, which would reach the kept error")
	}
	js, _ := json.Marshal(r.Refusal)
	var log strings.Builder
	slog.New(slog.NewTextHandler(&log, nil)).Info("x", "err", r.Refusal)
	for _, rendered := range []string{r.Refusal.Error(), fmt.Sprintf("%v %+v %#v %s %q", r.Refusal, r.Refusal, r.Refusal, r.Refusal, r.Refusal), string(js), log.String()} {
		if strings.Contains(rendered, planted) {
			t.Errorf("a rendering of the kept error carries the planted value: %q", rendered)
		}
	}
}

func TestAModuleBuiltSourceErrorIsAnsweredFromItsPrivateCopy(t *testing.T) {
	built := errorOf(&transport.Failure{Code: "", Kind: codes.KindRateLimited, RetryAfter: 3 * time.Second, Remaining: 0, Message: transport.Own("held")}, nil)
	built.Message, built.Code, built.Kind = planted, CodeReconnectRequired, KindUnauthorized
	r := refusalOf(t, built)
	if r.Failure.Code != "" || r.Failure.Kind != codes.KindRateLimited || r.Failure.RetryAfter != 3*time.Second || r.Failure.Message.String() != "held" {
		t.Errorf("module-built error = %+v, want the failure errorOf held, unedited", r.Failure)
	}
}

func TestAConsumerBuiltSourceErrorKeepsOnlyValidatedMachineFields(t *testing.T) {
	zone := time.FixedZone(planted, 3600)
	r := refusalOf(t, &Error{Code: "not_a_code", Kind: KindForbidden, Message: planted, Pool: planted, Needs: []string{planted}, Reset: time.Date(2030, 1, 1, 0, 0, 0, 0, zone)})
	f := r.Failure
	if f.Code != CodeReconnectRequired || f.Kind != codes.KindForbidden || f.Message.String() != textSourceRefused || f.Pool.String() != "" || f.Needs != nil {
		t.Errorf("consumer error = %+v, want an unlisted code as reconnect-required and the text fields dropped", f)
	}
	if f.Reset.Location() != time.UTC || strings.Contains(f.Reset.String(), planted) {
		t.Errorf("consumer error's Reset = %v, want it in UTC", f.Reset)
	}
	if r2 := refusalOf(t, &Error{Kind: KindRateLimited}); r2.Failure.Code != "" || !r2.Failure.Reset.IsZero() {
		t.Errorf("consumer error with no code = %+v, want the empty code and the zero reset kept", r2.Failure)
	}
}

type stateSource struct{ state CredState }

func (stateSource) Token(context.Context) (string, error) { return "t", nil }
func (stateSource) Kind() CredKind                        { return CredKindStatic }
func (s stateSource) State() CredState                    { return s.state }

type discardSource struct {
	stateSource
	got string
}

func (d *discardSource) Discard(token string) bool { d.got = token; return true }

func TestTheAdapterIsReadyExceptRefreshingOrReconnectRequired(t *testing.T) {
	for state, want := range map[CredState]bool{
		CredUnknown: true, CredValid: true, CredRefreshDue: true, CredRefreshing: false, CredReconnectRequired: false,
	} {
		if got := adapted(t, stateSource{state: state}).Ready(); got != want {
			t.Errorf("Ready() under %v = %v, want %v", state, got, want)
		}
	}
	if _, ok := adapted(t, stateSource{}).(transport.Discarder); ok {
		t.Error("a source with no Discard is adapted to a transport.Discarder")
	}
	d := &discardSource{}
	a, ok := adapted(t, d).(transport.Discarder)
	if !ok {
		t.Fatal("a source with Discard is not adapted to a transport.Discarder")
	}
	acq, _ := adapted(t, d).Token(t.Context())
	if !a.Discard(acq.Token) || d.got != "t" {
		t.Errorf("Discard reached the source with %q, want the token it answered", d.got)
	}
}

// refreshingSource answers its tokens in order while reporting CredRefreshing.
type refreshingSource struct{ tokens []string }

func (s *refreshingSource) Token(context.Context) (string, error) {
	tok := s.tokens[0]
	s.tokens = s.tokens[1:]
	return tok, nil
}
func (*refreshingSource) Kind() CredKind   { return CredKindRotatingOAuth }
func (*refreshingSource) State() CredState { return CredRefreshing }

func TestAfterATokenChangeAWriteIsAnsweredTheBoundarysRefusal(t *testing.T) {
	cred := adapted(t, &refreshingSource{tokens: []string{"token-a", "token-b"}})
	if cred.Ready() {
		t.Fatal("Ready = true for a refreshing source, want false before any change")
	}
	if _, err := cred.Token(t.Context()); err != nil {
		t.Fatalf("the first Token = %v, want the token", err)
	}
	_, err := cred.Token(t.Context())
	if r, ok := errors.AsType[*transport.SourceRefusal](err); !ok || r.Failure.Code != CodeReconnectRequired {
		t.Fatalf("the second Token = %v, want %q", err, CodeReconnectRequired)
	}
	if !cred.Ready() {
		t.Error("Ready = false after the change, want true: a write then asks Token and answers the refusal, never a retryable deferral")
	}
}
