package forgeapi_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// TestGitLabReadLimit runs every GitLab rate-limit case through ReadLimit
// and through a client's read of the fake answering it, and holds the
// cases to the expectation table: every GitLab Throttles row has a case.
func TestGitLabReadLimit(t *testing.T) {
	cases := gitlabtest.LimitCases(time.Now())
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			if got := forgeapi.ReadLimit(forgeapi.ProductGitLab, c.Status, c.Header, c.Body); got != c.Read {
				t.Errorf("ReadLimit = %+v, want %+v", got, c.Read)
			}
			f := gitlabtest.New(t)
			f.Answer("GET /user", c.Status, c.Header, string(c.Body))
			_, err := f.Client(t, "glpat-example").Whoami(t.Context())
			fe, ok := errors.AsType[*forgeapi.Error](err)
			if !ok {
				t.Fatalf("Whoami = %v, want a *forgeapi.Error", err)
			}
			if fe.Kind != c.Kind || fe.Status != c.Status || fe.Pool != c.Read.Pool || fe.Remaining != c.Read.Remaining ||
				!fe.Reset.Equal(c.Read.Reset) || fe.RetryAfter != c.Read.RetryAfter {
				t.Errorf("Whoami = kind %v status %d pool %q remaining %d reset %v retry after %v, want the case's %v, %d, %q, %d, %v, %v",
					fe.Kind, fe.Status, fe.Pool, fe.Remaining, fe.Reset, fe.RetryAfter,
					c.Kind, c.Status, c.Read.Pool, c.Read.Remaining, c.Read.Reset, c.Read.RetryAfter)
			}
		})
	}
	for _, th := range spec.Throttles {
		if th.Product != spec.GitLab {
			continue
		}
		if !slices.ContainsFunc(cases, func(c gitlabtest.LimitCase) bool {
			return c.Status == th.Status && c.Kind == forgeapi.KindRateLimited && (th.Header == "" || c.Header.Get(th.Header) != "")
		}) {
			t.Errorf("no case answers the Throttles row %d %q (%s)", th.Status, th.Header, th.Says)
		}
	}
}
