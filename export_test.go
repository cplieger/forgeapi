package forgeapi

import "testing"

// ResolveList is resolveList for the external tests.
var ResolveList = resolveList

// HandlerWire is handlerWire for the external tests.
type HandlerWire = handlerWire

// FakeInstance is an option a test fake passes to all its clients to be an
// instance of its own, sharing no account and no hold with another fake of
// the process.
func FakeInstance() Option { return linkFakeInstance().(Option) }

// SetDestinationKey keys every Destination this process answers with key until
// t ends, so a test can pin Destination.Digest's vectors.
func SetDestinationKey(t testing.TB, key []byte) {
	t.Helper()
	prev := destinationKey
	destinationKey = key
	t.Cleanup(func() { destinationKey = prev })
}
