package connect

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/masked"
)

// faultStore is a store whose writes answer the faults queued in it, one
// per write, before the inner store's own; a fault of errLost answers
// false with nothing written. Its Deferred view keeps the faults.
type faultStore struct {
	creds.Store
	q *faults
}

type faults struct {
	// lost runs where a write answers errLost, as another writer would.
	lost   func()
	await  error
	errs   []error
	writes int
	mu     sync.Mutex
}

var errLost = errors.New("lost the write")

func newFaultStore(inner creds.Store, errs ...error) *faultStore {
	return &faultStore{Store: inner, q: &faults{errs: errs}}
}

func (s *faultStore) next() error {
	s.q.mu.Lock()
	defer s.q.mu.Unlock()
	s.q.writes++
	if len(s.q.errs) == 0 {
		return nil
	}
	err := s.q.errs[0]
	s.q.errs = s.q.errs[1:]
	if errors.Is(err, errLost) && s.q.lost != nil {
		s.q.mu.Unlock()
		s.q.lost()
		s.q.mu.Lock()
	}
	return err
}

func (s *faultStore) AwaitRefresh(ctx context.Context, key string) error {
	if s.q.await != nil {
		return s.q.await
	}
	return s.Store.AwaitRefresh(ctx, key)
}

func (s *faultStore) writes() int {
	s.q.mu.Lock()
	defer s.q.mu.Unlock()
	return s.q.writes
}

func (s *faultStore) Create(key string, absentAt uint64, rec creds.Record) (creds.Record, bool, error) {
	if err := s.next(); err != nil {
		return creds.Record{}, false, faultOf(err)
	}
	return s.Store.Create(key, absentAt, rec)
}

func (s *faultStore) Replace(key string, prev, next creds.Record) (creds.Record, bool, error) {
	if err := s.next(); err != nil {
		return creds.Record{}, false, faultOf(err)
	}
	return s.Store.Replace(key, prev, next)
}

func (s *faultStore) Remove(key string, prev creds.Record) (bool, error) {
	if err := s.next(); err != nil {
		return false, faultOf(err)
	}
	return s.Store.Remove(key, prev)
}

func (s *faultStore) Deferred(e *creds.Events) creds.Store {
	return &faultStore{Store: s.Store.Deferred(e), q: s.q}
}

func faultOf(err error) error {
	if errors.Is(err, errLost) {
		return nil
	}
	return err
}

// logRecords is an slog handler keeping every record it is handed.
type logRecords struct {
	mu      sync.Mutex
	records []slog.Record
}

func (*logRecords) Enabled(context.Context, slog.Level) bool { return true }
func (l *logRecords) WithAttrs([]slog.Attr) slog.Handler     { return l }
func (l *logRecords) WithGroup(string) slog.Handler          { return l }
func (l *logRecords) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records = append(l.records, r.Clone())
	return nil
}

// lines answers each record as its level, message and attributes.
func (l *logRecords) lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, 0, len(l.records))
	for _, r := range l.records {
		var b strings.Builder
		fmt.Fprintf(&b, "%s %s", r.Level, r.Message)
		r.Attrs(func(a slog.Attr) bool {
			fmt.Fprintf(&b, " %s=%v", a.Key, a.Value)
			return true
		})
		out = append(out, b.String())
	}
	return out
}

// countedCommit is a Config.Commit counting its calls and running before
// ahead of fn.
type countedCommit struct {
	before func()
	calls  int
	mu     sync.Mutex
}

func (cc *countedCommit) commit(ctx context.Context, fn func(context.Context) error) error {
	cc.mu.Lock()
	cc.calls++
	before := cc.before
	cc.mu.Unlock()
	if before != nil {
		before()
	}
	return fn(ctx)
}

func (cc *countedCommit) n() int {
	cc.mu.Lock()
	defer cc.mu.Unlock()
	return cc.calls
}

func mustSave(t *testing.T, c *Connector, d *Draft, ticket, settings string) Version {
	t.Helper()
	v, err := c.Save(t.Context(), person, d, ticket, []byte(settings))
	if err != nil {
		t.Fatalf("Save = %v", err)
	}
	return v
}

func mustLoad(t *testing.T, s creds.Store, key string) creds.Entry {
	t.Helper()
	e, err := s.LoadSettled(key)
	if err != nil {
		t.Fatalf("LoadSettled = %v", err)
	}
	return e
}

