package transport

import (
	"net/url"
	"strconv"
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
// writes one, followed by its web base's mount path with each
// percent-encoded unreserved character decoded and every other escape's hex
// upper-cased (RFC 3986 §6.2.2.1, §6.2.2.2), so two spellings of one mount
// name one instance and two sibling mounts on one host name two.
func instanceOf(web *url.URL) string {
	path := web.EscapedPath()
	var b strings.Builder
	for i := 0; i < len(path); i++ {
		if path[i] != '%' {
			b.WriteByte(path[i])
			continue
		}
		// EscapedPath writes only well-formed escapes.
		d, _ := strconv.ParseUint(path[i+1:i+3], 16, 8)
		if unreserved(byte(d)) {
			b.WriteByte(byte(d))
		} else {
			b.WriteString("%" + strings.ToUpper(path[i+1:i+3]))
		}
		i += 2
	}
	return originPart(web) + strings.TrimSuffix(b.String(), "/")
}

// unreserved is RFC 3986 §2.3's unreserved set.
func unreserved(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' ||
		c == '-' || c == '.' || c == '_' || c == '~'
}
