package connect

import (
	"crypto/hmac"
	"encoding/binary"
	"fmt"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/sealed/v2"
)

// ticketTTL is how long a check's ticket opens: a device grant's ceiling, so
// a check of a device sign-in's record outlives no grant.
const ticketTTL = 15 * time.Minute

const ticketPurpose sealed.Purpose = "github.com/cplieger/forgeapi/connect check ticket"

// ticketFormat leads every ticket payload, so a change of layout refuses the
// tickets sealed before it.
const ticketFormat = 1

// ticketLen is the payload's fixed length: the format, provenance, kind and
// presence bytes, four 8-byte counters, the 16-byte scope and seven digests.
const ticketLen = 4 + 4*8 + 16 + 7*32

// ticket is what a check binds for the save that follows it.
type ticket struct {
	expected expectation
	// expires is the Unix second the ticket stops opening.
	expires int64
	who     [32]byte
	dest    [32]byte
	cred    [32]byte
	// stored fingerprints the saved secret a kept credential's check read;
	// zero for a supplied credential.
	stored [32]byte
	grant  [32]byte
	probe  [32]byte
	kept   [32]byte
	scope  [16]byte
	from   provenance
	kind   forgeapi.CredKind
}

// expectation is the entry a check read under its key: a record's binding
// and settings revision, or an absence's AbsentAt.
type expectation struct {
	binding          uint64
	settingsRevision uint64
	absentAt         uint64
	present          bool
}

// expectationOf answers e's expectation.
//
//nolint:gocritic // hugeParam: an entry by value matches the creds API it reads
func expectationOf(e creds.Entry) expectation {
	if !e.Present {
		return expectation{absentAt: e.AbsentAt}
	}
	return expectation{binding: e.Record.Binding, settingsRevision: e.Record.SettingsRevision, present: true}
}

// holds reports whether e, read in scope, is the entry t expected: the same
// record, refreshed or not, or the same absence.
//
//nolint:gocritic // hugeParam: an entry by value matches the creds API it reads
func (t *ticket) holds(scope [16]byte, e creds.Entry) bool {
	return t.scope == scope && expectationOf(e) == t.expected
}

// expired reports whether now is at or past t's expiry.
func (t *ticket) expired(now time.Time) bool {
	return now.Unix() >= t.expires
}

// encode answers t's payload.
func (t *ticket) encode() []byte {
	b := make([]byte, 0, ticketLen)
	present := byte(0)
	if t.expected.present {
		present = 1
	}
	b = append(b, ticketFormat, byte(t.from), byte(t.kind), present) //nolint:gosec // G115: CredKind's members are 0 to 4
	b = binary.BigEndian.AppendUint64(b, t.expected.binding)
	b = binary.BigEndian.AppendUint64(b, t.expected.settingsRevision)
	b = binary.BigEndian.AppendUint64(b, t.expected.absentAt)
	b = binary.BigEndian.AppendUint64(b, uint64(t.expires)) //nolint:gosec // G115: decodeTicket reads it back as the same int64
	b = append(b, t.scope[:]...)
	for _, d := range []*[32]byte{&t.who, &t.dest, &t.cred, &t.stored, &t.grant, &t.probe, &t.kept} {
		b = append(b, d[:]...)
	}
	return b
}

// decodeTicket reads [ticket.encode]'s payload, false for any other bytes.
func decodeTicket(b []byte) (ticket, bool) {
	if len(b) != ticketLen || b[0] != ticketFormat || b[1] < byte(fromPerson) || b[1] > byte(fromDevice) || b[3] > 1 {
		return ticket{}, false
	}
	t := ticket{from: provenance(b[1]), kind: forgeapi.CredKind(b[2])}
	t.expected = expectation{
		present:          b[3] == 1,
		binding:          binary.BigEndian.Uint64(b[4:]),
		settingsRevision: binary.BigEndian.Uint64(b[12:]),
		absentAt:         binary.BigEndian.Uint64(b[20:]),
	}
	t.expires = int64(binary.BigEndian.Uint64(b[28:])) //nolint:gosec // G115: encode wrote an int64
	b = b[36:]
	copy(t.scope[:], b[:16])
	b = b[16:]
	for _, d := range []*[32]byte{&t.who, &t.dest, &t.cred, &t.stored, &t.grant, &t.probe, &t.kept} {
		copy(d[:], b[:32])
		b = b[32:]
	}
	return t, true
}

// sealTicket answers t sealed for ticketTTL, setting its expiry.
func (c *Connector) sealTicket(t *ticket) (string, error) {
	t.expires = time.Now().Add(ticketTTL).Unix()
	v, err := c.tickets.Seal(ticketPurpose, t.encode(), ticketTTL)
	if err != nil {
		return "", fmt.Errorf("connect: seal the check ticket: %w", err)
	}
	return v, nil
}

// openTicket answers the ticket value names where it opens, before its
// expiry, and binds exactly cand within scope, else [ErrConnectionChanged].
// The provenance and kind need no comparison of their own: the kept set
// names a kept credential, and a supplied one's print covers its kind.
func (c *Connector) openTicket(value string, scope [16]byte, cand *candidate) (ticket, error) {
	payload, _, err := c.tickets.Open(ticketPurpose, value)
	if err != nil {
		return ticket{}, ErrConnectionChanged
	}
	t, ok := decodeTicket(payload)
	switch {
	case !ok, t.scope != scope, t.who != cand.who, t.dest != cand.target.live, t.grant != cand.target.grant,
		!hmac.Equal(t.cred[:], cand.cred[:]), t.probe != cand.probe, t.kept != cand.kept:
		return ticket{}, ErrConnectionChanged
	}
	return t, nil
}
