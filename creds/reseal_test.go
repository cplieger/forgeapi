//go:build unix

package creds

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/credfile"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/sealed/v2"
)

const holder = "forgeapi-creds"

// keyFile opens a key file holding one key, with the longest ttl the retire
// waits out at a second.
func keyFile(t *testing.T) *sealed.KeyFile {
	t.Helper()
	ctx := t.Context()
	kf, err := sealed.OpenKeyFile(ctx, filepath.Join(t.TempDir(), "keys", "sealing.key"), sealed.WithLongestTTL(time.Second))
	if err != nil {
		t.Fatalf("Setup: OpenKeyFile = %v", err)
	}
	t.Cleanup(func() { _ = kf.Close() })
	if err := kf.Create(ctx); err != nil {
		t.Fatalf("Setup: Create = %v", err)
	}
	return kf
}

func rotate(t *testing.T, kf *sealed.KeyFile, h sealed.ResealHook) {
	t.Helper()
	var stderr bytes.Buffer
	in := sealed.RotateInput{KeyFile: kf, Hooks: map[string]sealed.ResealHook{holder: h}}
	if code := sealed.RunRotateKey(t.Context(), in, nil, io.Discard, &stderr); code != 0 {
		t.Fatalf("Setup: rotate-key exit %d: %s", code, stderr.String())
	}
}

// rotateIdle rotates kf with a hook that seals nothing again, leaving every
// stored value stale.
func rotateIdle(t *testing.T, kf *sealed.KeyFile) {
	t.Helper()
	rotate(t, kf, sealed.ResealHook{
		Pending: func(context.Context, sealed.ResealInput) (sealed.ResealPending, error) {
			return sealed.ResealPending{}, nil
		},
		Reseal: func(context.Context, sealed.ResealInput) (int, error) { return 0, nil },
	})
}

