package transport

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
)

// Cause keeps an error for errors.Is alone: every rendering answers its fixed
// text, and no Unwrap or As reaches the kept error, whose text may hold a
// secret or a request operand no quoter saw.
type Cause struct { //nolint:errname // the wrapper is named for what it keeps, the cause, and is never matched by type
	kept error
	text string
}

// KeepCause is err kept behind text.
func KeepCause(err error, text string) Cause { return Cause{kept: err, text: text} }

func (c Cause) Error() string { return c.text }

// Format renders the fixed text for every verb, %#v included, which would
// otherwise print the kept error through reflection.
func (c Cause) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, c.text) }

// MarshalJSON encodes the fixed text.
func (c Cause) MarshalJSON() ([]byte, error) { return json.Marshal(c.text) }

// LogValue is the fixed text.
func (c Cause) LogValue() slog.Value { return slog.StringValue(c.text) }

// Is reports whether the kept error is target, as errors.Is reads it.
func (c Cause) Is(target error) bool { return errors.Is(c.kept, target) }
