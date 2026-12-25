package gitcred

import (
	"fmt"
	"regexp"
	"strings"
)

// redacted is what replaces each credential [Redact] finds.
const redacted = "[REDACTED]"

// ignorable is Unicode 15.0's Default_Ignorable_Code_Point, written as code
// points so a Unicode upgrade cannot move the rule: a reader does not see
// these runes, so a name or a "://" written with them reads as one without.
var ignorable = [...][2]rune{
	{0x00AD, 0x00AD}, {0x034F, 0x034F}, {0x061C, 0x061C}, {0x115F, 0x1160},
	{0x17B4, 0x17B5}, {0x180B, 0x180F}, {0x200B, 0x200F}, {0x202A, 0x202E},
	{0x2060, 0x206F}, {0x3164, 0x3164}, {0xFE00, 0xFE0F}, {0xFEFF, 0xFEFF},
	{0xFFA0, 0xFFA0}, {0xFFF0, 0xFFF8}, {0x1BCA0, 0x1BCA3}, {0x1D173, 0x1D17A},
	{0xE0000, 0xE0FFF},
}

// The full-width ASCII forms, which a reader reads as ASCII: wideFirst+i is
// the ASCII rune wideFirst-wideOffset+i.
const (
	wideFirst  = 0xFF01
	wideLast   = 0xFF5E
	wideOffset = 0xFEE0
)

// ignorableClass is ignorable as the body of a regexp character class.
func ignorableClass() string {
	var b strings.Builder
	for _, r := range ignorable {
		fmt.Fprintf(&b, `\x{%X}-\x{%X}`, r[0], r[1])
	}
	return b.String()
}

// userinfo is the userinfo of scheme://user:secret@host or
// scheme://token@host, any scheme, keeping "://" as group 1, an ignorable
// inside it included.
var userinfo = regexp.MustCompile(`(:[` + ignorableClass() + `]*/[` + ignorableClass() + `]*/)[^/]*@`)

// namedValue is a candidate "name: value" or "name=value": the name bare,
// quoted, single-quoted or JSON-escaped (group 1 the opening quote, group 2
// the name), then the separator. Names, quotes, blanks and separators match
// their full-width forms and carry ignorables too, so a match indexes the
// text as written and [secretName] judges the name as a reader reads it.
var namedValue = regexp.MustCompile(fmt.Sprintf(
	`(\\?["'\x{FF02}\x{FF07}]?)([\w.\-\x{FF0D}\x{FF0E}\x{FF10}-\x{FF19}\x{FF21}-\x{FF3A}\x{FF3F}\x{FF41}-\x{FF5A}%[1]s]+)(\\?["'\x{FF02}\x{FF07}]?)`+
		`[ \t\x{3000}%[1]s]*[:=\x{FF1A}\x{FF1D}][ \t\x{3000}%[1]s]*`, ignorableClass(),
))

// authScheme is an Authorization value that is one scheme word and one
// credential: the scheme stays readable, so a reader still sees which kind
// of credential was redacted. Any other value is replaced whole, since a
// first word that is not a scheme may be the credential itself.
var authScheme = regexp.MustCompile(`^((?i:basic|bearer|token|digest|negotiate|ntlm|bot|aws4-hmac-sha256)[ \t]+)\S+[ \t]*$`)

// Redact strips credentials from text git, a hook or a remote wrote, before
// a log line or a person reads it: a URL's userinfo, however it is chained,
// and the value of each header, field, variable or query parameter whose name
// names a credential, such as Authorization (which keeps its scheme word),
// Cookie, X-Gitlab-Token, client_secret or api_key. A value is taken quoted
// to its closing quote where its name is quoted, bracketed to its matching
// close, in a query to the next "&" or blank, and otherwise to its line's
// end, with the folded lines of a header after it. It is best effort over
// patterns, never a guarantee. A second call changes nothing. It keeps
// newlines and is unbounded, so cap its result, never its input: a value cut
// short is not found.
func Redact(s string) string {
	for {
		out := userinfo.ReplaceAllString(s, "${1}")
		if out == s {
			break
		}
		s = out
	}
	return redactNamed(s)
}

