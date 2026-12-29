package forgeapi_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/masked/maskedtest"
)

// connectionReviewed are the text fields of a connection, each with why it
// holds no secret.
var connectionReviewed = map[maskedtest.Field]string{
	{In: reflect.TypeFor[forgeapi.Connection](), Name: "WebBaseURL"}:    "the instance's origin, refused when it carries userinfo",
	{In: reflect.TypeFor[forgeapi.Connection](), Name: "APIBaseURL"}:    "the instance's API origin, refused when it carries userinfo",
	{In: reflect.TypeFor[forgeapi.Connection](), Name: "CABytes"}:       "the trust anchors' public certificates",
	{In: reflect.TypeFor[forgeapi.Connection](), Name: "ClientCert"}:    "the client's public certificate",
	{In: reflect.TypeFor[forgeapi.Connection](), Name: "Proxy"}:         "the proxy's URL, refused when it carries userinfo",
	{In: reflect.TypeFor[forgeapi.Connection](), Name: "ProxyUsername"}: "the account the proxy knows the connection as, the password beside it masked",
	{In: reflect.TypeFor[forgeapi.Header](), Name: "Name"}:              "a header's field name",
	{In: reflect.TypeFor[forgeapi.Connection](), Name: "Credential"}:    "encoded as nothing and printed as its kind, which TestConnection_printers_show_none_of_its_secrets holds with a source built to leak",
}

// leakingSource keeps its token where every printer that walks a value would
// find it: an exported field, a String and a MarshalJSON.
type leakingSource struct{ Held string }

func (s leakingSource) Token(context.Context) (string, error) { return s.Held, nil }
func (leakingSource) Kind() forgeapi.CredKind                 { return forgeapi.CredKindStatic }
func (leakingSource) State() forgeapi.CredState               { return forgeapi.CredValid }
func (s leakingSource) String() string                        { return s.Held }
func (s leakingSource) MarshalJSON() ([]byte, error)          { return json.Marshal(s.Held) }

func TestUnmasked_a_connection_carries_no_secret_in_clear(t *testing.T) {
	for _, reason := range connectionReviewed {
		if strings.TrimSpace(reason) == "" {
			t.Fatal("an allow entry has no reason")
		}
	}
	got := maskedtest.Unmasked(maskedtest.Allow{Fields: slices.Collect(maps.Keys(connectionReviewed))},
		reflect.TypeFor[forgeapi.Connection]())
	if len(got) > 0 {
		t.Errorf("Unmasked reported:\n%s", strings.Join(got, "\n"))
	}
}

func TestSecretNamed_a_connection_names_no_credential_in_clear(t *testing.T) {
	got := maskedtest.SecretNamed(maskedtest.NameAllow{}, reflect.TypeFor[forgeapi.Connection]())
	if len(got) > 0 {
		t.Errorf("SecretNamed reported:\n%s", strings.Join(got, "\n"))
	}
}

func TestConnection_printers_show_none_of_its_secrets(t *testing.T) {
	const (
		clientKey     = "test-client-key-material"
		gatewaySecret = "test-gateway-secret-value"
		proxyPassword = "test-proxy-password-value"
		sourceToken   = "test-source-token-value"
	)
	conn := forgeapi.Connection{
		WebBaseURL:    "https://forge.example.com",
		ClientCert:    []byte("test-client-certificate"),
		ClientKey:     masked.NewSecret(clientKey),
		Proxy:         "http://proxy.example.com:3128",
		ProxyUsername: "forge-client",
		ProxyPassword: masked.NewSecret(proxyPassword),
		Headers:       []forgeapi.Header{{Name: "X-Gateway-Secret", Value: masked.NewSecret(gatewaySecret)}},
		Credential:    leakingSource{Held: sourceToken},
	}
	for _, v := range []any{conn, &conn} {
		out := map[string]string{}
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
			out[verb] = fmt.Sprintf(verb, v)
		}
		var text, structured bytes.Buffer
		slog.New(slog.NewTextHandler(&text, nil)).Info("printed", "value", v)
		slog.New(slog.NewJSONHandler(&structured, nil)).Info("printed", "value", v)
		out["slog text"], out["slog JSON"] = text.String(), structured.String()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("json.Marshal(%T) = %v", v, err)
		}
		out["json.Marshal"] = string(b)
		for printer, got := range out {
			for _, secret := range []string{clientKey, gatewaySecret, proxyPassword, sourceToken} {
				if maskedtest.Leak(got, secret) {
					t.Errorf("%s of a %T carries %q: %q", printer, v, secret, got)
				}
			}
			if printer == "json.Marshal" || printer == "%x" {
				continue
			}
			for _, shown := range []string{"forge.example.com", "proxy.example.com", "static"} {
				if !strings.Contains(got, shown) {
					t.Errorf("%s of a %T = %q, want it to show %q: the printers keep every other field and the source's kind", printer, v, got, shown)
				}
			}
		}
	}
}

