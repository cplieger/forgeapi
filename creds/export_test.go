package creds

import (
	"errors"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// SetRefreshLead moves the refresh lead to d for the rest of the test, so a
// record turns due without the test waiting for its expiry.
func SetRefreshLead(t testing.TB, d time.Duration) {
	t.Helper()
	was := refreshLead.Swap(int64(d))
	t.Cleanup(func() { refreshLead.Store(was) })
}

// SameAnswer fails t where again, a later call's error, does not report the
// answer first reported: everything but Op and RetryAfter is first's, its
// status and figures included. It answers again's *forgeapi.Error.
func SameAnswer(t testing.TB, first, again error) *forgeapi.Error {
	t.Helper()
	was, okFirst := errors.AsType[*forgeapi.Error](first)
	fe, okAgain := errors.AsType[*forgeapi.Error](again)
	if !okFirst || !okAgain {
		t.Errorf("the first call = %v and the repeat = %v, want a *forgeapi.Error each", first, again)
		return &forgeapi.Error{}
	}
	if want, got := reportOf(was), reportOf(fe); got != want {
		t.Errorf("the repeat = %v (%+v), want the first call's answer %+v", again, got, want)
	}
	return fe
}

// reported is what an error reports of its answer, every field but Op and
// RetryAfter, which a repeat states for itself.
type reported struct {
	reset     time.Time
	code      string
	message   string
	pool      string
	diag      string
	family    forgeapi.Family
	kind      forgeapi.ErrorKind
	status    int
	remaining int
	source    bool
	retryable bool
	secondary bool
}

func reportOf(fe *forgeapi.Error) reported {
	return reported{
		reset: fe.Reset, code: fe.Code, message: fe.Message, pool: fe.Pool, diag: fe.DiagID, family: fe.Family, kind: fe.Kind,
		status: fe.Status, remaining: fe.Remaining, source: fe.Source, retryable: fe.Retryable, secondary: fe.Secondary,
	}
}
