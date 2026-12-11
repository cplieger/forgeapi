package creds

import (
	"encoding/hex"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// TestDigestDestinationIsTheStoredForm pins the value against the stored
// form's vector, computed from its encoding with the containment unkeyed, so
// a digest under the process's own key would fail it.
func TestDigestDestinationIsTheStoredForm(t *testing.T) {
	d, err := DigestDestination(forgeapi.Connection{WebBaseURL: "https://forge.example.com", APIBaseURL: "https://forge.example.com/api/v1"})
	if err != nil {
		t.Fatalf("DigestDestination = %v", err)
	}
	const want = "bf6244ccd05adaa23cc54ba79517915f8c52c6d99fec9c5726fd736c87fb0baa"
	if got := hex.EncodeToString(d.sum[:]); got != want {
		t.Errorf("DigestDestination = %s, want %s", got, want)
	}
}
