package creds

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/sealed/v2"
)

const (
	codecTokenA   = "ghp_plantedStaticTokenA"
	codecTokenB   = "plantedRotatingTokenB"
	codecRefreshB = "plantedRefreshTokenB"
	codecProxy    = "planted-proxy-password"
)

var codecStore = [storeIDBytes]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}

func codecSealer() *sealed.Sealer { return sealed.New([32]byte{7, 7, 7}) }

func codecSettings(t testing.TB, data string) Settings {
	t.Helper()
	s, err := NewSettings([]byte(data))
	if err != nil {
		t.Fatalf("Setup: NewSettings(%q) = %v", data, err)
	}
	return s
}

// codecState is a file with a static record a, a rotating record b and an
// absence c, whose encoding the cases below edit by substring.
func codecState(t testing.TB) *fileState {
	t.Helper()
	at := time.Date(2026, 1, 2, 3, 4, 5, 600, time.UTC)
	a := Record{
		Family: forgeapi.FamilyGitHub, WebBaseURL: "https://github.com", Kind: forgeapi.CredKindStatic,
		Token: masked.NewSecret(codecTokenA), Issued: at, ClientID: "Iv1.client", Account: "person",
		Scopes: []string{"repo", "read:org"}, Destination: DestinationDigest{sum: [32]byte{0x11, 0x12}},
		Settings: codecSettings(t, `{"host":"github.com","proxy_password":"`+codecProxy+`"}`), SettingsRevision: 1, Binding: 1, Revision: 1,
	}
	b := Record{
		Family: forgeapi.FamilyGitLab, WebBaseURL: "https://gitlab.example.com", Kind: forgeapi.CredKindRotatingOAuth,
		Token: masked.NewSecret(codecTokenB), Issued: at, IssuerCreated: at.Add(-time.Second), Expiry: at.Add(2 * time.Hour),
		RefreshToken: masked.NewSecret(codecRefreshB), RefreshExpiry: at.Add(48 * time.Hour), Usability: UsabilitySpent,
		Destination: DestinationDigest{sum: [32]byte{0x22}}, Settings: codecSettings(t, `{}`), SettingsRevision: 2, Binding: 2, Revision: 3,
	}
	return &fileState{
		store: codecStore, seq: 5, nextBinding: 4,
		records: map[string]*row{"a": {rec: a}, "b": {rec: b}}, absent: map[string]uint64{"c": 3},
	}
}

func encoded(t testing.TB, s *sealed.Sealer, st *fileState) []byte {
	t.Helper()
	data, err := encodeFile(s, st)
	if err != nil {
		t.Fatalf("Setup: encodeFile = %v", err)
	}
	return data
}

func decoded(t testing.TB, s *sealed.Sealer, data []byte) *fileState {
	t.Helper()
	st, err := decodeFile(s, data)
	if err != nil {
		t.Fatalf("decodeFile = %v\n%s", err, data)
	}
	return st
}

// edit answers data with old replaced once by new, failing the test where
// data does not hold old, so a case never passes on an edit it did not make.
func edit(t testing.TB, data []byte, old, new string) []byte {
	t.Helper()
	if !bytes.Contains(data, []byte(old)) {
		t.Fatalf("Setup: the file does not hold %q:\n%s", old, data)
	}
	return bytes.Replace(data, []byte(old), []byte(new), 1)
}

func sameState(a, b *fileState) bool {
	if a.store != b.store || a.seq != b.seq || a.nextBinding != b.nextBinding ||
		!maps.Equal(a.absent, b.absent) || len(a.records) != len(b.records) {
		return false
	}
	for key, ra := range a.records {
		rb, ok := b.records[key]
		if !ok || !ra.rec.Equal(&rb.rec) || ra.sealed != rb.sealed || ra.open != rb.open {
			return false
		}
	}
	return true
}

