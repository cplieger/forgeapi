package transport

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// TestAReserveHoldIsDeferredNeverRateLimited holds FA §4.9's row for the
// reserve's hold: [codes.KindDeferred] at status zero, retryable, and never
// [codes.KindRateLimited], which only an instance's throttle answers.
func TestAReserveHoldIsDeferredNeverRateLimited(t *testing.T) {
	c := answeringConn(t, "ListPRs", "1", withMutationReserve(1))
	_, err := c.Do(Call(t.Context(), "ListPRs"), &Request{Op: "ListPRs", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/x"})
	checkDeferred(t, err, codes.ReserveHeld)
}

// TestAPollIntervalHoldIsDeferredNeverRateLimited holds the same row for the
// poll interval's hold.
func TestAPollIntervalHoldIsDeferredNeverRateLimited(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Poll-Interval", "60")
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(srv.Close)
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, testOptions())
	const events = "/repos/o/r/events"
	if err := readOp(t, c, "ListEvents", events); err != nil {
		t.Fatalf("Setup: the first read = %v, want nil", err)
	}
	checkDeferred(t, readOp(t, c, "ListEvents", events), codes.PollIntervalHeld)
}

func checkDeferred(t *testing.T, err error, code string) {
	t.Helper()
	var fe *Failure
	if !asError(err, &fe) || fe.Code != code {
		t.Fatalf("the held read = %v, want code %q", err, code)
	}
	if fe.Kind == codes.KindRateLimited || fe.Kind != codes.KindDeferred || fe.Status != 0 || !fe.Retryable {
		t.Errorf("the hold = kind %v, status %d, retryable %t, want %v, 0 and true: no instance throttled it",
			fe.Kind, fe.Status, fe.Retryable, codes.KindDeferred)
	}
	if !IsDeferred(err) || IsThrottled(err) {
		t.Errorf("IsDeferred = %t, IsThrottled = %t, want true and false", IsDeferred(err), IsThrottled(err))
	}
}