func TestSaveStoresTheCheckedCredential(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	c := forgeConnector(t, store, func(cfg *Config) { cfg.Require = []forgeapi.GrantCap{forgeapi.CapReadMergeState} })
	d := patDraft(f, "ghp_one")
	v := mustSave(t, c, d, mustCheck(t, c, person, d).Ticket, `{"b":1, "a":2}`)
	e := mustLoad(t, store, "forge")
	if !e.Present || v != c.VersionOf(e.Record) || v != mustVersion(t, c, "forge") {
		t.Fatalf("Save = %v; the store holds %v", v, e.Present)
	}
	r := &e.Record
	if r.Token.Reveal() != "ghp_one" || r.Kind != forgeapi.CredKindStatic || r.Account != "person" || string(r.Settings.Reveal()) != `{"a":2,"b":1}` {
		t.Errorf("record = kind %v, account %q, settings %s; want the checked token, its account and the canonical settings", r.Kind, r.Account, r.Settings.Reveal())
	}
	t.Run("a second credential over it draws a new binding", func(t *testing.T) {
		d := patDraft(f, "ghp_two")
		w := mustSave(t, c, d, mustCheck(t, c, person, d).Ticket, `{}`)
		e2 := mustLoad(t, store, "forge")
		if w == v || e2.Record.Binding == r.Binding || e2.Record.Token.Reveal() != "ghp_two" {
			t.Errorf("Save = %v over %v; binding %d over %d; want a new version and binding", w, v, e2.Record.Binding, r.Binding)
		}
	})
}

func TestSaveRefusesACredentialItDidNotCheck(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	commit := &countedCommit{}
	c := forgeConnector(t, store, func(cfg *Config) { cfg.Commit = commit.commit })
	a := mustCheck(t, c, person, patDraft(f, "ghp_a"))
	sent := len(f.Requests())
	cases := map[string]struct {
		c      *Connector
		caller Caller
		d      *Draft
	}{
		"another token":                 {c, person, patDraft(f, "ghp_b")},
		"another session":               {c, Caller{Principal: person.Principal, Session: "s2"}, patDraft(f, "ghp_a")},
		"a kept token in place of A":    {c, person, &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}}},
		"after the Connector restarted": {forgeConnector(t, store, func(cfg *Config) { cfg.Commit = commit.commit }), person, patDraft(f, "ghp_a")},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := tc.c.Save(t.Context(), tc.caller, tc.d, a.Ticket, []byte(`{}`)); !errors.Is(err, ErrConnectionChanged) {
				t.Errorf("Save = %v; want ErrConnectionChanged", err)
			}
		})
	}
	if n := len(f.Requests()) - sent; n != 0 || commit.n() != 0 || mustLoad(t, store, "forge").Present {
		t.Errorf("%d forge requests, %d commits; want none and nothing stored", n, commit.n())
	}
}

func TestSaveRefusesAnEntryThatMovedSinceItsCheck(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	commit := &countedCommit{}
	c := forgeConnector(t, store, func(cfg *Config) { cfg.Commit = commit.commit })
	saveToken(t, store, "forge", f.conn(), forgeOptions, "ghp_saved")
	fresh := patDraft(f, "ghp_new")
	freshTicket := mustCheck(t, c, person, fresh).Ticket
	kept := &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}}
	keptTicket := mustCheck(t, c, person, kept).Ticket
	other := patDraft(f, "ghp_other")
	winner := mustSave(t, c, other, mustCheck(t, c, person, other).Ticket, `{"tab":2}`)
	sent, commits := len(f.Requests()), commit.n()
	for name, tc := range map[string]struct {
		d      *Draft
		ticket string
	}{"a new token": {fresh, freshTicket}, "the kept token": {kept, keptTicket}} {
		t.Run(name, func(t *testing.T) {
			if _, err := c.Save(t.Context(), person, tc.d, tc.ticket, []byte(`{"tab":1}`)); !errors.Is(err, ErrConnectionChanged) {
				t.Errorf("Save = %v; want ErrConnectionChanged", err)
			}
		})
	}
	if n := len(f.Requests()) - sent; n != 0 || commit.n() != commits {
		t.Errorf("%d forge requests, %d commits; want none", n, commit.n()-commits)
	}
	if e := mustLoad(t, store, "forge"); c.VersionOf(e.Record) != winner || e.Record.Token.Reveal() != "ghp_other" {
		t.Errorf("the record moved from the winner's save")
	}
}

func TestSaveRefusesAChangeBetweenItsPreflightAndItsCommit(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	commit := &countedCommit{}
	c := forgeConnector(t, store, func(cfg *Config) { cfg.Commit = commit.commit })
	saveToken(t, store, "forge", f.conn(), forgeOptions, "ghp_saved")
	cases := map[string]*Draft{
		"a new token":    patDraft(f, "ghp_new"),
		"the kept token": {Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}},
		"a retarget":     {Key: "forge", Connection: newForge(t, 0).conn(), Keep: Keep{Credential: true}},
	}
	for name, d := range cases {
		t.Run(name, func(t *testing.T) {
			caller := person
			caller.Retarget = true
			ck, err := c.Check(t.Context(), caller, d)
			if err != nil {
				t.Fatalf("Check = %v", err)
			}
			var winner creds.Record
			commit.before = func() {
				e := mustLoad(t, store, "forge")
				next := e.Record
				next.Settings = settingsOf(t, fmt.Sprintf(`{"winner":%q}`, name))
				var ok bool
				if winner, ok, err = store.Replace("forge", e.Record, next); err != nil || !ok {
					t.Fatalf("Setup: Replace = %v, %v", ok, err)
				}
			}
			defer func() { commit.before = nil }()
			if _, err := c.Save(t.Context(), caller, d, ck.Ticket, []byte(`{"loser":1}`)); !errors.Is(err, ErrConnectionChanged) {
				t.Errorf("Save = %v; want ErrConnectionChanged", err)
			}
			if e := mustLoad(t, store, "forge"); !e.Record.Equal(&winner) {
				t.Errorf("the winner's record changed")
			}
		})
	}
}