func sealFor(t testing.TB, s *sealed.Sealer, store [storeIDBytes]byte, key string, binding uint64, family forgeapi.Family, web string, f field, payload string) string {
	t.Helper()
	v, err := s.SealAtRest(purposeOf(store, key, &Record{Family: family, WebBaseURL: web, Binding: binding}, f), []byte(payload))
	if err != nil {
		t.Fatalf("Setup: SealAtRest = %v", err)
	}
	return v
}

func TestAPurposeKeepsItsPartsApart(t *testing.T) {
	s := codecSealer()
	x1 := Record{Family: forgeapi.FamilyGitHub, WebBaseURL: "https://github.com", Binding: 2}
	x := x1
	x.Binding = 12
	first, second := purposeOf(codecStore, "x1", &x1, fieldToken), purposeOf(codecStore, "x", &x, fieldToken)
	if first == second {
		t.Fatalf("key x1 at Binding 2 and key x at Binding 12 share the purpose %q", first)
	}
	v, err := s.SealAtRest(first, []byte("token"))
	if err != nil {
		t.Fatalf("Setup: SealAtRest = %v", err)
	}
	if _, _, err := s.OpenAtRest(second, v); err == nil {
		t.Error("a value sealed for key x1 at Binding 2 opened for key x at Binding 12")
	}
}

func TestAStoreIDAfterTheRecordsStillOpensThem(t *testing.T) {
	s := codecSealer()
	storeText := `"store":"` + b64.EncodeToString(codecStore[:]) + `",`
	data := edit(t, encoded(t, s, codecState(t)), storeText, "")
	got := decoded(t, s, edit(t, data, `"absent":`, storeText+`"absent":`))
	for key, r := range got.records {
		for f := range fieldCount {
			if r.sealed[f] != "" && r.open[f] != openCurrent {
				t.Errorf("record %s field %s opened %d, want current", key, fieldNames[f], r.open[f])
			}
		}
	}
}

func TestAFileRoundTrips(t *testing.T) {
	s := codecSealer()
	want := codecState(t)
	data := encoded(t, s, want)
	got := decoded(t, s, data)
	for key, r := range got.records {
		if !r.rec.Equal(&want.records[key].rec) {
			t.Errorf("record %s = %+v, want %+v", key, r.rec, want.records[key].rec)
		}
		for f := range fieldCount {
			wantOpen := openCurrent
			if f == fieldRefreshToken && key == "a" {
				wantOpen = 0
			}
			if r.open[f] != wantOpen {
				t.Errorf("record %s field %s opened %d, want %d", key, fieldNames[f], r.open[f], wantOpen)
			}
		}
	}
	if !maps.Equal(got.absent, want.absent) || got.seq != 5 || got.nextBinding != 4 || got.store != want.store {
		t.Errorf("decoded state = %+v", got)
	}
	again := encoded(t, s, got)
	if !bytes.Equal(again, data) {
		t.Errorf("a decoded state did not encode to its own bytes:\n%s\n%s", again, data)
	}
}

