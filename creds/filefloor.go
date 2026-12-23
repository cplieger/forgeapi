package creds

import (
	"bytes"
	"context"
	"path/filepath"
	"sync"

	"github.com/cplieger/forgeapi/v3/internal/credfile"
)

// FileFloor is a [Floor] kept as floor.json at mode 0600 in a directory this
// process owns. That directory must sit outside the credential directory and
// every backup that restores it: a floor restored with the file passes the
// file as the present. Load, Reserve, Settle and Abandon answer
// [ErrFloorFailed] for a directory the path no longer names, or a directory
// or file another user owns. The last three read and write under floor.lock,
// [ErrFloorFailed] while another floor holds it, and answer a write once it
// is proved durable. It is safe for concurrent use.
type FileFloor struct {
	dir    *credfile.Dir
	mu     sync.Mutex
	closed bool
}

var _ Floor = (*FileFloor)(nil)

const floorLockName = "floor.lock"

// OpenFileFloor opens the floor in dir, creating that directory level at
// 0700 and an empty floor where absent. Under floor.lock, [ErrWriterHeld]
// while another floor holds it, it writes the state again: [ErrNotDurable]
// unless the medium proves that durable. A directory, file or floor.lock it
// can open that another user owns is [ErrDirNotPrivate], a floor that does
// not decode [ErrFloorFailed], never rewritten, a failed step
// [ErrStorageFailed]. A directory others can reach is warned of once through
// [WithLogger]'s logger, naming no path; only that option applies.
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
	release, err := f.lease()
	if err != nil {
		return leaseRefused(err)
	}
	defer release()
	if err = f.dir.Held(); err != nil {
		return custodyFailure(err)
	}
	data, found, err := readFile(context.Background(), f.dir, floorFileName, maxFloorBytes)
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
	durable, err := publish(f.dir, floorFileName, data, maxFloorBytes)
	switch {
	case err != nil:
		return failure(ErrStorageFailed, err)
	case !durable:
		return ErrNotDurable
	}
	return nil
}

// Load answers the floor's state.
func (f *FileFloor) Load() (FloorState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	held, _, err := f.state()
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
	release, err := f.move()
	if err != nil {
		return err
	}
	defer release()
	held, _, err := f.state()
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
	return f.write(&FloorState{Settled: held.Settled, Pending: &step})
}

// Settle applies step where it is the pending step. A retry after a reply
// that was lost writes the floor's file again to prove it durable.
//
//nolint:gocritic // hugeParam: the step by value is the Floor interface's own parameter
func (f *FileFloor) Settle(step Step) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	release, err := f.move()
	if err != nil {
		return err
	}
	defer release()
	held, data, err := f.state()
	switch {
	case err != nil:
		return err
	case held.Pending != nil && *held.Pending == step:
		return f.write(&FloorState{Settled: held.Settled.apply(&step)})
	case held.Pending == nil && held.Settled.applied(&step):
		return f.put(data)
	}
	return ErrFloorSuperseded
}

// Abandon clears the pending step where it is step.
//
//nolint:gocritic // hugeParam: the step by value is the Floor interface's own parameter
func (f *FileFloor) Abandon(step Step) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	release, err := f.move()
	if err != nil {
		return err
	}
	defer release()
	held, _, err := f.state()
	switch {
	case err != nil:
		return err
	case held.Pending == nil:
		return nil
	case *held.Pending == step:
		return f.write(&FloorState{Settled: held.Settled})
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

func (f *FileFloor) move() (release func(), err error) {
	if f.closed {
		return nil, ErrClosed
	}
	if release, err = f.lease(); err != nil {
		return nil, failure(ErrFloorFailed, err)
	}
	return release, nil
}

func (f *FileFloor) lease() (release func(), err error) {
	l, err := f.dir.TakeLease(floorLockName)
	if err != nil {
		return nil, err
	}
	return func() { _ = l.Close() }, nil
}

func (f *FileFloor) state() (FloorState, []byte, error) {
	if f.closed {
		return FloorState{}, nil, ErrClosed
	}
	if same, err := f.dir.Same(); err != nil || !same {
		return FloorState{}, nil, ErrFloorFailed
	}
	if err := f.dir.Private(); err != nil {
		return FloorState{}, nil, ErrFloorFailed
	}
	data, found, err := readFile(context.Background(), f.dir, floorFileName, maxFloorBytes)
	if err != nil || !found {
		return FloorState{}, nil, ErrFloorFailed
	}
	held, err := decodeFloor(data)
	return held, data, err
}

func (f *FileFloor) write(state *FloorState) error { return f.put(encodeFloor(state)) }

// put replaces the floor's file with data, inside the caller's hold of
// floor.lock. A replace whose outcome is unknown is read back: the bytes
// there prove the contents only, so they are written again to prove them
// durable.
func (f *FileFloor) put(data []byte) error {
	durable, err := publish(f.dir, floorFileName, data, maxFloorBytes)
	if credfile.RenameUnknown(err) {
		back, found, readErr := readFile(context.Background(), f.dir, floorFileName, maxFloorBytes)
		if readErr != nil || !found || !bytes.Equal(back, data) {
			return ErrFloorFailed
		}
		durable, err = publish(f.dir, floorFileName, data, maxFloorBytes)
	}
	if err != nil || !durable {
		return ErrFloorFailed
	}
	return nil
}
