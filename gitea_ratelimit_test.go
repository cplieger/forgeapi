package forgeapi_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// TestGiteaReadLimit runs every Gitea-family rate-limit case through
// ReadLimit and through a client's read of each product's fake answering
// it, and holds the cases to the expectation table: every Gitea and
// Forgejo Throttles row has a case.
func TestGiteaReadLimit(t *testing.T) {
	cases := giteatest.LimitCases()
	for _, p := range []forgeapi.Product{forgeapi.ProductGitea, forgeapi.ProductForgejo} {
		for _, c := range cases {
			t.Run(p.String()+"_"+c.Name, func(t *testing.T) {
				before := time.Now()
				got := forgeapi.ReadLimit(p, c.Status, c.Header, c.Body)
				readsReset(t, got.Reset, before, c.ResetIn)
				got.Reset = time.Time{}
				if got != c.Read {
					t.Errorf("ReadLimit = %+v, want %+v", got, c.Read)
				}
				f := giteatest.New(t, p)
				f.Answer("GET /user", c.Status, c.Header, string(c.Body))
				_, err := f.Client(t, "example-token").Whoami(t.Context())
				fe, ok := errors.AsType[*forgeapi.Error](err)
				if !ok {
					t.Fatalf("Whoami = %v, want a *forgeapi.Error", err)
				}
				if fe.Kind != c.Kind || fe.Status != c.Status || fe.Pool != c.Read.Pool || fe.Remaining != c.Read.Remaining || fe.RetryAfter != c.Read.RetryAfter {
					t.Errorf("Whoami = kind %v status %d pool %q remaining %d retry after %v, want the case's %v, %d, %q, %d, %v",
						fe.Kind, fe.Status, fe.Pool, fe.Remaining, fe.RetryAfter, c.Kind, c.Status, c.Read.Pool, c.Read.Remaining, c.Read.RetryAfter)
				}
			})
		}
	}
	for _, th := range spec.Throttles {
		if th.Product != spec.Gitea && th.Product != spec.Forgejo {
			continue
		}
		if !slices.ContainsFunc(cases, func(c giteatest.LimitCase) bool {
			return c.Status == th.Status && c.Kind == forgeapi.KindRateLimited && (th.Header == "" || c.Header.Get(th.Header) != "")
		}) {
			t.Errorf("no case answers the %s Throttles row %d %q (%s)", th.Product, th.Status, th.Header, th.Says)
		}
	}
}

// readsReset holds a reset read from a window counted from the answer to
// that window after before, and a case with none to the zero time.
func readsReset(t *testing.T, reset, before time.Time, in time.Duration) {
	t.Helper()
	if in == 0 {
		if !reset.IsZero() {
			t.Errorf("ReadLimit's Reset = %v, want the zero time for an answer stating no window", reset)
		}
		return
	}
	if lo, hi := before.Add(in).Truncate(time.Second), time.Now().Add(in+time.Second); reset.Before(lo) || reset.After(hi) {
		t.Errorf("ReadLimit's Reset = %v, want %v after the answer", reset, in)
	}
}