func TestTheDecoderRefuses(t *testing.T) {
	s := codecSealer()
	st := codecState(t)
	valid := encoded(t, s, st)
	kept := decoded(t, s, valid)
	var top map[string]json.RawMessage
	var records map[string]json.RawMessage
	if json.Unmarshal(valid, &top) != nil || json.Unmarshal(top["records"], &records) != nil {
		t.Fatal("Setup: the file is not JSON")
	}
	recA := string(records["a"])
	aSettings, aToken := kept.records["a"].sealed[fieldSettings], kept.records["a"].sealed[fieldToken]
	aDest := kept.records["a"].sealed[fieldDestination]
	storeText := `"store":"` + base64.RawURLEncoding.EncodeToString(st.store[:]) + `"`
	settingsOfA := func(payload string) func([]byte) []byte {
		return func(d []byte) []byte {
			return edit(t, d, aSettings, sealFor(t, s, codecStore, "a", 1, forgeapi.FamilyGitHub, "https://github.com", fieldSettings, payload))
		}
	}
	destinationOfA := func(payload string) func([]byte) []byte {
		return func(d []byte) []byte {
			return edit(t, d, aDest, sealFor(t, s, codecStore, "a", 1, forgeapi.FamilyGitHub, "https://github.com", fieldDestination, payload))
		}
	}
	replace := func(old, new string) func([]byte) []byte {
		return func(d []byte) []byte { return edit(t, d, old, new) }
	}
	cases := []struct {
		edit func([]byte) []byte
		name string
	}{
		{replace(`"format":4,`, ``), "no_format"},
		{replace(`"format":4`, `"format":3`), "format_3"},
		{replace(`"seq":5`, `"seq":5,"extra":1`), "an_unknown_top_level_member"},
		{replace(`,"absent":{"c":3}`, ``), "a_missing_top_level_member"},
		{replace(`"seq":5`, `"seq":5,"seq":5`), "a_duplicate_top_level_member"},
		{replace(`"records":{"a":`, `"records":{"a":`+recA+`,"a":`), "a_key_named_twice"},
		{replace(`"records":{"a":`, `"records":{"a":`+recA+`,"\u0061":`), "a_key_named_twice_once_escaped"},
		{replace(`"kind":"static",`, `"kind":"static","kind":"static",`), "a_duplicate_member_in_a_record"},
		{settingsOfA(`{"a":1,"a":2}`), "a_duplicate_member_in_settings"},
		{replace(`"binding":1,`, ``), "a_record_missing_binding"},
		{replace(`"kind":"rotating_oauth"`, `"kind":"static"`), "a_record_carrying_another_kinds_member"},
		{replace(`"kind":"static",`, `"kind":"static","note":"x",`), "an_unknown_record_member"},
		{replace(`"kind":"static"`, `"kind":"unknown"`), "the_unknown_kind"},
		{replace(`"kind":"static"`, `"kind":"static_pat"`), "a_kind_no_member_spells"},
		{replace(`"family":"github"`, `"family":"unknown"`), "the_unknown_family"},
		{replace(`"expiry":`, `"expiry_was":`), "a_rotating_record_with_no_expiry"},
		{replace(`"usability":"spent"`, `"usability":"unmarked"`), "an_unmarked_mark_spelled"},
		{replace(`"usability":"spent"`, `"usability":"lost"`), "an_unknown_mark"},
		{replace(`"account":"person"`, `"account":""`), "an_empty_account"},
		{replace(`"scopes":["repo","read:org"]`, `"scopes":[]`), "empty_scopes"},
		{replace(`"issued":"2026-01-02T03:04:05.0000006Z"`, `"issued":"2026-01-02T04:04:05.0000006+01:00"`), "a_time_in_another_spelling"},
		{replace(`"issued":"2026-01-02T03:04:05.0000006Z"`, `"issued":"0001-01-01T00:00:00Z"`), "a_zero_time_spelled"},
		{replace(`"grant_digest":"`+strings.Repeat("A", 43), `"grant_digest":"B`+strings.Repeat("A", 42)), "a_grant_digest_on_a_user_token"},
		{replace(`"grant_digest":"`+strings.Repeat("A", 43), `"grant_digest":"`+strings.Repeat("A", 42)), "a_31_byte_grant_digest"},
		{replace(`"`+aToken+`"`, `"`+aToken+`="`), "a_sealed_value_outside_the_alphabet"},
		{replace(`"`+aToken+`"`, `""`), "an_empty_sealed_value"},
		{settingsOfA(`{ "host":"github.com"}`), "settings_not_in_canonical_form"},
		{settingsOfA(`[]`), "settings_not_an_object"},
		{destinationOfA(string(make([]byte, 32))), "a_zero_destination"},
		{destinationOfA(strings.Repeat("d", 31)), "a_31_byte_destination"},
		{replace(`,"settings":"`+aSettings+`"`, ``), "a_record_with_no_settings"},
		{func(d []byte) []byte { return append(d, " {}"...) }, "a_second_value"},
		{func(d []byte) []byte { return append(d, 'x') }, "a_trailing_byte"},
		{replace(storeText, `"store":"`+base64.RawURLEncoding.EncodeToString(make([]byte, 16))+`"`), "an_all_zero_store"},
		{replace(storeText, storeText[:len(storeText)-1]+`=="`), "a_padded_store"},
		{replace(storeText, `"store":"AQ\n`+storeText[11:]), "a_store_split_by_a_newline"},
		{replace(`"absent":{"c":3}`, `"absent":{"":3}`), "an_empty_key"},
		{replace(`"absent":{"c":3}`, `"absent":{"`+strings.Repeat("k", 257)+`":3}`), "a_257_byte_key"},
		{replace(`"absent":{"c":3}`, `"absent":{"c\u0007":3}`), "a_key_holding_a_control_character"},
		{replace(`"seq":5`, `"seq":0`), "seq_0"},
		{replace(`"seq":5`, `"seq":9007199254740992`), "a_counter_of_2_to_the_53"},
		{replace(`"seq":5`, `"seq":5.0`), "a_counter_written_with_a_fraction"},
		{replace(`"seq":5`, `"seq":5e0`), "a_counter_written_with_an_exponent"},
		{replace(`"seq":5`, `"seq":-5`), "a_negative_counter"},
		{replace(`"seq":5`, `"seq":"5"`), "a_counter_written_as_a_string"},
		{replace(`"binding":2,`, `"binding":1,`), "two_records_sharing_a_binding"},
		{replace(`"absent":{"c":3}`, `"absent":{"c":1}`), "an_absence_equal_to_a_binding"},
		{replace(`"next_binding":4`, `"next_binding":3`), "next_binding_not_above_every_binding"},
		{replace(`"absent":{"c":3}`, `"absent":{"a":3}`), "a_key_in_both_maps"},
		{func(d []byte) []byte { return append(d, bytes.Repeat([]byte(" "), maxFileBytes)...) }, "a_file_over_4_mib"},
		{func([]byte) []byte { return nil }, "empty"},
		{func([]byte) []byte { return []byte("[]") }, "a_top_level_array"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := tc.edit(bytes.Clone(valid))
			st, err := decodeFile(s, data)
			if !errors.Is(err, ErrFileInvalid) || st != nil {
				t.Errorf("decodeFile = %v, %v, want ErrFileInvalid and no state", st, err)
			}
		})
	}
}

