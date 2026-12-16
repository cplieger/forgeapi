package creds

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/jsontext"
	"errors"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/sealed/v2"
)

const (
	fileFormat    = 4
	maxFileBytes  = 4 << 20
	maxKeyBytes   = 256
	maxTokenBytes = 8192
	maxScopeBytes = 4 << 10
	storeIDBytes  = 16
)

var b64 = base64.RawURLEncoding.Strict()

// openState is how a field's sealed value opened when the file was read;
// the zero value is a field the record holds no value for.
type openState uint8

const (
	_ openState = iota
	openCurrent
	// openStale opened under the previous key only.
	openStale
	// openUnopenable did not open, under no key the file was read with or
	// for no purpose of this record and field; the record's field is zero
	// and the file's value is kept as it is.
	openUnopenable
)

// row is one stored record with its sealed values as the file holds them. A
// commit writes a held value back unchanged, so a row nothing changed keeps
// its bytes; a row built from a new Record holds none and is sealed afresh.
type row struct {
	sealed [fieldCount]string
	rec    Record
	open   [fieldCount]openState
	// digest is the SHA-256 of the row's bytes as read, so two rows at one
	// binding and revision tell apart; a row not read from a file has none.
	digest [32]byte
}

// fileState is one decoded credential file.
type fileState struct {
	records     map[string]*row
	absent      map[string]uint64
	seq         uint64
	nextBinding uint64
	store       [storeIDBytes]byte
}

// member is one record member of the file, as a bit of a set.
type member uint32

const (
	mKind member = 1 << iota
	mFamily
	mWebBase
	mToken
	mRefreshToken
	mIssued
	mIssuerCreated
	mExpiry
	mRefreshExpiry
	mClientID
	mAccount
	mScopes
	mUsability
	mDestination
	mGrantDigest
	mSettings
	mSettingsRevision
	mBinding
	mRevision
)

const (
	everyKind   = mKind | mFamily | mWebBase | mDestination | mGrantDigest | mSettings | mSettingsRevision | mBinding | mRevision
	anyKind     = mIssued | mAccount | mUsability
	userGranted = mToken | mIssuerCreated | mClientID | mScopes | mExpiry
)

// shape is the members a kind requires and the members it permits. An App
// connection's record holds no token: its key is the consumer's settings,
// and its tokens are minted, never stored.
type shape struct{ required, permitted member }

var shapes = map[forgeapi.CredKind]shape{
	forgeapi.CredKindStatic:          {everyKind | mToken, everyKind | anyKind | userGranted},
	forgeapi.CredKindRotatingOAuth:   {everyKind | mToken | mExpiry, everyKind | anyKind | userGranted | mRefreshToken | mRefreshExpiry},
	forgeapi.CredKindAppInstallation: {everyKind, everyKind | anyKind},
	forgeapi.CredKindAppJWT:          {everyKind, everyKind | anyKind},
}

var storedKinds = []forgeapi.CredKind{forgeapi.CredKindStatic, forgeapi.CredKindRotatingOAuth, forgeapi.CredKindAppInstallation, forgeapi.CredKindAppJWT}

var families = []forgeapi.Family{forgeapi.FamilyGitHub, forgeapi.FamilyGitLab, forgeapi.FamilyGitea}

var marks = []Usability{UsabilityReconnectRequired, UsabilitySpent, UsabilityRefreshing}

// encodeFile answers st as the file's bytes, ErrStoreFull past the file's
// bound, or ErrRecordInvalid where the decoder would refuse them, so a
// writer never publishes a file its next read refuses.
func encodeFile(s *sealed.Sealer, st *fileState) ([]byte, error) {
	data, _, err := encodeChecked(s, st)
	return data, err
}

