package creds

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"log/slog"
	"maps"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/link"
)

// The selector kinds as DigestGrant spells them. Changing a spelling changes
// every stored grant digest.
var selectorKinds = map[selector]string{
	selectByID: "id", selectUser: "user", selectOrg: "org", selectRepo: "repo",
	selectOnly: "only", selectEnterprise: "enterprise",
}

// DigestGrant is SHA-256 over a uvarint-length-prefixed encoding of the
// selector's kind and value, then the grant: "full" or "named", the
// permissions sorted by name each followed by its level, the repository names
// and the repository ids in decimal, each list sorted, without duplicates and
// led by its count. It is stored with a record, so the encoding is part of
// the credential file's format.
func DigestGrant(sel Installation, g AppGrant) [32]byte {
	h := sha256.New()
	writeField(h, selectorKinds[sel.by])
	value := sel.name
	if sel.by == selectByID {
		value = strconv.FormatInt(sel.id, 10)
	}
	writeField(h, value)
	if g.full {
		writeField(h, "full")
	} else {
		writeField(h, "named")
	}
	names := slices.Sorted(maps.Keys(g.Permissions))
	writeCount(h, names)
	for _, name := range names {
		writeField(h, name)
		writeField(h, g.Permissions[name])
	}
	repos := slices.Compact(slices.Sorted(slices.Values(g.Repositories)))
	writeCount(h, repos)
	for _, repo := range repos {
		writeField(h, repo)
	}
	ids := slices.Compact(slices.Sorted(slices.Values(g.RepositoryIDs)))
	writeCount(h, ids)
	for _, id := range ids {
		writeField(h, strconv.FormatInt(id, 10))
	}
	return [32]byte(h.Sum(nil))
}

func writeCount[T any](h hash.Hash, list []T) {
	_, _ = h.Write(binary.AppendUvarint(nil, uint64(len(list))))
}

func writeField(h hash.Hash, s string) {
	_, _ = h.Write(binary.AppendUvarint(nil, uint64(len(s))))
	_, _ = h.Write([]byte(s))
}

// DestinationDigest is the destination a stored credential is bound to, in a
// form equal in every process for one destination. It can confirm a guessed
// proxy password or gateway header offline, so every printer and
// encoding/json render it masked, and the store keeps it sealed. Compare two
// with ==; the zero value names no destination.
type DestinationDigest struct {
	sum [32]byte
}

// DigestDestination answers the stored form of [forgeapi.DestinationOf] for
// conn under opts, or its refusal.
//
//nolint:gocritic // hugeParam: the connection record is the published signature's own parameter, as DestinationOf takes it
func DigestDestination(conn forgeapi.Connection, opts ...forgeapi.Option) (DestinationDigest, error) {
	sum, err := link.DestinationAtRest(conn, opts)
	if err != nil {
		return DestinationDigest{}, err
	}
	return DestinationDigest{sum: sum}, nil
}

// IsZero reports whether d names no destination.
func (d DestinationDigest) IsZero() bool { return d == DestinationDigest{} }

func (d DestinationDigest) render() string {
	if d.IsZero() {
		return ""
	}
	return "[redacted]"
}

// Format writes "[redacted]", or nothing for the zero value, for every verb.
func (d DestinationDigest) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(d.render())) }

// LogValue answers the masked rendering.
func (d DestinationDigest) LogValue() slog.Value { return slog.StringValue(d.render()) }

// MarshalJSON encodes the masked rendering as a JSON string.
func (d DestinationDigest) MarshalJSON() ([]byte, error) { return json.Marshal(d.render()) }

// Reveal is d as text for the app's own store, sealed like the tokens.
func (d DestinationDigest) Reveal() string {
	if d.IsZero() {
		return ""
	}
	return hex.EncodeToString(d.sum[:])
}

// ParseDestinationDigest reads what [DestinationDigest.Reveal] wrote. Any
// other text is the zero digest, which no source accepts.
func ParseDestinationDigest(text string) DestinationDigest {
	var d DestinationDigest
	if b, err := hex.DecodeString(text); err == nil && len(b) == len(d.sum) {
		copy(d.sum[:], b)
	}
	return d
}
