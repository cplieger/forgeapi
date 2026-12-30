package creds

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cplieger/go/core/masked"
)

const maxKeyBytes = 256

// Keeper is where an app keeps its connections' credentials, one [Stored]
// under each connection's key, written beside the app's own data. The app
// makes and removes the rows; a [Custody] only updates them.
type Keeper interface {
	// Load answers what is saved at key, and false where there is no row. A
	// row whose text is missing or does not open is a row with a zero Text. A
	// read that failed is an error, never false.
	Load(ctx context.Context, key string) (Stored, bool, error)
	// Update writes next.Text at key where the row there still has
	// next.Binding, an equal text included, and returns once the save survives
	// a power cut. It answers false where there is no such row, and an error
	// for a save that failed or whose end is unknown.
	Update(ctx context.Context, key string, next Stored) (bool, error)
}

// Stored is a connection's credential as an app keeps it.
type Stored struct {
	// Text is the credential, both its tokens in clear: the app seals it and
	// leaves it out of its backups. It is zero where the row has none or it
	// does not open.
	Text masked.Secret
	// Binding names one credential at one destination. It is no secret. An app
	// writes a new one, from [NewBinding], with each new secret and each new
	// destination, and never otherwise.
	Binding int64
}

// NewBinding draws a [Stored] Binding: random and above 0.
func NewBinding() int64 {
	var b [8]byte
	for {
		_, _ = rand.Read(b[:])                                     // crypto/rand.Read never answers an error
		if n := int64(binary.BigEndian.Uint64(b[:]) >> 1); n > 0 { //nolint:gosec // G115: 63 bits fit an int64
			return n
		}
	}
}

// Entry is one key's state in a [Keeper].
type Entry struct {
	// Record is the saved credential. Where Unopenable is true it holds the
	// Binding alone, and where Present is false nothing.
	Record  Record
	Present bool
	// Unopenable is a row with no text, or with one that is not a credential
	// of this package's form: the connection is connected again.
	Unopenable bool
}

// entryOf reads what a Keeper answered.
func entryOf(stored *Stored, present bool) Entry {
	if !present {
		return Entry{}
	}
	rec, err := stored.Record()
	if err != nil {
		return Entry{Record: Record{Binding: stored.Binding}, Present: true, Unopenable: true}
	}
	return Entry{Record: rec, Present: true}
}

// validKey reports whether key is 1 to 256 bytes of UTF-8 with no control
// character.
func validKey(key string) bool {
	if key == "" || len(key) > maxKeyBytes || !utf8.ValidString(key) {
		return false
	}
	return !strings.ContainsFunc(key, unicode.IsControl)
}
