package creds

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/credfile"
	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/sealed/v2"
)

const (
	fileName    = "credentials.sealed.json"
	oldFileName = "credentials.json"
	// publicFileBytes bounds the file a Create or Replace may leave. The room
	// up to maxFileBytes is kept for what must still commit on a full store:
	// a Remove, and a refresh's custody writes.
	publicFileBytes = 3 << 20
)

// publish and readFile are the publication and the read of a custody file
// under its lease, the store's and the floor's, seams for the tests of a
// publication or read that fails or of a custody lost around one.
var (
	publish  = (*credfile.Lease).Publish
	readFile = func(ctx context.Context, l *credfile.Lease, name string, maxBytes int64) ([]byte, bool, error) {
		return l.Read(ctx, name, maxBytes)
	}
)

// lstatOld looks for the earlier release's file, a seam so a test sees
// whether it ran.
var lstatOld = os.Lstat

// FileStore is the writer over one credential directory: one file,
// credentials.sealed.json at mode 0600, in a directory this process owns,
// made at 0700 where absent, which no other process writes in. It is safe for
// concurrent use; its counters and log line run with its locks released, so
// they may call it. A write is conditional on what the caller read: false,
// nothing written, where that no longer holds. A call serves the file only as
// this store last committed it, in the directory and lock file it opened:
// either replaced latches [ErrWriterLost]; a check it cannot make is [ErrStorageFailed].
type FileStore struct {
	core   *fileStore
	events *Events
}

type fileStore struct {
	custodies map[string]*custody
	drained   sync.Cond
	dir       *credfile.Dir
	lease     *credfile.Lease
	sealer    *sealed.Sealer
	logger    *slog.Logger
	out       *outstanding
	floor     Floor
	counters  forgeapi.Counters
	oldPath   string
	gens      Generations
	last      Mark
	drawn     uint64
	mu        sync.Mutex
	// cmu guards custodies, owners and closing. A holder of mu may take it;
	// a holder of cmu never takes mu.
	cmu    sync.Mutex
	owners int
	id     [16]byte
	scope  [16]byte
	lost   bool
	// opened is set once OpenFileStore returns the store: from then on a
	// custody proved gone latches ErrWriterLost.
	opened  bool
	closed  bool
	closing bool
	oldSeen bool
	warned  bool
}

// outstanding is a commit that published, or may have, and is not
// acknowledged.
type outstanding struct {
	key  string
	data []byte
	step Step
	mark Mark
	// published is whether the file is known to hold it, durable whether its
	// publication was proved durable.
	published, durable bool
}

// OpenFileStore opens the store in dir as its one writer, creating that
// directory level at 0700 where absent; [WithSealer] is required. It holds
// credentials.sealed.lock there until Close, so a second writer on the
// directory from any process on this host is [ErrWriterHeld]. A directory,
// or a file it can open, that another user owns is [ErrDirNotPrivate], a file
// that does not decode [ErrFileInvalid]. A directory others can reach is
// opened with one warning through [WithLogger]'s logger, naming no path.
func OpenFileStore(dir string, opts ...Option) (*FileStore, error) {
	o := resolve(opts)
	if !sealerHolds(o.sealer) {
		return nil, ErrNoSealer
	}
	path, err := filepath.Abs(dir)
	if err != nil {
		return nil, ErrStorageFailed
	}
	d, reach, err := credfile.Open(path)
	if err != nil {
		return nil, custodyFailure(err)
	}
	reach.Warn(o.logger)
	s := &fileStore{dir: d, sealer: o.sealer, logger: o.logger, counters: o.counters, floor: o.floor, custodies: map[string]*custody{}}
	s.drained.L = &s.cmu
	if err := s.takeLease(); err != nil {
		_ = d.Close()
		return nil, err
	}
	if err := s.open(o.oldDir); err != nil {
		_ = s.release()
		return nil, err
	}
	s.opened = true
	return &FileStore{core: s}, nil
}