// TestConnection_printers_withhold_URL_credentials_and_a_bundled_key holds the
// two secrets a connection can carry outside its masked fields before Open
// refuses them: a URL's userinfo, query or fragment, and a private key in a
// combined PEM file given as ClientCert or CABytes.
func TestConnection_printers_withhold_URL_credentials_and_a_bundled_key(t *testing.T) {
	keyBody := []byte("test-bundled-private-key-material")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("test-certificate-body")})
	key := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyBody})
	conn := forgeapi.Connection{
		WebBaseURL: "https://web-user:test-web-password@forge.example.com/?private_token=test-web-query",
		APIBaseURL: "https://forge.example.com/api/v4#test-api-fragment",
		CABytes:    slices.Concat(cert, key),
		ClientCert: slices.Concat(key, cert),
		Proxy:      "http://proxy-user:test-proxy-password@proxy.example.com:3128/?auth=test-proxy-query",
		Credential: leakingSource{Held: "test-source-token-value"},
	}
	secrets := []string{
		"test-web-password", "web-user", "test-web-query", "test-api-fragment",
		"test-proxy-password", "proxy-user", "test-proxy-query",
		"PRIVATE KEY", base64.StdEncoding.EncodeToString(keyBody), string(keyBody),
	}
	for _, v := range []any{conn, &conn} {
		out := map[string]string{}
		for _, verb := range []string{"%v", "%+v", "%s"} {
			out[verb] = fmt.Sprintf(verb, v)
		}
		var text, structured bytes.Buffer
		slog.New(slog.NewTextHandler(&text, nil)).Info("printed", "value", v)
		slog.New(slog.NewJSONHandler(&structured, nil)).Info("printed", "value", v)
		out["slog text"], out["slog JSON"] = text.String(), structured.String()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("json.Marshal(%T) = %v", v, err)
		}
		var decoded struct{ CABytes, ClientCert []byte }
		if err := json.Unmarshal(b, &decoded); err != nil {
			t.Fatalf("json.Unmarshal(%s) = %v", b, err)
		}
		out["json.Marshal"] = string(b) + string(decoded.CABytes) + string(decoded.ClientCert)
		for printer, got := range out {
			for _, secret := range secrets {
				if strings.Contains(got, secret) {
					t.Errorf("%s of a %T carries %q: %q", printer, v, secret, got)
				}
			}
		}
		for _, field := range [][]byte{decoded.CABytes, decoded.ClientCert} {
			if !bytes.Equal(field, cert) {
				t.Errorf("json.Marshal(%T) encodes a bundle as %q, want its certificate alone %q", v, field, cert)
			}
		}
		for _, shown := range []string{"https://redacted@forge.example.com/?redacted", "https://forge.example.com/api/v4", "http://redacted@proxy.example.com:3128/?redacted"} {
			if !strings.Contains(out["json.Marshal"], shown) || !strings.Contains(out["%+v"], shown) {
				t.Errorf("%T prints without %q: the URL keeps its origin and path, and shows that it carried what it withholds\njson: %s\n%%+v: %s", v, shown, out["json.Marshal"], out["%+v"])
			}
		}
	}
}

// TestConnection_printers_withhold_userinfo_the_URL_parser_does_not_separate
// holds the forms whose userinfo net/url reads as a scheme and an opaque
// part, or as the host once a '#' or '/' in the password ends the authority:
// each prints as "redacted" whole, on every URL field and printer.
func TestConnection_printers_withhold_userinfo_the_URL_parser_does_not_separate(t *testing.T) {
	cases := map[string]string{
		"scheme-less":            "proxy-user:test-pass-word@proxy.example.com:3128",
		"scheme then opaque":     "http:proxy-user:test-pass-word@proxy.example.com:3128",
		"fragment-split":         "http://proxy-user:12#test-pass-word@proxy.example.com:3128",
		"path-split":             "http://proxy-user:12/test-pass-word@proxy.example.com:3128",
		"no host":                "http:///proxy-user:test-pass-word",
		"fragment-split, https":  "https://proxy-user:12#test-pass-word@forge.example.com",
		"scheme-less, a mount":   "proxy-user:test-pass-word@forge.example.com/gitlab",
		"path-split, a username": "https://proxy-user:34/test-pass-word@forge.example.com",
	}
	// The needles ":12" and ":34" are port-like fragments of the withheld
	// passwords; slog's timestamp must not be searched, as its minutes or
	// seconds can read ":12" or ":34".
	noClock := &slog.HandlerOptions{ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 && a.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return a
	}}
	for name, raw := range cases {
		for field, conn := range map[string]forgeapi.Connection{
			"WebBaseURL": {WebBaseURL: raw},
			"APIBaseURL": {APIBaseURL: raw},
			"Proxy":      {Proxy: raw},
		} {
			out := map[string]string{}
			for _, verb := range []string{"%v", "%+v", "%s"} {
				out[verb] = fmt.Sprintf(verb, conn)
			}
			var text, structured bytes.Buffer
			slog.New(slog.NewTextHandler(&text, noClock)).Info("printed", "value", conn)
			slog.New(slog.NewJSONHandler(&structured, noClock)).Info("printed", "value", conn)
			out["slog text"], out["slog JSON"] = text.String(), structured.String()
			b, err := json.Marshal(conn)
			if err != nil {
				t.Fatalf("%s: json.Marshal = %v", name, err)
			}
			out["json.Marshal"] = string(b)
			for printer, got := range out {
				for _, secret := range []string{"proxy-user", "test-pass-word", ":12", ":34"} {
					if strings.Contains(got, secret) {
						t.Errorf("%s in %s: %s carries %q: %q", name, field, printer, secret, got)
					}
				}
			}
			if want := `"` + field + `":"redacted"`; !strings.Contains(out["json.Marshal"], want) {
				t.Errorf("%s in %s: json.Marshal = %s, want %s", name, field, out["json.Marshal"], want)
			}
		}
	}
}