func TestSaveAnswersAnEarlierAttemptThatLanded(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	commit := &countedCommit{}
	c := forgeConnector(t, store, func(cfg *Config) { cfg.Commit = commit.commit })
	t.Run("a new token", func(t *testing.T) {
		d := patDraft(f, "ghp_one")
		ticket := mustCheck(t, c, person, d).Ticket
		v := mustSave(t, c, d, ticket, `{"a":1}`)
		sent, commits := len(f.Requests()), commit.n()
		if again := mustSave(t, c, d, ticket, `{ "a" : 1 }`); again != v {
			t.Errorf("Save again = %v; want the first attempt's %v", again, v)
		}
		if len(f.Requests()) != sent || commit.n() != commits {
			t.Errorf("the retry sent %d requests and %d commits; want none", len(f.Requests())-sent, commit.n()-commits)
		}
		if _, err := c.Save(t.Context(), person, d, ticket, []byte(`{"a":2}`)); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("Save with other settings = %v; want ErrConnectionChanged", err)
		}
	})
	t.Run("the kept token", func(t *testing.T) {
		d := &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}}
		ticket := mustCheck(t, c, person, d).Ticket
		v := mustSave(t, c, d, ticket, `{"a":3}`)
		if again := mustSave(t, c, d, ticket, `{"a":3}`); again != v {
			t.Errorf("Save again = %v; want %v", again, v)
		}
	})
	t.Run("a retarget of the kept token", func(t *testing.T) {
		caller := person
		caller.Retarget = true
		d := &Draft{Key: "forge", Connection: newForge(t, 0).conn(), Keep: Keep{Credential: true}}
		ck, err := c.Check(t.Context(), caller, d)
		if err != nil {
			t.Fatalf("Check = %v", err)
		}
		v, err := c.Save(t.Context(), caller, d, ck.Ticket, []byte(`{}`))
		if err != nil {
			t.Fatalf("Save = %v", err)
		}
		if again, err := c.Save(t.Context(), caller, d, ck.Ticket, []byte(`{}`)); err != nil || again != v {
			t.Errorf("Save again = %v, %v; want %v", again, err, v)
		}
	})
	t.Run("a record of another kind with the same settings", func(t *testing.T) {
		d := patDraft(f, "ghp_kind")
		d.Key = "kind"
		ticket := mustCheck(t, c, person, d).Ticket
		tg := mustTarget(t, f.conn(), [32]byte{}, forgeOptions...)
		rec := tg.record(&creds.Record{Kind: forgeapi.CredKindRotatingOAuth, Token: masked.NewSecret("ghp_kind"), RefreshToken: masked.NewSecret("r"), ClientID: "c", Expiry: time.Now().Add(time.Hour), Issued: time.Now()}, "person", settingsOf(t, `{}`))
		if _, ok, err := store.Create("kind", 0, rec); err != nil || !ok {
			t.Fatalf("Setup: Create = %v, %v", ok, err)
		}
		if _, err := c.Save(t.Context(), person, d, ticket, []byte(`{}`)); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("Save = %v; want ErrConnectionChanged", err)
		}
	})
}

func TestSaveChecksTheAuthorityAndTheTicketInsideTheCommit(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	revoked := errors.New("not an owner any more")
	var mu sync.Mutex
	refuse := 0
	authorize := func(context.Context, string) error {
		mu.Lock()
		defer mu.Unlock()
		if refuse == 0 {
			return nil
		}
		refuse--
		if refuse == 0 {
			return revoked
		}
		return nil
	}
	c := forgeConnector(t, store, func(cfg *Config) { cfg.Authorize = authorize })
	d := patDraft(f, "ghp_one")
	ticket := mustCheck(t, c, person, d).Ticket
	t.Run("revoked before the save", func(t *testing.T) {
		refuse = 1
		sent := len(f.Requests())
		if _, err := c.Save(t.Context(), person, d, ticket, []byte(`{}`)); !errors.Is(err, revoked) || len(f.Requests()) != sent {
			t.Errorf("Save = %v with %d requests; want the hook's error and none", err, len(f.Requests())-sent)
		}
	})
	t.Run("revoked inside the commit", func(t *testing.T) {
		refuse = 2
		if _, err := c.Save(t.Context(), person, d, ticket, []byte(`{}`)); !errors.Is(err, revoked) {
			t.Errorf("Save = %v; want the hook's error", err)
		}
	})
	t.Run("expired by the commit's clock", func(t *testing.T) {
		c.now = func() time.Time { return time.Now().Add(ticketTTL) }
		defer func() { c.now = time.Now }()
		if _, err := c.Save(t.Context(), person, d, ticket, []byte(`{}`)); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("Save = %v; want ErrConnectionChanged", err)
		}
	})
	if mustLoad(t, store, "forge").Present {
		t.Errorf("a refused save stored a record")
	}
	t.Run("a landed save retried after the authority was revoked", func(t *testing.T) {
		v := mustSave(t, c, d, ticket, `{}`)
		refuse = 1
		if _, err := c.Save(t.Context(), person, d, ticket, []byte(`{}`)); !errors.Is(err, revoked) {
			t.Errorf("Save = %v; want the hook's error, never the landed %v", err, v)
		}
	})
}

