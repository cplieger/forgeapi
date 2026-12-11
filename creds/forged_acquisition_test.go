package creds_test

import (
	"context"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// appSourceOf is an App source of issuer 123456 for in under grant on conn.
func appSourceOf(t *testing.T, conn forgeapi.Connection, in creds.Installation, grant creds.AppGrant) *creds.AppSource {
	t.Helper()
	src, err := creds.NewAppSource(conn, appKey(t, "123456"), creds.AppSourceConfig{Installation: in, Grant: grant}, quiet()...)
	if err != nil {
		t.Fatalf("Setup: NewAppSource = %v", err)
	}
	return src
}

// attempts records the Quota each attempt a client's hook saw was admitted
// on, and how many completed unsent.
type attempts struct {
	quotas []forgeapi.Quota
	unsent int
	mu     sync.Mutex
}

func (a *attempts) hook() forgeapi.Option {
	return forgeapi.WithAttemptHook(forgeapi.AttemptHook{
		Before: func(_ context.Context, at forgeapi.Attempt) error {
			a.mu.Lock()
			defer a.mu.Unlock()
			a.quotas = append(a.quotas, at.Quota)
			return nil
		},
		After: func(_ context.Context, _ forgeapi.Attempt, ans forgeapi.Answer) {
			a.mu.Lock()
			defer a.mu.Unlock()
			if ans.Result == forgeapi.ResultUnsent {
				a.unsent++
			}
		},
	})
}

func (a *attempts) seen() ([]forgeapi.Quota, int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.quotas), a.unsent
}

