package creds

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/credfile"
	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/go/sealed/v2"
)

const (
	fileName    = "credentials-v4.json"
	oldFileName = "credentials.json"
	// publicFileBytes bounds the file a Create or Replace may leave. The room
	// up to maxFileBytes is kept for what must still commit on a full store:
	// a Remove, and a refresh's custody writes.
	publicFileBytes = 3 << 20
)

// publish replaces the store's file, a seam for the tests of a publication
// that fails or is not durable.
var publish = (*credfile.Dir).Write

// readFile reads the store's file, a seam for the tests of a read the
// operating system refuses.
var readFile = (*credfile.Dir).Read

// lstatOld looks for the earlier release's file, a seam so a test sees
// whether it ran.
var lstatOld = os.Lstat

// FileStore is the writer over one credential directory: one file,
// credentials-v4.json at mode 0600, in a directory at mode 0700 this process
// owns, which no other process writes in. It is safe for concurrent use.
// Every write is conditional on what the caller read, and answers false,
// writing nothing, where that no longer holds. Every read and write serves
// the file only where it is the state this store last committed, in the
// directory and under the lock file it opened; otherwise the store answers
// [ErrWriterLost] from then on.
type FileStore struct {
	dir       *credfile.Dir
	lease     *credfile.Lease
	sealer    *sealed.Sealer
	logger    *slog.Logger
	counters  forgeapi.Counters
	oldPath   string
	last      Mark
	unsettled Mark
	drawn     uint64
	mu        sync.Mutex
	id        [16]byte
	scope     [16]byte
	lost      bool
	closed    bool
	oldSeen   bool
	warned    bool
}

// OpenFileStore opens the store in dir as its one writer, creating that
// directory level at 0700 where absent; [WithSealer] is required. On Linux it
// holds credentials-v4.lock there until Close, so a second writer on the
// directory from any process on this host is [ErrWriterHeld]; elsewhere two
// writers are a caller error it does not detect. A directory with group or
// other access or another owner is [ErrDirNotPrivate], a file that does not
// decode [ErrFileInvalid]. It never reads, moves or deletes credentials.json,
// the file of releases through v3.0.0-dev.13, and starts empty beside it.
func OpenFileStore(dir string, opts ...Option) (*FileStore, error) {
	o := resolve(opts)
	if !sealerHolds(o.sealer) {
		return nil, ErrNoSealer
	}
	path, err := filepath.Abs(dir)
	if err != nil {
		return nil, ErrStorageFailed
	}
	d, err := credfile.Open(path)
	if err != nil {
		return nil, custodyFailure(err)
	}
	s := &FileStore{dir: d, sealer: o.sealer, logger: o.logger, counters: o.counters}
	if err := s.takeLease(); err != nil {
		_ = d.Close()
		return nil, err
	}
	if err := s.open(o.oldDir); err != nil {
		_ = s.release()
		return nil, err
	}
	return s, nil
}

func (s *FileStore) open(oldDir string) error {
	s.dir.Sweep()
	data, found, err := readFile(s.dir, fileName, maxFileBytes)
	if err != nil {
		if credfile.TooLarge(err) {
			return ErrFileInvalid
		}
		return failure(ErrStorageFailed, err)
	}
	if found {
		st, err := decodeFile(s.sealer, data)
		if err != nil {
			return err
		}
		s.id, s.last = st.store, markOf(st, data)
	} else {
		_, _ = rand.Read(s.id[:])
	}
	_, _ = rand.Read(s.scope[:])
	s.lookForOld(oldDir)
	return nil
}

func (s *FileStore) lookForOld(dir string) {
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
	return s.oldPath, s.oldSeen
}

// ID is the store's identity: the file's, or one drawn at open for a store
// with no commit yet, which its first commit writes.
func (s *FileStore) ID() [16]byte { return s.id }

// Scope is what a precondition read from this store is valid within: a
// value drawn at each open, since a store reopened over a restored file may
// draw a binding again.
func (s *FileStore) Scope() [16]byte { return s.scope }

// Mark answers the mark of the last state this store committed or opened,
// the zero Mark where its directory holds no file yet.
func (s *FileStore) Mark() Mark {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

// Load answers key's entry: its record, or the absence its last removal
// left. A key that is not 1 to 256 bytes of UTF-8 with no control character
// is [ErrRecordInvalid].
func (s *FileStore) Load(key string) (Entry, error) {
	return s.entry(key)
}

// LoadSettled answers key's entry once no write of this store is left
// unacknowledged: it finishes one first, as [FileStore.Sync] does, and reads
// in the same hold of the store, so no other commit lands between the two.
// Completion is decided from it.
func (s *FileStore) LoadSettled(key string) (Entry, error) {
	return s.entry(key)
}

func (s *FileStore) entry(key string) (Entry, error) {
	if !validKey(key) {
		return Entry{}, ErrRecordInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.state()
	if err != nil {
		return Entry{}, err
	}
	if r, ok := st.records[key]; ok {
		return Entry{Record: r.rec, Present: true}, nil
	}
	return Entry{AbsentAt: st.absent[key]}, nil
}

// Sync checks the directory and file as every read does, and finishes a
// write answered [ErrNotAcknowledged], learning whether it landed. It
// commits nothing new.
func (s *FileStore) Sync() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.state()
	return err
}

// Keys answers the keys holding a record, sorted.
func (s *FileStore) Keys() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.state()
	if err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(st.records)), nil
}

