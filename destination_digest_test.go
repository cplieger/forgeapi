package forgeapi_test

import (
	"encoding/hex"
	"net/http"
	"net/url"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/go/core/masked"
)

// fixedDestinationKey is the containment key the digest vectors are written
// under.
var fixedDestinationKey = []byte("0123456789abcdef0123456789abcdef")

func atRest(t *testing.T, conn forgeapi.Connection, opts ...forgeapi.Option) [32]byte {
	t.Helper()
	sum, err := link.DestinationAtRest(conn, opts)
	if err != nil {
		t.Fatalf("DestinationAtRest(%v) = %v", conn, err)
	}
	return sum
}

// TestDestinationDigestVectors pins both digests, computed apart from this
// package from their encoding: SHA-256 over uvarint-length-prefixed web, api,
// a derived byte (1 where api is empty) and the containment digest, itself
// HMAC-SHA256 under the key (Digest) or SHA-256 (the stored form) over the
// length-prefixed containment fields.
func TestDestinationDigestVectors(t *testing.T) {
	forgeapi.SetDestinationKey(t, fixedDestinationKey)
	cases := []struct {
		name           string
		conn           forgeapi.Connection
		digest, atRest string
	}{
		{
			"explicit",
			forgeapi.Connection{WebBaseURL: "https://forge.example.com", APIBaseURL: "https://forge.example.com/api/v1"},
			"e6fc09f83ed16addbb88d64d6084abcf97d5671b956fe4ab9009adc729e07829",
			"bf6244ccd05adaa23cc54ba79517915f8c52c6d99fec9c5726fd736c87fb0baa",
		},
		{
			"derived",
			forgeapi.Connection{WebBaseURL: "https://forge.example.com"},
			"39e5113cce0bdf4000266459f51c251296b19af84fa379ba4379c78b898ff4b6",
			"7b8291c2007c157faabed1cc58ad3a92f4d995d7e0c4e8a6f0f284ce96fb22fc",
		},
		{
			"split_host",
			forgeapi.Connection{WebBaseURL: "https://forge.example.com", APIBaseURL: "https://api.example.com"},
			"137f56be080e40b869ac646d5a34297873525a1a5510053fabaa1486736ee6ec",
			"b98648542b2e66335b1a5f95cfaa8743ae7aa2efac7729bccf0e0337c41bc075",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := mustDestination(t, tc.conn).Digest()
			if got := hex.EncodeToString(d[:]); got != tc.digest {
				t.Errorf("Digest = %s, want %s", got, tc.digest)
			}
			r := atRest(t, tc.conn)
			if got := hex.EncodeToString(r[:]); got != tc.atRest {
				t.Errorf("DestinationAtRest = %s, want %s", got, tc.atRest)
			}
		})
	}
}

func TestAnExplicitAndADerivedDestinationDigestApart(t *testing.T) {
	derived := forgeapi.Connection{WebBaseURL: "https://forge.example.com"}
	explicit := pin(derived, forgeapi.FamilyGitea)
	if mustDestination(t, derived).Digest() == mustDestination(t, explicit).Digest() {
		t.Error("a derived destination and the explicit one its derivation reaches share a digest")
	}
	if atRest(t, derived) == atRest(t, explicit) {
		t.Error("a derived destination and the explicit one its derivation reaches share a stored digest")
	}
}

func TestDigestFollowsEquality(t *testing.T) {
	base := forgeapi.Connection{WebBaseURL: "https://forge.example.com", APIBaseURL: "https://forge.example.com/api/v1"}
	respelled := forgeapi.Connection{WebBaseURL: "HTTPS://Forge.Example.COM:443/", APIBaseURL: "https://FORGE.example.com/api/v1/"}
	if mustDestination(t, base) != mustDestination(t, respelled) {
		t.Fatal("Setup: two spellings of one destination answer two destinations")
	}
	if mustDestination(t, base).Digest() != mustDestination(t, respelled).Digest() {
		t.Error("two equal destinations answer two digests")
	}
	if atRest(t, base) != atRest(t, respelled) {
		t.Error("two equal destinations answer two stored digests")
	}
	changed := map[string]forgeapi.Connection{
		"web":    {WebBaseURL: "https://other.example.com", APIBaseURL: base.APIBaseURL},
		"api":    {WebBaseURL: base.WebBaseURL, APIBaseURL: "https://forge.example.com/api/v2"},
		"policy": {WebBaseURL: base.WebBaseURL, APIBaseURL: base.APIBaseURL, CABytes: []byte("ca")},
	}
	for name, conn := range changed {
		t.Run(name, func(t *testing.T) {
			if mustDestination(t, conn).Digest() == mustDestination(t, base).Digest() {
				t.Errorf("a destination differing in %s answers the same digest", name)
			}
			if atRest(t, conn) == atRest(t, base) {
				t.Errorf("a destination differing in %s answers the same stored digest", name)
			}
		})
	}
}

