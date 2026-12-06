package forgeapi

import (
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
)

// gitlabHeldRefusal stands in for a consumer's own refusal type, which the call's error
// must reach through errors.As.
type gitlabHeldRefusal struct{}

func (*gitlabHeldRefusal) Error() string { return "the pool is held" }

// gitlabRefuseFirst is a hook refusing the first n attempts whose request matches, passing
// every other attempt on.
func gitlabRefuseFirst(n int32, matches func(*http.Request) bool) Option {
	var refused atomic.Int32
	return WithAttemptObserver(func(next http.RoundTripper) http.RoundTripper {
		return gitlabRoundTrip(func(r *http.Request) (*http.Response, error) {
			if matches(r) && refused.Add(1) <= n {
				return nil, &gitlabHeldRefusal{}
			}
			return next.RoundTrip(r)
		})
	})
}

func gitlabCheckRefusedAttempt(t *testing.T, what string, err error) {
	t.Helper()
	var fe *Error
	if !gitlabAsError(err, &fe) || fe.Code != CodeAttemptRefused {
		t.Fatalf("%s = %v, want code %q", what, err, CodeAttemptRefused)
	}
	if _, ok := errors.AsType[*gitlabHeldRefusal](err); !ok {
		t.Errorf("%s = %v, which does not reach the hook's own refusal through errors.As", what, err)
	}
}

// A refused attempt sent nothing, so no metadata header can arrive: detection
// answers the refusal unchanged rather than an undetected family.
func TestGitLabConnectionCapsAnswersARefusedAttemptUnchanged(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{gitlabMetadataRoute: `{"version":"17.5.0"}`},
		gitlabRefuseFirst(1, func(*http.Request) bool { return true }))
	_, err := h.client.ConnectionCaps(t.Context())
	gitlabCheckRefusedAttempt(t, "ConnectionCaps with its metadata read refused", err)
	if n := h.instance.count(); n != 0 {
		t.Errorf("ConnectionCaps with its metadata read refused sent %d request(s), want 0", n)
	}
}
