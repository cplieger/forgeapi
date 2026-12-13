package connect

import (
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// TestEveryWireEnumNamesTheBasesValues holds each wire enum to every value
// the base answers, spelled as the base spells it.
func TestEveryWireEnumNamesTheBasesValues(t *testing.T) {
	for i := forgeapi.Support(0); i <= forgeapi.SupportNo; i++ {
		if !slices.Contains(Support("").Values(), i.String()) {
			t.Errorf("Support values lack %q", i)
		}
	}
	for i := forgeapi.TokenKind(0); i <= forgeapi.TokenAppInstallation; i++ {
		if !slices.Contains(TokenKind("").Values(), i.String()) {
			t.Errorf("TokenKind values lack %q", i)
		}
	}
	for i := forgeapi.Family(0); i <= forgeapi.FamilyGitea; i++ {
		if !slices.Contains(Family("").Values(), i.String()) {
			t.Errorf("Family values lack %q", i)
		}
	}
	for i := forgeapi.Product(0); i <= forgeapi.ProductForgejo; i++ {
		if !slices.Contains(Product("").Values(), i.String()) {
			t.Errorf("Product values lack %q", i)
		}
	}
	for _, s := range []forgeapi.EvidenceSource{
		forgeapi.EvidenceUnknown, forgeapi.EvidenceDefault, forgeapi.EvidenceMetadata, forgeapi.EvidenceProbe,
		forgeapi.EvidenceResponseBody, forgeapi.EvidenceResponseHeader, forgeapi.EvidenceSwagger, forgeapi.EvidenceVersion,
	} {
		if got := evidenceOf(forgeapi.Evidence{Source: s}).Source; !slices.Contains(EvidenceSource("").Values(), string(got)) {
			t.Errorf("EvidenceSource values lack %q", got)
		}
	}
	for _, k := range []forgeapi.OwnerKind{forgeapi.OwnerUnknown, forgeapi.OwnerUser, forgeapi.OwnerOrg} {
		if !slices.Contains(OwnerKind("").Values(), string(ownerKindOf(k))) {
			t.Errorf("OwnerKind values lack %q", ownerKindOf(k))
		}
	}
	for _, s := range []DeviceState{DevicePolling, DeviceGranted, DeviceSaved, DeviceEnded} {
		if !slices.Contains(DeviceStatus("").Values(), string(deviceStatusOf(s))) {
			t.Errorf("DeviceStatus values lack %q", deviceStatusOf(s))
		}
	}
}
