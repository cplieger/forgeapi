package forgeapi_test

import (
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// A kind's spelling is what a log line carries, so each member keeps the
// spelling its godoc publishes.
func TestCredKind_String_spells_each_member(t *testing.T) {
	for kind, want := range map[forgeapi.CredKind]string{
		forgeapi.CredKindUnknown:         "unknown",
		forgeapi.CredKindStatic:          "static",
		forgeapi.CredKindRotatingOAuth:   "rotating_oauth",
		forgeapi.CredKindAppInstallation: "app_installation",
		forgeapi.CredKindAppJWT:          "app_jwt",
	} {
		if got := kind.String(); got != want {
			t.Errorf("CredKind(%d).String() = %q, want %q", int(kind), got, want)
		}
	}
}
