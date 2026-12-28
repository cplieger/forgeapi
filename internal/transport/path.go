package transport

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// MaxPathValueBytes bounds a selector, a ref or a path. It is well above every
// name a forge issues and well below what an interpolated path should carry.
const MaxPathValueBytes = 512

// CheckRef holds a branch, a tag or a commit id to what git takes as a ref's
// name (git-check-ref-format), refusing it with [codes.RefInvalid]: [checkText],
// and none of git's forbidden forms. "~" passes, which a forge reads as a
// step back from a commit. A ref that passes is still escaped before it stands
// in an address.
func CheckRef(value string) *Failure {
	if fe := checkText(value, codes.RefInvalid); fe != nil {
		return fe
	}
	if strings.ContainsAny(value, " ^:?*[") || strings.Contains(value, "..") || strings.Contains(value, "@{") || value == "@" {
		return local(codes.RefInvalid, "value carries what git allows in no ref's name")
	}
	return nil
}

// CheckFilePath holds a file's path in a repository to [checkText], refusing
// it with [codes.RequestInvalid].
func CheckFilePath(value string) *Failure { return checkText(value, codes.RequestInvalid) }

// checkText is the rule of a value every caller escapes: refused with code
// where it is empty, over [MaxPathValueBytes], not UTF-8, or carries a control
// character or "\", an empty, "." or ".." component, or a "%" before two hex
// digits, which a second decode in front of the forge would read.
func checkText(value, code string) *Failure {
	switch {
	case value == "":
		return local(code, "value is empty")
	case len(value) > MaxPathValueBytes:
		return local(code, "value is over the byte cap")
	case !utf8.ValidString(value):
		return local(code, "value is not UTF-8")
	case strings.ContainsFunc(value, func(r rune) bool { return r == '\\' || unicode.IsControl(r) }):
		return local(code, "value carries a control character or a backslash")
	}
	for component := range strings.SplitSeq(value, "/") {
		switch component {
		case "", ".", "..":
			return local(code, "value carries an empty, dot or dot-dot component")
		}
	}
	for i := 0; i+2 < len(value); i++ {
		if value[i] == '%' && isHex(value[i+1]) && isHex(value[i+2]) {
			return local(code, "value carries an escape")
		}
	}
	return nil
}

// CheckPathValue holds a value that gets interpolated into a request path to
// its form, refusing it with code: a byte cap, the bytes A-Z, a-z, 0-9 and
// "-_./+~", no empty, "." or ".." segment, and no leading or trailing
// separator.
func CheckPathValue(value, code string) *Failure {
	switch {
	case value == "":
		return local(code, "value is empty")
	case len(value) > MaxPathValueBytes:
		return local(code, "value is over the byte cap")
	case strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/"):
		return local(code, "value carries a leading or trailing separator")
	}
	for segment := range strings.SplitSeq(value, "/") {
		switch segment {
		case "":
			return local(code, "value carries an empty segment")
		case ".", "..":
			return local(code, "value carries a dot or dot-dot segment")
		}
	}
	for i := range len(value) {
		if !pathValueBytes[value[i]] {
			return local(code, "value carries a byte outside the allowed class")
		}
	}
	return nil
}

var pathValueBytes = func() (class [256]bool) {
	for _, span := range [...][2]byte{{'a', 'z'}, {'A', 'Z'}, {'0', '9'}} {
		for b := span[0]; b <= span[1]; b++ {
			class[b] = true
		}
	}
	for _, b := range []byte("-_./+~") {
		class[b] = true
	}
	return class
}()

// Path is a request path [BuildPath] built: its escaped text and the offset
// of every %2F it wrote between the components of a placeholder. Only
// BuildPath makes one, and only its offsets admit an encoded "/".
type Path struct {
	text    string
	slashes []int
}

// Part is one piece of a route [BuildPath] joins: a [Literal], or a
// placeholder holding a value the caller or the forge supplied.
type Part interface {
	write(b *pathBuilder) *Failure
}

// Literal is the route's own text, written as is.
type Literal string

// Segment is one path segment: [CheckPathValue]'s rule with no "/", refused
// [codes.RepoRefInvalid].
type Segment string

// ProjectPath is a project's or a group's namespace path, sent as one argument
// with its separators encoded (GitLab REST API "Namespaced paths"): each
// component under [CheckPathValue]'s rule, refused [codes.RepoRefInvalid].
type ProjectPath string

// Name is a free-form name a forge takes as one percent-escaped argument,
// such as a GitHub environment's, with its "/" sent as %2F: [checkText]'s
// rule, refused [codes.RepoRefInvalid].
type Name string

// Ref is a branch, tag or commit ref, sent as one argument with its
// separators encoded: [CheckRef]'s rule.
type Ref string

type pathBuilder struct {
	text    strings.Builder
	slashes []int
}

// BuildPath joins a route's parts into the escaped path a [Request] carries
// in Built, or refuses a placeholder before any request. Each placeholder's
// raw value is checked before anything is escaped, then escaped once as one
// argument.
func BuildPath(parts ...Part) (Path, error) {
	var b pathBuilder
	for _, part := range parts {
		if fe := part.write(&b); fe != nil {
			return Path{}, fe
		}
	}
	return Path{text: b.text.String(), slashes: b.slashes}, nil
}