func (s *fileStore) open(oldDir string) error {
	s.dir.Sweep()
	data, found, err := readFile(context.Background(), s.lease, fileName, maxFileBytes)
	if err != nil {
		if credfile.TooLarge(err) {
			return ErrFileInvalid
		}
		return custodyFailure(err)
	}
	var st *fileState
	if found {
		if st, err = decodeFile(s.sealer, data); err != nil {
			return err
		}
		s.id, s.last = st.store, markOf(st, data)
	} else {
		s.id = drawID()
	}
	s.scope = drawID()
	if s.floor != nil {
		if err := s.openFloor(st, data); err != nil {
			return err
		}
		s.scope = s.id
	}
	s.lookForOld(oldDir)
	return nil
}

// openFloor admits the file read at open against the floor: the state it
// settled, abandoning a pending step that never landed; that state with the
// pending step applied, which it settles; or no file over an empty floor,
// which it starts. Each proves the medium durable first. Anything else is
// ErrRolledBack.
func (s *fileStore) openFloor(st *fileState, data []byte) error {
	held, err := s.floor.Load()
	if err != nil {
		return ErrFloorFailed
	}
	if st == nil {
		if !held.Settled.empty() {
			return ErrRolledBack
		}
		return s.reset(&held.Settled)
	}
	g := gensOf(st)
	switch {
	case g.equal(&held.Settled):
		err = s.openSettled(held.Pending, data)
	case held.Pending != nil && g.equal(new(held.Settled.apply(held.Pending))):
		err = s.openPending(held.Pending, data)
	default:
		err = ErrRolledBack
	}
	if err != nil {
		return err
	}
	s.gens = g
	return nil
}

// openSettled opens a file at the floor's settled state, abandoning a
// pending step that never landed.
func (s *fileStore) openSettled(pending *Step, data []byte) error {
	if pending != nil {
		if refused := s.guard(); refused != nil {
			return refused
		}
		if err := s.floor.Abandon(*pending); err != nil {
			return openRefused(err)
		}
	}
	return s.prove(data)
}

// openPending opens a file holding the floor's pending step, settling it
// once its bytes are proved durable.
func (s *fileStore) openPending(pending *Step, data []byte) error {
	if err := s.prove(data); err != nil {
		return err
	}
	if refused := s.guard(); refused != nil {
		return refused
	}
	if err := s.floor.Settle(*pending); err != nil {
		return openRefused(err)
	}
	return nil
}

// reset writes the empty state at seq 1 under the store's identity and,
// with a floor, settles it over settled. Once the new file may be in place,
// a failure is [ErrNotAcknowledged], as a commit's is.
func (s *fileStore) reset(settled *Generations) error {
	st := s.emptyState()
	st.seq = 1
	data, err := encodeFile(s.sealer, st)
	if err != nil {
		return err
	}
	step := Step{Over: overOf(settled), Store: s.id, Reset: true, NextBinding: 1}
	if s.floor != nil {
		if refused := s.guard(); refused != nil {
			return refused
		}
		if refused := s.floor.Reserve(step); refused != nil {
			return openRefused(refused)
		}
	}
	out, err := publish(s.lease, fileName, data, maxFileBytes)
	switch {
	case out == credfile.Unpublished:
		return s.refused(err)
	case out == credfile.Unknown:
		return failure(ErrNotAcknowledged, err)
	case s.floor == nil:
	case out == credfile.Published:
		return wrap(ErrNotAcknowledged, ErrNotDurable)
	default:
		if refused := s.guard(); refused != nil {
			return wrap(ErrNotAcknowledged, refused)
		}
		if refused := s.floor.Settle(step); refused != nil {
			cause := ErrFloorFailed
			if errors.Is(refused, ErrFloorSuperseded) {
				cause = ErrFloorSuperseded
			}
			return wrap(ErrNotAcknowledged, cause)
		}
		s.gens = settled.apply(&step)
	}
	s.last = markOf(st, data)
	return nil
}

