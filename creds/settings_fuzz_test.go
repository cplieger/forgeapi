package creds_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/cplieger/forgeapi/v3/creds"
)

// FuzzNewSettings_canonical holds that an accepted input answers one JSON
// object of at most 256 KiB that is its own canonical form.
func FuzzNewSettings_canonical(f *testing.F) {
	for _, seed := range []string{
		`{"a":1,"b":"x"}`, `{ "b" : "\u0078", "a" : -0 }`, `{"z":{"y":[3,"<&>"],"x":null},"é":true}`,
		`{"a":1.5}`, `{"a":1,"a":2}`, `[1]`, `{} {}`, "{\"a\":\"\xff\"}", `{"a":"\ud83d\ude00\u2028"}`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		s, err := creds.NewSettings(data)
		if err != nil {
			if !s.IsZero() {
				t.Fatal("a refused input answered Settings")
			}
			return
		}
		out := s.Reveal()
		if len(out) > 256<<10 {
			t.Fatalf("canonical form is %d bytes", len(out))
		}
		var obj map[string]any
		if err := json.Unmarshal(out, &obj); err != nil {
			t.Fatalf("canonical form %q is not one object: %v", out, err)
		}
		again, err := creds.NewSettings(out)
		if err != nil {
			t.Fatalf("NewSettings(canonical %q) = %v", out, err)
		}
		if !bytes.Equal(again.Reveal(), out) {
			t.Fatalf("canonical form %q re-encodes as %q", out, again.Reveal())
		}
	})
}
