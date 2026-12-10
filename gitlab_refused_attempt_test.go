package forgeapi

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

// gitlabHeldRefusal stands in for a consumer's own refusal type, which the call's error
// reaches through errors.Is alone.
type gitlabHeldRefusal struct{}

func (*gitlabHeldRefusal) Error() string { return "the pool is held" }

var gitlabHeld = &gitlabHeldRefusal{}

// gitlabRefuseFirst is a hook refusing the client's first n attempts, passing
// every other attempt on.
func gitlabRefuseFirst(n int32) Option {
	var refused atomic.Int32
	return WithAttemptHook(AttemptHook{Before: func(context.Context, Attempt) error {
		if refused.Add(1) <= n {
			return gitlabHeld
		}
		return nil
	}})
}

func gitlabCheckRefusedAttempt(t *testing.T, what string, err error) {
	t.Helper()
	var fe *Error
	if !gitlabAsError(err, &fe) || fe.Code != CodeAttemptRefused {
		t.Fatalf("%s = %v, want code %q", what, err, CodeAttemptRefused)
	}
	if !errors.Is(err, gitlabHeld) {
		t.Errorf("%s = %v, which does not reach the hook's own refusal through errors.Is", what, err)
	}
	if _, ok := errors.AsType[*gitlabHeldRefusal](err); ok {
		t.Errorf("%s = %v, which reaches the hook's own refusal through errors.As", what, err)
	}
}

// A refused attempt sent nothing, so no metadata header can arrive: detection
// answers the refusal unchanged rather than an undetected family.
func TestGitLabConnectionCapsAnswersARefusedAttemptUnchanged(t *testing.T) {
	h := gitlabNewHarness(t, map[string]string{gitlabMetadataRoute: `{"version":"17.5.0"}`},
		gitlabRefuseFirst(1))
	_, err := detect(t.Context(), h.client)
	gitlabCheckRefusedAttempt(t, "ConnectionCaps with its metadata read refused", err)
	if n := h.instance.count(); n != 0 {
		t.Errorf("ConnectionCaps with its metadata read refused sent %d request(s), want 0", n)
	}
}
