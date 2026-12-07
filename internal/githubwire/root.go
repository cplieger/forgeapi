package githubwire

import (
	"net/url"
	"strings"
)

// dotcomHost is github.com, whose API and web bases are two different hosts.
// Every other instance is an Enterprise Server, whose API root sits under its
// own web base.
const dotcomHost = "github.com"

// dotcomAPIBase is github.com's API root.
const dotcomAPIBase = "https://api.github.com"

// An Enterprise Server's two roots under its web base. The document endpoint
// sits beside the versioned REST root rather than under it, so [DocumentURL]
// replaces that segment rather than appending to it.
const (
	applianceAPIPath      = "/api/v3"
	applianceDocumentPath = "/api/graphql"
)

// APIRoot is the REST root for a web base, used where the connection names no
// API base of its own.
func APIRoot(web *url.URL) string {
	if IsDotcom(web) {
		return dotcomAPIBase
	}
	return strings.TrimSuffix(web.String(), "/") + applianceAPIPath
}

// IsDotcom reports whether a URL addresses github.com, by host, because the
// answer decides where the first request goes and which published limits hold.
func IsDotcom(u *url.URL) bool {
	host := strings.ToLower(u.Hostname())
	return host == dotcomHost || host == "www."+dotcomHost || host == "api."+dotcomHost
}

// DocumentURL is where a connection posts its GraphQL documents, derived from
// the REST root it resolved.
func DocumentURL(api *url.URL) string {
	base := strings.TrimSuffix(api.String(), "/")
	if trimmed, ok := strings.CutSuffix(base, applianceAPIPath); ok {
		return trimmed + applianceDocumentPath
	}
	return base + "/graphql"
}
