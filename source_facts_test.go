package forgeapi_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/masked"
)

// ownAcquisition is an Acquisition of a type outside package creds, reporting
// the facts a creds source would.
type ownAcquisition struct{ facts forgeapi.SourceFacts }

func (ownAcquisition) Token() masked.Secret          { return masked.NewSecret("consumer-token") }
func (a ownAcquisition) Facts() forgeapi.SourceFacts { return a.facts }

// acquiringSource is a consumer's Acquirer answering answer from every
// Acquire, counting its Token calls, which the client must never make.
type acquiringSource struct {
	answer forgeapi.Acquisition
	tokens atomic.Int32
}

func (a *acquiringSource) Acquire(context.Context) (forgeapi.Acquisition, error) {
	return a.answer, nil
}

func (a *acquiringSource) Token(context.Context) (string, error) {
	a.tokens.Add(1)
	return "consumer-token", nil
}
func (*acquiringSource) Kind() forgeapi.CredKind   { return forgeapi.CredKindStatic }
func (*acquiringSource) State() forgeapi.CredState { return forgeapi.CredValid }

func TestAnAcquisitionBuiltOutsideCredsIsTheZeroToken(t *testing.T) {
	for name, answer := range map[string]forgeapi.Acquisition{
		"a_type_of_its_own": ownAcquisition{facts: forgeapi.SourceFacts{Identity: "i", Installation: 42, App: 7, WholeGrant: true}},
		"nil":               nil,
	} {
		t.Run(name, func(t *testing.T) {
			src := &acquiringSource{answer: answer}
			r := &tokenRecipient{}
			var quotas []forgeapi.Quota
			var mu sync.Mutex
			hook := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
				mu.Lock()
				defer mu.Unlock()
				quotas = append(quotas, a.Quota)
				return nil
			}})
			client, answers := r.serve(t, src, hook)
			for range 2 {
				_, err := client.Whoami(t.Context())
				fe, ok := errors.AsType[*forgeapi.Error](err)
				if !ok || fe.Code != forgeapi.CodeReconnectRequired || !fe.Source || fe.Status != 0 {
					t.Errorf("Whoami = %v, want %q from the source, Status 0", err, forgeapi.CodeReconnectRequired)
				}
			}
			if got := r.received(); len(got) != 0 {
				t.Errorf("the instance received %q, want nothing", got)
			}
			if n := src.tokens.Load(); n != 0 {
				t.Errorf("the source's Token was called %d times, want 0: an Acquirer is asked through Acquire alone", n)
			}
			for _, ans := range *answers {
				if ans.Result != forgeapi.ResultUnsent || ans.Dispatch != forgeapi.DispatchUnsent {
					t.Errorf("After saw %+v, want each attempt completed unsent", ans)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if len(quotas) != 2 || quotas[1].Kind != forgeapi.QuotaPending {
				t.Errorf("the attempts carried quotas %+v, want two, the second still pending: refused facts join nothing", quotas)
			}
		})
	}
}