// redactNamed replaces the value of each [namedValue] whose name is a
// [secretName].
func redactNamed(s string) string {
	var b strings.Builder
	copied, from := 0, 0
	for from < len(s) {
		loc := namedValue.FindStringSubmatchIndex(s[from:])
		if loc == nil {
			break
		}
		start, sepEnd := from+loc[0], from+loc[1]
		name := s[from+loc[4] : from+loc[5]]
		quoted := loc[3] > loc[2]
		end, value, ok := len(s), "", false
		if secretName(name) {
			query := !quoted && start > 0 && (s[start-1] == '?' || s[start-1] == '&') && strings.ContainsRune(s[from+loc[5]:sepEnd], '=')
			end, value, ok = replacement(s, sepEnd, name, quoted, query)
		}
		if !ok {
			from = sepEnd
			continue
		}
		b.WriteString(s[copied:sepEnd])
		b.WriteString(value)
		copied, from = end, end
	}
	if copied == 0 {
		return s
	}
	b.WriteString(s[copied:])
	return b.String()
}

// replacement is the span of the value starting at i and what replaces it,
// or false where there is no value to replace: an empty one, or one already
// redacted.
func replacement(s string, i int, name string, quoted, query bool) (end int, value string, ok bool) {
	rest := s[i:]
	switch {
	case rest == "" || rest[0] == '\r' || rest[0] == '\n' || strings.HasPrefix(rest, redacted):
		return 0, "", false
	case query:
		return i + strings.IndexFunc(rest+" ", func(r rune) bool { return r == '&' || r == ' ' || r == '\t' || r == '\r' || r == '\n' }), redacted, true
	case rest[0] == '{' || rest[0] == '[':
		if quoted {
			return i + bracketEnd(rest), `"` + redacted + `"`, true
		}
		return i + bracketEnd(rest), redacted, true
	}
	if quote := openingQuote(rest); quoted && quote != "" {
		inner, closed := quotedEnd(rest, quote)
		if closed {
			return i + inner + len(quote), quote + secretValue(name, rest[len(quote):inner]) + quote, true
		}
	}
	// A header's value, after a colon, runs across its folded lines.
	n := lineEnd(rest)
	if strings.HasSuffix(strings.TrimRight(s[:i], " \t"), ":") {
		n = foldedEnd(rest)
	}
	return i + n, secretValue(name, rest[:n]), true
}

// openingQuote is the quote rest starts with, empty for none.
func openingQuote(rest string) string {
	for _, q := range []string{`\"`, `"`, `'`} {
		if strings.HasPrefix(rest, q) {
			return q
		}
	}
	return ""
}

// quotedEnd is the index in rest of the quote that closes rest's opening
// quote on its line, a backslash escaping the byte after it, and whether one
// does.
func quotedEnd(rest, quote string) (int, bool) {
	for j := len(quote); j < len(rest); j++ {
		switch {
		case strings.HasPrefix(rest[j:], quote):
			return j, true
		case rest[j] == '\n' || rest[j] == '\r':
			return 0, false
		case rest[j] == '\\':
			j++
		}
	}
	return 0, false
}

// bracketEnd is the length of the bracketed value rest starts with, to its
// matching close outside quotes, or all of rest where none closes it.
func bracketEnd(rest string) int {
	depth, inQuote := 0, false
	for j := 0; j < len(rest); j++ {
		c := rest[j]
		switch {
		case inQuote && c == '\\':
			j++
		case c == '"':
			inQuote = !inQuote
		case inQuote:
		case c == '{' || c == '[':
			depth++
		case c == '}' || c == ']':
			if depth--; depth == 0 {
				return j + 1
			}
		}
	}
	return len(rest)
}

