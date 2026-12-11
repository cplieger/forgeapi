package creds_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/masked/maskedtest"
)

const (
	plantedKeyBody = "MIIEplantedClientKeyBodyOnlyThisTestHolds"
	plantedToken   = "planted-access-token-value"
	plantedRefresh = "planted-refresh-token-value"
)

// TestTheRecordTypesPrintNoSecret plants a TLS client key in Settings and
// tokens in a Record and an Entry, then reads every printer.
func TestTheRecordTypesPrintNoSecret(t *testing.T) {
	pem := "-----BEGIN PRIVATE KEY-----\n" + plantedKeyBody + "\n-----END PRIVATE KEY-----\n"
	data, err := json.Marshal(map[string]string{"client_key": pem, "proxy_password": "planted-proxy-password"})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	settings := mustSettings(t, string(data))
	rec := fullRecord(t)
	rec.Token, rec.RefreshToken, rec.Settings = masked.NewSecret(plantedToken), masked.NewSecret(plantedRefresh), settings
	entry := creds.Entry{Record: rec, Present: true}
	values := map[string]any{"record": rec, "record_pointer": &rec, "entry": entry, "settings": settings, "destination": rec.Destination}
	if !strings.Contains(fmt.Sprintf("%+v", rec), "Account:person") {
		t.Fatal("Setup: the record's printer shows none of its fields, so the leak checks prove nothing")
	}
	secrets := []string{plantedKeyBody, plantedToken, plantedRefresh, "planted-proxy-password"}

	for name, v := range values {
		outputs := map[string]string{}
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
			outputs[verb] = fmt.Sprintf(verb, v)
		}
		b, err := json.Marshal(v)
		if err != nil {
			t.Errorf("%s: json.Marshal = %v", name, err)
		}
		outputs["json"] = string(b)
		for handler, h := range map[string]func(*bytes.Buffer) slog.Handler{
			"slog_json": func(w *bytes.Buffer) slog.Handler { return slog.NewJSONHandler(w, nil) },
			"slog_text": func(w *bytes.Buffer) slog.Handler { return slog.NewTextHandler(w, nil) },
		} {
			var buf bytes.Buffer
			slog.New(h(&buf)).Info("read", "value", v)
			outputs[handler] = buf.String()
		}
		for how, got := range outputs {
			for _, secret := range secrets {
				if maskedtest.Leak(got, secret) {
					t.Errorf("%s through %s shows a planted secret: %s", name, how, got)
				}
			}
		}
	}

	allow := maskedtest.Allow{
		Masked: []reflect.Type{reflect.TypeFor[creds.DestinationDigest]()},
		Types:  []reflect.Type{reflect.TypeFor[time.Time]()},
		Fields: []maskedtest.Field{
			{In: reflect.TypeFor[creds.Record](), Name: "WebBaseURL"},
			{In: reflect.TypeFor[creds.Record](), Name: "ClientID"},
			{In: reflect.TypeFor[creds.Record](), Name: "Scopes"},
			{In: reflect.TypeFor[creds.Record](), Name: "Account"},
			{In: reflect.TypeFor[creds.Record](), Name: "GrantDigest"},
		},
	}
	for _, line := range maskedtest.Unmasked(allow, reflect.TypeFor[creds.Record](), reflect.TypeFor[creds.Entry](), reflect.TypeFor[creds.Settings]()) {
		t.Errorf("a field can carry a secret in clear: %s", line)
	}
}
