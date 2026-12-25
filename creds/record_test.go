package creds_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/masked"
)

func fullRecord(t *testing.T) creds.Record {
	t.Helper()
	dest, err := creds.DigestDestination(forgeapi.Connection{WebBaseURL: "https://forge.example.com"})
	if err != nil {
		t.Fatalf("Setup: DigestDestination = %v", err)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return creds.Record{
		Family: forgeapi.FamilyGitLab, WebBaseURL: "https://forge.example.com", Kind: forgeapi.CredKindRotatingOAuth,
		Token: masked.NewSecret("access-one"), Issued: at, IssuerCreated: at.Add(-time.Second), Expiry: at.Add(time.Hour),
		RefreshToken: masked.NewSecret("refresh-one"), RefreshExpiry: at.Add(24 * time.Hour),
		ClientID: "client", Scopes: []string{"api", "read_user"}, Account: "person", Usability: creds.UsabilityUnmarked,
		Binding: 3, Revision: 4, Destination: dest, GrantDigest: [32]byte{1},
		Settings: mustSettings(t, `{"a":1}`), SettingsRevision: 2,
	}
}

// TestRecordEqualComparesEveryField changes each field of a record alone, by
// reflection, so a field added without a comparison fails here.
func TestRecordEqualComparesEveryField(t *testing.T) {
	base := fullRecord(t)
	other, err := creds.DigestDestination(forgeapi.Connection{WebBaseURL: "https://other.example.com"})
	if err != nil {
		t.Fatalf("Setup: DigestDestination = %v", err)
	}
	alternates := map[reflect.Type]reflect.Value{
		reflect.TypeFor[forgeapi.Family]():         reflect.ValueOf(forgeapi.FamilyGitHub),
		reflect.TypeFor[string]():                  reflect.ValueOf("another"),
		reflect.TypeFor[forgeapi.CredKind]():       reflect.ValueOf(forgeapi.CredKindStatic),
		reflect.TypeFor[masked.Secret]():           reflect.ValueOf(masked.NewSecret("another")),
		reflect.TypeFor[time.Time]():               reflect.ValueOf(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)),
		reflect.TypeFor[[]string]():                reflect.ValueOf([]string{"read_user", "api"}),
		reflect.TypeFor[creds.Usability]():         reflect.ValueOf(creds.UsabilitySpent),
		reflect.TypeFor[uint64]():                  reflect.ValueOf(uint64(9)),
		reflect.TypeFor[creds.DestinationDigest](): reflect.ValueOf(other),
		reflect.TypeFor[[32]byte]():                reflect.ValueOf([32]byte{2}),
		reflect.TypeFor[creds.Settings]():          reflect.ValueOf(mustSettings(t, `{"a":2}`)),
	}
	if same := fullRecord(t); !base.Equal(&same) {
		t.Fatal("Setup: two records built alike are not Equal")
	}
	rt := reflect.TypeFor[creds.Record]()
	for i := range rt.NumField() {
		f := rt.Field(i)
		t.Run(f.Name, func(t *testing.T) {
			alt, ok := alternates[f.Type]
			if !ok {
				t.Fatalf("no alternate value for a %s field", f.Type)
			}
			changed := fullRecord(t)
			reflect.ValueOf(&changed).Elem().Field(i).Set(alt)
			if base.Equal(&changed) || changed.Equal(&base) {
				t.Errorf("a record with another %s is Equal", f.Name)
			}
		})
	}
	t.Run("times_compare_as_instants", func(t *testing.T) {
		moved := fullRecord(t)
		paris := time.FixedZone("CET", 3600)
		moved.Issued, moved.Expiry = moved.Issued.In(paris), moved.Expiry.In(paris)
		if !base.Equal(&moved) {
			t.Error("one instant in another zone is not Equal")
		}
	})
	t.Run("zero_and_nil_scopes", func(t *testing.T) {
		a, b := fullRecord(t), fullRecord(t)
		a.Scopes, b.Scopes = nil, []string{}
		if !a.Equal(&b) {
			t.Error("nil and empty scopes are not Equal")
		}
	})
}

func TestUsabilitySpellings(t *testing.T) {
	for u, want := range map[creds.Usability]string{
		creds.UsabilityUnmarked:          "unmarked",
		creds.UsabilityReconnectRequired: "reconnect_required",
		creds.UsabilitySpent:             "spent",
		creds.UsabilityRefreshing:        "refreshing",
		creds.Usability(-1):              "reconnect_required",
		creds.Usability(99):              "reconnect_required",
	} {
		if got := u.String(); got != want {
			t.Errorf("Usability(%d).String() = %q, want %q", int(u), got, want)
		}
	}
}