// encodeChecked is encodeFile answering also the state its bytes decode to,
// whose rows carry their digests.
func encodeChecked(s *sealed.Sealer, st *fileState) ([]byte, *fileState, error) {
	var buf bytes.Buffer
	w := fileWriter{enc: jsontext.NewEncoder(&buf), sealer: s, store: st.store}
	w.file(st)
	if w.err != nil {
		if errors.Is(w.err, ErrNoSealer) {
			return nil, nil, ErrNoSealer
		}
		return nil, nil, ErrRecordInvalid
	}
	if buf.Len() > maxFileBytes {
		return nil, nil, ErrStoreFull
	}
	decoded, err := decodeFile(s, buf.Bytes())
	if err != nil {
		if errors.Is(err, ErrFileInvalid) {
			return nil, nil, ErrRecordInvalid
		}
		return nil, nil, err
	}
	return buf.Bytes(), decoded, nil
}

type fileWriter struct {
	err    error
	enc    *jsontext.Encoder
	sealer *sealed.Sealer
	store  [storeIDBytes]byte
}

func (w *fileWriter) token(t jsontext.Token) {
	if w.err == nil {
		w.err = w.enc.WriteToken(t)
	}
}

func (w *fileWriter) text(name, v string) {
	w.token(jsontext.String(name))
	w.token(jsontext.String(v))
}

func (w *fileWriter) optional(name, v string) {
	if v != "" {
		w.text(name, v)
	}
}

func (w *fileWriter) counter(name string, v uint64) {
	w.token(jsontext.String(name))
	w.token(jsontext.Uint(v))
}

func (w *fileWriter) instant(name string, t time.Time) {
	if !t.IsZero() {
		w.text(name, t.UTC().Format(time.RFC3339Nano))
	}
}

func (w *fileWriter) file(st *fileState) {
	w.token(jsontext.BeginObject)
	w.counter("format", fileFormat)
	w.text("store", b64.EncodeToString(st.store[:]))
	w.counter("seq", st.seq)
	w.counter("next_binding", st.nextBinding)
	w.token(jsontext.String("records"))
	w.token(jsontext.BeginObject)
	for _, key := range slices.Sorted(maps.Keys(st.records)) {
		w.token(jsontext.String(key))
		w.record(key, st.records[key])
	}
	w.token(jsontext.EndObject)
	w.token(jsontext.String("absent"))
	w.token(jsontext.BeginObject)
	for _, key := range slices.Sorted(maps.Keys(st.absent)) {
		w.counter(key, st.absent[key])
	}
	w.token(jsontext.EndObject)
	w.token(jsontext.EndObject)
}

func (w *fileWriter) record(key string, r *row) {
	rec := &r.rec
	if !slices.Contains(marks, rec.Usability) && rec.Usability != UsabilityUnmarked && w.err == nil {
		w.err = ErrRecordInvalid
	}
	w.token(jsontext.BeginObject)
	w.text("kind", rec.Kind.String())
	w.text("family", rec.Family.String())
	w.text("web_base_url", rec.WebBaseURL)
	w.secret(key, r, fieldToken, rec.Token)
	w.secret(key, r, fieldRefreshToken, rec.RefreshToken)
	w.instant("issued", rec.Issued)
	w.instant("issuer_created", rec.IssuerCreated)
	w.instant("expiry", rec.Expiry)
	w.instant("refresh_expiry", rec.RefreshExpiry)
	w.optional("client_id", rec.ClientID)
	w.optional("account", rec.Account)
	if len(rec.Scopes) > 0 {
		w.token(jsontext.String("scopes"))
		w.token(jsontext.BeginArray)
		for _, s := range rec.Scopes {
			w.token(jsontext.String(s))
		}
		w.token(jsontext.EndArray)
	}
	if rec.Usability != UsabilityUnmarked {
		w.text("usability", rec.Usability.String())
	}
	w.sealed(key, r, fieldDestination, rec.Destination.sum[:])
	w.text("grant_digest", b64.EncodeToString(rec.GrantDigest[:]))
	w.sealed(key, r, fieldSettings, rec.Settings.Reveal())
	w.counter("settings_revision", rec.SettingsRevision)
	w.counter("binding", rec.Binding)
	w.counter("revision", rec.Revision)
	w.token(jsontext.EndObject)
}