// prove writes data again in place of the file and refuses a medium that
// does not prove the write durable, so a floored store never opens where
// every commit would stay unacknowledged. The bytes are the file's own, so a
// rename of unknown outcome left them in place either way.
func (s *fileStore) prove(data []byte) error {
	out, err := publish(s.lease, fileName, data, maxFileBytes)
	switch out {
	case credfile.Unpublished:
		return s.refused(err)
	case credfile.Durable:
		return nil
	}
	return ErrNotDurable
}

// guard checks the store's custody right before a move of its floor: a
// refusal is answered as [fileStore.refused] answers it.
func (s *fileStore) guard() error {
	if err := s.lease.Check(); err != nil {
		return s.refused(err)
	}
	return nil
}

// refused answers err, a custody check or publication that published
// nothing. Once the store is open, a custody proved gone, or a file replaced
// at its name, latches ErrWriterLost; before, either is ErrStorageFailed
// carrying its cause, as is any other refusal, which latches nothing.
func (s *fileStore) refused(err error) error {
	if s.opened && (credfile.Lost(err) || credfile.Replaced(err)) {
		return s.lose()
	}
	return failure(ErrStorageFailed, err)
}

func openRefused(err error) error {
	switch {
	case errors.Is(err, ErrFloorSuperseded):
		return wrap(ErrWriterHeld, ErrFloorSuperseded)
	case credfile.Held(err):
		return failure(ErrWriterHeld, err)
	}
	return ErrFloorFailed
}

// ResetFileStore starts the store in dir again empty, under a fresh identity
// with bindings drawn from 1, discarding every record: the way back from
// [ErrRolledBack], [ErrStoreFull] of removed keys, [ErrStoreExhausted] or
// [ErrFileInvalid]. With f, nil for none, it settles f at the empty state.
// [ErrNotAcknowledged] is an empty file that may be in place and, with f, a
// step not confirmed: once its cause is gone, calling again finishes it. It
// takes dir as [OpenFileStore] does; of the options, only [WithLogger] applies.
func ResetFileStore(dir string, f Floor, opts ...Option) error {
	path, err := filepath.Abs(dir)
	if err != nil {
		return ErrStorageFailed
	}
	d, reach, err := credfile.Open(path)
	if err != nil {
		return custodyFailure(err)
	}
	reach.Warn(resolve(opts).logger)
	s := &fileStore{dir: d, floor: f, id: drawID()}
	if err = s.takeLease(); err != nil {
		_ = d.Close()
		return err
	}
	defer func() { _ = s.release() }()
	var held FloorState
	if f != nil {
		if held, err = f.Load(); err != nil {
			return ErrFloorFailed
		}
	}
	return s.reset(&held.Settled)
}

func (s *fileStore) lookForOld(dir string) {
	if dir == "" {
		return
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = filepath.Clean(dir)
	}
	s.oldPath = filepath.Join(abs, oldFileName)
	_, err = lstatOld(s.oldPath)
	s.oldSeen = !errors.Is(err, fs.ErrNotExist)
}

// OldRecordFile reports the credentials.json [WithOldRecordDir] named: its
// path, and whether an entry was there when the store opened. An entry the
// store could not stat reads as present. Without the option it answers "",
// false.
func (s *FileStore) OldRecordFile() (path string, present bool) {
	return s.core.oldPath, s.core.oldSeen
}

// ID is the store's identity: the file's, or one drawn at open for a store
// with no commit yet, which its first commit writes.
func (s *FileStore) ID() [16]byte { return s.core.id }

// Scope is what a precondition read from this store is valid within: a
// value drawn at each open, since a store reopened over a restored file may
// draw a binding again, or the store's ID where a floor refuses that file.
func (s *FileStore) Scope() [16]byte { return s.core.scope }

// Mark answers the mark of the last state this store committed or opened,
// the zero Mark where its directory holds no file yet.
func (s *FileStore) Mark() Mark {
	s.core.mu.Lock()
	defer s.core.mu.Unlock()
	return s.core.last
}

