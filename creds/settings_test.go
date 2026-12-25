package creds_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/sealed/v2"
)

func mustSettings(t *testing.T, data string) creds.Settings {
	t.Helper()
	s, err := creds.NewSettings([]byte(data))
	if err != nil {
		t.Fatalf("Setup: NewSettings(%q) = %v", data, err)
	}
	return s
}

func TestNewSettingsAnswersOneCanonicalForm(t *testing.T) {
	want := `{"a":1,"b":"x"}`
	first := mustSettings(t, `{"a":1,"b":"x"}`)
	for _, spelling := range []string{`{ "b" : "x", "a" : 1 }`, `{"a":1,"b":"\u0078"}`, "\n{\"b\":\"x\",\t\"a\":1}\r\n"} {
		t.Run(spelling, func(t *testing.T) {
			s := mustSettings(t, spelling)
			if got := string(s.Reveal()); got != want {
				t.Errorf("Reveal = %s, want %s", got, want)
			}
			if !s.Equal(first) {
				t.Error("two spellings of one object are not Equal")
			}
		})
	}
	cases := []struct{ name, in, want string }{
		{"nested_members_sorted", `{"z":{"y":[3,"b"],"x":null},"a":true}`, `{"a":true,"z":{"x":null,"y":[3,"b"]}}`},
		{"names_sorted_by_their_bytes", `{"é":1,"z":2,"Z":3}`, `{"Z":3,"z":2,"é":1}`},
		{"html_unescaped", `{"a":"<&>"}`, `{"a":"<&>"}`},
		{"escapes_as_encoding_json", `{"a":"\/\u00e9\n\u0001\u2028"}`, `{"a":"/é\n\u0001\u2028"}`},
		{"negative_zero", `{"a":-0}`, `{"a":0}`},
		{"largest_safe_integers", `{"a":9007199254740991,"b":-9007199254740991}`, `{"a":9007199254740991,"b":-9007199254740991}`},
		{"empty_object", ` {} `, `{}`},
		{"arrays_keep_their_order", `{"a":[3,1,2,[],{}]}`, `{"a":[3,1,2,[],{}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(mustSettings(t, tc.in).Reveal()); got != tc.want {
				t.Errorf("Reveal = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestSettingsHoldExactlyWhatTheStoreSeals(t *testing.T) {
	fits := `{"a":"` + strings.Repeat("x", sealed.MaxAtRestPayload-8) + `"}`
	if len(fits) != sealed.MaxAtRestPayload {
		t.Fatalf("Setup: the largest case is %d bytes", len(fits))
	}
	if got := len(mustSettings(t, fits).Reveal()); got != sealed.MaxAtRestPayload {
		t.Errorf("the largest Settings holds %d bytes, want %d", got, sealed.MaxAtRestPayload)
	}
	over := `{"a":"` + strings.Repeat("x", sealed.MaxAtRestPayload-7) + `"}`
	s, err := creds.NewSettings([]byte(over))
	if !errors.Is(err, creds.ErrRecordInvalid) || !s.IsZero() {
		t.Fatalf("NewSettings one byte over = %v, %v, want ErrRecordInvalid", s.IsZero(), err)
	}
	want := fmt.Sprintf("settings over %d KiB", sealed.MaxAtRestPayload>>10)
	if !strings.Contains(err.Error(), want) {
		t.Errorf("the refusal %q does not name the field and its bound %q", err, want)
	}
	for _, leak := range []string{"xxxx", strconv.Itoa(len(over))} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("the refusal %q carries %q, the value or its size", err, leak)
		}
	}
}

func TestNewSettingsRefuses(t *testing.T) {
	cases := []struct{ name, in string }{
		{"fraction", `{"a":1.5}`},
		{"integral_fraction", `{"a":1.0}`},
		{"exponent", `{"a":1e3}`},
		{"above_the_safe_range", `{"a":9007199254740992}`},
		{"below_the_safe_range", `{"a":-9007199254740992}`},
		{"beyond_int64", `{"a":99999999999999999999}`},
		{"invalid_utf8", "{\"a\":\"\xff\"}"},
		{"lone_surrogate", `{"a":"\ud800"}`},
		{"duplicate_member", `{"a":1,"a":2}`},
		{"duplicate_member_after_unescaping", `{"a":1,"\u0061":2}`},
		{"nested_duplicate_member", `{"a":{"b":1,"b":1}}`},
		{"top_level_array", `[1]`},
		{"top_level_string", `"x"`},
		{"empty", ``},
		{"two_values", `{} {}`},
		{"trailing_bytes", `{}x`},
		{"truncated", `{"a":`},
		{"over_the_bound_once_escaped", `{"a":"` + strings.Repeat("\u2028", sealed.MaxAtRestPayload/6) + `"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, err := creds.NewSettings([]byte(tc.in))
			if !errors.Is(err, creds.ErrRecordInvalid) {
				t.Errorf("NewSettings = %v, want ErrRecordInvalid", err)
			}
			if !s.IsZero() {
				t.Error("a refused input answered Settings")
			}
		})
	}
}

func TestSettingsIsImmutable(t *testing.T) {
	s := mustSettings(t, `{"a":1}`)
	b := s.Reveal()
	b[2] = 'z'
	if got := string(s.Reveal()); got != `{"a":1}` {
		t.Errorf("Reveal after changing an earlier answer = %s", got)
	}
	var zero creds.Settings
	if !zero.IsZero() || zero.Reveal() != nil || s.IsZero() {
		t.Errorf("IsZero: zero %v with %q, set %v", zero.IsZero(), zero.Reveal(), s.IsZero())
	}
	if zero.Equal(s) || !zero.Equal(creds.Settings{}) || s.Equal(mustSettings(t, `{"a":2}`)) {
		t.Error("Equal does not follow the canonical bytes")
	}
}

func TestSettingsRefusesToDecodeFromJSON(t *testing.T) {
	var holder struct{ S creds.Settings }
	if err := json.Unmarshal([]byte(`{"S":{"a":1}}`), &holder); err == nil {
		t.Error("json.Unmarshal into Settings answered nil")
	}
	if !holder.S.IsZero() {
		t.Error("json.Unmarshal filled Settings")
	}
	var rec creds.Record
	if err := json.Unmarshal([]byte(`{"Settings":"{}"}`), &rec); err == nil {
		t.Error("json.Unmarshal into a Record's Settings answered nil")
	}
}