func TestTheEncoderRefusesWhatTheDecoderWould(t *testing.T) {
	cases := []struct {
		change func(*fileState)
		name   string
	}{
		{func(st *fileState) { st.records["a"].rec.Kind = forgeapi.CredKindUnknown }, "the_unknown_kind"},
		{func(st *fileState) { st.records["a"].rec.Family = forgeapi.FamilyUnknown }, "the_unknown_family"},
		{func(st *fileState) { st.records["a"].rec.WebBaseURL = "" }, "no_web_base_url"},
		{func(st *fileState) { st.records["a"].rec.Token = masked.Secret{} }, "a_static_record_with_no_token"},
		{func(st *fileState) { st.records["a"].rec.RefreshToken = masked.NewSecret("r") }, "a_refresh_token_on_a_static_record"},
		{func(st *fileState) { st.records["b"].rec.Expiry = time.Time{} }, "a_rotating_record_with_no_expiry"},
		{func(st *fileState) { st.records["a"].rec.Destination = DestinationDigest{} }, "a_zero_destination"},
		{func(st *fileState) { st.records["a"].rec.Settings = Settings{} }, "zero_settings"},
		{func(st *fileState) { st.records["a"].rec.GrantDigest = [32]byte{1} }, "a_grant_digest_on_a_user_token"},
		{func(st *fileState) { st.records["a"].rec.Usability = Usability(9) }, "a_mark_outside_the_members"},
		{func(st *fileState) { st.records["a"].rec.Issued = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) }, "a_time_past_rfc_3339"},
		{func(st *fileState) { st.records["a"].rec.Scopes = []string{"repo", ""} }, "an_empty_scope"},
		{func(st *fileState) { st.records["a"].rec.Binding = 0 }, "binding_0"},
		{func(st *fileState) { st.records["a"].rec.Revision = 0 }, "revision_0"},
		{func(st *fileState) { st.records["a"].rec.SettingsRevision = 0 }, "settings_revision_0"},
		{func(st *fileState) { st.records["b"].rec.Binding = 1 }, "a_shared_binding"},
		{func(st *fileState) { st.nextBinding = 2 }, "next_binding_not_above"},
		{func(st *fileState) { st.seq = transport.MaxSafeInteger + 1 }, "seq_past_2_to_the_53_less_1"},
		{func(st *fileState) { st.store = [storeIDBytes]byte{} }, "a_zero_store"},
		{func(st *fileState) { st.absent["a"] = 9; st.nextBinding = 10 }, "a_key_in_both_maps"},
		{func(st *fileState) { st.absent[""] = 9; st.nextBinding = 10 }, "an_empty_key"},
		{func(st *fileState) { st.absent["\xff"] = 9; st.nextBinding = 10 }, "a_key_of_invalid_utf8"},
		{func(st *fileState) { st.absent["c\n"] = 9; st.nextBinding = 10 }, "a_key_holding_a_control_character"},
		{func(st *fileState) { st.absent[strings.Repeat("k", 257)] = 9; st.nextBinding = 10 }, "a_257_byte_key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := codecState(t)
			tc.change(st)
			data, err := encodeFile(codecSealer(), st)
			if !errors.Is(err, ErrRecordInvalid) || data != nil {
				t.Errorf("encodeFile = %d bytes, %v, want ErrRecordInvalid and nothing", len(data), err)
			}
		})
	}
}

