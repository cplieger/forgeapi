package forgeapi_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/masked"
)

// boundSource answers dest as the destination its tokens are for.
type boundSource struct{ dest forgeapi.Destination }

func (boundSource) Token(context.Context) (string, error) { return "bound-token", nil }
func (boundSource) Kind() forgeapi.CredKind               { return forgeapi.CredKindStatic }
func (boundSource) State() forgeapi.CredState             { return forgeapi.CredValid }
func (s boundSource) Destination() forgeapi.Destination   { return s.dest }

func mustDestination(t *testing.T, conn forgeapi.Connection, opts ...forgeapi.Option) forgeapi.Destination {
	t.Helper()
	d, err := forgeapi.DestinationOf(conn, opts...)
	if err != nil {
		t.Fatalf("DestinationOf(%v) = %v", conn, err)
	}
	return d
}

func TestDestinationOfAnswersTheCanonicalBases(t *testing.T) {
	web := forgeapi.Connection{WebBaseURL: "https://forge.example.com/forge"}
	cases := []struct {
		name     string
		conn     forgeapi.Connection
		web, api string
	}{
		{"derived", web, "https://forge.example.com/forge", ""},
		{"another_spelling", forgeapi.Connection{WebBaseURL: "HTTPS://Forge.Example.COM:443/forge/"}, "https://forge.example.com/forge", ""},
		{"explicit", forgeapi.Connection{WebBaseURL: web.WebBaseURL, APIBaseURL: "https://api.example.com:8443/v4/"}, "https://forge.example.com/forge", "https://api.example.com:8443/v4"},
		{"pinned_gitlab", pin(web, forgeapi.FamilyGitLab), "https://forge.example.com/forge", "https://forge.example.com/forge/api/v4"},
		{"pinned_ghes", pin(web, forgeapi.FamilyGitHub), "https://forge.example.com/forge", "https://forge.example.com/forge/api/v3"},
		{"pinned_gitea", pin(web, forgeapi.FamilyGitea), "https://forge.example.com/forge", "https://forge.example.com/forge/api/v1"},
		{"pinned_github_com", pin(forgeapi.Connection{WebBaseURL: "https://github.com"}, forgeapi.FamilyGitHub), "https://github.com", "https://api.github.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := mustDestination(t, tc.conn)
			if d.Web() != tc.web || d.API() != tc.api {
				t.Errorf("DestinationOf = (web %q, api %q), want (%q, %q)", d.Web(), d.API(), tc.web, tc.api)
			}
		})
	}
	if mustDestination(t, cases[0].conn) != mustDestination(t, cases[1].conn) {
		t.Error("two spellings of one web base answer two destinations")
	}
}

func TestDestinationOfRefusesWhatOpenRefusesOnABaseOrAProxy(t *testing.T) {
	cases := []struct {
		name string
		conn forgeapi.Connection
		want string
	}{
		{"no_web_base", forgeapi.Connection{}, forgeapi.CodeConnectionInvalid},
		{"userinfo", forgeapi.Connection{WebBaseURL: "https://user@forge.example.com"}, forgeapi.CodeConnectionInvalid},
		{"a_host_outside_ascii", forgeapi.Connection{WebBaseURL: "https://evİl.example"}, forgeapi.CodeConnectionInvalid},
		{"an_escaped_host_outside_ascii", forgeapi.Connection{WebBaseURL: "https://ev%C4%B0l.example"}, forgeapi.CodeConnectionInvalid},
		{"an_api_host_outside_ascii", forgeapi.Connection{WebBaseURL: "https://evil.example", APIBaseURL: "https://evİl.example/api/v1"}, forgeapi.CodeConnectionInvalid},
		{"plaintext", forgeapi.Connection{WebBaseURL: "http://forge.example.com"}, forgeapi.CodePlaintextRefused},
		{"private_web", forgeapi.Connection{WebBaseURL: "https://10.0.0.1"}, forgeapi.CodePrivateAddressRefused},
		{"private_api", forgeapi.Connection{WebBaseURL: "https://forge.example.com", APIBaseURL: "https://forge"}, forgeapi.CodePrivateAddressRefused},
		{"unknown_family", forgeapi.Connection{WebBaseURL: "https://forge.example.com", Family: forgeapi.Family(99)}, forgeapi.CodeConnectionInvalid},
		{"a_socks5h_proxy", forgeapi.Connection{WebBaseURL: "https://forge.example.com", Proxy: "socks5h://proxy.example.com"}, forgeapi.CodeConnectionInvalid},
		{"a_proxy_login_with_no_proxy", forgeapi.Connection{WebBaseURL: "https://forge.example.com", ProxyUsername: "user"}, forgeapi.CodeConnectionInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := forgeapi.DestinationOf(tc.conn)
			if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != tc.want {
				t.Errorf("DestinationOf = %v, want %q", err, tc.want)
			}
		})
	}
	malformedProxies := map[string]string{
		"an_empty_proxy_host":         "http://:3128",
		"a_zoned_proxy_address":       "http://[fe80::1%25eth0]:3128",
		"an_empty_proxy_label":        "http://a..b:3128",
		"a_hyphen_bounded_proxy_name": "socks5://-bad.example:1080",
		"a_numeric_last_proxy_label":  "http://proxy.123:3128",
		"a_hex_ipv4_proxy":            "http://0x7f000001:3128",
	}
	for name, proxy := range malformedProxies {
		t.Run(name, func(t *testing.T) {
			_, err := forgeapi.DestinationOf(forgeapi.Connection{WebBaseURL: "https://forge.example.com", Proxy: proxy})
			if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeConnectionInvalid {
				t.Errorf("DestinationOf with proxy %q = %v, want %q", proxy, err, forgeapi.CodeConnectionInvalid)
			}
		})
	}
}