func TestSaveAnswersEachOutcomeClass(t *testing.T) {
	f := newForge(t, 0)
	foreign := errors.New("wrapper said secret-text")
	cases := map[string]struct {
		fault     error
		code      string
		retryable bool
		is        error
	}{
		"a lost writer":               {creds.ErrWriterLost, forgeapi.CodeStoreFailed, false, creds.ErrWriterLost},
		"a closed store":              {creds.ErrClosed, forgeapi.CodeStoreFailed, false, creds.ErrClosed},
		"a storage failure":           {creds.ErrStorageFailed, forgeapi.CodeStoreFailed, true, creds.ErrStorageFailed},
		"an unacknowledged write":     {fmt.Errorf("%w: %w", creds.ErrNotAcknowledged, creds.ErrNotDurable), forgeapi.CodeOutcomeUnknown, true, ErrOutcomeUnknown},
		"an error naming no sentinel": {foreign, forgeapi.CodeOutcomeUnknown, true, ErrOutcomeUnknown},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			logs := &logRecords{}
			store := newFaultStore(testStore(t), tc.fault)
			c := forgeConnector(t, store, func(cfg *Config) { cfg.Logger = slog.New(logs) })
			d := patDraft(f, "ghp_one")
			_, err := c.Save(t.Context(), person, d, mustCheck(t, c, person, d).Ticket, []byte(`{}`))
			var fe *forgeapi.Error
			if !errors.As(err, &fe) || fe.Code != tc.code || fe.Retryable != tc.retryable || len(fe.DiagID) != forgeapi.DiagIDLength || fe.Op != opSave || !errors.Is(err, tc.is) {
				t.Fatalf("Save = %#v; want %s, retryable %v, a DiagID", err, tc.code, tc.retryable)
			}
			if errors.Is(err, foreign) || strings.Contains(err.Error(), "secret-text") {
				t.Errorf("Save = %v; carries the wrapper's error", err)
			}
			lines := logs.lines()
			if len(lines) != 1 || !strings.HasPrefix(lines[0], "WARN") || !strings.Contains(lines[0], "diag_id="+fe.DiagID) || !strings.Contains(lines[0], "family=github") {
				t.Errorf("log = %q; want one Warn line with the family and the DiagID", lines)
			}
			for _, l := range lines {
				if strings.Contains(l, "secret-text") || strings.Contains(l, "ghp_one") || strings.Contains(l, "\"forge\"") {
					t.Errorf("log line %q carries a key, token or the wrapper's text", l)
				}
			}
		})
	}
	t.Run("a Commit refusing before fn ran", func(t *testing.T) {
		store := newFaultStore(testStore(t))
		refusal := errors.New("lock held")
		c := forgeConnector(t, store, func(cfg *Config) {
			cfg.Commit = func(context.Context, func(context.Context) error) error { return refusal }
		})
		d := patDraft(f, "ghp_one")
		_, err := c.Save(t.Context(), person, d, mustCheck(t, c, person, d).Ticket, []byte(`{}`))
		var fe *forgeapi.Error
		if !errors.As(err, &fe) || fe.Code != forgeapi.CodeStoreFailed || !fe.Retryable || store.writes() != 0 {
			t.Errorf("Save = %v with %d writes; want a retryable %s and none", err, store.writes(), forgeapi.CodeStoreFailed)
		}
	})
	t.Run("a Commit answering an error after fn's write", func(t *testing.T) {
		logs := &logRecords{}
		store := newFaultStore(testStore(t))
		c := forgeConnector(t, store, func(cfg *Config) {
			cfg.Logger = slog.New(logs)
			cfg.Commit = func(ctx context.Context, fn func(context.Context) error) error {
				if err := fn(ctx); err != nil {
					return err
				}
				return errors.New("unlock failed")
			}
		})
		d := patDraft(f, "ghp_one")
		v, err := c.Save(t.Context(), person, d, mustCheck(t, c, person, d).Ticket, []byte(`{}`))
		if err != nil || v != mustVersion(t, c, "forge") || store.writes() != 1 {
			t.Errorf("Save = %v, %v with %d writes; want the committed version and one write", v, err, store.writes())
		}
		if lines := logs.lines(); len(lines) != 1 || !strings.HasPrefix(lines[0], "WARN") {
			t.Errorf("log = %q; want one Warn line", lines)
		}
	})
	t.Run("a Commit running fn twice", func(t *testing.T) {
		logs := &logRecords{}
		store := newFaultStore(testStore(t))
		var second error
		c := forgeConnector(t, store, func(cfg *Config) {
			cfg.Logger = slog.New(logs)
			cfg.Commit = func(ctx context.Context, fn func(context.Context) error) error {
				err := fn(ctx)
				second = fn(ctx)
				return err
			}
		})
		d := patDraft(f, "ghp_one")
		v, err := c.Save(t.Context(), person, d, mustCheck(t, c, person, d).Ticket, []byte(`{}`))
		if err != nil || v != mustVersion(t, c, "forge") || !errors.Is(second, ErrCommitMisuse) || store.writes() != 1 {
			t.Errorf("Save = %v; second run %v, %d writes; want the first run's answer, ErrCommitMisuse and one write", err, second, store.writes())
		}
		if lines := logs.lines(); len(lines) != 1 || !strings.HasPrefix(lines[0], "ERROR") {
			t.Errorf("log = %q; want one Error line", lines)
		}
	})
	t.Run("a Commit running fn after it returned", func(t *testing.T) {
		store := newFaultStore(testStore(t))
		var kept func(context.Context) error
		c := forgeConnector(t, store, func(cfg *Config) {
			cfg.Logger = slog.New(slog.DiscardHandler)
			cfg.Commit = func(_ context.Context, fn func(context.Context) error) error {
				kept = fn
				return nil
			}
		})
		d := patDraft(f, "ghp_one")
		if _, err := c.Save(t.Context(), person, d, mustCheck(t, c, person, d).Ticket, []byte(`{}`)); err == nil {
			t.Errorf("Save = nil; want a refusal for a Commit that never ran fn")
		}
		if err := kept(t.Context()); !errors.Is(err, ErrCommitMisuse) || store.writes() != 0 {
			t.Errorf("a late run = %v with %d writes; want ErrCommitMisuse and none", err, store.writes())
		}
	})
}

