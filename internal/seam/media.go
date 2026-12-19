package seam

import (
	"mime"
	"net/http"
	"net/url"
	"strings"
)

// GitHubMedia reports whether an entry of the Accept field's lines names
// GitHub's media type with param: application/vnd.github., an optional
// version and a dot, param, then the end or a "+" suffix, as
// api.github.com reads "application/vnd.github.v3.raw" and
// "application/vnd.github.raw+json" alike.
func GitHubMedia(accept []string, param string) bool {
	for _, field := range accept {
		for _, entry := range listEntries(field) {
			media, _, err := mime.ParseMediaType(entry)
			name, vendor := strings.CutPrefix(media, "application/vnd.github.")
			if err != nil || !vendor {
				continue
			}
			name, _, _ = strings.Cut(name, "+")
			if _, after, versioned := strings.Cut(name, "."); versioned {
				name = after
			}
			if name == param {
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

// NextLink is the Link field naming the page of r that query q asks for:
// the absolute URL r arrived at, as the forges write one, whatever path a
// fake's mux routes r by.
func NextLink(r *http.Request, q url.Values) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	at, err := url.ParseRequestURI(r.RequestURI)
	if err != nil {
		at = r.URL
	}
	return "<" + scheme + "://" + r.Host + at.EscapedPath() + "?" + q.Encode() + `>; rel="next"`
}
