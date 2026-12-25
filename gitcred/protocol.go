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

// The attributes an [Ask] is read from, and the names a refused input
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

// defaultPorts are the ports of a URL that names none.
var defaultPorts = map[string]string{"http": "80", "https": "443"}

// askOf reads what git asks for from attrs, or answers the attribute that
// refuses it. Every rule reads git's decoded text and decodes nothing: a %
// in it is a second layer of encoding or a caller that did not decode, and
// is refused rather than decoded again.
func askOf(attrs attributes) (a Ask, refused string) {
	scheme := attrs[attrProtocol]
	if scheme != "https" && scheme != "http" {
		return Ask{}, attrProtocol
	}
	host, port, ok := hostPort(attrs[attrHost])
	if !ok {
		return Ask{}, attrHost
	}
	if port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return Ask{}, attrHost
		}
		port = strconv.FormatUint(n, 10)
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		host = addr.String()
	}
	host = transport.FoldASCII(host)
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" && port != defaultPorts[scheme] {
		host += ":" + port
	}
	path := strings.TrimSuffix(attrs[attrPath], "/")
	if !plainPath(path) {
		return Ask{}, attrPath
	}
	return Ask{Scheme: scheme, Host: host, Path: path}, ""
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

// plainPath reports whether path is empty or has only segments none of which
// is empty, "." or "..", or holds a "\\", a "%", a control character or NUL.
func plainPath(path string) bool {
	if path == "" {
		return true
	}
	for p := range strings.SplitSeq(path, "/") {
		if p == "" || p == "." || p == ".." || strings.ContainsAny(p, `\%`) || hasControl(p) {
			return false
		}
	}
	return true
}

func hasControl(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
