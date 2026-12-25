// Package leaktest looks for a secret in what a test printed.
package leaktest

import (
	"encoding/base64"
	"encoding/hex"
	"net/url"
	"strconv"
	"strings"
)

// Leak reports whether got holds secret, as it is or the way it is written in
// JSON, an address, base64 or hexadecimal.
func Leak(got, secret string) bool {
	raw := []byte(secret)
	for _, form := range []string{
		secret, strings.Trim(strconv.Quote(secret), `"`), url.QueryEscape(secret), hex.EncodeToString(raw),
		base64.RawStdEncoding.EncodeToString(raw), base64.RawURLEncoding.EncodeToString(raw),
	} {
		if strings.Contains(got, form) {
			return true
		}
	}
	return false
}
