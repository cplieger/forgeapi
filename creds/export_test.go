package creds

import (
	"testing"
	"time"
)

// SetRefreshLead moves the refresh lead to d for the rest of the test, so a
// record turns due without the test waiting for its expiry.
func SetRefreshLead(t testing.TB, d time.Duration) {
	t.Helper()
	was := refreshLead.Swap(int64(d))
	t.Cleanup(func() { refreshLead.Store(was) })
}
