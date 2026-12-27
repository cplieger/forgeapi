package connect

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/creds/credstest"
	"github.com/cplieger/go/masked"
)

// app is a consumer: a row for each connection's credential, its own name for
// each connection, and one custody. Its save and removal are one transaction.
type app struct {
	credstest.Memory
	custody *creds.Custody
	names   map[string]string
	// loadErr is what Load answers, nil for its row.
	loadErr error
	// failSave is what the next save or removal answers, after it wrote
	// where landed is set and in place of writing otherwise.
	failSave error
	// inSave, where set, runs at the start of each save or removal.
	inSave func()
	last   Saving
	// saves counts the consumer's saves and removals, and stores those of
	// them that wrote a credential.
	saves, stores int
	mu            sync.Mutex
	landed        bool
}

var _ creds.Keeper = (*app)(nil)

func testStore(*testing.T) *app {
	a := &app{names: map[string]string{}}
	a.custody = creds.NewCustody(a, creds.WithLogger(slog.New(slog.DiscardHandler)))
	return a
}

func (a *app) Load(ctx context.Context, key string) (creds.Stored, bool, error) {
	a.mu.Lock()
	err := a.loadErr
	a.mu.Unlock()
	if err != nil {
		return creds.Stored{}, false, err
	}
	return a.Memory.Load(ctx, key)
}

func (a *app) setLoadErr(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.loadErr = err
}

func (a *app) counts() (saves, stores int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.saves, a.stores
}

func (a *app) name(key string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.names[key]
}

// transaction runs write where key's row still has the expected Binding.
func (a *app) transaction(ctx context.Context, key string, expected int64, write func()) error {
	a.mu.Lock()
	a.saves++
	in, fail, landed := a.inSave, a.failSave, a.landed
	a.failSave = nil
	a.mu.Unlock()
	if in != nil {
		in()
	}
	if fail != nil && !landed {
		return fail
	}
	now, present, err := a.Memory.Load(ctx, key)
	if err != nil {
		return err
	}
	if present && now.Binding != expected || !present && expected != 0 {
		return fmt.Errorf("%w: another tab was faster", ErrConnectionChanged)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	write()
	return fail
}

// save is the consumer's save of a connection called name.
func (a *app) save(name string) func(context.Context, *Saving) error {
	return func(ctx context.Context, s *Saving) error {
		return a.transaction(ctx, s.Key, s.Expected, func() {
			if s.Stored != nil {
				a.Put(s.Key, *s.Stored)
				a.stores++
			}
			a.names[s.Key], a.last = name, *s
		})
	}
}

// noSave is a consumer's save no request may reach.
func noSave(context.Context, *Saving) error { panic("the consumer's save ran") }

// remove is the consumer's removal of a connection.
func (a *app) remove(ctx context.Context, r *Removing) error {
	return a.transaction(ctx, r.Key, r.Expected, func() {
		a.Remove(r.Key)
		delete(a.names, r.Key)
	})
}

// seed saves rec at key under a new Binding and answers it as saved.
func (a *app) seed(t *testing.T, key string, rec creds.Record) creds.Record {
	t.Helper()
	rec.Binding = creds.NewBinding()
	s, err := rec.Stored()
	if err != nil {
		t.Fatalf("Setup: Stored = %v", err)
	}
	a.Put(key, s)
	return rec
}

// seedSecret saves secret at key for conn under opts, for the account person.
func (a *app) seedSecret(t *testing.T, key string, conn forgeapi.Connection, grant [32]byte, opts []forgeapi.Option, secret creds.Record) creds.Record {
	t.Helper()
	tg := mustTarget(t, conn, grant, opts...)
	secret.Family, secret.WebBaseURL, secret.Destination, secret.GrantDigest = tg.family, tg.web, tg.dest, tg.grant
	if secret.Kind != forgeapi.CredKindAppInstallation {
		secret.Account = "person"
	}
	return a.seed(t, key, secret)
}

// saveToken saves a static token at key for conn under opts.
func saveToken(t *testing.T, a *app, key string, conn forgeapi.Connection, opts []forgeapi.Option, token string) creds.Record {
	t.Helper()
	return a.seedSecret(t, key, conn, [32]byte{}, opts, creds.Record{Kind: forgeapi.CredKindStatic, Token: masked.NewSecret(token)})
}

func mustLoad(t *testing.T, a *app, key string) creds.Entry {
	t.Helper()
	e, err := a.custody.Load(t.Context(), key)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	return e
}

func mustSave(t *testing.T, c *Connector, a *app, d *Draft, ticket, name string) Version {
	t.Helper()
	v, err := c.Save(t.Context(), person, d, ticket, a.save(name))
	if err != nil {
		t.Fatalf("Save = %v", err)
	}
	return v
}

func mustConnector(t *testing.T, a *app) *Connector {
	t.Helper()
	c, err := New(Config{Custody: a.custody, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatalf("Setup: New = %v", err)
	}
	return c
}

func mustVersion(t *testing.T, c *Connector, key string) Version {
	t.Helper()
	v, ok, err := c.Version(t.Context(), key)
	if err != nil || !ok {
		t.Fatalf("Version = %v, %v, %v; want a saved connection", v, ok, err)
	}
	return v
}

// errStoreFault is an error of the consumer's own store, whose text must reach
// nobody.
var errStoreFault = errors.New("open /place/secret-text/app.db: disk I/O error")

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
