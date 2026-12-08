package forgeapi

import (
	"strings"
	"testing"
)

// The instance's version read, answered 200 with a body over the 100,000
// element bound (forgeapi design §4.4, §4.12 "failed"), holds VersionFailed
// with the validation's refusal, not retryable, since the same body comes
// again; the next read inside the window sends nothing.
func TestAVersionReadTheValidationRefusesIsHeldFailedForGood(t *testing.T) {
	over := `[` + strings.Repeat(`"x",`, 100_000) + `"x"]`
	t.Run("gitlab", func(t *testing.T) {
		f := newVersionFake(t, gitlabVersionRoute, versionReply{body: over})
		c := gitlabVersionClient(t, f, newVersionClock())
		for i := range 2 {
			_, _, err := c.versions.need(t.Context())
			if fe := heldFailureOf(t, err); fe.Code != CodeValidation || fe.Retryable {
				t.Errorf("need %d = %q, retryable %v, want %q, not retryable", i, fe.Code, fe.Retryable, CodeValidation)
			}
		}
		if _, state := c.versions.held(); state != VersionFailed || f.count() != 1 {
			t.Errorf("state = %v after %d reads, want failed after 1", state, f.count())
		}
	})
	t.Run("ghes", func(t *testing.T) {
		f := newGHESFake(t, versionReply{body: over})
		c := ghesVersionClient(t, f, newVersionClock())
		for i := range 2 {
			_, err := readAboveFloor(t.Context(), c)
			if e := errorOfAnswer(t, err); e.Code != CodeValidation || e.Kind != KindUpstream || e.Retryable {
				t.Errorf("answer %d = %v, want %q, %v, not retryable", i, err, CodeValidation, KindUpstream)
			}
		}
		if state := ghesState(c); state != VersionFailed || f.sent(ghesMetaRoute) != 1 || f.sent(ghesUserRoute) != 0 {
			t.Errorf("Caps().VersionState = %v after %d version reads and %d user reads, want failed after 1 and 0",
				state, f.sent(ghesMetaRoute), f.sent(ghesUserRoute))
		}
	})
}
