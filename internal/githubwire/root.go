package githubwire

import (
	"net/url"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/core/urlform"
)

// dotcomHost is github.com, whose API and web bases are two different hosts.
const dotcomHost = "github.com"

// gheSuffix ends a GHE.com host, whose API sits on api.<host>:
// https://docs.github.com/en/enterprise-cloud@latest/rest/using-the-rest-api/getting-started-with-the-rest-api
const gheSuffix = ".ghe.com"

// dotcomAPIBase is github.com's API root.
const dotcomAPIBase = "https://api.github.com"

const (
	applianceAPIPath      = "/api/v3"
	applianceDocumentPath = "/api/graphql"
	applianceUploadPath   = "/api/uploads"
)

// APIRoot is the REST root for a web base, used where the connection names no
// API base of its own: an Enterprise Server's sits under its web base.
func APIRoot(web *url.URL) string {
	if IsDotcom(web) {
		return dotcomAPIBase
	}
	if host, ok := gheOrigin(web); ok {
		if !strings.HasPrefix(host, "api.") {
			host = "api." + host
		}
		return "https://" + host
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
	_, ghe := gheOrigin(web)
	return !IsDotcom(web) && !ghe
}

// gheOrigin answers u's lowercased host where u is a bare origin under GHE.com.
func gheOrigin(u *url.URL) (string, bool) {
	host, ok := bareOrigin(u)
	return host, ok && strings.HasSuffix(host, gheSuffix)
}

// bareOrigin answers u's lowercased host where u is https on the default port
// with no path and an ASCII host: a non-ASCII host is never github.com's or
// GHE.com's, whatever it lowercases to.
func bareOrigin(u *url.URL) (string, bool) {
	if u.Scheme != "https" || (u.Port() != "" && u.Port() != "443") || (u.Path != "" && u.Path != "/") {
		return "", false
	}
	host := u.Hostname()
	if !urlform.IsASCIIHost(host) {
		return "", false
	}
	return urlform.FoldHostASCII(host), true
}

// UploadRoot is where a connection sends a release asset's bytes, derived
// from its web base and the REST root it resolved: uploads.github.com and
// uploads.SUBDOMAIN.ghe.com beside api.github.com and api.SUBDOMAIN.ghe.com,
// and /api/uploads in place of an Enterprise Server's /api/v3, else under its
// web base, as each REST description's upload server names it
// (https://docs.github.com/en/rest/releases/assets#upload-a-release-asset).
func UploadRoot(web, api *url.URL) string {
	if host, ok := bareOrigin(api); ok {
		if sub, cut := strings.CutPrefix(host, "api."); cut && (sub == dotcomHost || strings.HasSuffix(sub, gheSuffix)) {
			return "https://uploads." + sub
		}
	}
	if root, ok := transport.Beside(api, applianceAPIPath, applianceUploadPath); ok {
		return root
	}
	return strings.TrimSuffix(web.String(), "/") + applianceUploadPath
}

// DocumentURL is where a connection posts its GraphQL documents, derived from
// the REST root it resolved: /api/graphql in place of an Enterprise Server's
// /api/v3, else /graphql under the root.
func DocumentURL(api *url.URL) string {
	if document, ok := transport.Beside(api, applianceAPIPath, applianceDocumentPath); ok {
		return document
	}
	return strings.TrimSuffix(api.String(), "/") + "/graphql"
}

// StoreHost is the host github.com keeps attestation bundles on, whose signed
// addresses its answers name (seen at GET
// /repos/{owner}/{repo}/attestations/{subject_digest}, 28 December 2026).
const StoreHost = "tmaproduction.blob.core.windows.net"