// clientOn opens a client of cred on f's connection, its hook recording into
// a.
func clientOn(t *testing.T, f *mintingFake, cred forgeapi.CredentialSource, a *attempts) *forgeapi.Client {
	t.Helper()
	conn := f.conn()
	conn.Credential = cred
	c, err := forgeapi.Open(t.Context(), conn, quiet(a.hook())...)
	if err != nil {
		t.Fatalf("Setup: Open = %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

// embedding is a consumer's type embedding an App source and declaring its
// own Token.
type embedding struct{ *creds.AppSource }

func (embedding) Token(context.Context) (string, error) { return "wrapper-token", nil }

// holding is a consumer's type holding an App source in a field.
type holding struct{ app *creds.AppSource }

func (h holding) Token(ctx context.Context) (string, error) { return h.app.Token(ctx) }
func (h holding) Kind() forgeapi.CredKind                   { return h.app.Kind() }
func (h holding) State() forgeapi.CredState                 { return h.app.State() }

func TestTheFactsComeWithTheToken(t *testing.T) {
	t.Run("an embedding type with its own Token", func(t *testing.T) {
		f := newMintingFake(t)
		var a attempts
		c := clientOn(t, f, embedding{appSource(t, f.conn(), quiet()...)}, &a)
		for range 2 {
			if err := readRepo(t, c); err != nil {
				t.Fatalf("ReadRepo = %v", err)
			}
		}
		if got := f.reads(); !slices.Equal(got, []string{"Bearer ghs_minted", "Bearer ghs_minted"}) {
			t.Errorf("the reads carried %v, want the minted token twice", got)
		}
		quotas, _ := a.seen()
		if last := quotas[len(quotas)-1]; last.Kind != forgeapi.QuotaInstallation || last.ID != 42 {
			t.Errorf("the last read was admitted on %+v, want installation 42, the minted token's facts", last)
		}
	})
	t.Run("a type holding the source in a field", func(t *testing.T) {
		f := newMintingFake(t)
		h := holding{appSource(t, f.conn(), quiet()...)}
		if _, ok := any(h).(forgeapi.Acquirer); ok {
			t.Fatalf("a type holding the source in a field is an Acquirer")
		}
		var a attempts
		c := clientOn(t, f, h, &a)
		for range 2 {
			if err := readRepo(t, c); err != nil {
				t.Fatalf("ReadRepo = %v", err)
			}
		}
		quotas, _ := a.seen()
		for i, q := range quotas {
			if q.Kind != forgeapi.QuotaPending {
				t.Errorf("attempt %d was admitted on %+v, want the pending account: no facts reached the client", i, q)
			}
		}
	})
	for name, tc := range map[string]struct {
		grant creds.AppGrant
		whole bool
	}{
		"a whole grant":      {creds.FullGrant(), true},
		"permissions alone":  {creds.AppGrant{Permissions: map[string]string{"contents": "read"}}, true},
		"named repositories": {creds.AppGrant{Permissions: map[string]string{"contents": "read"}, Repositories: []string{"a"}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMintingFake(t)
			acq, err := appSourceOf(t, f.conn(), creds.InstallationByID(42), tc.grant).Acquire(t.Context())
			if err != nil {
				t.Fatalf("Acquire = %v", err)
			}
			if got := acq.Facts(); got.WholeGrant != tc.whole || got.Installation != 42 || got.App != 123456 {
				t.Errorf("facts = %+v, want WholeGrant %v for installation 42 of App 123456", got, tc.whole)
			}
		})
	}
}

// W is a consumer's generic pass-through of whatever its inner Acquire
// answers, declaring its own Token.
type W[A any] struct {
	inner func(context.Context) (A, error)
	kind  forgeapi.CredKind
	calls atomic.Int32
}

func wrap[A any](inner func(context.Context) (A, error)) *W[A] {
	return &W[A]{inner: inner, kind: forgeapi.CredKindAppInstallation}
}

func (w *W[A]) Acquire(ctx context.Context) (forgeapi.Acquisition, error) {
	w.calls.Add(1)
	got, err := w.inner(ctx)
	if err != nil {
		return nil, err
	}
	acq, _ := any(got).(forgeapi.Acquisition)
	return acq, nil
}

func (*W[A]) Token(context.Context) (string, error) { return "consumer-token", nil }
func (w *W[A]) Kind() forgeapi.CredKind             { return w.kind }
func (*W[A]) State() forgeapi.CredState             { return forgeapi.CredValid }

// swap answers first's acquisitions until swapped is set, then then's.
type swap struct {
	first, then func(context.Context) (forgeapi.Acquisition, error)
	swapped     atomic.Bool
}

func (s *swap) acquire(ctx context.Context) (forgeapi.Acquisition, error) {
	if s.swapped.Load() {
		return s.then(ctx)
	}
	return s.first(ctx)
}

func none(context.Context) (forgeapi.Acquisition, error) { return nil, nil }

// secondReadEnds fails t unless c's first read is sent, its second, after s
// swaps, answers code with nothing sent, and a third answers the same without
// asking w.
func secondReadEnds(t *testing.T, f *mintingFake, c *forgeapi.Client, s *swap, w *W[forgeapi.Acquisition], code string) {
	t.Helper()
	if err := readRepo(t, c); err != nil {
		t.Fatalf("the first ReadRepo = %v", err)
	}
	s.swapped.Store(true)
	if err := readRepo(t, c); codeOf(err) != code {
		t.Errorf("the second ReadRepo = %v, want %s", err, code)
	}
	asked := w.calls.Load()
	if err := readRepo(t, c); codeOf(err) != code || w.calls.Load() != asked {
		t.Errorf("the third ReadRepo = %v after %d more acquisitions, want %s with none", err, w.calls.Load()-asked, code)
	}
	if got := f.reads(); !slices.Equal(got, []string{"Bearer ghs_minted"}) {
		t.Errorf("the reads carried %v, want the first acquisition's token once", got)
	}
}

func TestTheConsumerWrapperNeverReachesTheWire(t *testing.T) {
	t.Run("a pass-through", func(t *testing.T) {
		f := newMintingFake(t)
		var a attempts
		c := clientOn(t, f, wrap(appSource(t, f.conn(), quiet()...).Acquire), &a)
		for range 2 {
			if err := readRepo(t, c); err != nil {
				t.Fatalf("ReadRepo = %v", err)
			}
		}
		if got := f.reads(); !slices.Equal(got, []string{"Bearer ghs_minted", "Bearer ghs_minted"}) {
			t.Errorf("the reads carried %v, want the minted token and never consumer-token", got)
		}
	})
	t.Run("an edited copy of the facts", func(t *testing.T) {
		f := newMintingFake(t)
		acq, err := appSource(t, f.conn(), quiet()...).Acquire(t.Context())
		if err != nil {
			t.Fatalf("Acquire = %v", err)
		}
		was := acq.Facts()
		edited := acq.Facts()
		edited.WholeGrant, edited.Installation, edited.Identity = !edited.WholeGrant, 43, "another"
		if acq.Facts() != was {
			t.Errorf("editing a copy changed the acquisition's facts to %+v", acq.Facts())
		}
		v := reflect.ValueOf(&acq).Elem().Elem()
		for i := range v.NumField() {
			if field := v.Field(i); field.CanSet() || field.CanAddr() {
				t.Errorf("the acquisition's field %s is settable or addressable", v.Type().Field(i).Name)
			}
		}
	})
	t.Run("a nil acquisition second", func(t *testing.T) {
		f := newMintingFake(t)
		s := &swap{first: appSource(t, f.conn(), quiet()...).Acquire, then: none}
		var a attempts
		c := clientOn(t, f, wrap(s.acquire), &a)
		if err := readRepo(t, c); err != nil {
			t.Fatalf("the first ReadRepo = %v", err)
		}
		s.swapped.Store(true)
		if err := readRepo(t, c); codeOf(err) != forgeapi.CodeReconnectRequired {
			t.Errorf("the second ReadRepo = %v, want CodeReconnectRequired", err)
		}
		if got := f.reads(); len(got) != 1 {
			t.Errorf("%d reads reached the fake, want the first alone", len(got))
		}
	})
	t.Run("another installation second", func(t *testing.T) {
		f := newMintingFake(t)
		first := appSource(t, f.conn(), quiet()...)
		other := appSourceOf(t, f.conn(), creds.InstallationByID(43), creds.FullGrant())
		s := &swap{first: first.Acquire, then: other.Acquire}
		w := wrap(s.acquire)
		var a attempts
		c := clientOn(t, f, w, &a)
		secondReadEnds(t, f, c, s, w, forgeapi.CodeReconnectRequired)
		if _, unsent := a.seen(); unsent == 0 {
			t.Errorf("no attempt completed unsent, want the refused one")
		}
	})
	t.Run("another destination second", func(t *testing.T) {
		f, g := newMintingFake(t), newMintingFake(t)
		s := &swap{first: appSource(t, f.conn(), quiet()...).Acquire, then: appSource(t, g.conn(), quiet()...).Acquire}
		w := wrap(s.acquire)
		var a attempts
		c := clientOn(t, f, w, &a)
		secondReadEnds(t, f, c, s, w, forgeapi.CodeConnectionInvalid)
		if got := g.reads(); len(got) != 0 {
			t.Errorf("the other destination saw reads %v, want none", got)
		}
	})
}