func TestSaveRetriesAWriteThatLostToARefresh(t *testing.T) {
	f := newForge(t, 0)
	t.Run("a lost write is written again", func(t *testing.T) {
		store := newFaultStore(testStore(t), errLost, errLost)
		c := forgeConnector(t, store, nil)
		d := patDraft(f, "ghp_one")
		if _, err := c.Save(t.Context(), person, d, mustCheck(t, c, person, d).Ticket, []byte(`{}`)); err != nil || store.writes() != 3 {
			t.Errorf("Save = %v with %d writes; want the third write to land", err, store.writes())
		}
	})
	t.Run("three lost writes", func(t *testing.T) {
		store := newFaultStore(testStore(t), errLost, errLost, errLost)
		c := forgeConnector(t, store, nil)
		d := patDraft(f, "ghp_one")
		if _, err := c.Save(t.Context(), person, d, mustCheck(t, c, person, d).Ticket, []byte(`{}`)); !errors.Is(err, ErrConnectionChanged) || store.writes() != 3 {
			t.Errorf("Save = %v with %d writes; want ErrConnectionChanged after three", err, store.writes())
		}
	})
	t.Run("a refresh in flight is waited out holding nothing", func(t *testing.T) {
		store := newFaultStore(testStore(t), creds.ErrRefreshInFlight)
		var commits int
		locked := make(chan struct{}, 1)
		locked <- struct{}{}
		c := forgeConnector(t, store, func(cfg *Config) {
			cfg.Commit = func(ctx context.Context, fn func(context.Context) error) error {
				<-locked
				defer func() { locked <- struct{}{} }()
				commits++
				return fn(ctx)
			}
		})
		d := patDraft(f, "ghp_one")
		if _, err := c.Save(t.Context(), person, d, mustCheck(t, c, person, d).Ticket, []byte(`{}`)); err != nil || commits != 2 {
			t.Errorf("Save = %v over %d commits; want the second commit to land", err, commits)
		}
	})
	t.Run("a write lost to another save", func(t *testing.T) {
		inner := testStore(t)
		store := newFaultStore(inner, errLost)
		c := forgeConnector(t, store, nil)
		d := patDraft(f, "ghp_one")
		ticket := mustCheck(t, c, person, d).Ticket
		other := tgRecord(t, f, "ghp_other")
		store.q.lost = func() {
			if _, ok, err := inner.Create("forge", 0, other); err != nil || !ok {
				t.Errorf("Setup: Create = %v, %v", ok, err)
			}
		}
		if _, err := c.Save(t.Context(), person, d, ticket, []byte(`{}`)); !errors.Is(err, ErrConnectionChanged) || store.writes() != 1 {
			t.Errorf("Save = %v with %d writes; want ErrConnectionChanged after one", err, store.writes())
		}
		if e := mustLoad(t, inner, "forge"); e.Record.Token.Reveal() != "ghp_other" {
			t.Errorf("the other save's record was written over")
		}
	})
	t.Run("a wait for the refresh that fails", func(t *testing.T) {
		store := newFaultStore(testStore(t), creds.ErrRefreshInFlight)
		store.q.await = creds.ErrStorageFailed
		c := forgeConnector(t, store, nil)
		d := patDraft(f, "ghp_one")
		_, err := c.Save(t.Context(), person, d, mustCheck(t, c, person, d).Ticket, []byte(`{}`))
		var fe *forgeapi.Error
		if !errors.As(err, &fe) || fe.Code != forgeapi.CodeStoreFailed || store.writes() != 1 {
			t.Errorf("Save = %v with %d writes; want %s and no second commit", err, store.writes(), forgeapi.CodeStoreFailed)
		}
	})
	t.Run("a refresh in flight twice", func(t *testing.T) {
		store := newFaultStore(testStore(t), creds.ErrRefreshInFlight, creds.ErrRefreshInFlight)
		c := forgeConnector(t, store, nil)
		d := patDraft(f, "ghp_one")
		if _, err := c.Save(t.Context(), person, d, mustCheck(t, c, person, d).Ticket, []byte(`{}`)); !errors.Is(err, ErrConnectionBusy) {
			t.Errorf("Save = %v; want ErrConnectionBusy", err)
		}
	})
}

