package creds

import (
	"context"
	"maps"
	"slices"
	"strconv"

	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/go/sealed/v2"
)

// ResealHook is the store in dir's part of sealed's rotate-key, opened with
// opts as the app opens it, for the hooks map of [sealed.RotateInput]. Each
// call opens the directory and closes it before returning, so a hook built
// before the rotation counts what the rotation made stale. Pending writes
// nothing; Reseal takes the directory as its writer, so the app must be
// stopped, and seals each stale value again under its own purpose, answering
// 0 once none is left. A value that does not open stays as it is and is
// named by its record's family and binding, such as github/7.
func ResealHook(dir string, opts ...Option) sealed.ResealHook {
	opts = slices.Clip(slices.Clone(opts))
	return sealed.ResealHook{
		Pending: func(ctx context.Context, in sealed.ResealInput) (sealed.ResealPending, error) {
			return pendingIn(ctx, dir, opts, in.Sealer)
		},
		Reseal: func(ctx context.Context, in sealed.ResealInput) (int, error) {
			return resealIn(ctx, dir, opts, in.Sealer)
		},
	}
}

func pendingIn(ctx context.Context, dir string, opts []Option, s *sealed.Sealer) (sealed.ResealPending, error) {
	if !sealerHolds(s) {
		return sealed.ResealPending{}, ErrNoSealer
	}
	r, err := openReadOnly(dir, s, opts...)
	if err != nil {
		return sealed.ResealPending{}, err
	}
	defer func() { _ = r.Close() }()
	snap, err := r.Snapshot(ctx)
	if err != nil {
		return sealed.ResealPending{}, err
	}
	return judge(s, snap.st), nil
}

func resealIn(ctx context.Context, dir string, opts []Option, s *sealed.Sealer) (int, error) {
	p, err := pendingIn(ctx, dir, opts, s)
	if err != nil || p.Stale == 0 {
		return 0, err
	}
	w, err := OpenFileStore(dir, append(opts, WithSealer(s))...)
	if err != nil {
		return 0, err
	}
	var b observe.Batch
	n, err := w.core.resealAll(ctx, &b)
	if closeErr := w.Close(); err == nil {
		err = closeErr
	}
	b.Deliver()
	return n, err
}

// PendingCount is the running store's count for [sealed.RetireInput]: how
// many of its sealed values open only under the previous key of in.Sealer.
// It writes nothing. A read of a record through the store seals its values
// again, so the count falls as records are read.
func (s *FileStore) PendingCount(ctx context.Context, in sealed.ResealInput) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if !sealerHolds(in.Sealer) {
		return 0, ErrNoSealer
	}
	st, err := s.core.current()
	if err != nil {
		return 0, err
	}
	return judge(in.Sealer, st).Stale, nil
}

// judge opens every sealed value of st with s: one that opens under the
// previous key alone is stale, and a record holding one that opens under no
// key is named once. A nil st is no file.
func judge(s *sealed.Sealer, st *fileState) sealed.ResealPending {
	var p sealed.ResealPending
	if st == nil {
		return p
	}
	for _, key := range slices.Sorted(maps.Keys(st.records)) {
		r := st.records[key]
		named := false
		for f := range fieldCount {
			if r.sealed[f] == "" {
				continue
			}
			_, current, err := s.OpenAtRest(purposeOf(st.store, key, &r.rec, f), r.sealed[f])
			switch {
			case err != nil && !named:
				p.Unopenable = append(p.Unopenable, r.rec.Family.String()+"/"+strconv.FormatUint(r.rec.Binding, 10))
				named = true
			case err == nil && !current:
				p.Stale++
			}
		}
	}
	return p
}

// resealAll seals again every stale value in the store, one commit per key.
// The file is read again after each commit: a commit encodes every row of
// the state it is handed, and a row it sealed afresh would change again.
func (s *fileStore) resealAll(ctx context.Context, b *observe.Batch) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.state(true, "")
	if err != nil {
		return 0, err
	}
	total := 0
	for _, key := range slices.Sorted(maps.Keys(st.records)) {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := s.reseal(b, st, key)
		if err != nil {
			return total, err
		}
		if n > 0 {
			total += n
			if st, err = s.state(true, ""); err != nil {
				return total, err
			}
		}
	}
	return total, nil
}

// reseal commits key's record with every value that opened under the
// previous key sealed again under the current one, inside the caller's hold
// of mu, and answers how many it sealed. Every field and counter of the
// record is kept, so a caller's earlier read of it still matches.
func (s *fileStore) reseal(b *observe.Batch, st *fileState, key string) (int, error) {
	r := st.records[key]
	n := r.count(openStale)
	if n == 0 {
		return 0, nil
	}
	st.records[key] = r.with(&r.rec)
	return n, s.commit(b, st, key, r.rec.Family, maxFileBytes, false)
}

func (r *row) count(o openState) int {
	n := 0
	for _, got := range r.open {
		if got == o {
			n++
		}
	}
	return n
}

// with answers a row of rec to seal afresh, keeping each value of r no key
// opened where rec leaves that field zero, so a write does not drop it.
func (r *row) with(rec *Record) *row {
	next := &row{rec: *rec}
	for f := range fieldCount {
		if r.open[f] == openUnopenable && rec.fieldZero(f) {
			next.sealed[f], next.open[f] = r.sealed[f], openUnopenable
		}
	}
	return next
}

func (rec *Record) fieldZero(f field) bool {
	switch f {
	case fieldToken:
		return rec.Token.IsZero()
	case fieldRefreshToken:
		return rec.RefreshToken.IsZero()
	case fieldDestination:
		return rec.Destination.IsZero()
	default:
		return rec.Settings.IsZero()
	}
}