func (l Literal) write(b *pathBuilder) *Failure {
	b.text.WriteString(string(l))
	return nil
}

func (s Segment) write(b *pathBuilder) *Failure {
	if fe := CheckPathValue(string(s), codes.RepoRefInvalid); fe != nil {
		return fe
	}
	if strings.Contains(string(s), "/") {
		return local(codes.RepoRefInvalid, "path segment carries a separator")
	}
	b.text.WriteString(string(s))
	return nil
}

func (p ProjectPath) write(b *pathBuilder) *Failure {
	if fe := CheckPathValue(string(p), codes.RepoRefInvalid); fe != nil {
		return fe
	}
	b.components(string(p))
	return nil
}

func (n Name) write(b *pathBuilder) *Failure {
	if fe := checkText(string(n), codes.RepoRefInvalid); fe != nil {
		return fe
	}
	b.components(string(n))
	return nil
}

func (r Ref) write(b *pathBuilder) *Failure {
	if fe := CheckRef(string(r)); fe != nil {
		return fe
	}
	b.components(string(r))
	return nil
}

// components writes value's "/"-separated components escaped, with a %2F
// recorded between each two.
func (b *pathBuilder) components(value string) {
	for i, component := range strings.Split(value, "/") {
		if i > 0 {
			b.slashes = append(b.slashes, b.text.Len())
			b.text.WriteString("%2F")
		}
		b.text.WriteString(url.PathEscape(component))
	}
}

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// pathSegments is the one path comparison's reading of an escaped path: its
// segments on "/", unreserved escapes decoded and other hex upper-cased (RFC
// 3986 §6.2.2.1, §6.2.2.2). It refuses what a server or proxy in front of the
// forge could resolve to another mount: an empty segment, a dot segment in any
// encoding (§5.2.4 removes only the plain form), a literal "\", an encoded "\"
// or "/", and an escape a second decode would read, such as "%252F" or
// "%25%32%46". An encoded "/" passes only at an offset in slashes, between
// components that are neither empty nor dots.
func pathSegments(escaped string, slashes []int) ([]string, *Failure) {
	if escaped == "" {
		return nil, nil
	}
	rest, ok := strings.CutPrefix(escaped, "/")
	if !ok {
		return nil, local(codes.RequestInvalid, "path is not absolute")
	}
	var segments []string
	start := 1
	for raw := range strings.SplitSeq(rest, "/") {
		segment, fe := normalSegment(raw, start, slashes)
		if fe != nil {
			return nil, fe
		}
		segments = append(segments, segment)
		start += len(raw) + 1
	}
	return segments, nil
}

// normalSegment is one raw segment, starting at byte offset start of the
// path, read as [pathSegments] states.
func normalSegment(raw string, start int, slashes []int) (string, *Failure) {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; c {
		case '\\':
			return "", local(codes.RequestInvalid, "path carries a backslash")
		case '%':
			if fe := writeEscape(&b, raw[i:], slices.Contains(slashes, start+i)); fe != nil {
				return "", fe
			}
			i += 2
		default:
			b.WriteByte(c)
		}
	}
	if escapedTwice(raw) {
		return "", local(codes.RequestInvalid, "path carries a nested escape")
	}
	segment := b.String()
	for component := range strings.SplitSeq(segment, "%2F") {
		if component == "" || component == "." || component == ".." {
			return "", local(codes.RequestInvalid, "path carries an empty, dot or dot-dot segment")
		}
	}
	return segment, nil
}

// writeEscape writes the escape escaped opens with in its normal form: an
// unreserved byte decoded, any other hex upper-cased, an encoded "/" only
// where built says the builder wrote it.
func writeEscape(b *strings.Builder, escaped string, built bool) *Failure {
	if len(escaped) < 3 || !isHex(escaped[1]) || !isHex(escaped[2]) {
		return local(codes.RequestInvalid, "path carries a malformed escape")
	}
	d, _ := strconv.ParseUint(escaped[1:3], 16, 8)
	switch {
	case unreserved(byte(d)):
		b.WriteByte(byte(d))
	case d == '/' && built:
		b.WriteString("%2F")
	case d == '/' || d == '\\':
		return local(codes.RequestInvalid, "path carries an encoded separator")
	default:
		b.WriteString("%" + strings.ToUpper(escaped[1:3]))
	}
	return nil
}

// escapedTwice reports whether raw, decoded once, still holds an escape.
func escapedTwice(raw string) bool {
	once, err := url.PathUnescape(raw)
	if err != nil {
		return true
	}
	for i := 0; i+2 < len(once); i++ {
		if once[i] == '%' && isHex(once[i+1]) && isHex(once[i+2]) {
			return true
		}
	}
	return false
}

// pathUnder reports whether a path's segments start with root's.
func pathUnder(path, root []string) bool {
	return len(path) >= len(root) && slices.Equal(path[:len(root)], root)
}

// basePath is a base URL's path under the one comparison, a trailing "/"
// trimmed.
func basePath(u *url.URL) ([]string, *Failure) {
	return pathSegments(strings.TrimSuffix(u.EscapedPath(), "/"), nil)
}