// lineEnd is the length of rest's first line, its line break left out.
func lineEnd(rest string) int {
	if n := strings.IndexAny(rest, "\r\n"); n >= 0 {
		return n
	}
	return len(rest)
}

// foldedEnd is lineEnd across the folded lines after it, each a line break
// then a space or a tab (RFC 9112 section 5.2, obs-fold).
func foldedEnd(rest string) int {
	n := lineEnd(rest)
	for {
		next := rest[n:]
		br := len(next) - len(strings.TrimPrefix(strings.TrimPrefix(next, "\r"), "\n"))
		if br == 0 || br == len(next) || next[br] != ' ' && next[br] != '\t' {
			return n
		}
		n += br + lineEnd(next[br:])
	}
}

// secretValue is what replaces a secret value: an Authorization value keeps
// its scheme word ([authScheme]).
func secretValue(name, value string) string {
	if segs := nameSegments(name); segs[len(segs)-1] == "authorization" {
		if m := authScheme.FindStringSubmatch(value); m != nil {
			return m[1] + redacted
		}
	}
	return redacted
}

// nonSecretKeyQualifiers are the segments that keep a last "key" segment
// readable (sort_key, primary_key); after any other segment it names a
// credential (STRIPE_KEY, X-Functions-Key).
var nonSecretKeyQualifiers = map[string]bool{
	"sort": true, "primary": true, "foreign": true, "partition": true, "cache": true, "map": true, "group": true,
	"lookup": true, "idempotency": true, "object": true, "row": true, "hash": true, "routing": true,
}

// secretName reports whether a header, field, variable or query parameter
// name names a credential. The name is read as a reader reads it
// (ignorables removed, full-width forms as ASCII) and split into lower-cased
// segments at "-", "_", "." and camelCase boundaries. It is secret where a
// segment contains "secret", where the last segment ends in "token",
// "password" or "apikey" or is "passwd", "authorization", "cookie",
// "credential" or "credentials", or where the last segment is "key" after a
// segment not in nonSecretKeyQualifiers. Whole segments keep sort_key and
// token_count readable.
func secretName(name string) bool {
	segs := nameSegments(name)
	if len(segs) == 0 {
		return false
	}
	for _, s := range segs {
		if strings.Contains(s, "secret") {
			return true
		}
	}
	last := segs[len(segs)-1]
	switch {
	case strings.HasSuffix(last, "token"), strings.HasSuffix(last, "password"), strings.HasSuffix(last, "apikey"),
		last == "passwd", last == "authorization", last == "cookie", last == "credential", last == "credentials":
		return true
	case last == "key" && len(segs) > 1:
		return !nonSecretKeyQualifiers[segs[len(segs)-2]]
	}
	return false
}

// nameSegments splits name, read as a reader reads it, into lower-cased
// segments.
func nameSegments(name string) []string {
	name = strings.Map(func(r rune) rune {
		switch {
		case r >= wideFirst && r <= wideLast:
			return r - wideOffset
		case isIgnorable(r):
			return -1
		}
		return r
	}, name)
	var segs []string
	start := 0
	flush := func(end int) {
		if end > start {
			segs = append(segs, strings.ToLower(name[start:end]))
		}
	}
	for i := range len(name) {
		c := name[i]
		if c == '-' || c == '_' || c == '.' {
			flush(i)
			start = i + 1
			continue
		}
		// camelCase splits before an upper after a lower or a digit; an
		// acronym (APIKey) splits before its last upper.
		if i > start && isUpper(c) && (!isUpper(name[i-1]) || i+1 < len(name) && name[i+1] >= 'a' && name[i+1] <= 'z') {
			flush(i)
			start = i
		}
	}
	flush(len(name))
	return segs
}

func isUpper(c byte) bool { return c >= 'A' && c <= 'Z' }

func isIgnorable(r rune) bool {
	for _, span := range ignorable {
		if r >= span[0] && r <= span[1] {
			return true
		}
	}
	return false
}