func TestSaveRefusesItsDraftBeforeAnyRequest(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	c := forgeConnector(t, store, nil)
	d := patDraft(f, "ghp_one")
	ticket := mustCheck(t, c, person, d).Ticket
	sent := len(f.Requests())
	for name, settings := range map[string]string{"settings that are not an object": `[1]`, "a fraction": `{"a":1.5}`} {
		t.Run(name, func(t *testing.T) {
			if _, err := c.Save(t.Context(), person, d, ticket, []byte(settings)); !errors.Is(err, ErrDraftInvalid) {
				t.Errorf("Save = %v; want ErrDraftInvalid", err)
			}
		})
	}
	t.Run("not a ticket", func(t *testing.T) {
		if _, err := c.Save(t.Context(), person, d, "nope", []byte(`{}`)); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("Save = %v; want ErrConnectionChanged", err)
		}
	})
	t.Run("a cancelled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := c.Save(ctx, person, d, ticket, []byte(`{}`)); !errors.Is(err, context.Canceled) {
			t.Errorf("Save = %v; want context.Canceled", err)
		}
	})
	if n := len(f.Requests()) - sent; n != 0 || mustLoad(t, store, "forge").Present {
		t.Errorf("%d requests; want none and nothing stored", n)
	}
}

// refreshingForge fronts a GHES fake with a token endpoint rotating its
// refresh token, so a stored rotating record refreshes on its way there.
// A non-nil stall holds each refresh until it is closed, after signalling
// reached.
type refreshingForge struct {
	*fakeForge
	srv       *httptest.Server
	reached   chan struct{}
	stall     chan struct{}
	refreshes int
	mu        sync.Mutex
}

func newRefreshingForge(t *testing.T) *refreshingForge {
	t.Helper()
	f := &refreshingForge{fakeForge: newForge(t, 0)}
	target, err := url.Parse(f.web)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	f.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/login/oauth/access_token" {
			proxy.ServeHTTP(w, r)
			return
		}
		f.mu.Lock()
		reached, stall := f.reached, f.stall
		f.mu.Unlock()
		if stall != nil {
			reached <- struct{}{}
			<-stall
		}
		f.mu.Lock()
		f.refreshes++
		n := f.refreshes + 1
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":"ghu_%d","refresh_token":"ghr_%d","expires_in":28800,"refresh_token_expires_in":15897600,"token_type":"bearer","scope":""}`, n, n)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *refreshingForge) conn() forgeapi.Connection {
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.srv.Certificate().Raw})
	return forgeapi.Connection{WebBaseURL: f.srv.URL, Family: forgeapi.FamilyGitHub, CABytes: ca}
}

