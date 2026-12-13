package connect

import (
	"fmt"
	"slices"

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
//
//nolint:gocritic // hugeParam: read once per request, as DestinationOf takes it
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

// draftSettings answers data as a record's Settings. The refusal names the
// field and its bounds, never a value, since settings can hold a secret.
func draftSettings(data []byte) (creds.Settings, error) {
	s, err := creds.NewSettings(data)
	if err != nil {
		return creds.Settings{}, fmt.Errorf("%w: settings must be one JSON object of at most 64 KiB whose numbers are integers", ErrDraftInvalid)
	}
	return s, nil
}

// recordInput is what a save's record is built from.
type recordInput struct {
	// secret holds a person's or a device sign-in's credential; nil for a
	// retained save.
	secret *creds.Record
	// loaded is the record the commit read under the key; nil for an absence.
	loaded   *creds.Record
	account  string
	settings creds.Settings
	target   target
	from     provenance
}

// nextRecord builds the record a save writes. A new credential starts a new
// binding. A retained one keeps the loaded record's secret and mark, and its
// binding only where the target is the loaded record's: the store refuses
// any change but Settings under a kept binding, so a retarget is a new one.
func nextRecord(in *recordInput) (creds.Record, error) {
	var src *creds.Record
	switch in.from {
	case fromStore:
		if src = in.loaded; src == nil {
			return creds.Record{}, ErrConnectionChanged
		}
	case fromPerson, fromDevice:
		src = in.secret
	}
	switch {
	case src == nil:
		return creds.Record{}, fmt.Errorf("%w: no credential", ErrDraftInvalid)
	case in.target.grant != [32]byte{} && src.Kind != forgeapi.CredKindAppInstallation:
		return creds.Record{}, fmt.Errorf("%w: an installation grant on a credential that is not an App installation", ErrDraftInvalid)
	case in.from == fromDevice && src.Destination != in.target.dest:
		return creds.Record{}, ErrConnectionChanged
	case in.from == fromStore && in.target.heldBy(src):
		next := *src
		next.Scopes = slices.Clone(next.Scopes)
		next.Settings = in.settings
		return next, nil
	}
	next := in.target.record(src, in.account, in.settings)
	if in.from == fromStore {
		next.Usability = src.Usability
	}
	return next, nil
}

// record answers secret's credential saved for t under a binding the store
// draws.
func (t *target) record(secret *creds.Record, account string, settings creds.Settings) creds.Record {
	return creds.Record{
		Family: t.family, WebBaseURL: t.web, Kind: secret.Kind, Token: secret.Token,
		Issued: secret.Issued, IssuerCreated: secret.IssuerCreated, Expiry: secret.Expiry,
		RefreshToken: secret.RefreshToken, RefreshExpiry: secret.RefreshExpiry,
		ClientID: secret.ClientID, Scopes: slices.Clone(secret.Scopes), Account: account,
		Destination: t.dest, GrantDigest: t.grant, Settings: settings,
	}
}