func TestBoundedSecrets(t *testing.T) {
	s := codecSealer()
	valid := encoded(t, s, codecState(t))
	aToken := decoded(t, s, valid).records["a"].sealed[fieldToken]
	tokens := map[string]string{
		"8193_bytes":  strings.Repeat("t", 8193),
		"a_7f_byte":   "tok\x7fen",
		"a_newline":   "tok\nen",
		"a_utf8_rune": "tokén",
	}
	for name, token := range tokens {
		t.Run("token_"+name, func(t *testing.T) {
			st := codecState(t)
			st.records["a"].rec.Token = masked.NewSecret(token)
			if data, err := encodeFile(s, st); !errors.Is(err, ErrRecordInvalid) || data != nil {
				t.Errorf("encodeFile = %v, want ErrRecordInvalid", err)
			}
			data := edit(t, valid, aToken, sealFor(t, s, codecStore, "a", 1, forgeapi.FamilyGitHub, "https://github.com", fieldToken, token))
			if _, err := decodeFile(s, data); !errors.Is(err, ErrFileInvalid) {
				t.Errorf("decodeFile = %v, want ErrFileInvalid", err)
			}
		})
	}
	t.Run("a_refresh_token_of_8193_bytes", func(t *testing.T) {
		st := codecState(t)
		st.records["b"].rec.RefreshToken = masked.NewSecret(strings.Repeat("r", 8193))
		if _, err := encodeFile(s, st); !errors.Is(err, ErrRecordInvalid) {
			t.Errorf("encodeFile = %v, want ErrRecordInvalid", err)
		}
	})
	t.Run("a_token_of_8192_bytes", func(t *testing.T) {
		st := codecState(t)
		st.records["a"].rec.Token = masked.NewSecret(strings.Repeat("~", 8192))
		got := decoded(t, s, encoded(t, s, st))
		if got.records["a"].rec.Token.Reveal() != strings.Repeat("~", 8192) {
			t.Error("the 8192-byte token did not round trip")
		}
	})
	scopes := map[string][]string{
		"a_scope_holding_a_space": {"read user"},
		"a_scope_holding_a_quote": {`read"user`},
		"scopes_of_4_kib_and_1":   {strings.Repeat("s", 2048), strings.Repeat("s", 2049)},
	}
	for name, list := range scopes {
		t.Run(name, func(t *testing.T) {
			st := codecState(t)
			st.records["a"].rec.Scopes = list
			if _, err := encodeFile(s, st); !errors.Is(err, ErrRecordInvalid) {
				t.Errorf("encodeFile = %v, want ErrRecordInvalid", err)
			}
			text, err := json.Marshal(list)
			if err != nil {
				t.Fatal(err)
			}
			data := edit(t, valid, `"scopes":["repo","read:org"]`, `"scopes":`+string(text))
			if _, err := decodeFile(s, data); !errors.Is(err, ErrFileInvalid) {
				t.Errorf("decodeFile = %v, want ErrFileInvalid", err)
			}
		})
	}
	t.Run("scopes_of_4_kib", func(t *testing.T) {
		st := codecState(t)
		st.records["a"].rec.Scopes = []string{strings.Repeat("s", 2048), strings.Repeat("s", 2048)}
		decoded(t, s, encoded(t, s, st))
	})
}

