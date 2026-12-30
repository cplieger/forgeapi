package creds_test

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/core/masked/maskedtest"
)

const (
	plantedToken      = "planted-access-token-value"
	plantedRefresh    = "planted-refresh-token-value"
	plantedDeviceCode = "planted-device-code-value"
	plantedMinted     = "ghs_minted"
	plantedProxy      = "planted-proxy-password"
)

// renderings is v through every printer a caller or a log line reaches.
func renderings(t *testing.T, v any) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
		out[verb] = fmt.Sprintf(verb, v)
	}
	if b, err := json.Marshal(v); err == nil {
		out["json"] = string(b)
	} else if _, isErr := v.(error); !isErr {
		t.Errorf("json.Marshal(%T) = %v", v, err)
	}
	for handler, h := range map[string]func(*bytes.Buffer) slog.Handler{
		"slog_json": func(w *bytes.Buffer) slog.Handler { return slog.NewJSONHandler(w, nil) },
		"slog_text": func(w *bytes.Buffer) slog.Handler { return slog.NewTextHandler(w, nil) },
	} {
		var buf bytes.Buffer
		slog.New(h(&buf)).Info("read", "value", v)
		out[handler] = buf.String()
	}
	return out
}

// checkPrintsNone fails t for each rendering of v that shows one of secrets.
func checkPrintsNone(t *testing.T, name string, v any, secrets ...string) {
	t.Helper()
	for how, got := range renderings(t, v) {
		for _, secret := range secrets {
			if maskedtest.Leak(got, secret) {
				t.Errorf("%s through %s shows a planted secret: %s", name, how, got)
			}
		}
	}
}

// TestTheRecordTypesPrintNoSecret plants tokens in a Record, then reads every
// printer of the record, its entry, its stored form and its parts.
func TestTheRecordTypesPrintNoSecret(t *testing.T) {
	rec := fullRecord(t)
	rec.Token, rec.RefreshToken, rec.AppKey = masked.NewSecret(plantedToken), masked.NewSecret(plantedRefresh), masked.Secret{}
	stored, err := rec.Stored()
	if err != nil {
		t.Fatalf("Setup: Stored = %v", err)
	}
	entry := creds.Entry{Record: rec, Present: true}
	if !strings.Contains(fmt.Sprintf("%+v", rec), "Account:person") {
		t.Fatal("Setup: the record's printer shows none of its fields, so the leak checks prove nothing")
	}
	secrets := []string{plantedToken, plantedRefresh}
	values := map[string]any{"record": rec, "record_pointer": &rec, "entry": entry, "stored": stored, "destination": rec.Destination}
	for name, v := range values {
		checkPrintsNone(t, name, v, secrets...)
	}

	allow := maskedtest.Allow{
		Masked: []reflect.Type{reflect.TypeFor[creds.DestinationDigest]()},
		Types:  []reflect.Type{reflect.TypeFor[time.Time]()},
		Fields: []maskedtest.Field{
			{In: reflect.TypeFor[creds.Record](), Name: "WebBaseURL"},
			{In: reflect.TypeFor[creds.Record](), Name: "ClientID"},
			{In: reflect.TypeFor[creds.Record](), Name: "Scopes"},
			{In: reflect.TypeFor[creds.Record](), Name: "Account"},
		},
	}
	for _, line := range maskedtest.Unmasked(allow, reflect.TypeFor[creds.Record](), reflect.TypeFor[creds.Entry](), reflect.TypeFor[creds.Stored]()) {
		t.Errorf("a field can carry a secret in clear: %s", line)
	}
}

