// Package fields writes a device grant's timing from outside creds, which
// must not compile.
package fields

import (
	"time"

	"github.com/cplieger/forgeapi/v3/creds"
)

// Shorten tries to poll sooner and for longer than the issuer allowed.
func Shorten(g *creds.DeviceGrant) {
	g.Interval = 0
	g.Expires = time.Now().Add(time.Hour)
}