// Load answers key's entry: its record, or the absence its last removal
// left, finishing first a write of key answered [ErrNotAcknowledged]. A
// record holding a value that opened under the previous key only is sealed
// again under the current one in the same hold, every field and revision
// kept; a re-seal that fails leaves it to a later read and fails nothing. A
// key that is not 1 to 256 bytes of UTF-8 with no control character is
// [ErrRecordInvalid].
func (s *FileStore) Load(key string) (Entry, error) {
	var b observe.Batch
	defer s.deliver(&b)
	return s.core.entry(&b, key, false)
}

// LoadSettled answers key's entry once no write of this store is left
// unacknowledged: it finishes one first, as [FileStore.Sync] does, and reads
// in the same hold of the store, so no other commit lands between the two.
// Completion is decided from it. It seals a stale record again as Load does.
func (s *FileStore) LoadSettled(key string) (Entry, error) {
	var b observe.Batch
	defer s.deliver(&b)
	return s.core.entry(&b, key, true)
}

func (s *fileStore) entry(b *observe.Batch, key string, settle bool) (Entry, error) {
	if !validKey(key) {
		return Entry{}, ErrRecordInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.entryHeld(b, key, settle)
}

// entryHeld is entry inside the caller's hold of mu.
func (s *fileStore) entryHeld(b *observe.Batch, key string, settle bool) (Entry, error) {
	st, err := s.state(settle, key)
	if err != nil {
		return Entry{}, err
	}
	r, ok := st.records[key]
	if !ok {
		return Entry{AbsentAt: st.absent[key]}, nil
	}
	// A commit replaces the outstanding one, which another key's write may
	// still hold; the read after it is settled seals this record again.
	if s.out == nil {
		_, _ = s.reseal(b, st, key)
	}
	return Entry{Record: r.rec, Present: true, Unopenable: r.count(openUnopenable) > 0}, nil
}

// Sync checks the directory and file as every read does, and finishes a
// write answered [ErrNotAcknowledged], learning whether it landed. It
// commits nothing new.
func (s *FileStore) Sync() error {
	return s.core.sync()
}

func (s *fileStore) sync() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.state(true, "")
	return err
}

// Keys answers the keys holding a record, sorted.
func (s *FileStore) Keys() ([]string, error) {
	return s.core.keys()
}

func (s *fileStore) keys() ([]string, error) {
	st, err := s.current()
	if err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(st.records)), nil
}

// current answers the state as a read finds it, a copy of its own.
func (s *fileStore) current() (*fileState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state(false, "")
}

// Create stores rec under key where key holds no record and its absence is
// still absentAt, and answers the committed record: the store draws its
// Binding and sets its Revision and SettingsRevision to 1. A rec setting
// Binding or Revision, with a zero Destination or Settings, or marked
// [UsabilityRefreshing] is [ErrRecordInvalid].
//
//nolint:gocritic // hugeParam: the record by value is the published signature's own parameter
func (s *FileStore) Create(key string, absentAt uint64, rec Record) (Record, bool, error) {
	var b observe.Batch
	defer s.deliver(&b)
	return s.core.create(&b, key, absentAt, &rec)
}

