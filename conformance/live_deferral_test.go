package conformance

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// refusingWire answers no request, so a client opened over it is one that
// has sent nothing.
type refusingWire struct{}

func (refusingWire) RoundTrip(r *http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("the test's wire sends nothing: %s %s", r.Method, r.URL)
}

// A live case failing on a deferral ends its message with the figures the
// library held the read against, the error's own and every pool the client
// reports, since nothing was sent and the log holds no answer to read them
// from. Any other error adds nothing.
func TestALiveDeferralNamesThePoolItWasHeldAgainst(t *testing.T) {
	reset := time.Date(2026, 12, 13, 19, 0, 0, 0, time.UTC)
	held := &forgeapi.Error{Code: forgeapi.CodeReserveHeld, Kind: forgeapi.KindDeferred, Pool: "core", Remaining: 9, Reset: reset, RetryAfter: 90 * time.Second}
	wrapped := fmt.Errorf("listing: %w", &forgeapi.Error{Code: forgeapi.CodePollIntervalHeld, Kind: forgeapi.KindDeferred, Pool: "core", RetryAfter: time.Minute})
	client, err := forgeapi.Open(t.Context(), forgeapi.Connection{WebBaseURL: "https://github.com", Anonymous: true}, forgeapi.WithWireTransport(refusingWire{}))
	if err != nil {
		t.Fatalf("Setup: opening a client on github.com that sends nothing: %v", err)
	}
	for _, test := range []struct {
		err    error
		client *forgeapi.Client
		name   string
		want   []string
	}{
		{name: "reserve_held_with_no_client", err: held, want: []string{`; deferred against pool "core" at 9 remaining, reset 2026-12-13T19:00:00Z, retry after 1m30s`}},
		{name: "poll_interval_held_with_a_client", err: wrapped, client: client, want: []string{`pool "core" at 0 remaining`, "retry after 1m0s", "; pools none reported"}},
		{name: "not_a_deferral", err: &forgeapi.Error{Code: forgeapi.CodeGone, Kind: forgeapi.KindNotFound}, client: client},
		{name: "no_error", client: client},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := deferral(test.err, test.client)
			if len(test.want) == 0 && got != "" {
				t.Errorf("deferral(%v) = %q, want empty: only a deferral sends nothing", test.err, got)
			}
			for _, w := range test.want {
				if !strings.Contains(got, w) {
					t.Errorf("deferral(%v) = %q, want it to hold %q", test.err, got, w)
				}
			}
		})
	}
}