// Create stores rec under key where key holds no record and its absence is
// still absentAt, and answers the committed record: the store draws its
// Binding and sets its Revision and SettingsRevision to 1. A rec setting
// Binding or Revision, with a zero Destination or Settings, or marked
// [UsabilityRefreshing] is [ErrRecordInvalid].
//
//nolint:gocritic // hugeParam: the record by value is the published signature's own parameter
func (s *FileStore) Create(key string, absentAt uint64, rec Record) (Record, bool, error) {
	if !validKey(key) || rec.Binding != 0 || rec.Revision != 0 || !savable(&rec) {
		return Record{}, false, ErrRecordInvalid
	}
	var b observe.Batch
	defer b.Deliver()
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.state()
	if err != nil {
		return Record{}, false, err
	}
	if _, held := st.records[key]; held || st.absent[key] != absentAt {
		return Record{}, false, nil
	}
	rec.Binding = s.draw(st)
	rec.Revision, rec.SettingsRevision = 1, 1
	delete(st.absent, key)
	st.records[key] = &row{rec: rec}
	err = s.commit(&b, st, rec.Family, publicFileBytes)
	if err != nil && !errors.Is(err, ErrNotAcknowledged) {
		return Record{}, false, err
	}
	// The answer shares no slice with the record the caller passed.
	rec.Scopes = slices.Clone(rec.Scopes)
	return rec, true, err
}

// Replace stores next under key where the stored record equals prev, and
// answers the committed record. A next keeping prev's Binding may change
// only Settings; one passing Binding 0 takes a new binding, which a new
// secret, account, client, destination or grant needs. Anything else, and
// Create's refusals of next, are [ErrRecordInvalid].
//
//nolint:gocritic // hugeParam: the records by value are the published signature's own parameters
func (s *FileStore) Replace(key string, prev, next Record) (Record, bool, error) {
	keep := next.Binding != 0
	if !validKey(key) || !savable(&next) || keep && !onlySettings(&prev, &next) {
		return Record{}, false, ErrRecordInvalid
	}
	var b observe.Batch
	defer b.Deliver()
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.state()
	if err != nil {
		return Record{}, false, err
	}
	if stored, held := st.records[key]; !held || !stored.rec.Equal(&prev) {
		return Record{}, false, nil
	}
	if !keep {
		next.Binding = s.draw(st)
	}
	next.Revision, next.SettingsRevision = prev.Revision+1, prev.SettingsRevision+1
	st.records[key] = &row{rec: next}
	err = s.commit(&b, st, next.Family, publicFileBytes)
	if err != nil && !errors.Is(err, ErrNotAcknowledged) {
		return Record{}, false, err
	}
	next.Scopes = slices.Clone(next.Scopes)
	return next, true, err
}

// Remove removes key's record where it equals prev, leaving prev's Binding
// as the key's absence.
//
//nolint:gocritic // hugeParam: the record by value is the published signature's own parameter
func (s *FileStore) Remove(key string, prev Record) (bool, error) {
	if !validKey(key) {
		return false, ErrRecordInvalid
	}
	var b observe.Batch
	defer b.Deliver()
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.state()
	if err != nil {
		return false, err
	}
	if stored, held := st.records[key]; !held || !stored.rec.Equal(&prev) {
		return false, nil
	}
	delete(st.records, key)
	st.absent[key] = prev.Binding
	err = s.commit(&b, st, prev.Family, maxFileBytes)
	if err != nil && !errors.Is(err, ErrNotAcknowledged) {
		return false, err
	}
	return true, err
}

// Close releases the directory and its lock file, after which another
// writer may open it. Every later call answers [ErrClosed].
func (s *FileStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	s.closed = true
	if err := s.release(); err != nil {
		return failure(ErrStorageFailed, err)
	}
	return nil
}

func (s *FileStore) release() error {
	var held error
	if s.lease != nil {
		held = s.lease.Close()
	}
	return errors.Join(held, s.dir.Close())
}