func (s *fileStore) create(b *observe.Batch, key string, absentAt uint64, rec *Record) (Record, bool, error) {
	if !validKey(key) || rec.Binding != 0 || rec.Revision != 0 || !savable(rec) {
		return Record{}, false, ErrRecordInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.state(true, "")
	if err != nil {
		return Record{}, false, err
	}
	if _, held := st.records[key]; held || st.absent[key] != absentAt {
		return Record{}, false, nil
	}
	rec.Binding = s.draw(st)
	rec.Revision, rec.SettingsRevision = 1, 1
	delete(st.absent, key)
	st.records[key] = &row{rec: *rec}
	err = s.commit(b, st, key, rec.Family, publicFileBytes, false)
	if err != nil && !errors.Is(err, ErrNotAcknowledged) {
		return Record{}, false, err
	}
	// The answer shares no slice with the record the caller passed.
	rec.Scopes = slices.Clone(rec.Scopes)
	return *rec, true, err
}

// Replace stores next under key where the stored record equals prev, and
// answers the committed record. A next keeping prev's Binding may change
// only Settings; Binding 0 takes a new one. Keeping prev's Token or
// RefreshToken is [ErrRefreshInFlight] over a prev marked
// [UsabilityRefreshing], and [ErrRecordInvalid] with another Usability, as
// are a foreign Binding, checked first, and Create's refusals of next.
//
//nolint:gocritic // hugeParam: the records by value are the published signature's own parameters
func (s *FileStore) Replace(key string, prev, next Record) (Record, bool, error) {
	var b observe.Batch
	defer s.deliver(&b)
	return s.core.replace(&b, key, &prev, &next)
}

func (s *fileStore) replace(b *observe.Batch, key string, prev, next *Record) (Record, bool, error) {
	if err := replaceRefused(key, prev, next); err != nil {
		return Record{}, false, err
	}
	keep := next.Binding != 0
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.state(true, "")
	if err != nil {
		return Record{}, false, err
	}
	stored, held := st.records[key]
	if !held || !stored.rec.Equal(prev) {
		return Record{}, false, nil
	}
	next.Revision, next.SettingsRevision = prev.Revision+1, prev.SettingsRevision+1
	if keep {
		st.records[key] = stored.with(next)
	} else {
		next.Binding = s.draw(st)
		st.records[key] = &row{rec: *next}
	}
	err = s.commit(b, st, key, next.Family, publicFileBytes, false)
	if err != nil && !errors.Is(err, ErrNotAcknowledged) {
		return Record{}, false, err
	}
	next.Scopes = slices.Clone(next.Scopes)
	return *next, true, err
}

// Remove removes key's record where it equals prev, leaving prev's Binding
// as the key's absence.
//
//nolint:gocritic // hugeParam: the record by value is the published signature's own parameter
func (s *FileStore) Remove(key string, prev Record) (bool, error) {
	var b observe.Batch
	defer s.deliver(&b)
	return s.core.remove(&b, key, &prev)
}

func (s *fileStore) remove(b *observe.Batch, key string, prev *Record) (bool, error) {
	if !validKey(key) {
		return false, ErrRecordInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.state(true, "")
	if err != nil {
		return false, err
	}
	if stored, held := st.records[key]; !held || !stored.rec.Equal(prev) {
		return false, nil
	}
	delete(st.records, key)
	st.absent[key] = prev.Binding
	err = s.commit(b, st, key, prev.Family, maxFileBytes, false)
	if err != nil && !errors.Is(err, ErrNotAcknowledged) {
		return false, err
	}
	return true, err
}

// Deferred answers a view of the same store whose calls capture their
// counters and log line into e rather than running them at their return, so a
// caller holding a lock of its own runs them with e.Deliver once it released
// it. A nil e answers a view that runs them at each call's return. A type
// embedding a *FileStore inherits Deferred, and its view skips the embedding
// type's methods unless that type answers its own view over this one.
func (s *FileStore) Deferred(e *Events) Store {
	return &FileStore{core: s.core, events: e}
}

func (s *FileStore) writer() *fileStore { return s.core }

// deliver runs b's observer calls, or hands them to the view's Events. Each
// exported call defers it around the unexported form, whose own deferred
// unlock runs first: an observer run inside that hold that called the store
// would wait on its own caller's lock forever.
func (s *FileStore) deliver(b *observe.Batch) {
	if s.events != nil {
		s.events.take(b)
		return
	}
	b.Deliver()
}

// Close stops admitting calls, waits for every refresh in flight to write
// its outcome, then releases the directory and its lock file, after which
// another writer may open it. Every call made once Close began answers
// [ErrClosed], a refresh waiting for its key included, and nothing of this
// store runs after Close returns. It waits as long as the slowest refresh
// in flight: its exchange's operation deadline and one write.
func (s *FileStore) Close() error {
	return s.core.close()
}

func (s *fileStore) close() error {
	s.cmu.Lock()
	if s.closing {
		s.cmu.Unlock()
		return ErrClosed
	}
	s.closing = true
	for s.owners > 0 {
		s.drained.Wait()
	}
	s.cmu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if err := s.release(); err != nil {
		return failure(ErrStorageFailed, err)
	}
	return nil
}

func (s *fileStore) release() error {
	return errors.Join(s.lease.Close(), s.dir.Close())
}

// savable reports whether a public write may store rec: it names its
// destination and settings, and only a refresh marks a record refreshing.
func savable(rec *Record) bool {
	return !rec.Destination.IsZero() && !rec.Settings.IsZero() && rec.Usability != UsabilityRefreshing
}

// replaceRefused answers a public Replace's refusal from its arguments
// alone, the first that holds: a caller's bug whatever prev holds; a refresh
// in flight over prev, which a save copying the claimed record meets before
// the mark it copied; a mark set or cleared over a kept secret.
func replaceRefused(key string, prev, next *Record) error {
	keep := next.Binding != 0
	retained := retains(prev, next)
	switch {
	case !validKey(key) || next.Destination.IsZero() || next.Settings.IsZero() || keep && next.Binding != prev.Binding:
		return ErrRecordInvalid
	case prev.Usability == UsabilityRefreshing && retained:
		return ErrRefreshInFlight
	case next.Usability == UsabilityRefreshing || retained && next.Usability != prev.Usability || keep && !onlySettings(prev, next):
		return ErrRecordInvalid
	}
	return nil
}

// retains reports whether next keeps prev's secret: the same nonzero Token
// or the same nonzero RefreshToken.
func retains(prev, next *Record) bool {
	return !prev.Token.IsZero() && prev.Token.Equal(next.Token) ||
		!prev.RefreshToken.IsZero() && prev.RefreshToken.Equal(next.RefreshToken)
}

// onlySettings reports whether next differs from prev in Settings and the
// revisions the store sets alone, which is all a write keeping a binding may
// change: another Binding is a difference.
func onlySettings(prev, next *Record) bool {
	c := *next
	c.Settings, c.Revision, c.SettingsRevision = prev.Settings, prev.Revision, prev.SettingsRevision
	return c.Equal(prev)
}

// draw takes a binding above every one this open store drew, published or
// not, so a binding an unfinished attempt exposed names that attempt alone.
func (s *fileStore) draw(st *fileState) uint64 {
	b := max(st.nextBinding, s.drawn+1)
	s.drawn = b
	st.nextBinding = b + 1
	return b
}

// state answers what served does, and ErrClosed once Close began: only a
// refresh in flight then still writes, through served.
func (s *fileStore) state(settle bool, key string) (*fileState, error) {
	if s.isClosing() {
		return nil, ErrClosed
	}
	return s.served(settle, key)
}

func (s *fileStore) isClosing() bool {
	s.cmu.Lock()
	defer s.cmu.Unlock()
	return s.closing
}

// served answers the file as this store last committed it, read inside the
// caller's hold of mu, finishing first an unacknowledged write where settle
// is set or the write is on key. A file or directory that is not that state
// latches ErrWriterLost: no credential is served from a state this writer
// did not commit.
func (s *fileStore) served(settle bool, key string) (*fileState, error) {
	if s.closed {
		return nil, ErrClosed
	}
	if s.lost {
		return nil, ErrWriterLost
	}
	if err := s.dir.Private(); err != nil {
		return nil, custodyFailure(err)
	}
	data, found, err := readFile(context.Background(), s.lease, fileName, maxFileBytes)
	st, read := s.emptyState(), Mark{}
	switch {
	case credfile.Lost(err), credfile.Replaced(err):
		return nil, s.lose()
	case credfile.TooLarge(err):
		return nil, ErrFileInvalid
	case err != nil:
		return nil, custodyFailure(err)
	case found:
		if st, err = decodeFile(s.sealer, data); err != nil {
			return nil, err
		}
		read = markOf(st, data)
	}
	if err := s.check(read); err != nil {
		return nil, err
	}
	if s.out != nil && (settle || s.out.key == key) {
		if err := s.settle(); err != nil {
			return nil, err
		}
	}
	return st, nil
}

func (s *fileStore) emptyState() *fileState {
	return &fileState{records: map[string]*row{}, absent: map[string]uint64{}, store: s.id, nextBinding: 1}
}

// check compares the mark of the file read with what this store committed.
// An unacknowledged write's own mark means it landed; while the store does
// not know that write published, the last commit's means it did not. Any
// other mark latches ErrWriterLost.
func (s *fileStore) check(read Mark) error {
	o := s.out
	switch {
	case o != nil && read == o.mark:
		if !o.published {
			// A read proves the contents only, not their durability.
			o.published, o.durable = true, false
		}
		if s.floor == nil {
			s.last, s.out = read, nil
		}
	case o != nil && !o.published && read == s.last:
		s.out = nil
	case o == nil && read == s.last:
	default:
		return s.lose()
	}
	return nil
}

// settle finishes an unacknowledged write the file is known to hold, with a
// floor: its bytes written again until the medium proves them durable, then
// its step settled. Only then does the store take it as committed. A
// refusal that latches nothing keeps what is known of the write.
func (s *fileStore) settle() error {
	o := s.out
	if !o.durable {
		out, err := publish(s.lease, fileName, o.data, maxFileBytes)
		switch out {
		case credfile.Unpublished:
			return unacknowledged(s.refused(err))
		case credfile.Unknown, credfile.Published:
			return wrap(ErrNotAcknowledged, ErrNotDurable)
		}
		o.durable = true
	}
	if refused := s.guard(); refused != nil {
		return unacknowledged(refused)
	}
	if err := s.floor.Settle(o.step); err != nil {
		if refused := s.floorRefused(err); errors.Is(refused, ErrWriterLost) {
			return refused
		}
		return wrap(ErrNotAcknowledged, ErrFloorFailed)
	}
	s.last, s.gens, s.out = o.mark, s.gens.apply(&o.step), nil
	return nil
}

// floorRefused answers a floor's refusal of a step: a floor another writer
// moved latches ErrWriterLost.
func (s *fileStore) floorRefused(err error) error {
	switch {
	case errors.Is(err, ErrFloorSuperseded):
		s.lost = true
		return wrap(ErrWriterLost, ErrFloorSuperseded)
	case errors.Is(err, ErrStoreFull):
		return ErrStoreFull
	}
	return ErrFloorFailed
}

// unacknowledged answers err, a refusal of a write that may be in place:
// ErrWriterLost as it latched, else ErrNotAcknowledged carrying it.
func unacknowledged(err error) error {
	if errors.Is(err, ErrWriterLost) {
		return err
	}
	return wrap(ErrNotAcknowledged, err)
}

func (s *fileStore) lose() error {
	s.lost = true
	return ErrWriterLost
}

// custodyFailure answers err, a refused check or read of the store's
// directory or file, as [ErrDirNotPrivate] where another user owns it, else
// as [ErrStorageFailed].
func custodyFailure(err error) error {
	if credfile.NotPrivate(err) {
		return failure(ErrDirNotPrivate, err)
	}
	return failure(ErrStorageFailed, err)
}

// commit publishes st as the next commit of key, inside the caller's hold of
// mu, leaving a file of at most limit bytes with room for what every claim in
// st still owes; claiming is st holding key's claim, which is counted too.
// With a floor, the floor reserves the commit's step first and settles it
// once the write is proved durable; without one, a write not proved durable
// is acknowledged and reported to the store's observers through b.
func (s *fileStore) commit(b *observe.Batch, st *fileState, key string, family forgeapi.Family, limit int, claiming bool) error {
	st.seq++
	owing := s.claimed(st, key, claiming)
	if exhausted(st) || st.seq+uint64(len(owing)) > transport.MaxSafeInteger || !revisionsLeft(owing) {
		return ErrStoreExhausted
	}
	data, next, err := encodeChecked(s.sealer, st)
	if err != nil {
		return err
	}
	if len(data)+growth(owing) > limit {
		return ErrStoreFull
	}
	o := &outstanding{key: key, data: data, mark: markOf(st, data)}
	if s.floor != nil {
		g := gensOf(next)
		o.step = Step{Over: overOf(&s.gens), Store: s.id, Key: key, Gen: g.Keys[key], NextBinding: g.NextBinding}
		if refused := s.guard(); refused != nil {
			return refused
		}
		if refused := s.floor.Reserve(o.step); refused != nil {
			return s.floorRefused(refused)
		}
	}
	// Recorded before the replace starts, so a replace that never returns
	// leaves the next call to learn whether it landed.
	s.out = o
	out, err := publish(s.lease, fileName, data, maxFileBytes)
	switch out {
	case credfile.Unpublished:
		s.out = nil
		return s.refused(err)
	case credfile.Unknown:
		return failure(ErrNotAcknowledged, err)
	}
	o.published, o.durable = true, out == credfile.Durable
	return s.acknowledge(b, family)
}

// acknowledge takes the published outstanding commit as committed: with a
// floor once it is durable and settled, without one at once.
func (s *fileStore) acknowledge(b *observe.Batch, family forgeapi.Family) error {
	o := s.out
	switch {
	case s.floor == nil:
		s.last, s.out = o.mark, nil
		if !o.durable {
			s.reportNotDurable(b, family)
		}
	case !o.durable:
		return wrap(ErrNotAcknowledged, ErrNotDurable)
	default:
		if err := s.settle(); err != nil {
			if !errors.Is(err, ErrNotAcknowledged) {
				err = wrap(ErrNotAcknowledged, err)
			}
			return err
		}
	}
	return nil
}

// exhausted reports whether a counter of st passed the largest the file
// holds exactly.
func exhausted(st *fileState) bool {
	if st.seq > transport.MaxSafeInteger || st.nextBinding > transport.MaxSafeInteger {
		return true
	}
	for _, r := range st.records {
		if r.rec.Revision > transport.MaxSafeInteger || r.rec.SettingsRevision > transport.MaxSafeInteger {
			return true
		}
	}
	return false
}

// reportNotDurable counts a write a power loss may take back, and logs it
// once per store; the record's key and the directory are not named.
func (s *fileStore) reportNotDurable(b *observe.Batch, family forgeapi.Family) {
	if c := s.counters; c.NonDurableCredentialWrite != nil {
		b.Add(func() { c.NonDurableCredentialWrite(family) })
	}
	if s.warned {
		return
	}
	s.warned = true
	logger := s.logger
	b.Add(func() {
		if logger == nil {
			logger = slog.Default()
		}
		logger.Warn("forgeapi credential write not proved durable", "family", family.String())
	})
}

// gensOf answers the generations st holds. An absence's digest is that of
// its bytes in the file, the binding in decimal.
func gensOf(st *fileState) Generations {
	g := Generations{Store: st.store, NextBinding: st.nextBinding, Keys: make(map[string]Gen, len(st.records)+len(st.absent))}
	for key, r := range st.records {
		g.Keys[key] = Gen{Binding: r.rec.Binding, Revision: r.rec.Revision, Digest: r.digest}
	}
	for key, binding := range st.absent {
		g.Keys[key] = Gen{Binding: binding, Absent: true, Digest: sha256.Sum256(strconv.AppendUint(nil, binding, 10))}
	}
	return g
}

func drawID() (id [16]byte) {
	_, _ = rand.Read(id[:])
	return id
}

func markOf(st *fileState, data []byte) Mark {
	return Mark{Store: st.store, Seq: st.seq, Digest: sha256.Sum256(data)}
}
