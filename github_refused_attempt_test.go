package forgeapi

import (
	"errors"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
)

// githubHeldRefusal stands in for a consumer's own refusal type, which the call's error
// must reach through errors.As.
type githubHeldRefusal struct{}

func (*githubHeldRefusal) Error() string { return "the pool is held" }

// githubRefuseFirst is a hook refusing the first n attempts whose request matches, passing
// every other attempt on.
func githubRefuseFirst(n int32, matches func(*http.Request) bool) Option {
	var refused atomic.Int32
	return WithAttemptObserver(func(next http.RoundTripper) http.RoundTripper {
		return githubRoundTrip(func(r *http.Request) (*http.Response, error) {
			if matches(r) && refused.Add(1) <= n {
				return nil, &githubHeldRefusal{}
			}
			return next.RoundTrip(r)
		})
	})
}

func githubEveryRequest(*http.Request) bool { return true }

type githubRoundTrip func(*http.Request) (*http.Response, error)

func (f githubRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func githubCheckRefusedAttempt(t *testing.T, what string, err error) {
	t.Helper()
	var fe *Error
	if !githubAsError(err, &fe) || fe.Code != CodeAttemptRefused {
		t.Fatalf("%s = %v, want code %q", what, err, CodeAttemptRefused)
	}
	if _, ok := errors.AsType[*githubHeldRefusal](err); !ok {
		t.Errorf("%s = %v, which does not reach the hook's own refusal through errors.As", what, err)
	}
}

// A refused attempt sent nothing, so no witness can arrive: detection answers the
// refusal unchanged rather than an undetected family.
func TestGitHubConnectionCapsAnswersARefusedAttemptUnchanged(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubMetaRoute: `{}`, githubVersionsRoute: githubServedVersions}, githubRefuseFirst(1, githubEveryRequest))
	githubWithWitness(h.instance)
	_, err := h.client.ConnectionCaps(t.Context())
	githubCheckRefusedAttempt(t, "ConnectionCaps with its metadata read refused", err)
	if n := h.instance.count(); n != 0 {
		t.Errorf("ConnectionCaps with its metadata read refused sent %d request(s), want 0", n)
	}
}

// A refused version-set read asked the instance nothing, so setup answers the refusal
// and holds no verdict; the next call asks again and holds the pin the set states.
func TestGitHubConnectionCapsAnswersARefusedVersionsReadAndAsksAgain(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubMetaRoute: `{}`, githubVersionsRoute: githubServedVersions},
		githubRefuseFirst(1, func(r *http.Request) bool { return r.URL.Path == "/api/v3"+githubVersionsPath }))
	githubWithWitness(h.instance)
	_, err := h.client.ConnectionCaps(t.Context())
	githubCheckRefusedAttempt(t, "ConnectionCaps with its version-set read refused", err)
	if _, err := h.client.ConnectionCaps(t.Context()); err != nil {
		t.Fatalf("ConnectionCaps after the refusal = %v, want the capabilities", err)
	}
	if got := h.instance.arrived(); !slices.Contains(got, githubVersionsRoute) {
		t.Errorf("ConnectionCaps after the refusal reached %v, want the version set read again", got)
	}
	if !h.driver.sendsPin() {
		t.Error("the connection holds no pin after the version set answered the pinned version, want it held")
	}
}

// A connection at its mutation reserve has the version-set read deferred: setup
// answers the deferral rather than holding no pin for the connection's life.
func TestGitHubConnectionCapsAnswersADeferredVersionsRead(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubMetaRoute: `{}`, githubVersionsRoute: githubServedVersions})
	githubWithWitness(h.instance)
	for _, pair := range [][2]string{{"X-RateLimit-Resource", "core"}, {"X-RateLimit-Remaining", "10"}, {"X-RateLimit-Limit", "5000"}, {"X-RateLimit-Reset", "4102444800"}} {
		h.instance.answerHeader(pair[0], pair[1])
	}
	_, err := h.client.ConnectionCaps(t.Context())
	var fe *Error
	if !githubAsError(err, &fe) || fe.Kind != KindRateLimited || fe.Status != 0 || fe.Pool != "core" {
		t.Fatalf("ConnectionCaps with its pool at the reserve = %v, want the governor's deferral of the core pool", err)
	}
	if got := h.instance.arrived(); slices.Contains(got, githubVersionsRoute) {
		t.Errorf("ConnectionCaps at the reserve reached %v, want the version set held back", got)
	}
}

// A metadata read deferred before any witness arrived asked nothing either, so the
// deferral is answered, never an undetected family.
func TestGitHubConnectionCapsAnswersADeferredMetadataRead(t *testing.T) {
	h := githubNewHarness(t, map[string]string{githubMetaRoute: `{}`})
	for _, pair := range [][2]string{{"X-RateLimit-Resource", "core"}, {"X-RateLimit-Remaining", "10"}, {"X-RateLimit-Limit", "5000"}, {"X-RateLimit-Reset", "4102444800"}} {
		h.instance.answerHeader(pair[0], pair[1])
	}
	var fe *Error
	if _, err := h.client.ConnectionCaps(t.Context()); !githubAsError(err, &fe) || fe.Code != CodeFamilyUndetected {
		t.Fatalf("Setup: ConnectionCaps over an answer with no witness = %v, want code %q", err, CodeFamilyUndetected)
	}
	_, err := h.client.ConnectionCaps(t.Context())
	if !githubAsError(err, &fe) || fe.Kind != KindRateLimited || fe.Status != 0 || fe.Code != "" {
		t.Errorf("ConnectionCaps with its pool at the reserve = %v, want the governor's deferral", err)
	}
}
