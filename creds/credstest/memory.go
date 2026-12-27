package credstest

import (
	"context"
	"errors"
	"sync"

	"github.com/cplieger/forgeapi/v3/creds"
)

var (
	errClosed = errors.New("credstest: memory closed")
	errFull   = errors.New("credstest: memory full")
)

// Memory is a [creds.Keeper] that lives as long as the test. The zero value is
// empty and ready.
type Memory struct {
	rows    map[string]creds.Stored
	mu      sync.Mutex
	closed  bool
	failing bool
}

var _ creds.Keeper = (*Memory)(nil)

// Load answers the row at key.
func (m *Memory) Load(ctx context.Context, key string) (creds.Stored, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.usable(ctx); err != nil {
		return creds.Stored{}, false, err
	}
	s, ok := m.rows[key]
	return s, ok, nil
}

// Update replaces the row at key where it still has next's Binding.
func (m *Memory) Update(ctx context.Context, key string, next creds.Stored) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.usable(ctx); err != nil {
		return false, err
	}
	if now, ok := m.rows[key]; !ok || now.Binding != next.Binding {
		return false, nil
	}
	if m.failing {
		return false, errFull
	}
	m.rows[key] = next
	return true, nil
}

// Put saves s at key over whatever is there, as an app does with a new or a
// changed connection.
func (m *Memory) Put(key string, s creds.Stored) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = map[string]creds.Stored{}
	}
	m.rows[key] = s
}

// Remove removes the row at key.
func (m *Memory) Remove(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, key)
}

// FailSaves makes every later Update of a row that is there answer an error,
// as a store on a full disk does, and ends that with false.
func (m *Memory) FailSaves(fail bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failing = fail
}

// Close makes every later Load and Update answer an error.
func (m *Memory) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
}

func (m *Memory) usable(ctx context.Context) error {
	if m.closed {
		return errClosed
	}
	return ctx.Err()
}
