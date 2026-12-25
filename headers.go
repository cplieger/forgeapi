package forgeapi

import (
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/core/masked"
)

// Header is one consumer-set request header on a [Connection]. The Value is a
// literal the consumer supplies, never a key this library resolves, because a
// consumer implementing [CredentialSource] already holds every secret a store could
// give. An empty or malformed Name, or a Value outside net/http's field grammar, is
// refused at connect time with [CodeConnectionInvalid]; a Name in [ReservedHeaders]
// is refused with [CodeHeaderReserved]. Names compare case-insensitively, as HTTP
// does.
type Header struct { //nolint:govet // fieldalignment: a header reads name then value, the declared order api/forgeapi.txt records
	// Name is the header's field name.
	Name string
	// Value is the value to send.
	Value masked.Secret
}

// ReservedHeaders returns the request header names a [Connection] may not set
// through [Connection.Headers]: those this library writes (the credential, the
// proxy credentials, the API-version pin, Accept, Content-Type, User-Agent, the
// read cache's validators), those Go's HTTP stack owns, the idempotency keys on
// which Go's transport resends a request it may have delivered, and the forges'
// own ways in (Cookie, Private-Token and Job-Token authenticate, Sudo
// impersonates), so a header never authenticates. Names compare
// case-insensitively, and each call returns a fresh slice.
func ReservedHeaders() []string { return transport.ReservedHeaders() }
