package forgewire

import (
	"context"
	"errors"
	"strconv"
)

// ErrVersionInvalid is a version text that names no saved state.
var ErrVersionInvalid = errors.New("forgewire: invalid version")

// Version names the credential a connection holds: the Binding of its row, and
// zero where it has no row. A token refresh never moves it; a save of another
// secret or destination does. It grants nothing and is comparable with ==.
// Whether the consumer's own settings changed is the consumer's to tell.
type Version struct{ binding int64 }

// VersionOf answers the version of a row with binding.
func VersionOf(binding int64) Version { return Version{binding: binding} }

// Version answers the version key holds, and false where it has no row. A
// store error is answered as the store gave it.
func (c *Connector) Version(ctx context.Context, key string) (Version, bool, error) {
	if err := c.open(); err != nil {
		return Version{}, false, err
	}
	e, err := c.cfg.Custody.Load(ctx, key)
	return Version{binding: bindingOf(&e)}, e.Present, err
}

// String is the Binding in decimal.
func (v Version) String() string { return strconv.FormatInt(v.binding, 10) }

// ParseVersion reads [Version.String]'s form, one spelling for each version,
// and answers [ErrVersionInvalid] for anything else.
func ParseVersion(s string) (Version, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 || strconv.FormatInt(n, 10) != s {
		return Version{}, ErrVersionInvalid
	}
	return Version{binding: n}, nil
}

// MarshalText answers [Version.String].
func (v Version) MarshalText() ([]byte, error) { return []byte(v.String()), nil }

// Bytes bounds a version's text: an int64 above zero has 19 digits at most.
func (Version) Bytes() (lo, hi int) { return 1, 19 }

// UnmarshalText reads b as [ParseVersion] does.
func (v *Version) UnmarshalText(b []byte) error {
	p, err := ParseVersion(string(b))
	if err != nil {
		return err
	}
	*v = p
	return nil
}
