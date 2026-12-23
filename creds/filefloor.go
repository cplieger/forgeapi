package creds

import (
	"bytes"
	"context"
	"path/filepath"
	"sync"

	"github.com/cplieger/forgeapi/v3/internal/credfile"
)

// FileFloor is a [Floor] kept as floor.json at mode 0600 in a directory this
// process owns, outside the credential directory and every backup that
// restores it: a floor restored with the file passes the file as the present.
// Its calls answer [ErrFloorFailed], carrying the cause's sentinel, for a
// directory the path no longer names or a directory or file another user
// owns. Reserve, Settle and Abandon read and write under floor.lock, and also
// answer it while another floor holds the lock or once it is replaced; they
// answer a write once it is proved durable. It is safe for concurrent use.
type FileFloor struct {
	dir    *credfile.Dir
	mu     sync.Mutex
	closed bool
}

var _ Floor = (*FileFloor)(nil)

const floorLockName = "floor.lock"

// OpenFileFloor opens the floor in dir, creating that directory level at
// 0700 and an empty floor where absent, and writes the state again under
// floor.lock: [ErrWriterHeld] while another floor holds it, [ErrNotDurable]
// unless the medium proves the write durable, [ErrNotAcknowledged] for a
// first floor that may not have landed (opening again finishes it). Another
// user's directory, file or floor.lock is [ErrDirNotPrivate], a floor that
// does not decode [ErrFloorFailed], a failed step [ErrStorageFailed]. Only
// [WithLogger] applies: the one warning of a directory others can reach.
func OpenFileFloor(dir string, opts ...Option) (*FileFloor, error) {
	path, err := filepath.Abs(dir)
	if err != nil {
		return nil, ErrStorageFailed
	}
	d, reach, err := credfile.Open(path)
	if err != nil {
		return nil, custodyFailure(err)
	}
	reach.Warn(resolve(opts).logger)
	f := &FileFloor{dir: d}
	if err := f.prove(); err != nil {
		_ = d.Close()
		return nil, err
	}
	return f, nil
}

func (f *FileFloor) prove() error {
	l, err := f.dir.TakeLease(floorLockName)
	if err != nil {
		return leaseRefused(err)
	}
	defer unlock(l)
	data, found, err := readFile(context.Background(), l, floorFileName, maxFloorBytes)
	switch {
	case credfile.TooLarge(err):
		return ErrFloorFailed
	case err != nil:
		return custodyFailure(err)
	case !found:
		data = encodeFloor(&FloorState{})
	default:
		if _, invalid := decodeFloor(data); invalid != nil {
			return invalid
		}
	}
	out, err := publish(l, floorFileName, data, maxFloorBytes)
	switch {
	case out == credfile.Durable:
		return nil
	case out == credfile.Unpublished:
		return failure(ErrStorageFailed, err)
	case out == credfile.Unknown && !found:
		return failure(ErrNotAcknowledged, err)
	}
	return ErrNotDurable
}

// Load answers the floor's state. It takes no file lock and checks the
// directory alone.
func (f *FileFloor) Load() (FloorState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return FloorState{}, ErrClosed
	}
	if err := f.dir.Private(); err != nil {
		return FloorState{}, failure(ErrFloorFailed, err)
	}
	held, _, err := decodeHeld(f.dir.ReadHeld(context.Background(), floorFileName, maxFloorBytes))
	return held, err
}

// Reserve records step as pending over the settled state its Over names. A
// step adding a key the floor could not hold at every counter's widest is
// [ErrStoreFull], nothing written.
//
//nolint:gocritic // hugeParam: the step by value is the Floor interface's own parameter
func (f *FileFloor) Reserve(step Step) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, err := f.move()
	if err != nil {
		return err
	}
	defer unlock(l)
	held, _, err := f.state(l)
	if err != nil {
		return err
	}
	if step.Over != overOf(&held.Settled) || held.Pending != nil && held.Pending.Over != step.Over {
		return ErrFloorSuperseded
	}
	if !step.validOver(&held.Settled) {
		return ErrFloorFailed
	}
	if _, known := held.Settled.Keys[step.Key]; !step.Reset && !known && worstFloorBytes(&held.Settled, step.Key) > maxFloorBytes {
		return ErrStoreFull
	}
	return f.write(l, &FloorState{Settled: held.Settled, Pending: &step})
}