// savable reports whether a public write may store rec: it names its
// destination and settings, and only a refresh marks a record refreshing.
func savable(rec *Record) bool {
	return !rec.Destination.IsZero() && !rec.Settings.IsZero() && rec.Usability != UsabilityRefreshing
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
func (s *FileStore) draw(st *fileState) uint64 {
	b := max(st.nextBinding, s.drawn+1)
	s.drawn = b
	st.nextBinding = b + 1
	return b
}

// state answers the file as this store last committed it, read inside the
// caller's hold of mu. A file or directory that is not that state latches
// ErrWriterLost: no credential is served from a state this writer did not
// commit.
func (s *FileStore) state() (*fileState, error) {
	if s.closed {
		return nil, ErrClosed
	}
	if err := s.observe(); err != nil {
		return nil, err
	}
	if err := s.dir.Private(); err != nil {
		return nil, custodyFailure(err)
	}
	data, found, err := readFile(s.dir, fileName, maxFileBytes)
	switch {
	case credfile.Replaced(err):
		return nil, s.lose()
	case credfile.TooLarge(err):
		return nil, ErrFileInvalid
	case err != nil:
		return nil, failure(ErrStorageFailed, err)
	case !found:
		if lost := s.finish(Mark{}); lost != nil {
			return nil, lost
		}
		return &fileState{records: map[string]*row{}, absent: map[string]uint64{}, store: s.id, nextBinding: 1}, nil
	}
	st, err := decodeFile(s.sealer, data)
	if err != nil {
		return nil, err
	}
	if err := s.finish(markOf(st, data)); err != nil {
		return nil, err
	}
	return st, nil
}

// finish compares the mark of the file read with the last commit, and
// finishes an unacknowledged write by it: the write's own mark means it
// landed, the last commit's means it did not. Any other mark latches
// ErrWriterLost.
func (s *FileStore) finish(read Mark) error {
	switch {
	case s.unsettled != (Mark{}) && read == s.unsettled:
		s.last, s.unsettled = read, Mark{}
	case read == s.last:
		s.unsettled = Mark{}
	default:
		return s.lose()
	}
	return nil
}

// observe refuses a store latched lost, or one whose path no longer names
// the directory it opened, or whose lock file is no longer the one it
// locked, so that another writer may hold another.
func (s *FileStore) observe() error {
	if s.lost {
		return ErrWriterLost
	}
	if !s.dir.Same() || s.lease != nil && !s.lease.Covers() {
		return s.lose()
	}
	return nil
}

func (s *FileStore) lose() error {
	s.lost = true
	return ErrWriterLost
}

func custodyFailure(err error) error {
	if credfile.NotPrivate(err) {
		return failure(ErrDirNotPrivate, err)
	}
	return failure(ErrStorageFailed, err)
}

// commit publishes st as the next commit, inside the caller's hold of mu,
// leaving a file of at most limit bytes. A write not proved durable is
// acknowledged and reported to the store's observers through b.
func (s *FileStore) commit(b *observe.Batch, st *fileState, family forgeapi.Family, limit int) error {
	st.seq++
	if exhausted(st) {
		return ErrStoreExhausted
	}
	data, err := encodeFile(s.sealer, st)
	if err != nil {
		return err
	}
	if len(data) > limit {
		return ErrStoreFull
	}
	if lost := s.observe(); lost != nil {
		return lost
	}
	// Recorded before the replace starts, so a replace that never returns
	// leaves the next call to learn whether it landed.
	s.unsettled = markOf(st, data)
	durable, err := publish(s.dir, fileName, data, maxFileBytes)
	switch {
	case err == nil:
		s.last, s.unsettled = s.unsettled, Mark{}
	case credfile.RenameUnknown(err):
		return failure(ErrNotAcknowledged, err)
	case credfile.Replaced(err):
		s.unsettled = Mark{}
		return s.lose()
	default:
		s.unsettled = Mark{}
		return failure(ErrStorageFailed, err)
	}
	if !durable {
		s.reportNotDurable(b, family)
	}
	return nil
}

// exhausted reports whether a counter of st passed the largest the file
// holds exactly.
func exhausted(st *fileState) bool {
	if st.seq > maxSafeInteger || st.nextBinding > maxSafeInteger {
		return true
	}
	for _, r := range st.records {
		if r.rec.Revision > maxSafeInteger || r.rec.SettingsRevision > maxSafeInteger {
			return true
		}
	}
	return false
}

// reportNotDurable counts a write a power loss may take back, and logs it
// once per store; the record's key and the directory are not named.
func (s *FileStore) reportNotDurable(b *observe.Batch, family forgeapi.Family) {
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

func markOf(st *fileState, data []byte) Mark {
	return Mark{Store: st.store, Seq: st.seq, Digest: sha256.Sum256(data)}
}