// TestDestinationOfAcceptsALANProxyWithoutThePrivateAddressOptIn holds
// [forgeapi.WithPrivateAddresses] to the forge's addresses: a proxy on a
// private literal or a single-label name is the operator's own setting.
func TestDestinationOfAcceptsALANProxyWithoutThePrivateAddressOptIn(t *testing.T) {
	for name, proxy := range map[string]string{
		"a_private_ipv4_literal": "http://10.0.0.5:3128",
		"a_private_ipv6_literal": "http://[fd00::1]:3128",
		"a_single_label_name":    "http://squid:3128",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := forgeapi.DestinationOf(forgeapi.Connection{WebBaseURL: "https://forge.example.com", Proxy: proxy}); err != nil {
				t.Errorf("DestinationOf with proxy %q = %v, want a destination", proxy, err)
			}
		})
	}
}

// TestABaseOutsideASCIIIsRefusedOnALANConnection holds a base's host to ASCII
// where no address check refuses it first: "evİl.example" lowercases to
// "evil.example" but is dialed at its IDNA form, so a source bound to one would
// open on the other.
func TestABaseOutsideASCIIIsRefusedOnALANConnection(t *testing.T) {
	lan := forgeapi.WithPrivateAddresses(true)
	bound := boundSource{dest: mustDestination(t, forgeapi.Connection{WebBaseURL: "https://evil.example"}, lan)}
	for _, web := range []string{"https://evİl.example", "https://ev%C4%B0l.example"} {
		if _, err := forgeapi.DestinationOf(forgeapi.Connection{WebBaseURL: web}, lan); !isCode(err, forgeapi.CodeConnectionInvalid) {
			t.Errorf("DestinationOf(%q) = %v, want %q", web, err, forgeapi.CodeConnectionInvalid)
		}
		client, err := forgeapi.Open(t.Context(), forgeapi.Connection{WebBaseURL: web, Credential: bound}, lan)
		if client != nil {
			client.Close()
		}
		if !isCode(err, forgeapi.CodeConnectionInvalid) {
			t.Errorf("Open(%q) with a source bound to evil.example = %v, want %q", web, err, forgeapi.CodeConnectionInvalid)
		}
	}
}

func TestEveryContainmentSettingIsPartOfTheDestination(t *testing.T) {
	base := forgeapi.Connection{WebBaseURL: "https://forge.example.com"}
	want := mustDestination(t, base)
	header := forgeapi.Header{Name: "X-Gateway", Value: masked.NewSecret("one")}
	cases := map[string]struct {
		conn forgeapi.Connection
		opts []forgeapi.Option
	}{
		"ca_bytes":         {conn: forgeapi.Connection{CABytes: []byte("ca")}},
		"client_cert":      {conn: forgeapi.Connection{ClientCert: []byte("cert")}},
		"client_key":       {conn: forgeapi.Connection{ClientKey: masked.NewSecret("key")}},
		"proxy":            {conn: forgeapi.Connection{Proxy: "https://proxy.example.com"}},
		"header":           {conn: forgeapi.Connection{Headers: []forgeapi.Header{header}}},
		"private_option":   {opts: []forgeapi.Option{forgeapi.WithPrivateAddresses(true)}},
		"plaintext_option": {opts: []forgeapi.Option{forgeapi.WithPlaintextHTTP(true)}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			conn := tc.conn
			conn.WebBaseURL = base.WebBaseURL
			if got := mustDestination(t, conn, tc.opts...); got == want {
				t.Errorf("a connection differing in %s answers the same destination", name)
			}
		})
	}
	t.Run("proxy_login", func(t *testing.T) {
		proxied := forgeapi.Connection{WebBaseURL: base.WebBaseURL, Proxy: "https://proxy.example.com"}
		user := proxied
		user.ProxyUsername = "user"
		password := user
		password.ProxyPassword = masked.NewSecret("pw")
		if mustDestination(t, proxied) == mustDestination(t, user) {
			t.Error("a proxy username changed nothing in the destination")
		}
		if mustDestination(t, user) == mustDestination(t, password) {
			t.Error("a proxy password changed nothing in the destination")
		}
	})
	t.Run("header_value", func(t *testing.T) {
		one := forgeapi.Connection{WebBaseURL: base.WebBaseURL, Headers: []forgeapi.Header{header}}
		two := one
		two.Headers = []forgeapi.Header{{Name: header.Name, Value: masked.NewSecret("two")}}
		if mustDestination(t, one) == mustDestination(t, two) {
			t.Error("two header values answer one destination")
		}
	})
	t.Run("header_name_case", func(t *testing.T) {
		one := forgeapi.Connection{WebBaseURL: base.WebBaseURL, Headers: []forgeapi.Header{header}}
		two := one
		two.Headers = []forgeapi.Header{{Name: strings.ToLower(header.Name), Value: header.Value}}
		if mustDestination(t, one) != mustDestination(t, two) {
			t.Error("one header name in two cases answers two destinations")
		}
	})
	t.Run("credential_is_not_part", func(t *testing.T) {
		conn := base
		conn.Credential = probeCredential{}
		if mustDestination(t, conn) != want {
			t.Error("the credential changed the destination")
		}
	})
}

