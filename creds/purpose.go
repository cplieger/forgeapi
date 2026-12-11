package creds

import (
	"github.com/cplieger/forgeapi/v3"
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

// purposeOf is what a record's field is sealed for: the store's prefix, the
// record's family and web base URL, and the field. A family's spelling and a
// field's never hold "/", so the part between them is the web base URL whole.
// Changing the encoding makes every stored value unopenable.
func purposeOf(family forgeapi.Family, webBase string, f field) sealed.Purpose {
	return sealed.Purpose("forgeapi/creds/" + family.String() + "/" + webBase + "/" + fieldNames[f])
}
