package transport

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/go/core/masked"
)

// factsSource answers one token with facts, counting its Token calls.
type factsSource struct {
	facts SourceFacts
	calls atomic.Int32
}

func (s *factsSource) Token(context.Context) (Acquired, error) {
	s.calls.Add(1)
	return Acquired{Token: masked.NewSecret("installation-token"), Facts: s.facts}, nil
}

func (*factsSource) Ready() bool { return true }

func inventoryRead(wholeGrant bool) *Request {
	return &Request{
		Op: "ListInstallationRepos", Method: http.MethodGet, Path: "/installation/repositories",
		Exchange: ExchangeRead, Replay: ReplayRead, WholeGrant: wholeGrant,
	}
}

func TestAWholeGrantRequestIsSentOnlyOnATokenReportingTheWholeGrant(t *testing.T) {
	for _, test := range []struct {
		name  string
		facts SourceFacts
	}{
		{name: "a_token_narrowed_to_named_repositories", facts: SourceFacts{Installation: 42, App: 7}},
		{name: "a_source_reporting_no_facts", facts: SourceFacts{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv := newReceipts(t)
			src := &factsSource{facts: test.facts}
			log := &attemptLog{}
			c := openTestConn(t, Config{WebBaseURL: srv.srv.URL}, withRetries(2), withAttemptHook(log.hook()),
				func(s *Settings) { s.Credential = src })
			_, err := c.Do(Call(t.Context(), "ListInstallationRepos"), inventoryRead(true))
			fe := failureOfErr(t, err)
			if fe.Code != codes.RequestInvalid || fe.Retryable || fe.Source || fe.Dispatch != DispatchUnsent {
				t.Errorf("Do = %s (retryable %t, source %t, dispatch %v), want %s, unsent, not retryable, not the source's", fe.Code, fe.Retryable, fe.Source, fe.Dispatch, codes.RequestInvalid)
			}
			if got := srv.seen(); len(got) != 0 || src.calls.Load() != 1 {
				t.Errorf("the instance saw %d requests after %d Token calls, want none after one", len(got), src.calls.Load())
			}
			checkUnsent(t, c, log)
		})
	}
}

func TestAWholeGrantRequestIsSentOnATokenReportingTheWholeGrant(t *testing.T) {
	srv := newReceipts(t)
	src := &factsSource{facts: SourceFacts{Installation: 42, App: 7, WholeGrant: true}}
	c := openTestConn(t, Config{WebBaseURL: srv.srv.URL}, func(s *Settings) { s.Credential = src })
	if _, err := c.Do(Call(t.Context(), "ListInstallationRepos"), inventoryRead(true)); err != nil {
		t.Fatalf("Do = %v, want answered", err)
	}
	if got := srv.seen(); len(got) != 1 || got[0] != "Bearer installation-token" {
		t.Errorf("the instance saw Authorization %q, want the one bearer", got)
	}
}

func TestARequestNeedingNoWholeGrantIsSentOnANarrowedToken(t *testing.T) {
	srv := newReceipts(t)
	src := &factsSource{facts: SourceFacts{Installation: 42}}
	c := openTestConn(t, Config{WebBaseURL: srv.srv.URL}, func(s *Settings) { s.Credential = src })
	if _, err := c.Do(Call(t.Context(), "ListInstallationRepos"), inventoryRead(false)); err != nil {
		t.Fatalf("Do = %v, want answered", err)
	}
	if got := srv.seen(); len(got) != 1 {
		t.Errorf("the instance saw %d requests, want 1", len(got))
	}
}
