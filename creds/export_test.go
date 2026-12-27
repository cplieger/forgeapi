package creds

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"sync/atomic"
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

// setRefreshRetry moves the wait between two refreshes to d for the rest of
// the test.
func setRefreshRetry(t testing.TB, d time.Duration) {
	t.Helper()
	was := refreshRetry.Swap(int64(d))
	t.Cleanup(func() { refreshRetry.Store(was) })
}

var mounts atomic.Int64

// FakeMount is a mount path no other fake server of the process has. A
// fake's connections name it in their web base, so each fake is an instance
// of its own: accounts are process-wide and keyed by instance, and a later
// fake on a closed fake's recycled port must not share its holds.
func FakeMount() string { return "/fake" + strconv.FormatInt(mounts.Add(1), 10) }

// SameAnswer fails t where again, a later call's error, does not report the
// answer first reported: every field but Op and RetryAfter is first's, its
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
	if !slices.Equal(fe.Needs, was.Needs) || !slices.Equal(fe.Evidence.Needs, was.Evidence.Needs) {
		t.Errorf("the repeat's needs = %q and %q, want the first call's %q and %q", fe.Needs, fe.Evidence.Needs, was.Needs, was.Evidence.Needs)
	}
	if !reflect.DeepEqual(fe.Moved, was.Moved) {
		t.Errorf("the repeat's move = %+v, want the first call's %+v", fe.Moved, was.Moved)
	}
	if !errors.Is(fe.Refusal, was.Refusal) {
		t.Errorf("the repeat's refusal = %v, want the first call's %v", fe.Refusal, was.Refusal)
	}
	return fe
}

// reported is the comparable part of what an error reports of its answer:
// every field but Op and RetryAfter, which a repeat states for itself, and
// Needs, Evidence.Needs, Moved and Refusal, which SameAnswer compares apart.
type reported struct {
	reset      time.Time
	code       string
	message    string
	pool       string
	diag       string
	capability forgeapi.ConnectionCap
	evidence   forgeapi.EvidenceSource
	detail     string
	floor      string
	family     forgeapi.Family
	kind       forgeapi.ErrorKind
	status     int
	remaining  int
	source     bool
	retryable  bool
	secondary  bool
}

func reportOf(fe *forgeapi.Error) reported {
	return reported{
		reset: fe.Reset, code: fe.Code, message: fe.Message, pool: fe.Pool, diag: fe.DiagID, family: fe.Family, kind: fe.Kind,
		status: fe.Status, remaining: fe.Remaining, source: fe.Source, retryable: fe.Retryable, secondary: fe.Secondary,
		capability: fe.Capability, evidence: fe.Evidence.Source, detail: fe.Evidence.Detail, floor: fe.Evidence.Floor,
	}
}
