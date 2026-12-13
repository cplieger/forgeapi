package gitcred

import "testing"

func TestABaseWithANonASCIIHostNamesNoOrigin(t *testing.T) {
	for _, raw := range []string{"https://g\u0130thub.com", "https://bitbuc\u212Aet.org", "https://\u017Fr.ht"} {
		if b, ok := baseOf(raw); ok {
			t.Errorf("baseOf(%q) = (%+v, true), want false", raw, b)
		}
	}
}
