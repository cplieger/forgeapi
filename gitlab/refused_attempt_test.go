package gitlab

import (
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v4"
)

// heldRefusal stands in for a consumer's own refusal type, which the call's error
// must reach through errors.As.
type heldRefusal struct{}

func (*heldRefusal) Error() string { return "the pool is held" }

// refuseFirst is a hook refusing the first n attempts whose request matches, passing
// every other attempt on.
func refuseFirst(n int32, matches func(*http.Request) bool) forgeapi.Option {
	var refused atomic.Int32
	return forgeapi.WithAttemptObserver(func(next http.RoundTripper) http.RoundTripper {
		return roundTrip(func(r *http.Request) (*http.Response, error) {
			if matches(r) && refused.Add(1) <= n {
				return nil, &heldRefusal{}
			}
			return next.RoundTrip(r)
		})
	})
}

func checkRefusedAttempt(t *testing.T, what string, err error) {
	t.Helper()
	var fe *forgeapi.Error
	if !asForgeError(err, &fe) || fe.Code != forgeapi.CodeAttemptRefused {
		t.Fatalf("%s = %v, want code %q", what, err, forgeapi.CodeAttemptRefused)
	}
	if _, ok := errors.AsType[*heldRefusal](err); !ok {
		t.Errorf("%s = %v, which does not reach the hook's own refusal through errors.As", what, err)
	}
}

// A refused attempt sent nothing, so no metadata header can arrive: detection
// answers the refusal unchanged rather than an undetected family.
func TestConnectionCapsAnswersARefusedAttemptUnchanged(t *testing.T) {
	h := newHarness(t, map[string]string{metadataRoute: `{"version":"17.5.0"}`},
		refuseFirst(1, func(*http.Request) bool { return true }))
	_, err := h.client.ConnectionCaps(t.Context())
	checkRefusedAttempt(t, "ConnectionCaps with its metadata read refused", err)
	if n := h.instance.count(); n != 0 {
		t.Errorf("ConnectionCaps with its metadata read refused sent %d request(s), want 0", n)
	}
}