func TestTheAtRestDigestSurvivesANewProcessKey(t *testing.T) {
	conn := forgeapi.Connection{
		WebBaseURL:    "https://forge.example.com",
		Proxy:         "https://proxy.example.com",
		ProxyUsername: "user",
		ProxyPassword: masked.NewSecret("pw"),
	}
	forgeapi.SetDestinationKey(t, fixedDestinationKey)
	digest, stored := mustDestination(t, conn).Digest(), atRest(t, conn)
	forgeapi.SetDestinationKey(t, []byte("another process's containment key"))
	if mustDestination(t, conn).Digest() == digest {
		t.Error("Digest is the same under another process key, so a printed destination could be guessed offline")
	}
	if atRest(t, conn) != stored {
		t.Error("the stored digest changed with the process key")
	}
}

func TestTheAtRestDigestCoversEveryContainmentField(t *testing.T) {
	web := "https://forge.example.com"
	header := forgeapi.Header{Name: "X-Gateway", Value: masked.NewSecret("one")}
	proxied := forgeapi.Connection{WebBaseURL: web, Proxy: "https://proxy.example.com"}
	withUser := proxied
	withUser.ProxyUsername = "user"
	withPassword := withUser
	withPassword.ProxyPassword = masked.NewSecret("pw")
	withHeader := forgeapi.Connection{WebBaseURL: web, Headers: []forgeapi.Header{header}}
	cases := []struct {
		name       string
		from, to   forgeapi.Connection
		opts       []forgeapi.Option
		equalWants bool
	}{
		{name: "ca_bytes", from: forgeapi.Connection{WebBaseURL: web}, to: forgeapi.Connection{WebBaseURL: web, CABytes: []byte("ca")}},
		{name: "client_cert", from: forgeapi.Connection{WebBaseURL: web}, to: forgeapi.Connection{WebBaseURL: web, ClientCert: []byte("cert")}},
		{name: "client_key", from: forgeapi.Connection{WebBaseURL: web}, to: forgeapi.Connection{WebBaseURL: web, ClientKey: masked.NewSecret("key")}},
		{name: "proxy", from: forgeapi.Connection{WebBaseURL: web}, to: proxied},
		{name: "proxy_username", from: proxied, to: withUser},
		{name: "proxy_password", from: withUser, to: withPassword},
		{name: "header", from: forgeapi.Connection{WebBaseURL: web}, to: withHeader},
		{name: "header_value", from: withHeader, to: forgeapi.Connection{WebBaseURL: web, Headers: []forgeapi.Header{{Name: header.Name, Value: masked.NewSecret("two")}}}},
		{name: "header_name", from: withHeader, to: forgeapi.Connection{WebBaseURL: web, Headers: []forgeapi.Header{{Name: "X-Other", Value: header.Value}}}},
		{name: "header_name_case", from: withHeader, to: forgeapi.Connection{WebBaseURL: web, Headers: []forgeapi.Header{{Name: "x-gateway", Value: header.Value}}}, equalWants: true},
		{name: "machines_proxy", from: forgeapi.Connection{WebBaseURL: web}, to: forgeapi.Connection{WebBaseURL: web}, opts: []forgeapi.Option{forgeapi.WithProxy(func(*http.Request) (*url.URL, error) { return url.Parse("http://ada:pw@proxy.example.com:3128") })}, equalWants: true},
		{name: "private_option", from: forgeapi.Connection{WebBaseURL: web}, to: forgeapi.Connection{WebBaseURL: web}, opts: []forgeapi.Option{forgeapi.WithPrivateAddresses(true)}},
		{name: "plaintext_option", from: forgeapi.Connection{WebBaseURL: web}, to: forgeapi.Connection{WebBaseURL: web}, opts: []forgeapi.Option{forgeapi.WithPlaintextHTTP(true)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if equal := atRest(t, tc.from) == atRest(t, tc.to, tc.opts...); equal != tc.equalWants {
				t.Errorf("stored digests equal = %t across %s, want %t", equal, tc.name, tc.equalWants)
			}
		})
	}
	t.Run("credential_is_not_part", func(t *testing.T) {
		conn := withStatic(t, forgeapi.Connection{WebBaseURL: web})
		if atRest(t, conn) != atRest(t, forgeapi.Connection{WebBaseURL: web}) {
			t.Error("the credential changed the stored digest")
		}
	})
}

func TestTheAtRestDigestRefusesWhatDestinationOfRefuses(t *testing.T) {
	cases := map[string]forgeapi.Connection{
		"no_web_base":                 {},
		"plaintext":                   {WebBaseURL: "http://forge.example.com"},
		"a_proxy_login_with_no_proxy": {WebBaseURL: "https://forge.example.com", ProxyUsername: "user"},
	}
	for name, conn := range cases {
		t.Run(name, func(t *testing.T) {
			_, want := forgeapi.DestinationOf(conn)
			fe, ok := want.(*forgeapi.Error)
			if !ok {
				t.Fatalf("Setup: DestinationOf = %v, want a refusal", want)
			}
			if _, err := link.DestinationAtRest(conn, []forgeapi.Option(nil)); !isCode(err, fe.Code) {
				t.Errorf("DestinationAtRest = %v, want %q", err, fe.Code)
			}
		})
	}
}