// countingForge counts every request and answers none of them with a family.
func countingForge(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	return srv, &sent
}

func fakeOptions(srv *httptest.Server) []forgeapi.Option {
	return []forgeapi.Option{
		forgeapi.WithWireTransport(srv.Client().Transport),
		forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true),
		forgeapi.WithLogger(slog.New(slog.DiscardHandler)),
	}
}

func TestABoundSourceForAnotherDestinationIsRefusedBeforeAnyRequest(t *testing.T) {
	srv, sent := countingForge(t)
	opts := fakeOptions(srv)
	web := forgeapi.Connection{WebBaseURL: srv.URL}
	explicit := forgeapi.Connection{WebBaseURL: srv.URL, APIBaseURL: srv.URL + "/api/v4"}
	cases := []struct {
		name         string
		built, opens forgeapi.Connection
	}{
		{"another_web_base", forgeapi.Connection{WebBaseURL: srv.URL + "/other"}, web},
		{"explicit_source_on_derived", explicit, web},
		{"derived_source_on_explicit", web, explicit},
		{"pinned_root_beside_explicit", pin(web, forgeapi.FamilyGitLab), pin(forgeapi.Connection{WebBaseURL: srv.URL, APIBaseURL: srv.URL + "/api/v1"}, forgeapi.FamilyGitLab)},
		{"another_header", forgeapi.Connection{WebBaseURL: srv.URL, Headers: []forgeapi.Header{{Name: "X-Gateway", Value: masked.NewSecret("one")}}}, web},
		{"another_ca_bundle", web, forgeapi.Connection{WebBaseURL: srv.URL, CABytes: []byte("other")}},
		{"zero_destination", forgeapi.Connection{}, web},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var dest forgeapi.Destination
			if tc.built.WebBaseURL != "" {
				dest = mustDestination(t, tc.built, opts...)
			}
			conn := tc.opens
			conn.Credential = boundSource{dest: dest}
			client, err := forgeapi.Open(t.Context(), conn, opts...)
			if client != nil {
				client.Close()
			}
			if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeConnectionInvalid {
				t.Errorf("Open = %v, want %q", err, forgeapi.CodeConnectionInvalid)
			}
		})
	}
	if n := sent.Load(); n != 0 {
		t.Errorf("the refused connections sent %d requests, want none", n)
	}
}

func TestABoundSourceForItsOwnDestinationOpens(t *testing.T) {
	srv, sent := countingForge(t)
	opts := fakeOptions(srv)
	t.Run("pinned", func(t *testing.T) {
		conn := pin(forgeapi.Connection{WebBaseURL: srv.URL, Headers: []forgeapi.Header{{Name: "X-Gateway", Value: masked.NewSecret("one")}}}, forgeapi.FamilyGitLab)
		built := conn
		built.Headers = []forgeapi.Header{{Name: "x-gateway", Value: masked.NewSecret("one")}}
		conn.Credential = boundSource{dest: mustDestination(t, built, opts...)}
		client, err := forgeapi.Open(t.Context(), conn, opts...)
		if err != nil {
			t.Fatalf("Open = %v, want a client", err)
		}
		client.Close()
	})
	t.Run("detected", func(t *testing.T) {
		conn := forgeapi.Connection{WebBaseURL: srv.URL + "/"}
		conn.Credential = boundSource{dest: mustDestination(t, forgeapi.Connection{WebBaseURL: srv.URL}, opts...)}
		_, err := forgeapi.Open(t.Context(), conn, opts...)
		if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeFamilyUndetected {
			t.Errorf("Open on a fake answering no family = %v, want %q after the walk", err, forgeapi.CodeFamilyUndetected)
		}
		if sent.Load() == 0 {
			t.Error("the walk sent no request")
		}
	})
}

func TestAConnectionPrintsABoundSourcesWebBase(t *testing.T) {
	built := forgeapi.Connection{WebBaseURL: "https://forge.example.com/forge"}
	conn := built
	conn.Credential = boundSource{dest: mustDestination(t, built)}
	for _, got := range []string{fmt.Sprintf("%v", conn), fmt.Sprintf("%+v", &conn)} {
		if !strings.Contains(got, "static for https://forge.example.com/forge") {
			t.Errorf("printed %q, want the source's kind and web base", got)
		}
		if strings.Contains(got, "bound-token") {
			t.Errorf("printed %q, which carries the token", got)
		}
	}
}
