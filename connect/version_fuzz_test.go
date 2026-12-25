package connect

import "testing"

func FuzzParseVersion_roundtrip(f *testing.F) {
	f.Add(Version{scope: [16]byte{1}, binding: 1, settingsRevision: 1}.String())
	f.Add(Version{binding: 1<<64 - 1, settingsRevision: 2}.String())
	f.Add("")
	f.Add("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	f.Add("AQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAF")
	f.Add("00000000000000000000000000000000000000\r00000")
	f.Add("000000000000000000000000000000\n\n\n\n\n\n\n000000")
	f.Fuzz(func(t *testing.T, s string) {
		v, err := ParseVersion(s)
		if err != nil {
			return
		}
		if got := v.String(); got != s {
			t.Fatalf("ParseVersion(%q).String() = %q; one version has one text", s, got)
		}
		b, err := v.MarshalText()
		if err != nil {
			t.Fatalf("MarshalText of a parsed version = %v", err)
		}
		var back Version
		if err := back.UnmarshalText(b); err != nil || back != v {
			t.Fatalf("UnmarshalText(MarshalText) = %v, %v; want %v", back, err, v)
		}
	})
}
