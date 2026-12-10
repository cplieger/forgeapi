package transport

import (
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// A capability the product does not serve rides KindUnsupported, so a
// consumer tells it from a local refusal without branching on the code.
func TestACapabilityRefusalIsUnsupported(t *testing.T) {
	c := openTestConn(t, Config{WebBaseURL: "http://forge.example"})
	for _, support := range []Support{SupportNo, SupportUnknown} {
		fe := c.Refuse(t.Context(), "RerunFailedChecks", CapRerunChecks, support, Evidence{})
		if fe.Kind != codes.KindUnsupported || fe.Retryable || fe.Status != 0 {
			t.Errorf("Refuse(%v) = kind %v retryable %v status %d, want %v, false, 0", support, fe.Kind, fe.Retryable, fe.Status, codes.KindUnsupported)
		}
	}
}
