package creds_test

import (
	"crypto/x509"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/masked"
)

// storedRecord is a record with every field set that a rotating one has.
func storedRecord(t *testing.T) creds.Record {
	t.Helper()
	rec := fullRecord(t)
	rec.AppKey, rec.Usability = masked.Secret{}, creds.UsabilitySpent
	rec.Issued = rec.Issued.Add(123_456_789 * time.Nanosecond)
	return rec
}

func TestARecordReadsBackFromItsStoredForm(t *testing.T) {
	full := storedRecord(t)
	v := reflect.ValueOf(full)
	for i := range v.NumField() {
		if name := v.Type().Field(i).Name; v.Field(i).IsZero() && name != "AppKey" {
			t.Errorf("Setup: %s is zero, so its round trip proves nothing", name)
		}
	}
	app := appRecord(t)
	static := creds.Record{
		Family: full.Family, WebBaseURL: full.WebBaseURL, Kind: forgeapi.CredKindStatic,
		Binding: 1<<63 - 1, Destination: full.Destination, Token: masked.NewSecret(strings.Repeat("~", 8192)),
	}
	unrefreshed := full
	unrefreshed.RefreshToken = masked.Secret{}
	for name, rec := range map[string]creds.Record{"rotating": full, "a GitHub App": app, "static": static, "rotating without a refresh token": unrefreshed} {
		t.Run(name, func(t *testing.T) {
			s, err := rec.Stored()
			if err != nil {
				t.Fatalf("Stored = %v", err)
			}
			back, err := s.Record()
			if err != nil || !back.Equal(&rec) || s.Binding != rec.Binding {
				t.Errorf("Record = %+v, %v, want %+v", back, err, rec)
			}
		})
	}
}

func TestARecordNoAppCanKeepIsRefused(t *testing.T) {
	for name, edit := range map[string]func(*creds.Record){
		"the zero record":                 func(r *creds.Record) { *r = creds.Record{} },
		"no binding":                      func(r *creds.Record) { r.Binding = 0 },
		"a binding below zero":            func(r *creds.Record) { r.Binding = -1 },
		"no family":                       func(r *creds.Record) { r.Family = forgeapi.FamilyUnknown },
		"no web base":                     func(r *creds.Record) { r.WebBaseURL = "" },
		"no destination":                  func(r *creds.Record) { r.Destination = creds.DestinationDigest{} },
		"no kind":                         func(r *creds.Record) { r.Kind = forgeapi.CredKindUnknown },
		"no token":                        func(r *creds.Record) { r.Token = masked.Secret{} },
		"a token with a newline":          func(r *creds.Record) { r.Token = masked.NewSecret("a\nb") },
		"a token past its bound":          func(r *creds.Record) { r.Token = masked.NewSecret(strings.Repeat("a", 8193)) },
		"a refresh token with a newline":  func(r *creds.Record) { r.RefreshToken = masked.NewSecret("a\nb") },
		"a rotating token with no expiry": func(r *creds.Record) { r.Expiry = time.Time{} },
		"a static token beside a refresh": func(r *creds.Record) { r.Kind = forgeapi.CredKindStatic },
		"an installation's token":         func(r *creds.Record) { r.Kind = forgeapi.CredKindAppInstallation },
		"an App key beside a token":       func(r *creds.Record) { r.AppKey = masked.NewSecret("der") },
		"an account below zero":           func(r *creds.Record) { r.AccountID = -1 },
		"a scope with a space":            func(r *creds.Record) { r.Scopes = []string{"read user"} },
		"scopes past their bound":         func(r *creds.Record) { r.Scopes = slices.Repeat([]string{"abcd"}, 1025) },
		"a mark no release writes":        func(r *creds.Record) { r.Usability = 99 },
		"an account that is not UTF-8":    func(r *creds.Record) { r.Account = "\xff" },
	} {
		t.Run(name, func(t *testing.T) {
			rec := storedRecord(t)
			edit(&rec)
			if s, err := rec.Stored(); !errors.Is(err, creds.ErrRecordInvalid) || !s.Text.IsZero() {
				t.Errorf("Stored = %v, %v, want no text and ErrRecordInvalid", s, err)
			}
		})
	}
}

