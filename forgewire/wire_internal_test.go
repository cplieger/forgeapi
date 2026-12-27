package forgewire

import (
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// spellings answers of(i) for i from 0 to last.
func spellings[T ~int | ~uint8](last T, of func(T) string) []string {
	var out []string
	for i := T(0); i <= last; i++ {
		out = append(out, of(i))
	}
	return out
}

// TestEveryWireEnumNamesTheBasesValues holds each wire enum to the base's
// values both ways: each base value reaches the wire spelled as the base
// spells it, each member is some base value's, and a spelling a later base
// could add reaches the wire as unknown.
func TestEveryWireEnumNamesTheBasesValues(t *testing.T) {
	for _, test := range []struct {
		wire    func(string) string
		name    string
		stray   string
		members []string
		base    []string
	}{
		{
			name: "Support", members: Support("").Values(),
			base:  spellings(forgeapi.SupportNo, forgeapi.Support.String),
			stray: "a_later_member",
			wire:  func(s string) string { return string(enumOf[Support](s)) },
		},
		{
			name: "TokenKind", members: TokenKind("").Values(),
			base:  append(spellings(forgeapi.TokenAppInstallation, forgeapi.TokenKind.String), tokenApp),
			stray: "a_later_member",
			wire:  func(s string) string { return string(enumOf[TokenKind](s)) },
		},
		{
			name: "Family", members: Family("").Values(),
			base:  spellings(forgeapi.FamilyGitea, forgeapi.Family.String),
			stray: "a_later_member",
			wire:  func(s string) string { return string(enumOf[Family](s)) },
		},
		{
			name: "Product", members: Product("").Values(),
			base:  spellings(forgeapi.ProductForgejo, forgeapi.Product.String),
			stray: "a_later_member",
			wire:  func(s string) string { return string(enumOf[Product](s)) },
		},
		{
			name: "EvidenceSource", members: EvidenceSource("").Values(),
			base: []string{
				forgeapi.EvidenceUnknown.String(), forgeapi.EvidenceDefault.String(), forgeapi.EvidenceMetadata.String(),
				forgeapi.EvidenceProbe.String(), forgeapi.EvidenceResponseBody.String(), forgeapi.EvidenceResponseHeader.String(),
				forgeapi.EvidenceSwagger.String(), forgeapi.EvidenceVersion.String(),
			},
			stray: "a-later-step",
			wire: func(s string) string {
				return string(evidenceOf(forgeapi.Evidence{Source: forgeapi.EvidenceSource(s)}).Source)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var reached []string
			for _, s := range test.base {
				got := test.wire(s)
				if got != s {
					t.Errorf("the base's %q reaches the wire as %q", s, got)
				}
				reached = append(reached, got)
			}
			for _, m := range test.members {
				if !slices.Contains(reached, m) {
					t.Errorf("no base value reaches the member %q", m)
				}
			}
			if got := test.wire(test.stray); got != unknown {
				t.Errorf("a spelling the base does not answer today, %q, reaches the wire as %q; want unknown", test.stray, got)
			}
		})
	}
	t.Run("OwnerKind", func(t *testing.T) {
		var reached []string
		for _, k := range []forgeapi.OwnerKind{forgeapi.OwnerUnknown, forgeapi.OwnerUser, forgeapi.OwnerOrg} {
			reached = append(reached, string(ownerKindOf(k)))
		}
		if !slices.Equal(reached, OwnerKind("").Values()) {
			t.Errorf("owner kinds reach %v; want each member once, %v", reached, OwnerKind("").Values())
		}
		if got := ownerKindOf(forgeapi.OwnerOrg + 1); got != unknown {
			t.Errorf("an owner kind the base does not answer today reaches the wire as %q; want unknown", got)
		}
	})
	t.Run("DeviceStatus", func(t *testing.T) {
		var reached []string
		for _, s := range []DeviceState{DevicePolling, DeviceGranted, DeviceSaved, DeviceEnded} {
			reached = append(reached, string(deviceStatusOf(s)))
		}
		if !slices.Equal(reached, DeviceStatus("").Values()) {
			t.Errorf("device states reach %v; want each member once, %v", reached, DeviceStatus("").Values())
		}
	})
}
