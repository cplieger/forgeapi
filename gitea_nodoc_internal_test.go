package forgeapi

import (
	"errors"
	"net/http"
	"slices"
	"testing"
)

// A connection holding no version, on an instance serving no API document,
// answers the lock and the re-run unknown and refuses both before any write.
func TestAGiteaFamilyWithNoDocumentAndNoVersionRefusesTheLockAndTheRerun(t *testing.T) {
	h := giteaNewAnsweringHarness(t, http.StatusNotFound, nil, `{"message":"Not Found"}`)
	h.driver.mu.Lock()
	h.driver.forgejo, h.driver.product = true, ProductForgejo
	h.driver.mu.Unlock()
	if version, _ := h.driver.versions.held(); version != "" {
		t.Fatalf("Setup: the connection holds version %q, want none", version)
	}
	writes := map[ConnectionCap]error{
		CapLockIssues:  h.client.LockIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7}, IssueLock{Reason: LockResolved}),
		CapRerunChecks: h.client.RerunFailedRun(t.Context(), giteaTestRef(), RunRef{ID: 5}),
	}
	for capability, err := range writes {
		fe, ok := errors.AsType[*Error](err)
		if !ok || fe.Code != CodeCapabilityUnsupported || fe.Capability != capability {
			t.Errorf("the %s write = %v, want %s on it", capability, err, CodeCapabilityUnsupported)
		}
		if s, ev := h.client.Caps().Support(capability); s != SupportUnknown {
			t.Errorf("Caps()[%s] = %v, %+v, want unknown", capability, s, ev)
		}
	}
	if sent := h.instance.arrived(); !slices.Equal(sent, []string{giteaSwaggerRoute}) {
		t.Errorf("the writes sent %v, want the one document read alone", sent)
	}
}