func TestAnAppRecordIsAKeyAndItsApp(t *testing.T) {
	for name, edit := range map[string]func(*creds.Record){
		"no key":        func(r *creds.Record) { r.AppKey = masked.Secret{} },
		"no key at all": func(r *creds.Record) { r.AppKey = masked.NewSecret("not a key") },
		"a small key": func(r *creds.Record) {
			r.AppKey = masked.NewSecret(string(x509.MarshalPKCS1PrivateKey(smallPrivateKey(t))))
		},
		"no App ID":        func(r *creds.Record) { r.AccountID = 0 },
		"no issuer":        func(r *creds.Record) { r.ClientID = "" },
		"an issuer in two": func(r *creds.Record) { r.ClientID = "Iv1 a" },
		"a token":          func(r *creds.Record) { r.Token = masked.NewSecret("t") },
		"a refresh token":  func(r *creds.Record) { r.RefreshToken = masked.NewSecret("t") },
		"an expiry":        func(r *creds.Record) { r.Expiry = time.Now() },
		"another family":   func(r *creds.Record) { r.Family = forgeapi.FamilyGitLab },
		"a mark":           func(r *creds.Record) { r.Usability = creds.UsabilitySpent },
	} {
		t.Run(name, func(t *testing.T) {
			rec := appRecord(t)
			edit(&rec)
			if s, err := rec.Stored(); !errors.Is(err, creds.ErrRecordInvalid) || !s.Text.IsZero() {
				t.Errorf("Stored = %v, %v, want no text and ErrRecordInvalid", s, err)
			}
		})
	}
}

func TestATextNoReleaseWritesIsRefused(t *testing.T) {
	rec := storedRecord(t)
	good, err := rec.Stored()
	if err != nil {
		t.Fatalf("Setup: Stored = %v", err)
	}
	text := good.Text.Reveal()
	for name, bad := range map[string]string{
		"nothing":            "",
		"what masks a token": `"[redacted]"`,
		"a member it adds":   strings.Replace(text, `{`, `{"later":1,`, 1),
		"a later form":       strings.Replace(text, `"format":1`, `"format":2`, 1),
		"a member twice":     strings.Replace(text, `{`, `{"account":"other",`, 1),
		"a cut text":         text[:len(text)-1],
		"two texts":          text + text,
		"an unknown kind":    strings.Replace(text, `"rotating_oauth"`, `"another"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if bad == text {
				t.Fatal("Setup: the edit changed nothing")
			}
			s := creds.Stored{Text: masked.NewSecret(bad), Binding: 1}
			if got, err := s.Record(); !errors.Is(err, creds.ErrRecordInvalid) || got.Kind != forgeapi.CredKindUnknown || strings.Contains(err.Error(), "access-one") {
				t.Errorf("Record = %+v, %v, want the zero record and ErrRecordInvalid alone", got, err)
			}
		})
	}
}

// FuzzStoredRecord_roundtrip holds every text that reads as a record to its
// round trip: what is accepted is saved again as the same record.
func FuzzStoredRecord_roundtrip(f *testing.F) {
	f.Add(`{"format":1,"family":"gitlab","web_base_url":"https://forge.example","kind":"static","token":"t","usability":"unmarked","destination":"AQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}`)
	f.Add(`{"format":1}`)
	f.Add(`[]`)
	f.Fuzz(func(t *testing.T, text string) {
		in := creds.Stored{Text: masked.NewSecret(text), Binding: 1}
		rec, err := in.Record()
		if err != nil {
			return
		}
		again, err := rec.Stored()
		if err != nil {
			t.Fatalf("a record that was read is not one to save: %v", err)
		}
		if back, err := again.Record(); err != nil || !back.Equal(&rec) {
			t.Fatalf("the round trip = %+v, %v, want %+v", back, err, rec)
		}
	})
}
