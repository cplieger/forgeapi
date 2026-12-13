package connect

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/sealed/v2"
)

var testSealer = sealed.New([32]byte{9, 9, 9})

func openAt(t *testing.T, dir string) *creds.FileStore {
	t.Helper()
	s, err := creds.OpenFileStore(dir, creds.WithSealer(testSealer))
	if err != nil {
		t.Fatalf("Setup: OpenFileStore = %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func settingsOf(t *testing.T, data string) creds.Settings {
	t.Helper()
	s, err := creds.NewSettings([]byte(data))
	if err != nil {
		t.Fatalf("Setup: NewSettings = %v", err)
	}
	return s
}

// patRecord is an unsaved GitHub personal token record, ready for Create.
func patRecord(t *testing.T) creds.Record {
	t.Helper()
	conn := forgeapi.Connection{Family: forgeapi.FamilyGitHub, WebBaseURL: "https://github.com"}
	dest, err := creds.DigestDestination(conn)
	if err != nil {
		t.Fatalf("Setup: DigestDestination = %v", err)
	}
	return creds.Record{
		Family: conn.Family, WebBaseURL: conn.WebBaseURL, Kind: forgeapi.CredKindStatic,
		Token: masked.NewSecret("ghp_one"), Account: "person",
		Destination: dest, Settings: settingsOf(t, `{"slot":1}`),
	}
}

func mustConnector(t *testing.T, s creds.Store) *Connector {
	t.Helper()
	c, err := New(Config{Store: s})
	if err != nil {
		t.Fatalf("Setup: New = %v", err)
	}
	return c
}

func mustVersion(t *testing.T, c *Connector, key string) Version {
	t.Helper()
	v, ok, err := c.Version(t.Context(), key)
	if err != nil || !ok {
		t.Fatalf("Version(%q) = %v, %v, %v; want a present version", key, v, ok, err)
	}
	return v
}

func TestVersionTextRoundTrips(t *testing.T) {
	v := Version{scope: [16]byte{1, 2, 3, 0xff}, binding: 7, settingsRevision: 1 << 40}
	t.Run("string", func(t *testing.T) {
		got, err := ParseVersion(v.String())
		if err != nil || got != v {
			t.Errorf("ParseVersion(String()) = %v, %v; want %v", got, err, v)
		}
	})
	t.Run("json", func(t *testing.T) {
		b, err := json.Marshal(map[string]Version{"version": v})
		if err != nil {
			t.Fatalf("Marshal = %v", err)
		}
		if want := `{"version":"` + v.String() + `"}`; string(b) != want {
			t.Errorf("Marshal = %s; want %s", b, want)
		}
		var got map[string]Version
		if err := json.Unmarshal(b, &got); err != nil || got["version"] != v {
			t.Errorf("Unmarshal = %v, %v; want %v", got, err, v)
		}
	})
}

func TestParseVersionRefusesWhatNamesNoSavedState(t *testing.T) {
	enc := func(scope byte, binding, rev uint64) string {
		return Version{scope: [16]byte{scope}, binding: binding, settingsRevision: rev}.String()
	}
	good := enc(1, 1, 1)
	raw, _ := base64.RawURLEncoding.DecodeString(good)
	cases := map[string]string{
		"empty":                    "",
		"padded":                   base64.URLEncoding.EncodeToString(raw),
		"standard alphabet":        "+" + good[1:],
		"short":                    base64.RawURLEncoding.EncodeToString(raw[:31]),
		"long":                     base64.RawURLEncoding.EncodeToString(append(raw, 0)),
		"not base64":               "not a version!",
		"line break":               good[:20] + "\r" + good[21:],
		"line break added":         good[:20] + "\n" + good[20:],
		"non-canonical final char": good[:len(good)-1] + "F",
		"zero binding":             enc(1, 0, 1),
		"zero settings revision":   enc(1, 1, 0),
	}
	for name, s := range cases {
		t.Run(name, func(t *testing.T) {
			if v, err := ParseVersion(s); !errors.Is(err, ErrVersionInvalid) {
				t.Errorf("ParseVersion(%q) = %v, %v; want ErrVersionInvalid", s, v, err)
			}
			var v Version
			if err := v.UnmarshalText([]byte(s)); !errors.Is(err, ErrVersionInvalid) || v != (Version{}) {
				t.Errorf("UnmarshalText(%q) = %v, left %v; want ErrVersionInvalid and the zero Version", s, err, v)
			}
		})
	}
}

func TestMarshalTextRefusesAVersionItCannotReadBack(t *testing.T) {
	for name, v := range map[string]Version{
		"zero":                   {},
		"zero settings revision": {scope: [16]byte{1}, binding: 1},
	} {
		t.Run(name, func(t *testing.T) {
			if b, err := v.MarshalText(); !errors.Is(err, ErrVersionInvalid) {
				t.Errorf("MarshalText = %q, %v; want ErrVersionInvalid", b, err)
			}
		})
	}
}

func TestVersionOfLeavesOutTheCredential(t *testing.T) {
	scope := [16]byte{4}
	rec := patRecord(t)
	rec.Binding, rec.SettingsRevision, rec.Revision = 3, 2, 1
	refreshed := rec
	refreshed.Revision = 9
	refreshed.Token = masked.NewSecret("ghp_two")
	refreshed.Expiry = time.Unix(1_900_000_000, 0)
	refreshed.Usability = creds.UsabilityRefreshing
	if VersionOf(scope, refreshed) != VersionOf(scope, rec) {
		t.Errorf("a credential-only change moved the version")
	}
	for name, other := range map[string]Version{
		"another scope":             VersionOf([16]byte{5}, rec),
		"another binding":           VersionOf(scope, creds.Record{Binding: 4, SettingsRevision: 2}),
		"another settings revision": VersionOf(scope, creds.Record{Binding: 3, SettingsRevision: 3}),
	} {
		t.Run(name, func(t *testing.T) {
			if other == VersionOf(scope, rec) {
				t.Errorf("%s left the version unchanged", name)
			}
		})
	}
}

func TestConnectorVersionFollowsTheStoredRecord(t *testing.T) {
	store := openAt(t, filepath.Join(t.TempDir(), "credentials"))
	c := mustConnector(t, store)
	created, ok, err := store.Create("main", 0, patRecord(t))
	if err != nil || !ok {
		t.Fatalf("Setup: Create = %v, %v", ok, err)
	}
	first := mustVersion(t, c, "main")
	if first != c.VersionOf(created) || first != VersionOf(store.Scope(), created) {
		t.Fatalf("Version = %v; want the created record's %v", first, c.VersionOf(created))
	}

	t.Run("a settings-only save moves it", func(t *testing.T) {
		next := created
		next.Settings = settingsOf(t, `{"slot":2}`)
		saved, ok, err := store.Replace("main", created, next)
		if err != nil || !ok || saved.Binding != created.Binding {
			t.Fatalf("Setup: Replace = %v, %v, %v; want the same binding kept", saved.Binding, ok, err)
		}
		if got := mustVersion(t, c, "main"); got == first || got != c.VersionOf(saved) {
			t.Errorf("Version = %v; want the saved record's %v, not %v", got, c.VersionOf(saved), first)
		}
		created = saved
	})
	t.Run("a replacing save moves it", func(t *testing.T) {
		before := mustVersion(t, c, "main")
		next := patRecord(t)
		saved, ok, err := store.Replace("main", created, next)
		if err != nil || !ok || saved.Binding == created.Binding {
			t.Fatalf("Setup: Replace = %v, %v, %v; want a new binding", saved.Binding, ok, err)
		}
		if got := mustVersion(t, c, "main"); got == before || got != c.VersionOf(saved) {
			t.Errorf("Version = %v; want the replacement's %v", got, c.VersionOf(saved))
		}
		created = saved
	})
	t.Run("a removal leaves an absence", func(t *testing.T) {
		if ok, err := store.Remove("main", created); err != nil || !ok {
			t.Fatalf("Setup: Remove = %v, %v", ok, err)
		}
		if v, ok, err := c.Version(t.Context(), "main"); err != nil || ok || v != (Version{}) {
			t.Errorf("Version = %v, %v, %v; want the zero Version, false, nil", v, ok, err)
		}
	})
	t.Run("a key never held is an absence", func(t *testing.T) {
		if v, ok, err := c.Version(t.Context(), "other"); err != nil || ok || v != (Version{}) {
			t.Errorf("Version = %v, %v, %v; want the zero Version, false, nil", v, ok, err)
		}
	})
}

func TestVersionDoesNotRepeatAcrossANoFloorReopen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "credentials")
	first := openAt(t, dir)
	if _, ok, err := first.Create("main", 0, patRecord(t)); err != nil || !ok {
		t.Fatalf("Setup: Create = %v, %v", ok, err)
	}
	before := mustVersion(t, mustConnector(t, first), "main")
	if err := first.Close(); err != nil {
		t.Fatalf("Setup: Close = %v", err)
	}
	after := mustVersion(t, mustConnector(t, openAt(t, dir)), "main")
	if after == before {
		t.Errorf("the reopened store answered the version from before the reopen: %v", after)
	}
}