func TestASealedValueIsBoundToItsRowAndField(t *testing.T) {
	s := codecSealer()
	valid := encoded(t, s, codecState(t))
	kept := decoded(t, s, valid)
	bToken, bRefresh := kept.records["b"].sealed[fieldToken], kept.records["b"].sealed[fieldRefreshToken]
	t.Run("an_edited_web_base_url", func(t *testing.T) {
		got := decoded(t, s, edit(t, valid, `"https://gitlab.example.com"`, `"https://gitlab.example.org"`))
		b := got.records["b"]
		if b.open[fieldToken] != openUnopenable || b.open[fieldRefreshToken] != openUnopenable || !b.rec.Token.IsZero() || !b.rec.RefreshToken.IsZero() {
			t.Errorf("the tokens opened under another web base: %v", b.open)
		}
		if got.records["a"].open[fieldToken] != openCurrent {
			t.Error("another record's token stopped opening")
		}
	})
	t.Run("an_edited_family", func(t *testing.T) {
		b := decoded(t, s, edit(t, valid, `"family":"gitlab"`, `"family":"gitea"`)).records["b"]
		if b.open[fieldToken] != openUnopenable || b.open[fieldRefreshToken] != openUnopenable {
			t.Errorf("the tokens opened under another family: %v", b.open)
		}
	})
	t.Run("a_refresh_token_moved_into_token", func(t *testing.T) {
		b := decoded(t, s, edit(t, valid, `"token":"`+bToken+`"`, `"token":"`+bRefresh+`"`)).records["b"]
		if b.open[fieldToken] != openUnopenable || !b.rec.Token.IsZero() {
			t.Errorf("a refresh token opened as the access token: %v", b.open)
		}
	})
	t.Run("a_token_moved_to_another_record", func(t *testing.T) {
		aToken := kept.records["a"].sealed[fieldToken]
		a := decoded(t, s, edit(t, valid, `"token":"`+aToken+`"`, `"token":"`+bToken+`"`)).records["a"]
		if a.open[fieldToken] != openUnopenable {
			t.Errorf("another record's token opened: %v", a.open)
		}
	})
	t.Run("clear_members_read_as_written", func(t *testing.T) {
		data := edit(t, valid, `"usability":"spent"`, `"usability":"refreshing"`)
		data = edit(t, data, `"scopes":["repo","read:org"]`, `"scopes":["repo","admin:org"]`)
		data = edit(t, data, `"expiry":"2026-01-02T05:04:05.0000006Z"`, `"expiry":"2027-01-02T05:04:05.0000006Z"`)
		got := decoded(t, s, data)
		a, b := got.records["a"], got.records["b"]
		if b.rec.Usability != UsabilityRefreshing || a.rec.Scopes[1] != "admin:org" || b.rec.Expiry.Year() != 2027 {
			t.Errorf("an edited clear member did not read as written: %+v, %+v", a.rec, b.rec)
		}
		if b.open[fieldToken] != openCurrent || a.open[fieldToken] != openCurrent {
			t.Error("an edit to a clear member stopped a token opening")
		}
	})
}

