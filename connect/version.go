package connect

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"

	"github.com/cplieger/forgeapi/v3/creds"
)

// ErrVersionInvalid is a version text that names no saved state.
var ErrVersionInvalid = errors.New("connect: invalid version")

const versionLen = 16 + 8 + 8

// Version names one saved state of a connection within one scope of its
// store: the store's Scope, the record's Binding and its SettingsRevision,
// never the credential's Revision, token or Usability. A token refresh never
// moves it; every save, retarget, removal and new creation does. It is opaque
// and comparable with ==, and grants nothing.
type Version struct {
	scope            [16]byte
	binding          uint64
	settingsRevision uint64
}

// VersionOf answers r's version within scope, a [creds.Store]'s Scope.
//
//nolint:gocritic // hugeParam: a record by value matches the creds API it reads
func VersionOf(scope [16]byte, r creds.Record) Version {
	return Version{scope: scope, binding: r.Binding, settingsRevision: r.SettingsRevision}
}

// VersionOf answers r's version within the Config.Store's Scope.
//
//nolint:gocritic // hugeParam: a record by value matches the creds API it reads
func (c *Connector) VersionOf(r creds.Record) Version {
	return VersionOf(c.cfg.Store.Scope(), r)
}

// Version answers the version key holds, read through the store's
// LoadSettled, and false where key holds an acknowledged absence. A store
// error is answered as the store gave it.
func (c *Connector) Version(ctx context.Context, key string) (Version, bool, error) {
	if err := c.open(); err != nil {
		return Version{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return Version{}, false, err
	}
	e, err := c.cfg.Store.LoadSettled(key)
	if err != nil || !e.Present {
		return Version{}, false, err
	}
	return c.VersionOf(e.Record), true, nil
}

// String is the unpadded base64url of the 16-byte scope, then the Binding and
// the SettingsRevision, each as 8 bytes big-endian.
func (v Version) String() string {
	var b [versionLen]byte
	copy(b[:16], v.scope[:])
	binary.BigEndian.PutUint64(b[16:24], v.binding)
	binary.BigEndian.PutUint64(b[24:], v.settingsRevision)
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// ParseVersion reads [Version.String]'s form. Anything else, and a version
// whose Binding or SettingsRevision is 0, which no stored record carries, is
// [ErrVersionInvalid].
func ParseVersion(s string) (Version, error) {
	// Both lengths are checked: the decoder skips '\r' and '\n', so a text
	// carrying them would otherwise parse as a second spelling.
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil || len(b) != versionLen || len(s) != base64.RawURLEncoding.EncodedLen(versionLen) {
		return Version{}, ErrVersionInvalid
	}
	var v Version
	copy(v.scope[:], b[:16])
	v.binding = binary.BigEndian.Uint64(b[16:24])
	v.settingsRevision = binary.BigEndian.Uint64(b[24:])
	if v.binding == 0 || v.settingsRevision == 0 {
		return Version{}, ErrVersionInvalid
	}
	return v, nil
}

// MarshalText answers [Version.String], and [ErrVersionInvalid] for a
// version [ParseVersion] would refuse, so no text it writes fails to read
// back.
func (v Version) MarshalText() ([]byte, error) {
	if v.binding == 0 || v.settingsRevision == 0 {
		return nil, ErrVersionInvalid
	}
	return []byte(v.String()), nil
}

// Bytes bounds a version's text, which is always versionLen bytes in
// unpadded base64url.
func (Version) Bytes() (lo, hi int) { return 43, 43 }

// UnmarshalText reads b as [ParseVersion] does.
func (v *Version) UnmarshalText(b []byte) error {
	p, err := ParseVersion(string(b))
	if err != nil {
		return err
	}
	*v = p
	return nil
}
