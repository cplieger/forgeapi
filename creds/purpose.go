package creds

import (
	"strconv"

	"github.com/cplieger/go/sealed/v2"
)

// field is one secret-bearing member of a stored record, each sealed on its
// own so a value cannot be moved into another member and open there.
type field int

const (
	fieldToken field = iota
	fieldRefreshToken
	fieldDestination
	fieldSettings
	fieldCount
)

// fieldNames spell each field in the file and in its purpose. Changing one
// makes every value sealed under it unopenable.
var fieldNames = [fieldCount]string{"token", "refresh_token", "destination", "settings"}

// purposeOf is what field f of rec, stored at key in the store whose id is
// store, is sealed for: the store's prefix, the record's family and the
// field, then the store id in base64url, its web base URL, key and Binding,
// each as its byte length in decimal, a colon and its bytes. A family's
// spelling and a field's never hold "/", so no two part lists share a
// purpose. Changing the encoding makes every stored value unopenable.
func purposeOf(store [storeIDBytes]byte, key string, rec *Record, f field) sealed.Purpose {
	return sealed.Purpose("forgeapi/creds/" + rec.Family.String() + "/" + fieldNames[f] + "/" +
		lengthPrefixed(b64.EncodeToString(store[:])) + lengthPrefixed(rec.WebBaseURL) + lengthPrefixed(key) +
		lengthPrefixed(strconv.FormatUint(rec.Binding, 10)))
}

func lengthPrefixed(s string) string { return strconv.Itoa(len(s)) + ":" + s }