func TestARetainedSaveKeepsARefreshedCredential(t *testing.T) {
	f := newRefreshingForge(t)
	store := testStore(t)
	tg := mustTarget(t, f.conn(), [32]byte{}, forgeOptions...)
	now := time.Now()
	rec := tg.record(&creds.Record{
		Kind: forgeapi.CredKindRotatingOAuth, Token: masked.NewSecret("ghu_1"), RefreshToken: masked.NewSecret("ghr_1"),
		ClientID: "Iv1.client", Issued: now.Add(-8 * time.Hour), Expiry: now.Add(time.Minute), RefreshExpiry: now.Add(time.Hour),
	}, "person", settingsOf(t, `{"n":1}`))
	saved, ok, err := store.Create("forge", 0, rec)
	if err != nil || !ok {
		t.Fatalf("Setup: Create = %v, %v", ok, err)
	}
	c := forgeConnector(t, store, nil)
	d := &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}}
	ticket := mustCheck(t, c, person, d).Ticket
	f.mu.Lock()
	refreshes := f.refreshes
	f.mu.Unlock()
	if refreshes != 1 {
		t.Fatalf("Setup: %d refreshes during the check; want one", refreshes)
	}
	v := mustSave(t, c, d, ticket, `{"n":2}`)
	e := mustLoad(t, store, "forge")
	r := &e.Record
	if r.Binding != saved.Binding || r.Token.Reveal() != "ghu_2" || r.RefreshToken.Reveal() != "ghr_2" || string(r.Settings.Reveal()) != `{"n":2}` || v != c.VersionOf(*r) {
		t.Errorf("record = binding %d, settings %s; want binding %d with the refreshed pair and the new settings", r.Binding, r.Settings.Reveal(), saved.Binding)
	}
	t.Run("after another tab saved a new secret", func(t *testing.T) {
		ticket := mustCheck(t, c, person, d).Ticket
		other := patDraft(f.fakeForge, "ghp_other")
		other.Connection = f.conn()
		mustSave(t, c, other, mustCheck(t, c, person, other).Ticket, `{"n":2}`)
		sent := len(f.Requests())
		if _, err := c.Save(t.Context(), person, d, ticket, []byte(`{"n":3}`)); !errors.Is(err, ErrConnectionChanged) || len(f.Requests()) != sent {
			t.Errorf("Save = %v after %d requests; want ErrConnectionChanged and none", err, len(f.Requests())-sent)
		}
	})
}

// tgRecord is a static record of token for f's connection, ready for Create.
func tgRecord(t *testing.T, f *fakeForge, token string) creds.Record {
	t.Helper()
	tg := mustTarget(t, f.conn(), [32]byte{}, forgeOptions...)
	return tg.record(&creds.Record{Kind: forgeapi.CredKindStatic, Token: masked.NewSecret(token)}, "person", settingsOf(t, `{}`))
}