func TestAnEditedFamilyOrWebBaseFailsTheSettingsAndDestinationToo(t *testing.T) {
	s := codecSealer()
	valid := encoded(t, s, codecState(t))
	edits := map[string][2]string{
		"web_base_url": {`"https://github.com"`, `"https://github.example.com"`},
		"family":       {`"family":"github"`, `"family":"gitea"`},
	}
	for name, e := range edits {
		t.Run(name, func(t *testing.T) {
			a := decoded(t, s, edit(t, valid, e[0], e[1])).records["a"]
			for _, f := range []field{fieldToken, fieldDestination, fieldSettings} {
				if a.open[f] != openUnopenable {
					t.Errorf("%s opened after the edit", fieldNames[f])
				}
			}
			if !a.rec.Settings.IsZero() || a.rec.Destination != (DestinationDigest{}) {
				t.Error("an unopenable value left a field set")
			}
			if a.sealed[fieldSettings] == "" {
				t.Error("the unopenable value was not kept")
			}
		})
	}
}

func TestAnUnopenableValueIsWrittenBackAsItIs(t *testing.T) {
	s := codecSealer()
	valid := encoded(t, s, codecState(t))
	other := sealed.NewEphemeral()
	foreign := sealFor(t, other, codecStore, "a", 1, forgeapi.FamilyGitHub, "https://github.com", fieldToken, "foreign")
	aToken := decoded(t, s, valid).records["a"].sealed[fieldToken]
	got := decoded(t, s, edit(t, valid, aToken, foreign))
	if got.records["a"].open[fieldToken] != openUnopenable {
		t.Fatalf("a value sealed under another key opened: %v", got.records["a"].open)
	}
	again := decoded(t, s, encoded(t, s, got))
	if again.records["a"].sealed[fieldToken] != foreign || !sameState(got, again) {
		t.Error("an unopenable value was not written back unchanged")
	}
}

func TestTheFileHoldsNoSecretInClear(t *testing.T) {
	st := codecState(t)
	data := encoded(t, codecSealer(), st)
	a, b := st.records["a"].rec, st.records["b"].rec
	planted := map[string]string{
		"token":         codecTokenA,
		"rotating":      codecTokenB,
		"refresh_token": codecRefreshB,
		"settings":      string(a.Settings.Reveal()),
		"settings_part": codecProxy,
	}
	for _, d := range []DestinationDigest{a.Destination, b.Destination} {
		planted["destination_raw"] = string(d.sum[:])
		planted["destination_hex"] = hex.EncodeToString(d.sum[:])
		planted["destination_base64url"] = base64.RawURLEncoding.EncodeToString(d.sum[:])
		planted["destination_base64"] = base64.StdEncoding.EncodeToString(d.sum[:])
		for name, secret := range planted {
			if bytes.Contains(data, []byte(secret)) {
				t.Errorf("the file holds the %s in clear", name)
			}
		}
	}
	if !bytes.Contains(data, []byte(`"account":"person"`)) {
		t.Error("Setup: the file holds none of the record's clear members, so the checks prove nothing")
	}
}

func TestIssuerCreatedRoundTrips(t *testing.T) {
	s := codecSealer()
	st := codecState(t)
	data := encoded(t, s, st)
	if got := decoded(t, s, data).records["b"].rec.IssuerCreated; !got.Equal(st.records["b"].rec.IssuerCreated) {
		t.Errorf("issuer_created = %v, want %v", got, st.records["b"].rec.IssuerCreated)
	}
	if bytes.Count(data, []byte(`"issuer_created"`)) != 1 {
		t.Errorf("the file spells issuer_created %d times, want once (record a's is zero)", bytes.Count(data, []byte(`"issuer_created"`)))
	}
	if !decoded(t, s, data).records["a"].rec.IssuerCreated.IsZero() {
		t.Error("a zero issuer_created read back set")
	}
}

