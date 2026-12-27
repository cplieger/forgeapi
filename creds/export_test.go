package creds

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// SetRefreshLead moves the refresh lead to d for the rest of the test, so a
// record turns due without the test waiting for its expiry.
func SetRefreshLead(t testing.TB, d time.Duration) {
	t.Helper()
	was := refreshLead.Swap(int64(d))
	t.Cleanup(func() { refreshLead.Store(was) })
}

// setRefreshRetry moves the wait between two refreshes to d for the rest of
// the test.
func setRefreshRetry(t testing.TB, d time.Duration) {
	t.Helper()
	was := refreshRetry.Swap(int64(d))
	t.Cleanup(func() { refreshRetry.Store(was) })
}

// DigestGrant is digestGrant.
var DigestGrant = digestGrant

// SetGoodWait moves how long a caller with a good token waits for a refresh
// to d for the rest of the test.
func SetGoodWait(t testing.TB, d time.Duration) {
	t.Helper()
	was := goodWait.Swap(int64(d))
	t.Cleanup(func() { goodWait.Store(was) })
}

var mounts atomic.Int64

// FakeMount is a mount path no other fake server of the process has. A
// fake's connections name it in their web base, so each fake is an instance
// of its own: accounts are process-wide and keyed by instance, and a later
// fake on a closed fake's recycled port must not share its holds.
func FakeMount() string { return "/fake" + strconv.FormatInt(mounts.Add(1), 10) }

// SameAnswer fails t where again, a later call's error, does not report the
// answer first reported: every field but Op and RetryAfter is first's, its
// status and figures included. It answers again's *forgeapi.Error.
func SameAnswer(t testing.TB, first, again error) *forgeapi.Error {
	t.Helper()
	was, okFirst := errors.AsType[*forgeapi.Error](first)
	fe, okAgain := errors.AsType[*forgeapi.Error](again)
	if !okFirst || !okAgain {
		t.Errorf("the first call = %v and the repeat = %v, want a *forgeapi.Error each", first, again)
		return &forgeapi.Error{}
	}
	if want, got := reportOf(was), reportOf(fe); got != want {
		t.Errorf("the repeat = %v (%+v), want the first call's answer %+v", again, got, want)
	}
	if !slices.Equal(fe.Needs, was.Needs) || !slices.Equal(fe.Evidence.Needs, was.Evidence.Needs) {
		t.Errorf("the repeat's needs = %q and %q, want the first call's %q and %q", fe.Needs, fe.Evidence.Needs, was.Needs, was.Evidence.Needs)
	}
	if !reflect.DeepEqual(fe.Moved, was.Moved) {
		t.Errorf("the repeat's move = %+v, want the first call's %+v", fe.Moved, was.Moved)
	}
	if !errors.Is(fe.Refusal, was.Refusal) {
		t.Errorf("the repeat's refusal = %v, want the first call's %v", fe.Refusal, was.Refusal)
	}
	return fe
}

// reported is the comparable part of what an error reports of its answer:
// every field but Op and RetryAfter, which a repeat states for itself, and
// Needs, Evidence.Needs, Moved and Refusal, which SameAnswer compares apart.
type reported struct {
	reset      time.Time
	code       string
	message    string
	pool       string
	diag       string
	capability forgeapi.ConnectionCap
	evidence   forgeapi.EvidenceSource
	detail     string
	floor      string
	family     forgeapi.Family
	kind       forgeapi.ErrorKind
	status     int
	remaining  int
	source     bool
	retryable  bool
	secondary  bool
}

func reportOf(fe *forgeapi.Error) reported {
	return reported{
		reset: fe.Reset, code: fe.Code, message: fe.Message, pool: fe.Pool, diag: fe.DiagID, family: fe.Family, kind: fe.Kind,
		status: fe.Status, remaining: fe.Remaining, source: fe.Source, retryable: fe.Retryable, secondary: fe.Secondary,
		capability: fe.Capability, evidence: fe.Evidence.Source, detail: fe.Evidence.Detail, floor: fe.Evidence.Floor,
	}
}

// MemStore is a [Keeper] in memory whose saves a test may script. It exists
// beside credstest.Memory because that package imports this one.
type MemStore struct {
	rows map[string]Stored
	// onUpdate, where set, answers each Update instead; write saves the row
	// as Update would.
	onUpdate func(ctx context.Context, next Stored, write func() bool) (bool, error)
	mu       sync.Mutex
	updates  int
	failLoad error
	// afterLoad, where set, runs once after the next Load read its row and
	// before it answers.
	afterLoad func()
}

var _ Keeper = (*MemStore)(nil)

func (m *MemStore) Load(_ context.Context, key string) (Stored, bool, error) {
	m.mu.Lock()
	s, ok := m.rows[key]
	err, after := m.failLoad, m.afterLoad
	m.afterLoad = nil
	m.mu.Unlock()
	if after != nil {
		after()
	}
	return s, ok, err
}

// AfterLoad runs fn once, after the next Load read its row and before it
// answers.
func (m *MemStore) AfterLoad(fn func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.afterLoad = fn
}

func (m *MemStore) Update(ctx context.Context, key string, next Stored) (bool, error) {
	write := func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		if now, ok := m.rows[key]; !ok || now.Binding != next.Binding {
			return false
		}
		m.rows[key] = next
		return true
	}
	m.mu.Lock()
	m.updates++
	scripted := m.onUpdate
	m.mu.Unlock()
	if scripted != nil {
		return scripted(ctx, next, write)
	}
	return write(), nil
}

// Script answers every later Update with fn, the default again for nil.
func (m *MemStore) Script(fn func(ctx context.Context, next Stored, write func() bool) (bool, error)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onUpdate = fn
}

// FailLoads makes every later Load answer err, nil for none.
func (m *MemStore) FailLoads(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failLoad = err
}

// Updates counts the Updates so far.
func (m *MemStore) Updates() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.updates
}

// Put saves s at key.
func (m *MemStore) Put(key string, s Stored) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = map[string]Stored{}
	}
	m.rows[key] = s
}

// Remove removes key's row.
func (m *MemStore) Remove(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, key)
}

// Seed saves rec at key under a new Binding and answers it as saved.
func (m *MemStore) Seed(t testing.TB, key string, rec Record) Record {
	t.Helper()
	rec.Binding = NewBinding()
	s, err := rec.Stored()
	if err != nil {
		t.Fatalf("Setup: Stored = %v", err)
	}
	m.Put(key, s)
	return rec
}

// Saved answers key's record as saved, the zero Record where there is none.
func (m *MemStore) Saved(t testing.TB, key string) Record {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.rows[key]
	if !ok {
		return Record{}
	}
	rec, err := s.Record()
	if err != nil {
		t.Fatalf("the row at %q does not read: %v", key, err)
	}
	return rec
}