func TestConnectorVersionAnswersTheStoreError(t *testing.T) {
	t.Run("closed store", func(t *testing.T) {
		store := openAt(t, filepath.Join(t.TempDir(), "credentials"))
		c := mustConnector(t, store)
		if err := store.Close(); err != nil {
			t.Fatalf("Setup: Close = %v", err)
		}
		if v, ok, err := c.Version(t.Context(), "main"); !errors.Is(err, creds.ErrClosed) || ok || v != (Version{}) {
			t.Errorf("Version = %v, %v, %v; want ErrClosed", v, ok, err)
		}
	})
	t.Run("cancelled context", func(t *testing.T) {
		c := mustConnector(t, openAt(t, filepath.Join(t.TempDir(), "credentials")))
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, ok, err := c.Version(ctx, "main"); !errors.Is(err, context.Canceled) || ok {
			t.Errorf("Version = %v, %v; want context.Canceled", ok, err)
		}
	})
}

func TestVersionBytesIsItsTextsLength(t *testing.T) {
	v := VersionOf([16]byte{1}, creds.Record{Binding: 2, SettingsRevision: 3})
	lo, hi := v.Bytes()
	if n := len(v.String()); lo != n || hi != n {
		t.Errorf("Bytes = %d, %d, want the text's %d", lo, hi, n)
	}
}