func openKeyed(t *testing.T, dir string, s *sealed.Sealer, opts ...Option) *FileStore {
	t.Helper()
	st, err := OpenFileStore(dir, append([]Option{WithSealer(s)}, opts...)...)
	if err != nil {
		t.Fatalf("Setup: OpenFileStore = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func oauthRecord(t *testing.T) Record {
	t.Helper()
	rec := storeRecord(t, "access-b")
	rec.Kind, rec.RefreshToken = forgeapi.CredKindRotatingOAuth, masked.NewSecret("refresh-b")
	rec.Expiry = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return rec
}

// storedPair writes a static record under "a" and a rotating one under "b",
// seven sealed values, and closes the store.
func storedPair(t *testing.T, dir string, s *sealed.Sealer, opts ...Option) (a, b Record) {
	t.Helper()
	w := openKeyed(t, dir, s, opts...)
	a = mustCreate(t, w, "a", 0, storeRecord(t, "access-a"))
	b = mustCreate(t, w, "b", 0, oauthRecord(t))
	closeStore(t, w)
	return a, b
}

func pendingOf(t *testing.T, h sealed.ResealHook, in sealed.ResealInput) sealed.ResealPending {
	t.Helper()
	p, err := h.Pending(t.Context(), in)
	if err != nil {
		t.Fatalf("Pending = %v", err)
	}
	return p
}

func resealOf(t *testing.T, h sealed.ResealHook, in sealed.ResealInput) int {
	t.Helper()
	n, err := h.Reseal(t.Context(), in)
	if err != nil {
		t.Fatalf("Reseal = %v", err)
	}
	return n
}

func inputOf(s *sealed.Sealer) sealed.ResealInput { return sealed.ResealInput{Sealer: s, Before: s} }

// assertAllCurrent checks that every sealed value of the file opens under
// s's current key.
func assertAllCurrent(t *testing.T, dir string, s *sealed.Sealer) {
	t.Helper()
	for key, r := range decoded(t, s, fileOf(t, dir)).records {
		for f := range fieldCount {
			if r.sealed[f] != "" && r.open[f] != openCurrent {
				t.Errorf("record %s field %s opened %d, want current", key, fieldNames[f], r.open[f])
			}
		}
	}
}

func TestRotateKeyReSealsEveryStoredValue(t *testing.T) {
	kf := keyFile(t)
	dir := storeDir(t)
	a, b := storedPair(t, dir, kf.Sealer())
	hook := ResealHook(dir)
	var pending []sealed.ResealPending
	var resealed []int
	rotate(t, kf, sealed.ResealHook{
		Pending: func(ctx context.Context, in sealed.ResealInput) (sealed.ResealPending, error) {
			p, err := hook.Pending(ctx, in)
			pending = append(pending, p)
			return p, err
		},
		Reseal: func(ctx context.Context, in sealed.ResealInput) (int, error) {
			n, err := hook.Reseal(ctx, in)
			resealed = append(resealed, n)
			return n, err
		},
	})
	if !slices.Equal(resealed, []int{7}) {
		t.Errorf("Reseal answered %v, want [7]: every value of both records", resealed)
	}
	for i, p := range pending {
		if p.Stale != 0 || len(p.Unopenable) != 0 {
			t.Errorf("Pending call %d = %+v, want nothing pending", i, p)
		}
	}
	assertAllCurrent(t, dir, kf.Sealer())
	in := inputOf(kf.Sealer())
	if p := pendingOf(t, hook, in); p.Stale != 0 {
		t.Errorf("Pending after rotate-key = %+v, want 0 stale", p)
	}
	if n := resealOf(t, hook, in); n != 0 {
		t.Errorf("a second Reseal = %d, want 0", n)
	}
	w := openKeyed(t, dir, kf.Sealer())
	for key, want := range map[string]Record{"a": a, "b": b} {
		if got := mustLoad(t, w, key).Record; !got.Equal(&want) {
			t.Errorf("record %s after rotate-key = %+v, want %+v", key, got, want)
		}
	}
}

func TestAHookBuiltBeforeTheRotationStillCounts(t *testing.T) {
	kf := keyFile(t)
	dir := storeDir(t)
	floor := WithFloor(openFloor(t, floorDir(t)))
	hook := ResealHook(dir, floor)
	in := inputOf(kf.Sealer())
	if p := pendingOf(t, hook, in); p.Stale != 0 || len(p.Unopenable) != 0 {
		t.Errorf("Pending over no directory = %+v, want nothing", p)
	}
	storedPair(t, dir, kf.Sealer(), floor)
	rotateIdle(t, kf)
	if p := pendingOf(t, hook, in); p.Stale != 7 || len(p.Unopenable) != 0 {
		t.Errorf("Pending after the rotation = %+v, want 7 stale", p)
	}
	if n := resealOf(t, hook, in); n != 7 {
		t.Errorf("Reseal = %d, want 7", n)
	}
	if p := pendingOf(t, hook, in); p.Stale != 0 {
		t.Errorf("Pending after Reseal = %+v, want 0 stale", p)
	}
	if n := resealOf(t, hook, in); n != 0 {
		t.Errorf("a second Reseal = %d, want 0", n)
	}
	assertAllCurrent(t, dir, kf.Sealer())
	openKeyed(t, dir, kf.Sealer(), floor)
}

func TestAReSealWaitsForAnUnsettledWrite(t *testing.T) {
	kf := keyFile(t)
	dir := storeDir(t)
	floor := WithFloor(openFloor(t, floorDir(t)))
	a, b := storedPair(t, dir, kf.Sealer(), floor)
	rotateIdle(t, kf)
	s := openKeyed(t, dir, kf.Sealer(), floor)
	in := inputOf(kf.Sealer())
	swapPublish(t, func(real publishFunc) publishFunc {
		done := false
		return func(d *credfile.Dir, name string, data []byte, maxBytes int64) (bool, error) {
			if name != fileName || done {
				return real(d, name, data, maxBytes)
			}
			done = true
			return notDurable(real)(d, name, data, maxBytes)
		}
	})
	if _, ok, err := s.Replace("b", b, withSettings(t, b, `{"slot":2}`)); !ok || !errors.Is(err, ErrNotAcknowledged) {
		t.Fatalf("Setup: Replace = %v, %v, want true and ErrNotAcknowledged", ok, err)
	}
	if got := mustLoad(t, s, "a").Record; !got.Equal(&a) {
		t.Errorf("Load beside an unsettled write = %+v, want record a", got)
	}
	if n, err := s.PendingCount(t.Context(), in); err != nil || n != 3 {
		t.Errorf("PendingCount = %d, %v, want 3: record a left stale", n, err)
	}
	if err := s.Sync(); err != nil {
		t.Fatalf("Sync = %v", err)
	}
	mustLoad(t, s, "a")
	if n, err := s.PendingCount(t.Context(), in); err != nil || n != 0 {
		t.Errorf("PendingCount after the settled read = %d, %v, want 0", n, err)
	}
	closeStore(t, s)
	openKeyed(t, dir, kf.Sealer(), floor)
}

func TestAHookRefusesWhileTheAppHoldsTheStore(t *testing.T) {
	kf := keyFile(t)
	dir := storeDir(t)
	storedPair(t, dir, kf.Sealer())
	rotateIdle(t, kf)
	openKeyed(t, dir, kf.Sealer())
	_, err := ResealHook(dir).Reseal(t.Context(), inputOf(kf.Sealer()))
	if !errors.Is(err, ErrWriterHeld) {
		t.Errorf("Reseal beside an open writer = %v, want ErrWriterHeld", err)
	}
	if _, err := ResealHook(dir).Pending(t.Context(), sealed.ResealInput{}); !errors.Is(err, ErrNoSealer) {
		t.Errorf("Pending with no Sealer = %v, want ErrNoSealer", err)
	}
}

// retire runs RetireKey with s's count until the wait the rotation set has
// passed, and answers its first other answer.
func retire(t *testing.T, kf *sealed.KeyFile, s *FileStore) error {
	t.Helper()
	ctx := t.Context()
	for {
		_, err := sealed.RetireKey(ctx, sealed.RetireInput{KeyFile: kf, Pending: map[string]sealed.PendingCount{holder: s.PendingCount}})
		var ref *sealed.RetireRefusalError
		if !errors.As(err, &ref) || !errors.Is(ref.Err, sealed.ErrRetireWait) {
			return err
		}
		timer := time.NewTimer(time.Until(ref.NotBefore) + 10*time.Millisecond)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
}

func TestRetireWaitsForTheRunningWritersCount(t *testing.T) {
	kf := keyFile(t)
	dir := storeDir(t)
	w := openKeyed(t, dir, kf.Sealer())
	a := mustCreate(t, w, "a", 0, storeRecord(t, "access-a"))
	closeStore(t, w)
	rotateIdle(t, kf)

	s := openKeyed(t, dir, kf.Sealer())
	in := inputOf(kf.Sealer())
	if n, err := s.PendingCount(t.Context(), in); err != nil || n != 3 {
		t.Errorf("PendingCount = %d, %v, want 3: token, destination and settings", n, err)
	}
	err := retire(t, kf, s)
	var ref *sealed.RetireRefusalError
	if !errors.As(err, &ref) || !errors.Is(ref.Err, sealed.ErrValuesPending) ||
		!slices.Equal(ref.Pending, []sealed.HolderCount{{Holder: holder, Count: 3}}) {
		t.Fatalf("RetireKey over a stale record = %v, want ErrValuesPending naming %s with 3", err, holder)
	}
	mustLoad(t, s, "a")
	if n, err := s.PendingCount(t.Context(), in); err != nil || n != 0 {
		t.Errorf("PendingCount after a read = %d, %v, want 0", n, err)
	}
	if err := retire(t, kf, s); err != nil {
		t.Fatalf("RetireKey after the read = %v", err)
	}
	if ids := kf.Sealer().KeyIDs(); ids.Previous != "" {
		t.Errorf("the previous key %s is still held", ids.Previous)
	}
	if got := mustLoad(t, s, "a").Record; !got.Equal(&a) {
		t.Errorf("record a after the retire = %+v, want %+v", got, a)
	}
	if _, err := s.PendingCount(t.Context(), sealed.ResealInput{}); !errors.Is(err, ErrNoSealer) {
		t.Errorf("PendingCount with no Sealer = %v, want ErrNoSealer", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.PendingCount(ctx, in); !errors.Is(err, context.Canceled) {
		t.Errorf("PendingCount on a done context = %v, want context.Canceled", err)
	}
}

func TestAWritersReadReSealsAndKeepsTheRecord(t *testing.T) {
	cases := map[string]func(t *testing.T) []Option{
		"no_floor":   func(*testing.T) []Option { return nil },
		"with_floor": func(t *testing.T) []Option { return []Option{WithFloor(openFloor(t, floorDir(t)))} },
	}
	for name, optsOf := range cases {
		t.Run(name, func(t *testing.T) {
			kf := keyFile(t)
			dir := storeDir(t)
			opts := optsOf(t)
			a, b := storedPair(t, dir, kf.Sealer(), opts...)
			rotateIdle(t, kf)

			s := openKeyed(t, dir, kf.Sealer(), opts...)
			before := s.Mark()
			gotA := mustLoad(t, s, "a").Record
			gotB, err := s.LoadSettled("b")
			if err != nil {
				t.Fatalf("LoadSettled = %v", err)
			}
			if !gotA.Equal(&a) || !gotB.Record.Equal(&b) {
				t.Errorf("a re-sealing read answered %+v and %+v, want the records as written", gotA, gotB.Record)
			}
			assertAllCurrent(t, dir, kf.Sealer())
			if seq := s.Mark().Seq; seq != before.Seq+2 {
				t.Errorf("seq after two re-seals = %d, want %d", seq, before.Seq+2)
			}
			if n, err := s.PendingCount(t.Context(), inputOf(kf.Sealer())); err != nil || n != 0 {
				t.Errorf("PendingCount = %d, %v, want 0", n, err)
			}
			if _, ok, err := s.Replace("a", a, withSettings(t, a, `{"slot":2}`)); err != nil || !ok {
				t.Errorf("Replace with the record read before the rotation = %v, %v, want true", ok, err)
			}
			closeStore(t, s)
			openKeyed(t, dir, kf.Sealer(), opts...)
		})
	}
}

func TestAReaderAnswersAStaleValueAndCountsIt(t *testing.T) {
	kf := keyFile(t)
	dir := storeDir(t)
	a, _ := storedPair(t, dir, kf.Sealer())
	r, err := OpenFileStoreReadOnly(dir, WithSealer(kf.Sealer()))
	if err != nil {
		t.Fatalf("Setup: OpenFileStoreReadOnly = %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if n := snapshotOf(t, r).Stale(); n != 0 {
		t.Errorf("Stale before the rotation = %d, want 0", n)
	}
	rotateIdle(t, kf)
	data := fileOf(t, dir)
	snap := snapshotOf(t, r)
	e := snap.Load("a")
	if !e.Present || e.Unopenable || !e.Record.Equal(&a) {
		t.Errorf("Load of a stale record = %+v, want it as written", e)
	}
	if n := snap.Stale(); n != 7 {
		t.Errorf("Stale = %d, want 7", n)
	}
	assertUnchanged(t, dir, data)
	if n := (Snapshot{}).Stale(); n != 0 {
		t.Errorf("Stale of no file = %d, want 0", n)
	}
}

func TestAValueUnderNoKeyIsNamedWithoutAURL(t *testing.T) {
	s := codecSealer()
	dir := storeDir(t)
	a, b := storedPair(t, dir, s)
	data := fileOf(t, dir)
	st := decoded(t, s, data)
	other := sealed.NewEphemeral()
	for key, rec := range map[string]Record{"a": a, "b": b} {
		foreign := sealFor(t, other, st.store, key, rec.Binding, rec.Family, rec.WebBaseURL, fieldToken, rec.Token.Reveal())
		data = edit(t, data, st.records[key].sealed[fieldToken], foreign)
	}
	// Two values of a under no key still name the record once.
	foreign := sealFor(t, other, st.store, "a", a.Binding, a.Family, a.WebBaseURL, fieldSettings, string(a.Settings.Reveal()))
	data = edit(t, data, st.records["a"].sealed[fieldSettings], foreign)
	putFile(t, dir, data)
	hook := ResealHook(dir)
	in := inputOf(s)
	want := []string{"github/" + strconv.FormatUint(a.Binding, 10), "github/" + strconv.FormatUint(b.Binding, 10)}
	if p := pendingOf(t, hook, in); p.Stale != 0 || !slices.Equal(p.Unopenable, want) {
		t.Errorf("Pending = %+v, want 0 stale and %v", p, want)
	}
	if n := resealOf(t, hook, in); n != 0 {
		t.Errorf("Reseal = %d, want 0: a value under no key stays", n)
	}
	assertUnchanged(t, dir, data)
	snap := snapshotOf(t, openReader(t, dir))
	if e := snap.Load("a"); !e.Present || !e.Unopenable || !e.Record.Token.IsZero() {
		t.Errorf("a reader's Load = %+v, want present, unopenable, no token", e)
	}

	w := openKeyed(t, dir, s)
	e := mustLoad(t, w, "a")
	if !e.Present || !e.Unopenable || !e.Record.Token.IsZero() || e.Record.Account != a.Account {
		t.Fatalf("Load = %+v, want present and unopenable with no token", e)
	}
	t.Run("a_settings_change_keeps_the_value", func(t *testing.T) {
		if _, ok, err := w.Replace("a", e.Record, withSettings(t, e.Record, `{"slot":2}`)); err != nil || !ok {
			t.Fatalf("Replace keeping the binding = %v, %v", ok, err)
		}
		kept := decoded(t, s, fileOf(t, dir)).records["a"]
		if kept.open[fieldToken] != openUnopenable || !bytes.Contains(data, []byte(kept.sealed[fieldToken])) {
			t.Error("a settings change dropped or changed the value no key opens")
		}
	})
	t.Run("a_new_binding_clears_it", func(t *testing.T) {
		eb := mustLoad(t, w, "b")
		next := eb.Record
		next.Binding, next.Token = 0, masked.NewSecret("access-b2")
		if _, ok, err := w.Replace("b", eb.Record, next); err != nil || !ok {
			t.Fatalf("Replace with a new binding = %v, %v", ok, err)
		}
		if got := mustLoad(t, w, "b"); got.Unopenable || got.Record.Token.Reveal() != "access-b2" {
			t.Errorf("Load after the new binding = %+v, want the new token", got)
		}
	})
	t.Run("a_removal_clears_it", func(t *testing.T) {
		if ok, err := w.Remove("a", mustLoad(t, w, "a").Record); err != nil || !ok {
			t.Fatalf("Remove = %v, %v", ok, err)
		}
		if p := pendingOf(t, hook, in); len(p.Unopenable) != 0 {
			t.Errorf("Pending after the removal = %+v, want nothing unopenable", p)
		}
	})
}

func TestARefusedReSealDoesNotFailTheRead(t *testing.T) {
	kf := keyFile(t)
	dir := storeDir(t)
	a, _ := storedPair(t, dir, kf.Sealer())
	rotateIdle(t, kf)
	s := openKeyed(t, dir, kf.Sealer())
	data := fileOf(t, dir)
	in := inputOf(kf.Sealer())
	failStaging(t)
	e, err := s.Load("a")
	if err != nil || !e.Record.Equal(&a) {
		t.Fatalf("Load with its re-seal refused = %+v, %v, want the record", e, err)
	}
	assertUnchanged(t, dir, data)
	if n, err := s.PendingCount(t.Context(), in); err != nil || n != 7 {
		t.Errorf("PendingCount after the refused re-seal = %d, %v, want 7", n, err)
	}
	mustLoad(t, s, "a")
	if n, err := s.PendingCount(t.Context(), in); err != nil || n != 4 {
		t.Errorf("PendingCount after the next read = %d, %v, want 4: record b alone", n, err)
	}
}