func TestTheDecoderNeedsAKey(t *testing.T) {
	data := encoded(t, codecSealer(), codecState(t))
	for name, s := range map[string]*sealed.Sealer{"nil": nil, "keyless": {}} {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeFile(s, data); !errors.Is(err, ErrNoSealer) {
				t.Errorf("decodeFile = %v, want ErrNoSealer", err)
			}
			if _, err := encodeFile(s, codecState(t)); !errors.Is(err, ErrNoSealer) {
				t.Errorf("encodeFile = %v, want ErrNoSealer", err)
			}
		})
	}
	t.Run("an_empty_file_state", func(t *testing.T) {
		empty := &fileState{store: [storeIDBytes]byte{1}, seq: 1, nextBinding: 1, records: map[string]*row{}, absent: map[string]uint64{}}
		got := decoded(t, nil, encoded(t, nil, empty))
		if !sameState(got, empty) {
			t.Errorf("an empty state decoded to %+v", got)
		}
	})
}

// TestStaleAndUnopenableValuesAreReported rotates a real key file: a value
// sealed before the rotation opens stale, one sealed after opens current,
// and one under a key the file never held opens under none.
func TestStaleAndUnopenableValuesAreReported(t *testing.T) {
	ctx := t.Context()
	kf, err := sealed.OpenKeyFile(ctx, filepath.Join(t.TempDir(), "keys", "sealing.key"))
	if err != nil {
		t.Fatalf("Setup: OpenKeyFile = %v", err)
	}
	t.Cleanup(func() { _ = kf.Close() })
	if err := kf.Create(ctx); err != nil {
		t.Fatalf("Setup: Create = %v", err)
	}
	s := kf.Sealer()
	before := encoded(t, s, codecState(t))
	idle := sealed.ResealHook{
		Pending: func(context.Context, sealed.ResealInput) (sealed.ResealPending, error) {
			return sealed.ResealPending{}, nil
		},
		Reseal: func(context.Context, sealed.ResealInput) (int, error) { return 0, nil },
	}
	rotate := sealed.RotateInput{KeyFile: kf, Hooks: map[string]sealed.ResealHook{"forgeapi-creds": idle}}
	if code := sealed.RunRotateKey(ctx, rotate, nil, io.Discard, io.Discard); code != 0 {
		t.Fatalf("Setup: rotate-key exit %d", code)
	}

	st := decoded(t, s, before)
	st.records["b"] = &row{rec: st.records["b"].rec}
	foreign := sealFor(t, sealed.NewEphemeral(), st.store, "a", st.records["a"].rec.Binding, forgeapi.FamilyGitHub, "https://github.com", fieldSettings, `{}`)
	data := edit(t, encoded(t, s, st), st.records["a"].sealed[fieldSettings], foreign)
	got := decoded(t, s, data)

	a, b := got.records["a"], got.records["b"]
	want := map[string][fieldCount]openState{
		"a": {openStale, 0, openStale, openUnopenable},
		"b": {openCurrent, openCurrent, openCurrent, openCurrent},
	}
	if a.open != want["a"] {
		t.Errorf("record a opened %v, want %v", a.open, want["a"])
	}
	if b.open != want["b"] {
		t.Errorf("record b opened %v, want %v", b.open, want["b"])
	}
	if a.rec.Token.Reveal() != codecTokenA || !a.rec.Settings.IsZero() {
		t.Error("a stale value did not open to its payload, or an unopenable one left settings set")
	}
	if a.sealed[fieldSettings] != foreign {
		t.Error("the unopenable value was not kept as the file holds it")
	}
}
