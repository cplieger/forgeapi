package forgeapi

import "testing"

// ResolveList is resolveList for the external tests.
var ResolveList = resolveList

// SetDestinationKey keys every Destination this process answers with key until
// t ends, so a test can pin Destination.Digest's vectors.
func SetDestinationKey(t testing.TB, key []byte) {
	t.Helper()
	prev := destinationKey
	destinationKey = key
	t.Cleanup(func() { destinationKey = prev })
}