// Settle applies step where it is the pending step. A retry after a reply
// that was lost writes the floor's file again to prove it durable.
//
//nolint:gocritic // hugeParam: the step by value is the Floor interface's own parameter
func (f *FileFloor) Settle(step Step) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, err := f.move()
	if err != nil {
		return err
	}
	defer unlock(l)
	held, data, err := f.state(l)
	switch {
	case err != nil:
		return err
	case held.Pending != nil && *held.Pending == step:
		return f.write(l, &FloorState{Settled: held.Settled.apply(&step)})
	case held.Pending == nil && held.Settled.applied(&step):
		return f.put(l, data)
	}
	return ErrFloorSuperseded
}

// Abandon clears the pending step where it is step. With no step pending, a
// retry after a reply that was lost, it writes the floor's file again to
// prove it durable.
//
//nolint:gocritic // hugeParam: the step by value is the Floor interface's own parameter
func (f *FileFloor) Abandon(step Step) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, err := f.move()
	if err != nil {
		return err
	}
	defer unlock(l)
	held, data, err := f.state(l)
	switch {
	case err != nil:
		return err
	case held.Pending == nil:
		return f.put(l, data)
	case *held.Pending == step:
		return f.write(l, &FloorState{Settled: held.Settled})
	}
	return ErrFloorSuperseded
}

// Close releases the directory. Every later call answers [ErrClosed].
func (f *FileFloor) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return ErrClosed
	}
	f.closed = true
	if err := f.dir.Close(); err != nil {
		return failure(ErrStorageFailed, err)
	}
	return nil
}

func (f *FileFloor) move() (*credfile.Lease, error) {
	if f.closed {
		return nil, ErrClosed
	}
	l, err := f.dir.TakeLease(floorLockName)
	if err != nil {
		return nil, failure(ErrFloorFailed, err)
	}
	return l, nil
}

func unlock(l *credfile.Lease) { _ = l.Close() }

func (f *FileFloor) state(l *credfile.Lease) (FloorState, []byte, error) {
	if err := f.dir.Private(); err != nil {
		return FloorState{}, nil, failure(ErrFloorFailed, err)
	}
	return decodeHeld(readFile(context.Background(), l, floorFileName, maxFloorBytes))
}

// decodeHeld answers the state a read of floor.json found: a refused read is
// [ErrFloorFailed] carrying its cause's sentinel, as is a missing file.
func decodeHeld(data []byte, found bool, err error) (FloorState, []byte, error) {
	switch {
	case err != nil:
		return FloorState{}, nil, failure(ErrFloorFailed, err)
	case !found:
		return FloorState{}, nil, ErrFloorFailed
	}
	held, err := decodeFloor(data)
	return held, data, err
}

func (f *FileFloor) write(l *credfile.Lease, state *FloorState) error {
	return f.put(l, encodeFloor(state))
}

// put replaces the floor's file with data under the move's lease l. A
// replace whose outcome is unknown is read back: the bytes there prove the
// contents only, so they are published again to prove them durable.
func (f *FileFloor) put(l *credfile.Lease, data []byte) error {
	out, err := publish(l, floorFileName, data, maxFloorBytes)
	if out == credfile.Unknown {
		back, found, readErr := readFile(context.Background(), l, floorFileName, maxFloorBytes)
		switch {
		case readErr != nil:
			return failure(ErrFloorFailed, readErr)
		case !found || !bytes.Equal(back, data):
			return failure(ErrFloorFailed, err)
		}
		out, err = publish(l, floorFileName, data, maxFloorBytes)
	}
	switch out {
	case credfile.Durable:
		return nil
	case credfile.Published:
		return wrap(ErrFloorFailed, ErrNotDurable)
	}
	return failure(ErrFloorFailed, err)
}
