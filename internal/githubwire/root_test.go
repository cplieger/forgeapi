package githubwire

import (
	"net/url"
	"testing"
)

// TestTheDocumentEndpointIsDerivedPerProduct holds the two addressings GitHub
// has. github.com and GHE.com serve their API on a host of their own, so the document sits
// under that host; an appliance serves a versioned REST root under its own web base and
// the document endpoint sits BESIDE that root rather than under it, so appending would
// address a path no instance serves.
func TestTheDocumentEndpointIsDerivedPerProduct(t *testing.T) {
	for _, test := range []struct{ name, web, api, want string }{
		{name: "github.com", web: "https://github.com", api: "https://api.github.com", want: "https://api.github.com/graphql"},
		{name: "www.github.com", web: "https://www.github.com", api: "https://api.github.com", want: "https://api.github.com/graphql"},
		{name: "a GHE.com subdomain", web: "https://octo.ghe.com", api: "https://api.octo.ghe.com", want: "https://api.octo.ghe.com/graphql"},
		{name: "a GHE.com API host", web: "https://api.octo.ghe.com", api: "https://api.octo.ghe.com", want: "https://api.octo.ghe.com/graphql"},
		{name: "a GHE.com subdomain in capitals on 443", web: "https://OCTO.GHE.com:443/", api: "https://api.octo.ghe.com", want: "https://api.octo.ghe.com/graphql"},
		{name: "a GHE.com name on another port", web: "https://octo.ghe.com:8443", api: "https://octo.ghe.com:8443/api/v3", want: "https://octo.ghe.com:8443/api/graphql"},
		{name: "ghe.com itself", web: "https://ghe.com", api: "https://ghe.com/api/v3", want: "https://ghe.com/api/graphql"},
		{name: "an appliance", web: "https://forge.example", api: "https://forge.example/api/v3", want: "https://forge.example/api/graphql"},
		{name: "a plaintext loopback appliance", web: "http://127.0.0.1:8080", api: "http://127.0.0.1:8080/api/v3", want: "http://127.0.0.1:8080/api/graphql"},
	} {
		t.Run(test.name, func(t *testing.T) {
			web, err := url.Parse(test.web)
			if err != nil {
				t.Fatalf("Setup: parsing %q: %v", test.web, err)
			}
			if got := APIRoot(web); got != test.api {
				t.Errorf("API(%q) = %q, want %q", test.web, got, test.api)
			}
			api, err := url.Parse(test.api)
			if err != nil {
				t.Fatalf("Setup: parsing %q: %v", test.api, err)
			}
			if got := DocumentURL(api); got != test.want {
				t.Errorf("Document(%q) = %q, want %q", test.api, got, test.want)
			}
		})
	}
}

// A named REST root ending in /api/v3 keeps its mount as it escapes it and
// matches /api/v3 once each segment is decoded; any other root takes /graphql
// under itself.
func TestTheDocumentEndpointKeepsTheRESTRootsSpelling(t *testing.T) {
	for _, test := range []struct{ name, api, want string }{
		{name: "an escaped mount", api: "https://forge.example/team%3Ablue/api/v3", want: "https://forge.example/team%3Ablue/api/graphql"},
		{name: "an escaped root", api: "https://forge.example/api/%76%33", want: "https://forge.example/api/graphql"},
		{name: "a mount and a trailing slash", api: "https://forge.example/github/api/v3/", want: "https://forge.example/github/api/graphql"},
		{name: "a scoped IPv6 appliance", api: "https://[fe80::1%25eth0]/api/v3", want: "https://[fe80::1%25eth0]/api/graphql"},
		{name: "a root of its own", api: "https://forge.example/gh-api", want: "https://forge.example/gh-api/graphql"},
	} {
		t.Run(test.name, func(t *testing.T) {
			api, err := url.Parse(test.api)
			if err != nil {
				t.Fatalf("Setup: parsing %q: %v", test.api, err)
			}
			if got := DocumentURL(api); got != test.want {
				t.Errorf("DocumentURL(%q) = %q, want %q", test.api, got, test.want)
			}
		})
	}
}

// TestOnlyGitHubsBareOriginDerivesThePublicAPI holds the bearer on the origin
// the caller named: a port, a mount or plaintext under a github.com name is
// another server, so its root sits under its own web base.
func TestOnlyGitHubsBareOriginDerivesThePublicAPI(t *testing.T) {
	for _, test := range []struct {
		name, web, api string
		dotcom         bool
	}{
		{name: "github.com", web: "https://github.com", api: "https://api.github.com", dotcom: true},
		{name: "github.com with a trailing slash", web: "https://github.com/", api: "https://api.github.com", dotcom: true},
		{name: "github.com in capitals on 443", web: "https://GitHub.com:443", api: "https://api.github.com", dotcom: true},
		{name: "github.com's API host", web: "https://api.github.com", api: "https://api.github.com", dotcom: true},
		{name: "github.com on another port", web: "https://github.com:8443", api: "https://github.com:8443/api/v3"},
		{name: "a github.com mount", web: "https://github.com/mount", api: "https://github.com/mount/api/v3"},
		{name: "www.github.com on another port with a mount", web: "https://www.github.com:8443/mount", api: "https://www.github.com:8443/mount/api/v3"},
		{name: "github.com over plaintext", web: "http://github.com", api: "http://github.com/api/v3"},
		{name: "a dotted capital I in github.com", web: "https://g\u0130thub.com", api: "https://g%C4%B0thub.com/api/v3"},
		{name: "a dotted capital I in github.com's API host", web: "https://api.g\u0130thub.com", api: "https://api.g%C4%B0thub.com/api/v3"},
	} {
		t.Run(test.name, func(t *testing.T) {
			web, err := url.Parse(test.web)
			if err != nil {
				t.Fatalf("Setup: parsing %q: %v", test.web, err)
			}
			if got := IsDotcom(web); got != test.dotcom {
				t.Errorf("IsDotcom(%q) = %v, want %v", test.web, got, test.dotcom)
			}
			if got := APIRoot(web); got != test.api {
				t.Errorf("APIRoot(%q) = %q, want %q", test.web, got, test.api)
			}
		})
	}
}