func (w *fileWriter) secret(key string, r *row, f field, s masked.Secret) {
	if r.sealed[f] != "" || !s.IsZero() {
		w.sealed(key, r, f, []byte(s.Reveal()))
	}
}

func (w *fileWriter) sealed(key string, r *row, f field, payload []byte) {
	value := r.sealed[f]
	if value == "" && w.err == nil {
		var err error
		value, err = w.sealer.SealAtRest(purposeOf(w.store, key, &r.rec, f), payload)
		switch {
		case errors.Is(err, sealed.ErrNoKey):
			w.err = ErrNoSealer
		case err != nil:
			w.err = ErrRecordInvalid
		}
	}
	w.text(fieldNames[f], value)
}

// opener is the open half [sealed.Sealer] and [sealed.Opener] share, so the
// writer and the reader decode a file the same way.
type opener interface {
	OpenAtRest(purpose sealed.Purpose, value string) (payload []byte, current bool, err error)
}

// decodeFile answers the state data holds, ErrFileInvalid where data is not
// one credential file, or ErrNoSealer. A sealed value that does not open is
// no refusal: its row reports it.
func decodeFile(key opener, data []byte) (*fileState, error) {
	if len(data) > maxFileBytes {
		return nil, ErrFileInvalid
	}
	r := fileReader{dec: jsontext.NewDecoder(bytes.NewReader(data)), key: key}
	st, err := r.file()
	if err != nil {
		return nil, err
	}
	if _, err := r.dec.ReadToken(); !errors.Is(err, io.EOF) {
		return nil, ErrFileInvalid
	}
	if !st.issuedOnce() {
		return nil, ErrFileInvalid
	}
	if err := r.openRecords(st); err != nil {
		return nil, err
	}
	return st, nil
}

// issuedOnce reports whether every binding and absence generation is drawn
// once, no key is both stored and absent, and next_binding is above all.
func (st *fileState) issuedOnce() bool {
	drawn := make(map[uint64]bool, len(st.records)+len(st.absent))
	issue := func(n uint64) bool {
		if drawn[n] || n >= st.nextBinding {
			return false
		}
		drawn[n] = true
		return true
	}
	for key, r := range st.records {
		if _, both := st.absent[key]; both || !issue(r.rec.Binding) {
			return false
		}
	}
	for _, gen := range st.absent {
		if !issue(gen) {
			return false
		}
	}
	return true
}

// fileReader walks the file with jsontext, whose defaults refuse invalid
// UTF-8 and a member named twice in one object, names compared unescaped.
type fileReader struct {
	dec *jsontext.Decoder
	key opener
}

func (r *fileReader) next() (jsontext.Token, error) {
	tok, err := r.dec.ReadToken()
	if err != nil {
		return jsontext.Token{}, ErrFileInvalid
	}
	return tok, nil
}

func (r *fileReader) object(each func(name string) error) error {
	if tok, err := r.next(); err != nil || tok.Kind() != '{' {
		return ErrFileInvalid
	}
	for r.dec.PeekKind() != '}' {
		name, err := r.next()
		if err != nil {
			return err
		}
		if err := each(strings.Clone(name.String())); err != nil {
			return err
		}
	}
	_, err := r.next()
	return err
}

func (r *fileReader) text() (string, error) {
	tok, err := r.next()
	if err != nil || tok.Kind() != '"' {
		return "", ErrFileInvalid
	}
	return strings.Clone(tok.String()), nil
}

func (r *fileReader) nonEmpty() (string, error) {
	s, err := r.text()
	if err == nil && s == "" {
		return "", ErrFileInvalid
	}
	return s, err
}

// counter reads an integer from 1 to 2^53-1 in plain decimal, the range
// every JSON reader holds exactly (RFC 7493 section 2.2).
func (r *fileReader) counter() (uint64, error) {
	tok, err := r.next()
	if err != nil || tok.Kind() != '0' {
		return 0, ErrFileInvalid
	}
	n, err := strconv.ParseUint(tok.String(), 10, 64)
	if err != nil || n < 1 || n > transport.MaxSafeInteger {
		return 0, ErrFileInvalid
	}
	return n, nil
}

