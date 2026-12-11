package creds

import (
	"bytes"
	"errors"
	"testing"
)

// FuzzDecodeFile_roundtrip holds the decoder to one rule for any bytes: a
// refusal is ErrFileInvalid, and an accepted state encodes to bytes that
// decode to the same state.
func FuzzDecodeFile_roundtrip(f *testing.F) {
	s := codecSealer()
	valid := encoded(f, s, codecState(f))
	f.Add(valid)
	f.Add([]byte(`{"format":4,"store":"AQIDBAUGBwgJCgsMDQ4PEA","seq":1,"next_binding":1,"records":{},"absent":{}}`))
	f.Add([]byte(`{"format":4,"store":"AQIDBAUGBwgJCgsMDQ4PEA","seq":1,"next_binding":9,"records":{},"absent":{"k":8}}`))
	f.Add(bytes.Replace(valid, []byte(`"https://github.com"`), []byte(`"https://github.example"`), 1))
	f.Add([]byte(`{}`))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		st, err := decodeFile(s, data)
		if err != nil {
			if !errors.Is(err, ErrFileInvalid) {
				t.Fatalf("decodeFile = %v, want ErrFileInvalid", err)
			}
			return
		}
		again, err := encodeFile(s, st)
		if err != nil {
			t.Fatalf("encodeFile of an accepted state = %v", err)
		}
		got, err := decodeFile(s, again)
		if err != nil || !sameState(st, got) {
			t.Fatalf("an accepted state did not round trip: %v\n%s\n%s", err, data, again)
		}
	})
}
