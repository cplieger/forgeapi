package forgewire

import (
	"crypto/hmac"
	"encoding/binary"
	"fmt"
	"time"

	"github.com/cplieger/go/core/sealed"
)

// ticketTTL is how long a check's ticket opens.
const ticketTTL = 15 * time.Minute

const ticketPurpose sealed.Purpose = "github.com/cplieger/forgeapi/forgewire check ticket"

// ticketLen is the payload's fixed length: four 8-byte numbers and six
// digests.
const ticketLen = 4*8 + 6*32

// ticket is what a check binds for the save that follows it.
type ticket struct {
	// expected is the Binding of the row the check read, 0 for none, and next
	// the one the save leaves there: a new one for a new secret or
	// destination, so a save sent again finds its own.
	expected int64
	next     int64
	// removals is the number of the last removal when the row was read.
	removals int64
	// expires is the Unix second the ticket stops opening.
	expires int64
	who     [32]byte
	dest    [32]byte
	cred    [32]byte
	// account is the account the check found, so a save never stores another.
	account [32]byte
	probe   [32]byte
	kept    [32]byte
}

// expired reports whether now is at or past t's expiry.
func (t *ticket) expired(now time.Time) bool {
	return now.Unix() >= t.expires
}

func (t *ticket) digests() []*[32]byte {
	return []*[32]byte{&t.who, &t.dest, &t.cred, &t.account, &t.probe, &t.kept}
}

// encode answers t's payload.
func (t *ticket) encode() []byte {
	b := make([]byte, 0, ticketLen)
	for _, n := range []int64{t.expected, t.next, t.removals, t.expires} {
		b = binary.BigEndian.AppendUint64(b, uint64(n)) //nolint:gosec // G115: decodeTicket reads it back as the same int64
	}
	for _, d := range t.digests() {
		b = append(b, d[:]...)
	}
	return b
}

// decodeTicket reads [ticket.encode]'s payload, false for any other length.
func decodeTicket(b []byte) (ticket, bool) {
	if len(b) != ticketLen {
		return ticket{}, false
	}
	var t ticket
	for _, n := range []*int64{&t.expected, &t.next, &t.removals, &t.expires} {
		*n = int64(binary.BigEndian.Uint64(b)) //nolint:gosec // G115: encode wrote an int64
		b = b[8:]
	}
	for _, d := range t.digests() {
		copy(d[:], b)
		b = b[32:]
	}
	return t, true
}

// sealTicket answers t sealed for ticketTTL, setting its expiry.
func (c *Connector) sealTicket(t *ticket) (string, error) {
	t.expires = c.now().Add(ticketTTL).Unix()
	v, err := c.tickets.Seal(ticketPurpose, t.encode(), ticketTTL)
	if err != nil {
		return "", fmt.Errorf("forgewire: seal the check ticket: %w", err)
	}
	return v, nil
}

// openTicket answers the ticket value names where it opens, before its
// expiry, and binds exactly cand, else [ErrConnectionChanged].
func (c *Connector) openTicket(value string, cand *candidate) (ticket, error) {
	payload, _, err := c.tickets.Open(ticketPurpose, value)
	if err != nil {
		return ticket{}, ErrConnectionChanged
	}
	t, ok := decodeTicket(payload)
	switch {
	case !ok, t.who != cand.who, t.dest != cand.target.live,
		!hmac.Equal(t.cred[:], cand.cred[:]), t.probe != cand.probe, t.kept != cand.kept:
		return ticket{}, ErrConnectionChanged
	}
	return t, nil
}
