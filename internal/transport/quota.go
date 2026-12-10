package transport

import (
	"net/url"
	"strings"
	"sync/atomic"
)

// Quota names the account an attempt spends: the instance, what ID names, and
// the id.
type Quota struct {
	Instance string
	Kind     QuotaKind
	ID       int64
}

// QuotaKind is what a [Quota]'s ID names. The zero value is QuotaPending.
type QuotaKind int

// The QuotaKind members.
const (
	// QuotaPending is a client whose account is not yet known; ID is the
	// client's own serial, so its attempts spend an account of its own.
	QuotaPending QuotaKind = iota
	// QuotaAccount is a user account, ID its numeric id.
	QuotaAccount
	// QuotaInstallation is an App installation, ID its numeric id.
	QuotaInstallation
	// QuotaApp is an App acting as itself, ID its numeric id.
	QuotaApp
	// QuotaAnonymous is every unauthenticated client of one instance, ID 0.
	QuotaAnonymous
)

// serials numbers every client of the process, so no two pending quotas
// share an ID.
var serials atomic.Int64

func pendingQuota(web *url.URL) Quota {
	return Quota{Instance: instanceOf(web), Kind: QuotaPending, ID: serials.Add(1)}
}

// instanceOf is an instance's identity: its web origin as [originPart]
// writes one, followed by its web base's mount path as the one path
// comparison reads it ([basePath]), so two spellings of one mount name one
// instance and two sibling mounts on one host name two. The web base passed
// [parseBase], which refuses a path the comparison refuses.
func instanceOf(web *url.URL) string {
	path, _ := basePath(web)
	if len(path) == 0 {
		return originPart(web)
	}
	return originPart(web) + "/" + strings.Join(path, "/")
}

// CanonicalBase answers raw as [instanceOf] writes a base, after the checks
// [Open] makes on one under set's postures.
func CanonicalBase(raw string, set *Settings) (string, error) {
	u, err := parseBase(raw, set)
	if err != nil {
		return "", err
	}
	return instanceOf(u), nil
}

// unreserved is RFC 3986 §2.3's unreserved set.
func unreserved(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' ||
		c == '-' || c == '.' || c == '_' || c == '~'
}
