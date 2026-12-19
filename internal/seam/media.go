package seam

import (
	"errors"
	"mime"
	"strings"
)

// GitHubRaw reports whether an entry of the Accept field's lines names
// GitHub's raw media type as api.github.com reads it: application/vnd.github.,
// then a name and a dot, or none, then raw, then the end or a "+" suffix;
// parameters, a q=0 or a malformed one included, do not change it.
// githubtest, a data package (internal/limits), reads it here.
func GitHubRaw(accept []string) bool {
	for _, field := range accept {
		for _, entry := range listEntries(field) {
			media, _, err := mime.ParseMediaType(entry)
			name, vendor := strings.CutPrefix(media, "application/vnd.github.")
			if err != nil && !errors.Is(err, mime.ErrInvalidMediaParameter) || !vendor {
				continue
			}
			name, _, _ = strings.Cut(name, "+")
			if version, after, versioned := strings.Cut(name, "."); versioned && version != "" {
				name = after
			}
			if name == "raw" {
				return true
			}
		}
	}
	return false
}

// listEntries splits an HTTP field's list at its commas, keeping a comma
// inside a quoted string (RFC 9110 sections 5.6.1 and 5.6.4).
func listEntries(field string) []string {
	var entries []string
	start, quoted, escaped := 0, false, false
	for i := range len(field) {
		switch c := field[i]; {
		case escaped:
			escaped = false
		case quoted && c == '\\':
			escaped = true
		case c == '"':
			quoted = !quoted
		case c == ',' && !quoted:
			entries, start = append(entries, field[start:i]), i+1
		}
	}
	return append(entries, field[start:])
}