func TestOnlyANeitherGitHubNorGHEOriginIsAnEnterpriseServer(t *testing.T) {
	for _, test := range []struct {
		name, web string
		server    bool
	}{
		{name: "github.com", web: "https://github.com"},
		{name: "github.com's API host", web: "https://api.github.com"},
		{name: "a GHE.com subdomain", web: "https://octo.ghe.com"},
		{name: "a GHE.com API host", web: "https://api.octo.ghe.com/"},
		{name: "a GHE.com subdomain in capitals on 443", web: "https://OCTO.GHE.com:443"},
		{name: "ghe.com itself", web: "https://ghe.com", server: true},
		{name: "a GHE.com name on another port", web: "https://octo.ghe.com:8443", server: true},
		{name: "a GHE.com name with a mount", web: "https://octo.ghe.com/mount", server: true},
		{name: "a GHE.com name over plaintext", web: "http://octo.ghe.com", server: true},
		{name: "a name ending past ghe.com", web: "https://octo.ghe.com.example", server: true},
		{name: "an appliance", web: "https://forge.example", server: true},
		{name: "a github.com mount", web: "https://github.com/mount", server: true},
		{name: "a dotted capital I in github.com", web: "https://g\u0130thub.com", server: true},
		{name: "a Kelvin sign in a GHE.com subdomain", web: "https://\u212Aube.ghe.com", server: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			u, err := url.Parse(test.web)
			if err != nil {
				t.Fatalf("Setup: parsing %q: %v", test.web, err)
			}
			if got := IsEnterpriseServer(u); got != test.server {
				t.Errorf("IsEnterpriseServer(%q) = %v, want %v", test.web, got, test.server)
			}
		})
	}
}

// TestTheUploadRootIsTheOneEachDescriptionNames holds the upload origin to
// the server each REST description gives "Upload a release asset":
// https://uploads.github.com in the 2026-03-10 description,
// https://HOSTNAME/api/uploads in Enterprise Server 3.19's, and
// uploads.SUBDOMAIN.ghe.com among GHE.com's hostnames
// (https://docs.github.com/en/enterprise-cloud@latest/admin/data-residency/network-details-for-ghecom).
func TestTheUploadRootIsTheOneEachDescriptionNames(t *testing.T) {
	for _, test := range []struct{ name, web, api, want string }{
		{name: "github.com", web: "https://github.com", api: "https://api.github.com", want: "https://uploads.github.com"},
		{name: "a GHE.com subdomain", web: "https://octo.ghe.com", api: "https://api.octo.ghe.com", want: "https://uploads.octo.ghe.com"},
		{name: "an appliance", web: "https://forge.example", api: "https://forge.example/api/v3", want: "https://forge.example/api/uploads"},
		{name: "an appliance's REST root apart from its web base", web: "https://www.forge.example/web", api: "https://forge.example/github/api/v3/", want: "https://forge.example/github/api/uploads"},
		{name: "an escaped REST root apart from its web base", web: "https://www.forge.example/web", api: "https://forge.example/team%3Ablue/api/%76%33", want: "https://forge.example/team%3Ablue/api/uploads"},
		{name: "a scoped IPv6 appliance", web: "https://[fe80::1%25eth0]", api: "https://[fe80::1%25eth0]/api/v3", want: "https://[fe80::1%25eth0]/api/uploads"},
		{name: "a REST root of its own under the web base", web: "https://forge.example/web", api: "https://forge.example/gh-api", want: "https://forge.example/web/api/uploads"},
		{name: "a plaintext loopback root", web: "http://127.0.0.1:8080", api: "http://127.0.0.1:8080", want: "http://127.0.0.1:8080/api/uploads"},
		{name: "ghe.com itself", web: "https://ghe.com", api: "https://api.ghe.com", want: "https://ghe.com/api/uploads"},
		{name: "github.com on another port", web: "https://github.com:8443", api: "https://api.github.com:8443", want: "https://github.com:8443/api/uploads"},
	} {
		t.Run(test.name, func(t *testing.T) {
			web, err := url.Parse(test.web)
			if err != nil {
				t.Fatalf("Setup: parsing %q: %v", test.web, err)
			}
			api, err := url.Parse(test.api)
			if err != nil {
				t.Fatalf("Setup: parsing %q: %v", test.api, err)
			}
			if got := UploadRoot(web, api); got != test.want {
				t.Errorf("UploadRoot(%q, %q) = %q, want %q", test.web, test.api, got, test.want)
			}
		})
	}
}
