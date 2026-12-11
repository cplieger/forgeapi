package creds

import (
	"crypto/sha256"
	"strconv"
)

// identityStored labels a stored source's identity, so no other source's
// inputs hash alike. Changing it ends every client of a stored source at its
// next acquisition.
const identityStored = "forgeapi/creds/stored"

// storedIdentity is the identity a stored source vouches to its client: the
// store's scope, the key, the binding and the destination, each
// length-prefixed after the label. Two stores, or one store opened again
// without a floor, have different scopes, so equal identities mean one
// credential lineage at one destination.
func storedIdentity(scope [16]byte, key string, binding uint64, destination [32]byte) string {
	h := sha256.New()
	writeField(h, identityStored)
	writeField(h, string(scope[:]))
	writeField(h, key)
	writeField(h, strconv.FormatUint(binding, 10))
	writeField(h, string(destination[:]))
	return string(h.Sum(nil))
}