// TestTheSourceTypesPrintNoSecret reads every printer of a device grant
// holding its device code, an App key, an App source holding a minted token,
// the token it mints, and a stored source with its custody, none of which may
// show the digest that confirms a guessed proxy password either.
func TestTheSourceTypesPrintNoSecret(t *testing.T) {
	w := newGrantWire(`{"device_code":"` + plantedDeviceCode + `","user_code":"WDJB-MJHT","verification_uri":"` + grantWeb +
		`/login/device","expires_in":900,"interval":5}`)
	grant := startGrant(t, w)

	priv := appPrivateKey(t)
	der := x509.MarshalPKCS1PrivateKey(priv)
	keySecrets := []string{priv.D.String(), priv.Primes[0].String(), fmt.Sprintf("%x", priv.D.Bytes()), base64.StdEncoding.EncodeToString(der)[100:140]}
	key, err := creds.ParseAppKeyPEM("123456", pkcs1PEM(priv))
	if err != nil {
		t.Fatalf("Setup: ParseAppKeyPEM = %v", err)
	}

	f := newMintingFake(t)
	src, err := creds.NewAppSource(f.conn(), key, creds.AppSourceConfig{Installation: creds.InstallationByID(42), Grant: creds.FullGrant()}, quiet()...)
	if err != nil {
		t.Fatalf("Setup: NewAppSource = %v", err)
	}
	if tok, err := src.Token(t.Context()); err != nil || tok != plantedMinted {
		t.Fatalf("Setup: Token = %q, %v, want the minted token held", tok, err)
	}
	minted, err := src.Mint(t.Context())
	if err != nil || minted.Token.Reveal() != plantedMinted {
		t.Fatalf("Setup: Mint = %v, want the minted token", err)
	}

	conn := forgeapi.Connection{WebBaseURL: "https://gitlab.example.com", Family: forgeapi.FamilyGitLab, Proxy: "http://proxy.example:8080", ProxyUsername: "proxy", ProxyPassword: masked.NewSecret(plantedProxy)}
	rows := newStore()
	draft := due(t, conn, quiet()...)
	draft.Token, draft.RefreshToken = masked.NewSecret(plantedToken), masked.NewSecret(plantedRefresh)
	stored := source(t, conn, rows, rows.Seed(t, "k", draft).Binding, quiet()...)
	digest, err := creds.DigestDestination(conn, quiet()...)
	if err != nil {
		t.Fatalf("Setup: DigestDestination = %v", err)
	}
	sum := reflect.ValueOf(digest).Field(0)
	confirms := fmt.Sprintf("%d %d %d", sum.Index(0).Uint(), sum.Index(1).Uint(), sum.Index(2).Uint())

	values := map[string]any{
		"stored_source": stored, "stored_source_value": *stored, "stored_source_in_a_struct": struct{ src *creds.StoredSource }{stored}, "committed_source": stored.Committed(), "custody": rows.custody,
		"device_grant": grant, "app_key": key, "app_source": src, "installation_token": minted,
		"installation_token_pointer": &minted,
	}
	secrets := append([]string{plantedDeviceCode, plantedMinted, plantedToken, plantedRefresh, plantedProxy, confirms}, keySecrets...)
	for name, v := range values {
		checkPrintsNone(t, name, v, secrets...)
	}

	allow := maskedtest.Allow{
		Types: []reflect.Type{reflect.TypeFor[time.Time]()},
		Fields: []maskedtest.Field{
			{In: reflect.TypeFor[creds.InstallationToken](), Name: "Permissions"},
			{In: reflect.TypeFor[creds.InstallationToken](), Name: "SingleFile"},
			{In: reflect.TypeFor[creds.InstallationToken](), Name: "Repositories"},
			{In: reflect.TypeFor[creds.InstallationToken](), Name: "SingleFilePaths"},
		},
	}
	for _, line := range maskedtest.Unmasked(allow, reflect.TypeFor[creds.InstallationToken]()) {
		t.Errorf("a field can carry a secret in clear: %s", line)
	}
}

// TestAnIssuersFreeTextReachesNoSurface answers a poll with an OAuth error
// whose error_description and error_uri carry a planted value: RFC 6749
// section 5.2 makes both free text for a person, which the library neither
// keeps nor renders, so neither the error nor the grant's log carries it.
func TestAnIssuersFreeTextReachesNoSurface(t *testing.T) {
	const planted = "planted-issuer-text"
	for _, test := range []struct {
		code    string
		pending bool
	}{{"access_denied", false}, {"expired_token", false}, {"invalid_grant", false}, {"slow_down", true}, {"authorization_pending", true}} {
		t.Run(test.code, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				body := `{"error":"` + test.code + `","error_description":"` + planted + `","error_uri":"` + grantWeb + `/` + planted + `"}`
				w := newGrantWire(githubCodes(5, 900), reply{status: 400, body: body})
				logs := &bytes.Buffer{}
				g := startGrant(t, w, forgeapi.WithLogger(slog.New(slog.NewTextHandler(logs, nil))))
				_, _, err := g.Poll(t.Context())
				if (err == nil) != test.pending {
					t.Fatalf("Poll = %v, want an error only where %s ends the poll", err, test.code)
				}
				rendered := renderings(t, err)
				rendered["the grant's log"] = logs.String()
				for how, got := range rendered {
					if strings.Contains(got, planted) {
						t.Errorf("%s carries the issuer's text: %s", how, got)
					}
				}
			})
		})
	}
}
