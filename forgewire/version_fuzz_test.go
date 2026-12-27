package forgewire

import "testing"

func FuzzParseVersion_roundtrip(f *testing.F) {
	for _, s := range []string{"0", "1", "9223372036854775807", "9223372036854775808", "", "-1", "+1", "01", "1\n", "\u0661"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		v, err := ParseVersion(s)
		if err != nil {
			return
		}
		if got := v.String(); got != s {
			t.Fatalf("ParseVersion(%q).String() = %q; one version has one text", s, got)
		}
	})
}
