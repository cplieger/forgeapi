package connect

import (
	"fmt"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// provenance is where a save's credential comes from.
type provenance uint8

const (
	// fromPerson is a credential the person supplies with the draft.
	fromPerson provenance = iota + 1
	// fromStore is the saved connection's own credential, kept in custody.
	fromStore
	// fromDevice is the record a device sign-in granted.
	fromDevice
)

// target is where a draft's credential goes, in the forms a record stores.
type target struct {
	web    string
	family forgeapi.Family
	dest   creds.DestinationDigest
	// live is the destination's Digest: a ticket carries it, because a
	// DestinationDigest has no byte form, and it compares only within this
	// process.
	live [32]byte
	// grant is creds.DigestGrant of an App installation's selector and grant,
	// and zero for every other kind.
	grant [32]byte
}

// targetOf answers conn's target under opts, or the refusal
// [forgeapi.DestinationOf] gives. conn's Family must be known, since a
// record names its family.
func targetOf(conn forgeapi.Connection, opts []forgeapi.Option, grant [32]byte) (target, error) {
	if conn.Family == forgeapi.FamilyUnknown {
		return target{}, fmt.Errorf("%w: no family", ErrDraftInvalid)
	}
	d, err := forgeapi.DestinationOf(conn, opts...)
	if err != nil {
		return target{}, err
	}
	dest, err := creds.DigestDestination(conn, opts...)
	if err != nil {
		return target{}, err
	}
	return target{family: conn.Family, web: d.Web(), dest: dest, live: d.Digest(), grant: grant}, nil
}

// heldBy reports whether rec is saved for t: the same family, destination
// and grant. A retained credential sent anywhere else is a retarget.
func (t *target) heldBy(rec *creds.Record) bool {
	return rec.Family == t.family && rec.Destination == t.dest && rec.GrantDigest == t.grant
}
