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

// IsDotcom reports whether a URL is one of github.com's bare origins: https on
// the default port with no path. The answer moves the bearer to api.github.com
// and decides which published limits hold, so a port or a mount under one of
// those names is some other server and derives like an Enterprise one.
func IsDotcom(u *url.URL) bool {
	host, ok := bareOrigin(u)
	return ok && (host == dotcomHost || host == "www."+dotcomHost || host == "api."+dotcomHost)
}

// IsEnterpriseServer reports whether a GitHub web base is an Enterprise Server
// appliance: neither a github.com bare origin nor a GHE.com one, GHE.com
// being Enterprise Cloud with data residency:
// https://docs.github.com/en/enterprise-cloud@latest/admin/data-residency/about-github-enterprise-cloud-with-data-residency
func IsEnterpriseServer(web *url.URL) bool {
	host, ok := bareOrigin(web)
	return !IsDotcom(web) && (!ok || !strings.HasSuffix(host, ".ghe.com"))
}

// bareOrigin answers u's lowercased host where u is https on the default port
// with no path.
func bareOrigin(u *url.URL) (string, bool) {
	if u.Scheme != "https" || (u.Port() != "" && u.Port() != "443") || (u.Path != "" && u.Path != "/") {
		return "", false
	}
	return strings.ToLower(u.Hostname()), true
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
