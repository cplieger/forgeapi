package transport

import "github.com/cplieger/go/core/link"

// The ASCII-only case rule every value from outside is folded and compared
// under, core/link's, which the packages outside internal/ reach here because
// they name no dependency. Unicode case folding reads some non-ASCII letters
// as ASCII ones (U+0130 as "i", U+212A as "k", U+017F as "s"), so a homograph
// of a forge's host or login would compare equal to it; under this rule it
// never does.

// ASCIIHost reports whether host is ASCII, the one form a host from outside
// is matched in; an internationalized host is named by its punycode form.
func ASCIIHost(host string) bool {
	for i := range len(host) {
		if host[i] >= 0x80 {
			return false
		}
	}
	return true
}

// FoldASCII is s with its ASCII letters lowercased and every other byte kept.
func FoldASCII(s string) string { return link.Lower(s) }

// EqualASCIIFold reports whether a and b are equal under [FoldASCII].
func EqualASCIIFold(a, b string) bool { return link.SameHost(a, b) }
