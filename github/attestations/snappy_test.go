package attestations

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

// Expected values: the format's own description
// (https://github.com/google/snappy/blob/main/format_description.txt), and
// the bundle GitHub's file store answered on 28 December 2026 for
// gh_*_linux_amd64.tar.gz of cli/cli's release, unpacked by
// another decoder (https://pypi.org/project/cramjam/).

const unpackedSum = "3aed5d617c927fa0bc2034a676ec1e9c7b2c46e996a36f0626c7620faa5dbab1"

func TestUnsnappyReadsAStoredBundle(t *testing.T) {
	packed, err := os.ReadFile("testdata/bundle.json.sn")
	if err != nil {
		t.Fatal(err)
	}
	got, err := unsnappy(packed, maxStored)
	if sum := sha256.Sum256(got); err != nil || hex.EncodeToString(sum[:]) != unpackedSum {
		t.Errorf("unsnappy = %d bytes with SHA-256 %x, %v, want %s", len(got), sum, err, unpackedSum)
	}
}

func TestUnsnappyReadsEachElement(t *testing.T) {
	long := strings.Repeat("x", 300)
	for _, tc := range []struct{ name, src, want string }{
		{"nothing", "\x00", ""},
		{"a short literal", "\x03\x08abc", "abc"},
		{"a literal with a one-byte length", "\x3d\xf0\x3c" + long[:61], long[:61]},
		{"a literal with a two-byte length", "\xac\x02\xf4\x2b\x01" + long, long},
		{"a literal with a three-byte length", "\x03\xf8\x02\x00\x00abc", "abc"},
		{"a literal with a four-byte length", "\x03\xfc\x02\x00\x00\x00abc", "abc"},
		{"a copy with a one-byte offset", "\x08\x0cabcd\x01\x04", "abcdabcd"},
		{"a copy with a two-byte offset", "\x06\x08abc\x0a\x03\x00", "abcabc"},
		{"a copy with a four-byte offset", "\x06\x08abc\x0b\x03\x00\x00\x00", "abcabc"},
		{"a copy that reads what it writes", "\x09\x00a\x1e\x01\x00", "aaaaaaaaa"},
		{"a one-byte offset past 255", "\xb0\x02\xf4\x2b\x01" + "abcd" + long[:296] + "\x21\x2c", "abcd" + long[:296] + "abcd"},
	} {
		if got, err := unsnappy([]byte(tc.src), 1<<10); err != nil || string(got) != tc.want {
			t.Errorf("%s: unsnappy = (%q, %v), want %q", tc.name, got, err, tc.want)
		}
	}
}

func TestUnsnappyRefusesWhatIsNoWholeBlock(t *testing.T) {
	for name, src := range map[string]string{
		"no length":                      "",
		"a length that never ends":       "\xff\xff",
		"a length past the bound":        "\x81\x08\xf4\x00\x04" + strings.Repeat("x", 1025),
		"a length past 64 bits":          "\xff\xff\xff\xff\xff\xff\xff\xff\xff\xff\x01",
		"less than its length":           "\x04\x08abc",
		"more than its length":           "\x02\x08abc",
		"a literal cut short":            "\x03\x08ab",
		"a literal's length cut short":   "\x03\xf4\x02",
		"a literal of four gigabytes":    "\x03\xfc\xff\xff\xff\xffabc",
		"a copy cut short":               "\x06\x08abc\x0a\x03",
		"a copy from nowhere":            "\x06\x08abc\x0a\x00\x00",
		"a copy from before the content": "\x06\x08abc\x0a\x04\x00",
		"a copy past its length":         "\x05\x08abc\x0a\x03\x00",
	} {
		if got, err := unsnappy([]byte(src), 1<<10); err == nil {
			t.Errorf("%s: unsnappy = %q, want an error", name, got)
		}
	}
}

func FuzzUnsnappy(f *testing.F) {
	f.Add([]byte("\x08\x0cabcd\x01\x04"))
	f.Add([]byte("\x09\x00a\x1e\x01\x00"))
	f.Add([]byte("\x03\xf4\x02"))
	f.Fuzz(func(t *testing.T, src []byte) {
		const limit = 1 << 16
		got, err := unsnappy(src, limit)
		if err != nil {
			return
		}
		if len(got) > limit || len(got) > 32*len(src) {
			t.Fatalf("%d bytes unpacked to %d, past what the format or the bound allows", len(src), len(got))
		}
		if again, err := unsnappy(append(bytes.Clone(src), 0, 'x'), limit); err == nil {
			t.Fatalf("a literal past the stated length answered %d bytes", len(again))
		}
	})
}
