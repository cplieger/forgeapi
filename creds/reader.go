package creds

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"sync"

	"github.com/cplieger/forgeapi/v3/internal/credfile"
	"github.com/cplieger/go/sealed/v2"
)

// ReadOnlyFileStore reads a credential directory another process writes,
// as git's credential helper does. It has no write method, takes no lock
// and is never refused because a writer exists or does not. It is safe for
// concurrent use.
type ReadOnlyFileStore struct {
	dir    *credfile.Dir
	key    opener
	logger *slog.Logger
	path   string
	mu     sync.Mutex
	closed bool
}

// OpenFileStoreReadOnly opens a reader on dir that opens the writer's sealed
// values with key, from [sealed.OpenKeyFileReadOnly]; a nil key, or one
// holding no key, answers [ErrNoSealer]. It creates, sweeps and locks
// nothing; a missing directory or file reads as no record. It holds the
// first directory it finds at dir, warning through [WithLogger]'s logger,
// naming no path, where others can reach it; of the options, only
// [WithLogger] applies. It serves whatever file is committed, a restored one
// included.
func OpenFileStoreReadOnly(dir string, key *sealed.Opener, opts ...Option) (*ReadOnlyFileStore, error) {
	if key == nil {
		return nil, ErrNoSealer
	}
	// sealed's zero Opener holds no key and answers ErrNoKey to every call.
	if _, _, err := key.OpenAtRest(sealed.Purpose(""), ""); errors.Is(err, sealed.ErrNoKey) {
		return nil, ErrNoSealer
	}
	return openReadOnly(dir, key, opts...)
}

// openReadOnly opens a reader on dir; key must not be nil, or the first
// sealed field panics.
func openReadOnly(dir string, key opener, opts ...Option) (*ReadOnlyFileStore, error) {
	path, err := filepath.Abs(dir)
	if err != nil {
		return nil, ErrStorageFailed
	}
	r := &ReadOnlyFileStore{key: key, logger: resolve(opts).logger, path: path}
	reach, err := r.pin()
	if err != nil {
		return nil, err
	}
	reach.Warn(r.logger)
	return r, nil
}

// readSnapshot is the reader's read of the file, which checks no custody: a
// reader keeps the directory it opened. A seam for the tests of a read the
// operating system refuses.
var readSnapshot = func(ctx context.Context, d *credfile.Dir, name string, maxBytes int64) ([]byte, bool, error) {
	return d.Read(ctx, name, maxBytes)
}

// pin holds the directory at r.path once one exists; only the call that
// holds it answers its reach. Once r is shared, its caller holds r.mu.
func (r *ReadOnlyFileStore) pin() (credfile.Reach, error) {
	if r.dir != nil {
		return credfile.Reach{}, nil
	}
	d, reach, err := credfile.OpenExisting(r.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return credfile.Reach{}, nil
	case err != nil:
		return credfile.Reach{}, custodyFailure(err)
	}
	r.dir = d
	return reach, nil
}

// Snapshot reads the file once and answers the state the writer last
// published: one whole commit, every answer of the Snapshot from it. A
// directory or file shown to be another user's is [ErrDirNotPrivate], a file
// that does not decode [ErrFileInvalid], and any other refused check or
// read, of a directory the reader can no longer search included,
// [ErrStorageFailed].
func (r *ReadOnlyFileStore) Snapshot(ctx context.Context) (Snapshot, error) {
	var reach credfile.Reach
	// Runs after the unlock below, so a log handler may call the reader.
	defer func() { reach.Warn(r.logger) }()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return Snapshot{}, ErrClosed
	}
	var err error
	if reach, err = r.pin(); err != nil || r.dir == nil {
		return Snapshot{}, err
	}
	if err = r.dir.Private(); err != nil {
		return Snapshot{}, custodyFailure(err)
	}
	data, found, err := readSnapshot(ctx, r.dir, fileName, maxFileBytes)
	switch {
	case ctx.Err() != nil:
		return Snapshot{}, ctx.Err()
	case credfile.TooLarge(err):
		return Snapshot{}, ErrFileInvalid
	case err != nil:
		return Snapshot{}, custodyFailure(err)
	case !found:
		return Snapshot{}, nil
	}
	st, err := decodeFile(r.key, data)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{st: st, mark: markOf(st, data)}, nil
}

// Close releases the directory. Every later call answers [ErrClosed].
func (r *ReadOnlyFileStore) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return ErrClosed
	}
	r.closed = true
	if r.dir == nil {
		return nil
	}
	if err := r.dir.Close(); err != nil {
		return failure(ErrStorageFailed, err)
	}
	return nil
}

// Snapshot is one committed state as a reader read it; the zero Snapshot is
// a store with no file. Every answer comes from the same decode.
type Snapshot struct {
	st   *fileState
	mark Mark
}

// Load answers key's entry: its record, with a slice of its own, or the
// absence its last removal left.
func (s Snapshot) Load(key string) Entry {
	if s.st == nil {
		return Entry{}
	}
	if r, ok := s.st.records[key]; ok {
		rec := r.rec
		rec.Scopes = slices.Clone(rec.Scopes)
		return Entry{Record: rec, Present: true, Unopenable: r.count(openUnopenable) > 0}
	}
	return Entry{AbsentAt: s.st.absent[key]}
}

// Keys answers the keys holding a record, sorted.
func (s Snapshot) Keys() []string {
	if s.st == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(s.st.records))
}

// Stale answers how many sealed values of the state opened under the
// previous key alone. A reader answers them and leaves them as they are; the
// writer seals each again when it reads the record.
func (s Snapshot) Stale() int {
	if s.st == nil {
		return 0
	}
	n := 0
	for _, r := range s.st.records {
		n += r.count(openStale)
	}
	return n
}

// Mark answers the mark of the state read, the zero Mark for no file.
func (s Snapshot) Mark() Mark { return s.mark }