// instant reads a time in the one spelling the encoder writes.
func (r *fileReader) instant() (time.Time, error) {
	s, err := r.text()
	if err != nil {
		return time.Time{}, err
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || t.IsZero() || t.UTC().Format(time.RFC3339Nano) != s {
		return time.Time{}, ErrFileInvalid
	}
	return t.UTC(), nil
}

// digest reads n bytes in their one spelling: the decoder ignores CR and LF
// even under Strict, so the bytes are encoded again and compared.
func (r *fileReader) digest(n int) ([]byte, error) {
	s, err := r.text()
	if err != nil {
		return nil, err
	}
	b, err := b64.DecodeString(s)
	if err != nil || len(b) != n || b64.EncodeToString(b) != s {
		return nil, ErrFileInvalid
	}
	return b, nil
}

// sealedValue reads a sealed value, refusing any byte outside the unpadded
// base64url alphabet so a value has one spelling.
func (r *fileReader) sealedValue() (string, error) {
	s, err := r.nonEmpty()
	if err != nil {
		return "", err
	}
	if strings.ContainsFunc(s, outsideBase64URL) {
		return "", ErrFileInvalid
	}
	return s, nil
}

func outsideBase64URL(c rune) bool {
	switch {
	case 'A' <= c && c <= 'Z', 'a' <= c && c <= 'z', '0' <= c && c <= '9', c == '-', c == '_':
		return false
	}
	return true
}

func (r *fileReader) file() (*fileState, error) {
	st := &fileState{}
	var seen int
	err := r.object(func(name string) error {
		var err error
		seen++
		switch name {
		case "format":
			var n uint64
			if n, err = r.counter(); err == nil && n != fileFormat {
				err = ErrFileInvalid
			}
		case "store":
			var b []byte
			if b, err = r.digest(storeIDBytes); err == nil {
				st.store = [storeIDBytes]byte(b)
				if st.store == ([storeIDBytes]byte{}) {
					err = ErrFileInvalid
				}
			}
		case "seq":
			st.seq, err = r.counter()
		case "next_binding":
			st.nextBinding, err = r.counter()
		case "records":
			st.records, err = r.records()
		case "absent":
			st.absent, err = r.absent()
		default:
			err = ErrFileInvalid
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if seen != 6 {
		return nil, ErrFileInvalid
	}
	return st, nil
}

// validKey reports whether key is a store key: 1 to 256 bytes of UTF-8 with
// no control character.
func validKey(key string) bool {
	if key == "" || len(key) > maxKeyBytes || !utf8.ValidString(key) {
		return false
	}
	return !strings.ContainsFunc(key, unicode.IsControl)
}

func (r *fileReader) records() (map[string]*row, error) {
	out := map[string]*row{}
	err := r.object(func(key string) error {
		if !validKey(key) {
			return ErrFileInvalid
		}
		raw, err := r.dec.ReadValue()
		if err != nil {
			return ErrFileInvalid
		}
		raw = bytes.Clone(raw)
		sub := fileReader{dec: jsontext.NewDecoder(bytes.NewReader(raw))}
		rw, err := sub.record()
		if err != nil {
			return err
		}
		rw.digest = sha256.Sum256(raw)
		out[key] = rw
		return nil
	})
	return out, err
}

func (r *fileReader) absent() (map[string]uint64, error) {
	out := map[string]uint64{}
	err := r.object(func(key string) error {
		if !validKey(key) {
			return ErrFileInvalid
		}
		gen, err := r.counter()
		out[key] = gen
		return err
	})
	return out, err
}

// rawRecord is a record's members as read, before its kind's shape is
// checked and its sealed values are opened.
type rawRecord struct {
	issued, issuerCreated, expiry, refreshExpiry time.Time
	sealed                                       [fieldCount]string
	kind, family, webBase                        string
	clientID, account, usability                 string
	scopes                                       []string
	grant                                        [32]byte
	settingsRevision, binding, revision          uint64
	seen                                         member
}

type recordMember struct {
	read func(r *fileReader, raw *rawRecord) error
	bit  member
}

func textInto(at func(*rawRecord) *string) func(*fileReader, *rawRecord) error {
	return func(r *fileReader, raw *rawRecord) (err error) {
		*at(raw), err = r.nonEmpty()
		return err
	}
}

func instantInto(at func(*rawRecord) *time.Time) func(*fileReader, *rawRecord) error {
	return func(r *fileReader, raw *rawRecord) (err error) {
		*at(raw), err = r.instant()
		return err
	}
}

func counterInto(at func(*rawRecord) *uint64) func(*fileReader, *rawRecord) error {
	return func(r *fileReader, raw *rawRecord) (err error) {
		*at(raw), err = r.counter()
		return err
	}
}

func sealedInto(f field) func(*fileReader, *rawRecord) error {
	return func(r *fileReader, raw *rawRecord) (err error) {
		raw.sealed[f], err = r.sealedValue()
		return err
	}
}

var recordMembers = map[string]recordMember{
	"kind":              {textInto(func(raw *rawRecord) *string { return &raw.kind }), mKind},
	"family":            {textInto(func(raw *rawRecord) *string { return &raw.family }), mFamily},
	"web_base_url":      {textInto(func(raw *rawRecord) *string { return &raw.webBase }), mWebBase},
	"client_id":         {textInto(func(raw *rawRecord) *string { return &raw.clientID }), mClientID},
	"account":           {textInto(func(raw *rawRecord) *string { return &raw.account }), mAccount},
	"usability":         {textInto(func(raw *rawRecord) *string { return &raw.usability }), mUsability},
	"issued":            {instantInto(func(raw *rawRecord) *time.Time { return &raw.issued }), mIssued},
	"issuer_created":    {instantInto(func(raw *rawRecord) *time.Time { return &raw.issuerCreated }), mIssuerCreated},
	"expiry":            {instantInto(func(raw *rawRecord) *time.Time { return &raw.expiry }), mExpiry},
	"refresh_expiry":    {instantInto(func(raw *rawRecord) *time.Time { return &raw.refreshExpiry }), mRefreshExpiry},
	"settings_revision": {counterInto(func(raw *rawRecord) *uint64 { return &raw.settingsRevision }), mSettingsRevision},
	"binding":           {counterInto(func(raw *rawRecord) *uint64 { return &raw.binding }), mBinding},
	"revision":          {counterInto(func(raw *rawRecord) *uint64 { return &raw.revision }), mRevision},
	"token":             {sealedInto(fieldToken), mToken},
	"refresh_token":     {sealedInto(fieldRefreshToken), mRefreshToken},
	"destination":       {sealedInto(fieldDestination), mDestination},
	"settings":          {sealedInto(fieldSettings), mSettings},
	"scopes":            {(*fileReader).scopesInto, mScopes},
	"grant_digest":      {(*fileReader).grantInto, mGrantDigest},
}

func (r *fileReader) grantInto(raw *rawRecord) error {
	b, err := r.digest(32)
	if err == nil {
		raw.grant = [32]byte(b)
	}
	return err
}

// scopesInto reads at least one scope-token of NQCHAR (RFC 6749 appendix
// A.4), at most 4 KiB across them all.
func (r *fileReader) scopesInto(raw *rawRecord) error {
	if tok, err := r.next(); err != nil || tok.Kind() != '[' {
		return ErrFileInvalid
	}
	total := 0
	for r.dec.PeekKind() != ']' {
		s, err := r.text()
		if err != nil || !validScope(s) {
			return ErrFileInvalid
		}
		total += len(s)
		if total > maxScopeBytes {
			return ErrFileInvalid
		}
		raw.scopes = append(raw.scopes, s)
	}
	if _, err := r.next(); err != nil || len(raw.scopes) == 0 {
		return ErrFileInvalid
	}
	return nil
}

func validScope(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if c := s[i]; c < 0x21 || c > 0x7E || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}

// validToken reports whether b is 1 to 8192 bytes of VSCHAR (RFC 6749
// appendix A.12), the bound a stored token and its refresh's successor are
// held to.
func validToken(b []byte) bool {
	if len(b) == 0 || len(b) > maxTokenBytes {
		return false
	}
	for _, c := range b {
		if c < 0x20 || c > 0x7E {
			return false
		}
	}
	return true
}

func (r *fileReader) record() (*row, error) {
	var raw rawRecord
	err := r.object(func(name string) error {
		m, ok := recordMembers[name]
		if !ok {
			return ErrFileInvalid
		}
		raw.seen |= m.bit
		return m.read(r, &raw)
	})
	if err != nil {
		return nil, err
	}
	return buildRow(&raw)
}

func spelled[T interface{ String() string }](members []T, s string) (T, bool) {
	for _, m := range members {
		if m.String() == s {
			return m, true
		}
	}
	var zero T
	return zero, false
}

func buildRow(raw *rawRecord) (*row, error) {
	kind, okKind := spelled(storedKinds, raw.kind)
	family, okFamily := spelled(families, raw.family)
	sh := shapes[kind]
	if !okKind || !okFamily || raw.seen&^sh.permitted != 0 || raw.seen&sh.required != sh.required {
		return nil, ErrFileInvalid
	}
	if kind != forgeapi.CredKindAppInstallation && raw.grant != ([32]byte{}) {
		return nil, ErrFileInvalid
	}
	mark := UsabilityUnmarked
	if raw.seen&mUsability != 0 {
		var ok bool
		if mark, ok = spelled(marks, raw.usability); !ok {
			return nil, ErrFileInvalid
		}
	}
	rw := &row{sealed: raw.sealed, rec: Record{
		Family: family, WebBaseURL: raw.webBase, Kind: kind,
		Issued: raw.issued, IssuerCreated: raw.issuerCreated, Expiry: raw.expiry, RefreshExpiry: raw.refreshExpiry,
		ClientID: raw.clientID, Scopes: raw.scopes, Account: raw.account, Usability: mark,
		Binding: raw.binding, Revision: raw.revision, GrantDigest: raw.grant, SettingsRevision: raw.settingsRevision,
	}}
	return rw, nil
}

// openRecords opens every sealed value of st into its row's record. It runs
// once the whole file is read, since each purpose holds the store id and
// the file's members may come in any order.
func (r *fileReader) openRecords(st *fileState) error {
	for _, key := range slices.Sorted(maps.Keys(st.records)) {
		rw := st.records[key]
		for f := range fieldCount {
			if rw.sealed[f] == "" {
				continue
			}
			if err := r.openField(st.store, key, rw, f); err != nil {
				return err
			}
		}
	}
	return nil
}

// openField opens one sealed value of the record stored at key into the
// row's record. A value that does not open leaves the field zero and is
// reported, not refused.
func (r *fileReader) openField(store [storeIDBytes]byte, key string, rw *row, f field) error {
	payload, current, err := r.key.OpenAtRest(purposeOf(store, key, &rw.rec, f), rw.sealed[f])
	switch {
	case errors.Is(err, sealed.ErrNoKey):
		return ErrNoSealer
	case err != nil:
		rw.open[f] = openUnopenable
		return nil
	case current:
		rw.open[f] = openCurrent
	default:
		rw.open[f] = openStale
	}
	return rw.rec.setField(f, payload)
}

func (rec *Record) setField(f field, payload []byte) error {
	switch f {
	case fieldToken, fieldRefreshToken:
		if !validToken(payload) {
			return ErrFileInvalid
		}
		secret := masked.NewSecret(string(payload))
		if f == fieldToken {
			rec.Token = secret
		} else {
			rec.RefreshToken = secret
		}
	case fieldDestination:
		if len(payload) != 32 || [32]byte(payload) == ([32]byte{}) {
			return ErrFileInvalid
		}
		rec.Destination = DestinationDigest{sum: [32]byte(payload)}
	case fieldSettings:
		s, err := NewSettings(payload)
		if err != nil || !bytes.Equal(s.Reveal(), payload) {
			return ErrFileInvalid
		}
		rec.Settings = s
	case fieldCount:
	}
	return nil
}