func TestALandedSaveIsToldByWhatTheRecordHolds(t *testing.T) {
	f, elsewhere := newForge(t, 0), newForge(t, 0)
	c := forgeConnector(t, testStore(t), nil)
	signer := appSigner(t)
	org := creds.InstallationOfOrg("acme")
	drafts := map[provenance]*Draft{
		fromPerson: patDraft(f, "ghp_one"),
		fromStore:  {Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}},
	}
	app := &Draft{Key: "forge", Connection: f.conn(), Credential: Credential{App: &AppKey{Signer: signer, Issuer: "Iv1", Installation: org, Grant: creds.FullGrant()}}}
	settings := settingsOf(t, `{"a":1}`)
	scope := [16]byte{7}
	saveOf := func(d *Draft, tk ticket) *save {
		cand := mustCandidate(t, c, person, d)
		tk.dest, tk.cred, tk.grant = cand.target.live, cand.cred, cand.target.grant
		if tk.kind == forgeapi.CredKindUnknown {
			tk.kind = cand.kind
		}
		return &save{c: c, caller: &person, cand: &cand, ticket: &tk, settings: settings, key: d.Key, scope: scope}
	}
	recordFor := func(d *Draft, kind forgeapi.CredKind, token string, binding uint64) creds.Record {
		cand := mustCandidate(t, c, person, d)
		r := cand.target.record(&creds.Record{Kind: kind, Token: masked.NewSecret(token)}, "person", settings)
		r.Binding, r.SettingsRevision = binding, 2
		return r
	}
	saved := recordFor(drafts[fromStore], forgeapi.CredKindStatic, "ghp_saved", 4)
	keptTicket := ticket{expected: expectation{binding: 4, settingsRevision: 1, present: true}, stored: c.tokenPrint(forgeapi.CredKindStatic, masked.NewSecret("ghp_saved"), masked.Secret{}, ""), kind: forgeapi.CredKindStatic}
	appRecord := recordFor(app, forgeapi.CredKindAppInstallation, "", 5)
	appRecord.Token = masked.Secret{}
	cases := []struct {
		name   string
		s      *save
		rec    creds.Record
		landed bool
	}{
		{"the token it asked", saveOf(drafts[fromPerson], ticket{}), recordFor(drafts[fromPerson], forgeapi.CredKindStatic, "ghp_one", 3), true},
		{"another token", saveOf(drafts[fromPerson], ticket{}), recordFor(drafts[fromPerson], forgeapi.CredKindStatic, "ghp_two", 3), false},
		{"its token at another destination", saveOf(drafts[fromPerson], ticket{}), recordFor(patDraft(elsewhere, "ghp_one"), forgeapi.CredKindStatic, "ghp_one", 3), false},
		{"an App installation in place of its token", saveOf(drafts[fromPerson], ticket{}), func() creds.Record {
			r := recordFor(drafts[fromPerson], forgeapi.CredKindAppInstallation, "", 3)
			r.Token = masked.Secret{}
			return r
		}(), false},
		{"its App installation", saveOf(app, ticket{}), appRecord, true},
		{"its App key under another installation", saveOf(app, ticket{}), func() creds.Record {
			r := appRecord
			r.GrantDigest = creds.DigestGrant(creds.InstallationOfUser("acme"), creds.FullGrant())
			return r
		}(), false},
		{"the kept token under its binding", saveOf(drafts[fromStore], keptTicket), saved, true},
		{"the kept token refreshed under its binding", saveOf(drafts[fromStore], keptTicket), func() creds.Record {
			r := saved
			r.Token = masked.NewSecret("ghp_refreshed")
			return r
		}(), true},
		{"the kept token retargeted under a new binding", saveOf(drafts[fromStore], keptTicket), func() creds.Record {
			r := saved
			r.Binding = 9
			return r
		}(), true},
		{"another token under a new binding", saveOf(drafts[fromStore], keptTicket), func() creds.Record {
			r := saved
			r.Binding, r.Token = 9, masked.NewSecret("ghp_other")
			return r
		}(), false},
		{"the kept token as another kind", saveOf(drafts[fromStore], keptTicket), func() creds.Record {
			r := saved
			r.Kind = forgeapi.CredKindRotatingOAuth
			return r
		}(), false},
		{"other settings", saveOf(drafts[fromPerson], ticket{}), func() creds.Record {
			r := recordFor(drafts[fromPerson], forgeapi.CredKindStatic, "ghp_one", 3)
			r.Settings = settingsOf(t, `{"a":2}`)
			return r
		}(), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, err := tc.s.landed(&creds.Entry{Record: tc.rec, Present: true})
			switch {
			case tc.landed && (err != nil || v != VersionOf(scope, tc.rec)):
				t.Errorf("landed = %v, %v; want the record's version", v, err)
			case !tc.landed && !errors.Is(err, ErrConnectionChanged):
				t.Errorf("landed = %v, %v; want ErrConnectionChanged", v, err)
			}
		})
	}
	t.Run("an absence", func(t *testing.T) {
		if _, err := saveOf(drafts[fromPerson], ticket{}).landed(&creds.Entry{AbsentAt: 3}); !errors.Is(err, ErrConnectionChanged) {
			t.Errorf("landed = %v; want ErrConnectionChanged", err)
		}
	})
}

// TestRequireRefusesAGrantReadAsNotHeld drives require over a hand-built
// grant answer, since no shipped family reads a grant as SupportNo.
func TestRequireRefusesAGrantReadAsNotHeld(t *testing.T) {
	answer := func(no ...forgeapi.GrantCap) func(forgeapi.GrantCap) (forgeapi.Support, forgeapi.Evidence) {
		return func(g forgeapi.GrantCap) (forgeapi.Support, forgeapi.Evidence) {
			if slices.Contains(no, g) {
				return forgeapi.SupportNo, forgeapi.Evidence{}
			}
			return forgeapi.SupportUnknown, forgeapi.Evidence{}
		}
	}
	c := &Connector{cfg: Config{Require: []forgeapi.GrantCap{forgeapi.CapReadMergeState}}}
	t.Run("a grant read as not held", func(t *testing.T) {
		err := c.require(answer(forgeapi.CapReadMergeState))
		m, ok := errors.AsType[*MissingGrantsError](err)
		if !ok || !errors.Is(err, ErrCapsInsufficient) || !slices.Equal(m.Grants, []forgeapi.GrantCap{forgeapi.CapReadMergeState}) {
			t.Fatalf("require = %v; want a MissingGrantsError naming read_merge_state", err)
		}
		i := slices.IndexFunc(ownerCodes, func(o httpwire.OwnerCode) bool { return o.Type == reflect.TypeOf(wireError(err)) })
		if i < 0 {
			t.Fatalf("no owner code answers %T", err)
		}
		e := ownerCodes[i].Answer(err, time.Now())
		d, ok := e.Detail.(CapsDetail)
		if e.Code != "forge_caps_insufficient" || !ok || !slices.Equal(d.Missing, []string{"read_merge_state"}) {
			t.Errorf("answer = %+v; want forge_caps_insufficient naming read_merge_state", e)
		}
	})
	t.Run("a grant read as unknown", func(t *testing.T) {
		if err := c.require(answer()); err != nil {
			t.Errorf("require = %v; want nil", err)
		}
	})
}
