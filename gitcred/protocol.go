package gitcred

import (
	"bufio"
	"errors"
	"io"
	"net/netip"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// maxBlock bounds the attribute block a helper reads. git writes a few short
// lines and, on newer versions, the authentication headers the remote answered.
const maxBlock = 64 << 10

var (
	errBlockTooLarge = errors.New("gitcred: the attribute block git wrote exceeds the helper's bound")
	errBlockUnread   = errors.New("gitcred: the attribute block git wrote could not be read")
)

// The attributes a remote is read from, and the names a refused input
// reports.
const (
	attrProtocol = "protocol"
	attrHost     = "host"
	attrPath     = "path"
)

// attributes is git's attribute block, each key holding the last value written
// for it, which is how git reads a repeated key.
type attributes map[string]string

// readAttributes reads one block: key=value lines ending at an empty line or at
// the end of the input. A line with no separator carries nothing and is skipped.
func readAttributes(in io.Reader) (attributes, error) {
	r := bufio.NewReader(io.LimitReader(in, maxBlock+1))
	attrs := attributes{}
	read := 0
	for {
		line, err := r.ReadString('\n')
		read += len(line)
		if read > maxBlock {
			return nil, errBlockTooLarge
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, errBlockUnread
		}
		line = strings.TrimSuffix(line, "\n")
		if line == "" {
			return attrs, nil
		}
		if key, value, ok := strings.Cut(line, "="); ok {
			attrs[key] = value
		}
		if err != nil {
			return attrs, nil
		}
	}
}

// origin is what a remote and a web base URL are matched on: the scheme and
// the effective port as decimal text, the host ASCII-only and folded by ASCII
// case alone, an IP address in netip's spelling.
type origin struct {
	scheme string
	host   string
	port   string
}

// defaultPorts are the effective ports of a URL that names none.
var defaultPorts = map[string]string{"http": "80", "https": "443"}

func originOf(scheme, host, port string) (origin, bool) {
	if port == "" {
		port = defaultPorts[scheme]
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return origin{}, false
	}
	if !transport.ASCIIHost(host) {
		return origin{}, false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		host = addr.String()
	}
	return origin{scheme: scheme, host: transport.FoldASCII(host), port: strconv.FormatUint(n, 10)}, true
}

// remote is the repository git asks for, as its decoded attributes name it.
// hasPath is false where git sent no path attribute, which it does only
// under credential.useHttpPath.
type remote struct {
	origin
	path    []string
	hasPath bool
}

// remoteOf reads the remote from attrs, or answers the attribute that
// refuses it. Every rule reads git's decoded text and decodes nothing: a %
// in it is a second layer of encoding or a caller that did not decode, and
// is refused rather than decoded again.
func remoteOf(attrs attributes) (r remote, refused string) {
	scheme := attrs[attrProtocol]
	if scheme != "https" && scheme != "http" {
		return remote{}, attrProtocol
	}
	host, port, ok := hostPort(attrs[attrHost])
	if !ok {
		return remote{}, attrHost
	}
	o, ok := originOf(scheme, host, port)
	if !ok {
		return remote{}, attrHost
	}
	r = remote{origin: o}
	raw, sent := attrs[attrPath]
	if !sent {
		return r, ""
	}
	if r.path, ok = segments(raw); !ok {
		return remote{}, attrPath
	}
	r.hasPath = true
	return r, ""
}

// hostPort splits git's host attribute: a host name of letters, digits, "-",
// "." and "_" (an IPv4 address among them) or a bracketed IPv6 address with
// no zone, then an optional ":port".
func hostPort(raw string) (host, port string, ok bool) {
	if rest, bracketed := strings.CutPrefix(raw, "["); bracketed {
		inside, after, closed := strings.Cut(rest, "]")
		addr, err := netip.ParseAddr(inside)
		if !closed || err != nil || !addr.Is6() || addr.Zone() != "" {
			return "", "", false
		}
		if after == "" {
			return inside, "", true
		}
		p, hasPort := strings.CutPrefix(after, ":")
		return inside, p, hasPort && digits(p)
	}
	host, port, hasPort := strings.Cut(raw, ":")
	if host == "" || !nameChars(host) || hasPort && !digits(port) {
		return "", "", false
	}
	return host, port, true
}

func nameChars(s string) bool {
	for i := range len(s) {
		if !nameByte(s[i]) {
			return false
		}
	}
	return true
}

func nameByte(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-' || c == '.' || c == '_'
}

func digits(s string) bool {
	if s == "" || len(s) > 5 {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// segments splits a path, one trailing "/" dropped first, into segments none
// of which is empty, "." or "..", or holds a "\", a "%", a control character
// or NUL. An empty path is the origin's root, no segments.
func segments(raw string) ([]string, bool) {
	raw = strings.TrimSuffix(raw, "/")
	if raw == "" {
		return nil, true
	}
	parts := strings.Split(raw, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || strings.ContainsAny(p, `\%`) || hasControl(p) {
			return nil, false
		}
	}
	return parts, true
}

func hasControl(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// base is a record's web base URL as the helper matches it. served is
// false where the base's escaped path breaks the rules a remote's path is
// held to: such a record is served to no remote, though it still counts as
// a path-scoped record on its origin.
type base struct {
	origin
	instance string // the URL's host and port as saved, for a log line and a decline
	path     []string
	served   bool
}

// baseOf reads a record's web base URL, or answers false where it names no
// origin, which no remote matches. The path is split as the person saved it
// (URL.EscapedPath), never as Go decodes it: a base /git%2Flab is not the
// two segments git and lab.
func baseOf(raw string) (base, bool) {
	u, ok := transport.ParseOriginAndPath(raw)
	if !ok || u.Host == "" {
		return base{}, false
	}
	o, ok := originOf(transport.FoldASCII(u.Scheme), u.Hostname(), u.Port())
	if !ok {
		return base{}, false
	}
	path, served := segments(strings.TrimPrefix(u.EscapedPath(), "/"))
	return base{origin: o, instance: u.Host, path: path, served: served}, true
}

// basePath is b's path as a log line and a decline name it.
func (b *base) basePath() string { return "/" + strings.Join(b.path, "/") }

// scoped reports whether b names a path below its origin's root.
func (b *base) scoped() bool { return !b.served || len(b.path) > 0 }

// covers reports whether b is the web base of r: the same origin, and r's
// path starting with every segment of b's, compared case-sensitively.
func (b *base) covers(r *remote) bool {
	if !b.served || b.origin != r.origin || len(b.path) > len(r.path) {
		return false
	}
	for i, seg := range b.path {
		if r.path[i] != seg {
			return false
		}
	}
	return true
}
