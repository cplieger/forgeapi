package forgewire

import (
	"errors"
	"testing"

	"github.com/cplieger/forgeapi/v3/creds"
)

func TestVersionTextRoundTrips(t *testing.T) {
	for _, n := range []int64{0, 1, 42, 1<<63 - 1} {
		v := VersionOf(n)
		b, err := v.MarshalText()
		if err != nil || string(b) != v.String() {
			t.Errorf("MarshalText of %d = %q, %v; want %q", n, b, err, v.String())
		}
		var back Version
		if err := back.UnmarshalText(b); err != nil || back != v {
			t.Errorf("UnmarshalText(%q) = %v, %v; want %v", b, back, err, v)
		}
		if lo, hi := v.Bytes(); len(b) < lo || len(b) > hi {
			t.Errorf("%q has %d bytes; want %d to %d", b, len(b), lo, hi)
		}
	}
}

func TestParseVersionTakesOneSpelling(t *testing.T) {
	for name, s := range map[string]string{
		"empty": "", "a sign": "+1", "below zero": "-1", "a leading zero": "01", "a space": " 1", "a line break": "1\n",
		"past an int64": "9223372036854775808", "text": "abc", "another base": "0x1",
	} {
		t.Run(name, func(t *testing.T) {
			if v, err := ParseVersion(s); !errors.Is(err, ErrVersionInvalid) || v != (Version{}) {
				t.Errorf("ParseVersion(%q) = %v, %v; want ErrVersionInvalid", s, v, err)
			}
		})
	}
}

func TestVersionFollowsTheRow(t *testing.T) {
	a := testStore(t)
	c := mustConnector(t, a)
	if v, ok, err := c.Version(t.Context(), "k"); ok || err != nil || v != (Version{}) {
		t.Errorf("Version of no row = %v, %v, %v; want none", v, ok, err)
	}
	made := saveToken(t, a, "k", githubConn, nil, "ghp_one")
	if v := mustVersion(t, c, "k"); v != VersionOf(made.Binding) {
		t.Errorf("Version = %v; want the row's binding %d", v, made.Binding)
	}
	a.Put("k", creds.Stored{Binding: made.Binding})
	if v := mustVersion(t, c, "k"); v != VersionOf(made.Binding) {
		t.Errorf("Version of a row that does not open = %v; want its binding %d", v, made.Binding)
	}
	a.setLoadErr(errStoreFault)
	if _, _, err := c.Version(t.Context(), "k"); !errors.Is(err, errStoreFault) {
		t.Errorf("Version over a store that does not read = %v; want its error", err)
	}
}
