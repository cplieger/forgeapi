package creds

import (
	"bytes"
	"crypto/sha256"
	"encoding/json/jsontext"
	"errors"
	"io"
	"maps"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Floor is a durable record of a store's highest acknowledged generations,
// kept outside the credential directory and outside every backup that
// restores it, so an open can refuse a restored file. The store's one writer
// alone writes it, and acknowledges a commit only once the floor settled it.
// [OpenFileFloor] is one; each method is durable before it returns.
type Floor interface {
	// Load answers the floor's state.
	Load() (FloorState, error)
	// Reserve records step as pending. It answers ErrFloorSuperseded unless
	// step.Over is the digest of the settled Generations, replacing a pending
	// step only where that step's Over is the same.
	Reserve(step Step) error
	// Settle applies step where it is exactly the pending step. Where none is
	// pending and the settled Generations already are step applied, it
	// answers nil once that state is proved durable. Anything else is
	// ErrFloorSuperseded.
	Settle(step Step) error
	// Abandon clears the pending step where it is exactly step, and answers
	// nil where none is pending; anything else is ErrFloorSuperseded.
	Abandon(step Step) error
}

// FloorState is what a [Floor] holds.
type FloorState struct {
	// Pending is a step reserved and not yet settled, or nil.
	Pending *Step
	// Settled is empty, its Store zero, before the store's first commit.
	Settled Generations
}

// Generations is a store's committed history: its identity, its next
// binding, and the generation of every key that ever held a record.
type Generations struct {
	Keys        map[string]Gen
	NextBinding uint64
	Store       [16]byte
}

// Gen is one key's generation: its record's Binding and Revision, or the
// Binding its last removal left with Absent true and Revision 0, and the
// SHA-256 of the row's bytes in the file.
type Gen struct {
	Binding, Revision uint64
	Absent            bool
	Digest            [32]byte
}

// Step is one commit's change to Generations: one key's next Gen and the
// next binding after it, or, with Reset, a fresh Store with no keys and
// NextBinding 1.
type Step struct {
	Key         string
	Gen         Gen
	NextBinding uint64
	// Over is the SHA-256 of the canonical encoding of the settled
	// Generations the step applies over, so a floor refuses a step reserved
	// over a state it has left.
	Over  [32]byte
	Store [16]byte
	Reset bool
}

// WithFloor makes [OpenFileStore] acknowledge a commit only once f settled
// it, and refuse at open, as [ErrRolledBack], a file that is neither the
// state f settled nor that state with its pending step applied. A store with
// commits opens against a floor only after [ResetFileStore] with that floor.
func WithFloor(f Floor) Option {
	return optionFunc(func(o *options) { o.floor = f })
}

const (
	floorFormat   = 4
	maxFloorBytes = 4 << 20
	floorFileName = "floor.json"
)

func (g *Generations) empty() bool { return g.Store == [16]byte{} }

func (g *Generations) equal(o *Generations) bool {
	return g.Store == o.Store && g.NextBinding == o.NextBinding && maps.Equal(g.Keys, o.Keys)
}

// apply answers g with step applied, sharing nothing with g.
func (g *Generations) apply(step *Step) Generations {
	if step.Reset {
		return Generations{Store: step.Store, NextBinding: 1, Keys: map[string]Gen{}}
	}
	keys := maps.Clone(g.Keys)
	if keys == nil {
		keys = map[string]Gen{}
	}
	keys[step.Key] = step.Gen
	return Generations{Store: g.Store, NextBinding: step.NextBinding, Keys: keys}
}

// applied reports whether g already is step applied over some state.
func (g *Generations) applied(step *Step) bool {
	if step.Reset {
		return g.Store == step.Store && g.NextBinding == 1 && len(g.Keys) == 0
	}
	gen, ok := g.Keys[step.Key]
	return ok && g.Store == step.Store && gen == step.Gen && g.NextBinding == step.NextBinding
}

// overOf is the digest a step reserved over g names.
func overOf(g *Generations) [32]byte {
	w := newFloorWriter()
	w.generations(g)
	return sha256.Sum256(w.bytes())
}

func (gen *Gen) valid() bool {
	if gen.Binding < 1 || gen.Binding > transport.MaxSafeInteger || gen.Revision > transport.MaxSafeInteger {
		return false
	}
	return gen.Absent == (gen.Revision == 0)
}

// valid reports whether g is the empty state, or an identity with each
// binding below NextBinding and drawn once.
func (g *Generations) valid() bool {
	if g.empty() {
		return g.NextBinding == 0 && len(g.Keys) == 0
	}
	if g.NextBinding < 1 || g.NextBinding > transport.MaxSafeInteger {
		return false
	}
	drawn := make(map[uint64]bool, len(g.Keys))
	for key, gen := range g.Keys {
		if !validKey(key) || !gen.valid() || gen.Binding >= g.NextBinding || drawn[gen.Binding] {
			return false
		}
		drawn[gen.Binding] = true
	}
	return true
}

// validOver reports whether step may be pending over settled: a reset to a
// fresh identity, or one key's step that leaves a valid state.
func (step *Step) validOver(settled *Generations) bool {
	if step.Reset {
		return step.Store != [16]byte{} && step.Store != settled.Store && step.Key == "" &&
			step.Gen == Gen{} && step.NextBinding == 1
	}
	if settled.empty() || step.Store != settled.Store || !validKey(step.Key) || !step.Gen.valid() {
		return false
	}
	next := settled.apply(step)
	return step.Gen.Binding < step.NextBinding && next.valid()
}

func (fs *FloorState) valid() bool {
	return fs.Settled.valid() && (fs.Pending == nil || fs.Pending.validOver(&fs.Settled))
}

// floorWriter writes the floor's one canonical form: members in a fixed
// order, keys sorted by their bytes, no whitespace.
type floorWriter struct {
	buf *bytes.Buffer
	fileWriter
}

func newFloorWriter() *floorWriter {
	buf := &bytes.Buffer{}
	return &floorWriter{buf: buf, enc: jsontext.NewEncoder(buf)}
}

// bytes answers what was written without the newline the encoder ends a
// top-level value with.
func (w *floorWriter) bytes() []byte { return bytes.TrimSuffix(w.buf.Bytes(), []byte("\n")) }

func (w *floorWriter) digest(name string, b []byte) { w.text(name, b64.EncodeToString(b)) }

func (w *floorWriter) flag(name string, v bool) {
	w.token(jsontext.String(name))
	w.token(jsontext.Bool(v))
}

func (w *floorWriter) generations(g *Generations) {
	if g.empty() {
		w.token(jsontext.Null)
		return
	}
	w.token(jsontext.BeginObject)
	w.digest("store", g.Store[:])
	w.counter("next_binding", g.NextBinding)
	w.token(jsontext.String("keys"))
	w.token(jsontext.BeginObject)
	for _, key := range slices.Sorted(maps.Keys(g.Keys)) {
		w.token(jsontext.String(key))
		gen := g.Keys[key]
		w.gen(&gen)
	}
	w.token(jsontext.EndObject)
	w.token(jsontext.EndObject)
}

func (w *floorWriter) gen(gen *Gen) {
	w.token(jsontext.BeginObject)
	w.counter("binding", gen.Binding)
	w.counter("revision", gen.Revision)
	w.flag("absent", gen.Absent)
	w.digest("digest", gen.Digest[:])
	w.token(jsontext.EndObject)
}

func (w *floorWriter) step(step *Step) {
	if step == nil {
		w.token(jsontext.Null)
		return
	}
	w.token(jsontext.BeginObject)
	w.digest("over", step.Over[:])
	w.digest("store", step.Store[:])
	w.flag("reset", step.Reset)
	w.text("key", step.Key)
	w.token(jsontext.String("gen"))
	if step.Reset {
		w.token(jsontext.Null)
	} else {
		w.gen(&step.Gen)
	}
	w.counter("next_binding", step.NextBinding)
	w.token(jsontext.EndObject)
}

func encodeFloor(fs *FloorState) []byte {
	w := newFloorWriter()
	w.token(jsontext.BeginObject)
	w.counter("format", floorFormat)
	w.token(jsontext.String("settled"))
	w.generations(&fs.Settled)
	w.token(jsontext.String("pending"))
	w.step(fs.Pending)
	w.token(jsontext.EndObject)
	return w.bytes()
}

// decodeFloor answers the state data holds, or ErrFloorFailed where data is
// not a valid floor in its canonical form.
func decodeFloor(data []byte) (FloorState, error) {
	if len(data) > maxFloorBytes {
		return FloorState{}, ErrFloorFailed
	}
	r := floorReader{fileReader{dec: jsontext.NewDecoder(bytes.NewReader(data))}}
	fs, err := r.file()
	if err != nil {
		return FloorState{}, ErrFloorFailed
	}
	if _, err := r.dec.ReadToken(); !errors.Is(err, io.EOF) {
		return FloorState{}, ErrFloorFailed
	}
	// The encoding is canonical, so any other spelling of a valid state, its
	// order, whitespace or escapes, is refused by comparing it written again.
	if !fs.valid() || !bytes.Equal(encodeFloor(&fs), data) {
		return FloorState{}, ErrFloorFailed
	}
	return fs, nil
}

type floorReader struct{ fileReader }

func (r *floorReader) expect(kind jsontext.Kind) error {
	tok, err := r.next()
	if err != nil || tok.Kind() != kind {
		return ErrFileInvalid
	}
	return nil
}

func (r *floorReader) name(want string) error {
	tok, err := r.next()
	if err != nil || tok.Kind() != '"' || tok.String() != want {
		return ErrFileInvalid
	}
	return nil
}

// null reads a null where one is next.
func (r *floorReader) null() bool {
	if r.dec.PeekKind() != 'n' {
		return false
	}
	_, err := r.next()
	return err == nil
}

func (r *floorReader) number(name string) (uint64, error) {
	if err := r.name(name); err != nil {
		return 0, err
	}
	tok, err := r.next()
	if err != nil || tok.Kind() != '0' {
		return 0, ErrFileInvalid
	}
	n, err := strconv.ParseUint(tok.String(), 10, 64)
	if err != nil {
		return 0, ErrFileInvalid
	}
	return n, nil
}

func (r *floorReader) flag(name string) (bool, error) {
	if err := r.name(name); err != nil {
		return false, err
	}
	tok, err := r.next()
	if err != nil || tok.Kind() != 't' && tok.Kind() != 'f' {
		return false, ErrFileInvalid
	}
	return tok.Kind() == 't', nil
}

func (r *floorReader) bytesOf(name string, n int) ([]byte, error) {
	if err := r.name(name); err != nil {
		return nil, err
	}
	return r.digest(n)
}

func (r *floorReader) file() (FloorState, error) {
	var fs FloorState
	if err := r.expect('{'); err != nil {
		return fs, err
	}
	if n, err := r.number("format"); err != nil || n != floorFormat {
		return fs, ErrFileInvalid
	}
	if err := r.name("settled"); err != nil {
		return fs, err
	}
	var err error
	if fs.Settled, err = r.generations(); err != nil {
		return fs, err
	}
	if r.name("pending") != nil {
		return fs, ErrFileInvalid
	}
	if fs.Pending, err = r.step(); err != nil {
		return fs, err
	}
	return fs, r.expect('}')
}

func (r *floorReader) generations() (Generations, error) {
	var g Generations
	if r.null() {
		return g, nil
	}
	if err := r.expect('{'); err != nil {
		return g, err
	}
	store, err := r.bytesOf("store", storeIDBytes)
	if err != nil {
		return g, err
	}
	g.Store = [16]byte(store)
	if g.NextBinding, err = r.number("next_binding"); err != nil {
		return g, err
	}
	if r.name("keys") != nil {
		return g, ErrFileInvalid
	}
	g.Keys = map[string]Gen{}
	err = r.object(func(key string) error {
		gen, genErr := r.gen()
		g.Keys[key] = gen
		return genErr
	})
	if err != nil {
		return g, err
	}
	if g.empty() {
		return g, ErrFileInvalid
	}
	return g, r.expect('}')
}

func (r *floorReader) gen() (Gen, error) {
	var gen Gen
	if err := r.expect('{'); err != nil {
		return gen, err
	}
	var err error
	if gen.Binding, err = r.number("binding"); err != nil {
		return gen, err
	}
	if gen.Revision, err = r.number("revision"); err != nil {
		return gen, err
	}
	if gen.Absent, err = r.flag("absent"); err != nil {
		return gen, err
	}
	digest, err := r.bytesOf("digest", 32)
	if err != nil {
		return gen, err
	}
	gen.Digest = [32]byte(digest)
	return gen, r.expect('}')
}

func (r *floorReader) step() (*Step, error) {
	if r.null() {
		return nil, nil
	}
	var step Step
	if err := r.expect('{'); err != nil {
		return nil, err
	}
	over, err := r.bytesOf("over", 32)
	if err != nil {
		return nil, err
	}
	step.Over = [32]byte(over)
	store, err := r.bytesOf("store", storeIDBytes)
	if err != nil {
		return nil, err
	}
	step.Store = [16]byte(store)
	if step.Reset, err = r.flag("reset"); err != nil {
		return nil, err
	}
	if r.name("key") != nil {
		return nil, ErrFileInvalid
	}
	if step.Key, err = r.text(); err != nil {
		return nil, err
	}
	if r.name("gen") != nil {
		return nil, ErrFileInvalid
	}
	if r.null() == !step.Reset {
		return nil, ErrFileInvalid
	}
	if !step.Reset {
		if step.Gen, err = r.gen(); err != nil {
			return nil, err
		}
	}
	if step.NextBinding, err = r.number("next_binding"); err != nil {
		return nil, err
	}
	return &step, r.expect('}')
}

// worstFloorBytes is the size settled with key added and a pending step
// would take with every counter at its widest, the step on the longest key:
// what a floor admitting key must have room for, so no later step of a key
// it holds is ever refused for size.
func worstFloorBytes(settled *Generations, key string) int {
	widest := Gen{Binding: transport.MaxSafeInteger, Revision: transport.MaxSafeInteger}
	worst := Generations{Store: [16]byte{1}, NextBinding: transport.MaxSafeInteger, Keys: make(map[string]Gen, len(settled.Keys)+1)}
	longest := key
	for k := range settled.Keys {
		worst.Keys[k] = widest
		if quotedLen(k) > quotedLen(longest) {
			longest = k
		}
	}
	worst.Keys[key] = widest
	step := Step{Key: longest, Gen: widest, NextBinding: transport.MaxSafeInteger}
	return len(encodeFloor(&FloorState{Settled: worst, Pending: &step}))
}

func quotedLen(s string) int {
	q, _ := jsontext.AppendQuote(nil, s)
	return len(q)
}
