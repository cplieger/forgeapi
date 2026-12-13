package creds

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"

	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/sealed/v2"
)

// maxSettingsBytes is the most a Settings holds in canonical form: the most
// SealAtRest seals, since the store keeps settings sealed.
const maxSettingsBytes = sealed.MaxAtRestPayload

// maxSafeInteger is the largest integer every JSON reader holds exactly
// (RFC 8259 section 6).
const maxSafeInteger = 1<<53 - 1

var errSettingsDecode = errors.New("creds: settings are read only from a credential store")

// errSettingsTooLarge names the field and its bound, never the value or its
// size, since the value can hold a secret.
var errSettingsTooLarge = fmt.Errorf("%w: settings over %d KiB", ErrRecordInvalid, maxSettingsBytes>>10)

// Settings is one connection's configuration in canonical JSON form: an
// object this package never interprets. It is immutable, and every printer,
// encoding/json and a reflect walk see it masked, because a consumer's
// configuration can hold a secret such as a TLS client key. The zero Settings
// holds nothing and a store write refuses it.
type Settings struct {
	canonical masked.Secret
}

// NewSettings answers data in canonical form, or [ErrRecordInvalid]. data is
// one JSON object, then nothing: valid UTF-8, no duplicate member, every
// number an integer from -(2^53-1) to 2^53-1 with no fraction or exponent.
// The canonical form has no insignificant whitespace, every object's members
// sorted by the bytes of their names, strings escaped as encoding/json
// escapes them with HTML escaping off and integers in shortest decimal; it is
// at most 64 KiB (sealed.MaxAtRestPayload, the most the store seals in one
// field). Two spellings of one object answer equal Settings.
func NewSettings(data []byte) (Settings, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(data))
	if dec.PeekKind() != '{' {
		return Settings{}, ErrRecordInvalid
	}
	v, err := settingsValue(dec)
	if err != nil {
		return Settings{}, ErrRecordInvalid
	}
	if _, err := dec.ReadToken(); !errors.Is(err, io.EOF) {
		return Settings{}, ErrRecordInvalid
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return Settings{}, ErrRecordInvalid
	}
	out := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	if len(out) > maxSettingsBytes {
		return Settings{}, errSettingsTooLarge
	}
	return Settings{canonical: masked.NewSecret(string(out))}, nil
}

// settingsValue reads one value as the canonical encoder takes it: an object
// as a map, which encoding/json writes with its members sorted. The decoder's
// defaults refuse a duplicate member and invalid UTF-8.
func settingsValue(dec *jsontext.Decoder) (any, error) {
	tok, err := dec.ReadToken()
	if err != nil {
		return nil, err
	}
	switch tok.Kind() {
	case '{':
		return settingsObject(dec)
	case '[':
		return settingsArray(dec)
	case '"':
		return strings.Clone(tok.String()), nil
	case '0':
		return canonicalInteger(tok.String())
	case 't', 'f':
		return tok.Bool(), nil
	case 'n':
		return json.RawMessage("null"), nil
	default:
		return nil, ErrRecordInvalid
	}
}

func settingsObject(dec *jsontext.Decoder) (map[string]any, error) {
	obj := map[string]any{}
	for dec.PeekKind() != '}' {
		name, err := dec.ReadToken()
		if err != nil {
			return nil, err
		}
		key := strings.Clone(name.String())
		v, err := settingsValue(dec)
		if err != nil {
			return nil, err
		}
		obj[key] = v
	}
	_, err := dec.ReadToken()
	return obj, err
}

func settingsArray(dec *jsontext.Decoder) ([]any, error) {
	arr := []any{}
	for dec.PeekKind() != ']' {
		v, err := settingsValue(dec)
		if err != nil {
			return nil, err
		}
		arr = append(arr, v)
	}
	_, err := dec.ReadToken()
	return arr, err
}

// canonicalInteger answers raw in shortest decimal. ParseInt refuses a
// fraction and an exponent.
func canonicalInteger(raw string) (json.Number, error) {
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n > maxSafeInteger || n < -maxSafeInteger {
		return "", ErrRecordInvalid
	}
	return json.Number(strconv.FormatInt(n, 10)), nil
}

// Reveal answers a fresh copy of the canonical bytes, nil for the zero
// Settings.
func (s Settings) Reveal() []byte {
	if s.canonical.IsZero() {
		return nil
	}
	return []byte(s.canonical.Reveal())
}

// Equal reports whether s and o hold the same canonical bytes.
func (s Settings) Equal(o Settings) bool { return s.canonical.Equal(o.canonical) }

// IsZero reports whether s is the zero Settings.
func (s Settings) IsZero() bool { return s.canonical.IsZero() }

// Format writes the masked rendering for every verb.
func (s Settings) Format(f fmt.State, verb rune) { s.canonical.Format(f, verb) }

// LogValue answers the masked rendering.
func (s Settings) LogValue() slog.Value { return s.canonical.LogValue() }

// MarshalJSON encodes the masked rendering as a JSON string.
func (s Settings) MarshalJSON() ([]byte, error) { return s.canonical.MarshalJSON() }

// UnmarshalJSON always answers an error, so a struct holding Settings fails
// to decode rather than holding the zero value: only a store reads settings.
func (*Settings) UnmarshalJSON([]byte) error { return errSettingsDecode }
