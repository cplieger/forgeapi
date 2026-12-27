package connect

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/httpwire"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/sealed/v2"
)

// gatewayConn is f's connection behind a gateway header.
func gatewayConn(f *fakeForge, value string) forgeapi.Connection {
	conn := f.conn()
	conn.Headers = []forgeapi.Header{{Name: "X-Gateway", Value: masked.NewSecret(value)}}
	return conn
}

func TestTheGateRefusesARetargetBeforeAnyRequest(t *testing.T) {
	saved, moved := newForge(t, 0), newForge(t, 0)
	store := testStore(t)
	saveToken(t, store, "forge", gatewayConn(saved, "gw"), forgeOptions, "ghp_saved")
	c := forgeConnector(t, store, nil)
	keepHeader := func(conn forgeapi.Connection) *Draft {
		return &Draft{Key: "forge", Connection: conn, Credential: Credential{Token: masked.NewSecret("ghp_new")}, Keep: Keep{Headers: []string{"x-gateway"}}}
	}
	keepToken := func(conn forgeapi.Connection) *Draft {
		return &Draft{Key: "forge", Connection: conn, Keep: Keep{Credential: true}}
	}
	sent := func() int { return len(saved.Requests()) + len(moved.Requests()) }
	refusals := map[string]struct {
		d    *Draft
		c    *Connector
		want error
	}{
		"a new token beside a kept header, at another host": {keepHeader(gatewayConn(moved, "gw")), c, ErrSecretRetarget},
		"the kept token at another host":                    {keepToken(gatewayConn(moved, "gw")), c, ErrSecretRetarget},
		"the kept token behind another gateway value":       {keepToken(gatewayConn(saved, "gw2")), c, ErrSecretRetarget},
		"a kept header of a key with no saved record":       {func() *Draft { d := keepHeader(gatewayConn(saved, "gw")); d.Key = "unsaved"; return d }(), c, ErrConnectionChanged},
		"a kept App key over a saved token": {
			&Draft{Key: "forge", Connection: gatewayConn(saved, "gw"), Keep: Keep{Credential: true}, Credential: Credential{App: &AppKey{Signer: appSigner(t), Issuer: "Iv1", Installation: creds.OnlyInstallation(), Grant: creds.FullGrant()}}},
			c, ErrDraftInvalid,
		},
	}
	for name, tc := range refusals {
		t.Run(name, func(t *testing.T) {
			if _, err := tc.c.Check(t.Context(), person, tc.d); !errors.Is(err, tc.want) {
				t.Errorf("Check = %v; want %v", err, tc.want)
			}
			if n := sent(); n != 0 {
				t.Errorf("the forges saw %d requests; want none", n)
			}
		})
	}
	t.Run("the person's authorised retarget sends the saved token there", func(t *testing.T) {
		ck, err := c.Check(t.Context(), Caller{Principal: person.Principal, Session: person.Session, Retarget: true}, keepToken(gatewayConn(moved, "gw")))
		if err != nil || ck.Ticket == "" {
			t.Fatalf("Check = %v; want the check answered", err)
		}
		if moved.Sent("GET /user") == 0 || len(saved.Requests()) != 0 {
			t.Errorf("requests: moved %d to GET /user, saved %d; want the moved forge alone", moved.Sent("GET /user"), len(saved.Requests()))
		}
	})
	t.Run("a new token beside a kept header at the saved destination", func(t *testing.T) {
		if _, err := c.Check(t.Context(), person, keepHeader(gatewayConn(saved, "gw"))); err != nil {
			t.Errorf("Check = %v; want the check answered", err)
		}
	})
	t.Run("the kept token at the saved destination", func(t *testing.T) {
		before := saved.Sent("GET /user")
		if _, err := c.Check(t.Context(), person, keepToken(gatewayConn(saved, "gw"))); err != nil || saved.Sent("GET /user") == before {
			t.Errorf("Check = %v; want the check answered at the saved forge", err)
		}
	})
}

func TestAKeptTokenIsSentThroughTheStore(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	tg := mustTarget(t, f.conn(), [32]byte{}, forgeOptions...)
	rec := tg.record(&creds.Record{Kind: forgeapi.CredKindStatic, Token: masked.NewSecret("ghp_saved")}, "person", settingsOf(t, `{}`))
	rec.Usability = creds.UsabilityReconnectRequired
	if _, ok, err := store.Create("forge", 0, rec); err != nil || !ok {
		t.Fatalf("Setup: Create = %v, %v", ok, err)
	}
	c := forgeConnector(t, store, nil)
	var fe *forgeapi.Error
	if _, err := c.Check(t.Context(), person, &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}}); !errors.As(err, &fe) || fe.Code != forgeapi.CodeReconnectRequired {
		t.Errorf("Check = %v; want %s for a token marked for reconnection", err, forgeapi.CodeReconnectRequired)
	}
	if n := f.Sent("GET /user"); n != 0 {
		t.Errorf("the forge read the account %d times; want the marked token never sent", n)
	}
}

func TestTheGateComparesWithTheOptionsOfTheSave(t *testing.T) {
	store := testStore(t)
	saveToken(t, store, "forge", gheConn, nil, "ghp_saved")
	c := forgeConnector(t, store, nil)
	if _, err := c.Check(t.Context(), person, &Draft{Key: "forge", Connection: gheConn, Keep: Keep{Credential: true}}); !errors.Is(err, ErrSecretRetarget) {
		t.Errorf("Check = %v; want ErrSecretRetarget for private addresses and plain HTTP allowed since the save", err)
	}
}

func TestTheGateRefusesAKeptAppKeyForAnotherInstallation(t *testing.T) {
	f := newForge(t, 0)
	store := testStore(t)
	org := creds.InstallationOfOrg("acme")
	tg := mustTarget(t, f.conn(), creds.DigestGrant(org, creds.FullGrant()), forgeOptions...)
	if _, ok, err := store.Create("app", 0, tg.record(&creds.Record{Kind: forgeapi.CredKindAppInstallation}, "", settingsOf(t, `{}`))); err != nil || !ok {
		t.Fatalf("Setup: Create = %v, %v", ok, err)
	}
	c := forgeConnector(t, store, nil)
	d := &Draft{Key: "app", Connection: f.conn(), Keep: Keep{Credential: true}, Credential: Credential{App: &AppKey{
		Signer: appSigner(t), Issuer: "Iv1.one", Installation: creds.InstallationOfUser("acme"), Grant: creds.FullGrant(),
	}}}
	if _, err := c.Check(t.Context(), person, d); !errors.Is(err, ErrSecretRetarget) {
		t.Errorf("Check = %v; want ErrSecretRetarget", err)
	}
	d.Credential.App = nil
	if _, err := c.Check(t.Context(), person, d); !errors.Is(err, ErrDraftInvalid) {
		t.Errorf("Check of a kept token over an App record = %v; want ErrDraftInvalid", err)
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("the forge saw %d requests; want none", n)
	}
}

func TestTheGateRefusesARecordThatNoLongerOpens(t *testing.T) {
	f := newForge(t, 0)
	dir := filepath.Join(t.TempDir(), "credentials")
	first := openAt(t, dir)
	saveToken(t, first, "forge", f.conn(), forgeOptions, "ghp_saved")
	if err := first.Close(); err != nil {
		t.Fatalf("Setup: Close = %v", err)
	}
	store, err := creds.OpenFileStore(dir, creds.WithSealer(sealed.New([32]byte{1, 2, 3})))
	if err != nil {
		t.Fatalf("Setup: OpenFileStore = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	c := forgeConnector(t, store, nil)
	if _, err := c.Check(t.Context(), person, &Draft{Key: "forge", Connection: f.conn(), Keep: Keep{Credential: true}}); !errors.Is(err, ErrReconnectRequired) {
		t.Errorf("Check = %v; want ErrReconnectRequired", err)
	}
	if n := len(f.Requests()); n != 0 {
		t.Errorf("the forge saw %d requests; want none", n)
	}
}

// errNoSaveAuthority is an Authorize refusal.
var errNoSaveAuthority = errors.New("no save authority")

func TestARetargetAsksTheSaveAuthority(t *testing.T) {
	saved, moved := newForge(t, 0), newForge(t, 0)
	store := testStore(t)
	saveToken(t, store, "forge", saved.conn(), forgeOptions, "ghp_saved")
	asked := 0
	c := forgeConnector(t, store, func(cfg *Config) {
		cfg.Authorize = func(context.Context, string) error {
			asked++
			return errNoSaveAuthority
		}
	})
	retarget := Caller{Principal: person.Principal, Session: person.Session, Retarget: true}
	t.Run("a kept token for another host", func(t *testing.T) {
		d := &Draft{Key: "forge", Connection: moved.conn(), Keep: Keep{Credential: true}}
		if _, err := c.Check(t.Context(), retarget, d); !errors.Is(err, errNoSaveAuthority) {
			t.Errorf("Check = %v; want Authorize's refusal", err)
		}
		if n := len(moved.Requests()); n != 0 {
			t.Errorf("the new host saw %d requests; want none", n)
		}
	})
	t.Run("a kept token at its saved host", func(t *testing.T) {
		asked = 0
		d := &Draft{Key: "forge", Connection: saved.conn(), Keep: Keep{Credential: true}}
		if _, err := c.Check(t.Context(), retarget, d); err != nil || asked != 0 {
			t.Errorf("Check = %v with Authorize asked %d times; want the check answered and Authorize not asked", err, asked)
		}
	})
}

func TestARetargetRefusesATokenTheStoreHandsToNoOne(t *testing.T) {
	for _, test := range []struct {
		mark func(*creds.Record)
		name string
	}{
		{name: "reconnect required", mark: func(r *creds.Record) { r.Usability = creds.UsabilityReconnectRequired }},
		{name: "spent", mark: func(r *creds.Record) { r.Usability = creds.UsabilitySpent }},
		{name: "expired", mark: func(r *creds.Record) { r.Expiry = time.Now().Add(-time.Minute) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			saved, moved := newForge(t, 0), newForge(t, 0)
			store := testStore(t)
			tg := mustTarget(t, saved.conn(), [32]byte{}, forgeOptions...)
			rec := tg.record(&creds.Record{Kind: forgeapi.CredKindStatic, Token: masked.NewSecret("ghp_saved")}, "person", settingsOf(t, `{}`))
			test.mark(&rec)
			if _, ok, err := store.Create("forge", 0, rec); err != nil || !ok {
				t.Fatalf("Setup: Create = %v, %v", ok, err)
			}
			c := forgeConnector(t, store, nil)
			d := &Draft{Key: "forge", Connection: moved.conn(), Keep: Keep{Credential: true}}
			_, err := c.Check(t.Context(), Caller{Principal: person.Principal, Session: person.Session, Retarget: true}, d)
			if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeReconnectRequired || strings.Contains(err.Error(), "ghp_saved") {
				t.Errorf("Check = %v; want %s naming no token", err, forgeapi.CodeReconnectRequired)
			}
			if n := len(moved.Requests()) + len(saved.Requests()); n != 0 {
				t.Errorf("the forges saw %d requests; want none", n)
			}
		})
	}
}

// claimStore is a store whose loads read the key's record marked refreshing
// while mark holds, as a record under the store's refresh claim reads, and
// whose AwaitRefresh clears the mark unless keep is set. It signals awaiting
// as each wait starts, runs onAwait, then answers awaitErr or the store's
// wait; after runs on every load once a wait ran.
type claimStore struct {
	creds.Store
	awaiting chan struct{}
	onAwait  func()
	awaitErr error
	after    func(*creds.Entry) error
	awaits   int
	mu       sync.Mutex
	mark     bool
	keep     bool
	awaited  bool
}

func (s *claimStore) LoadSettled(key string) (creds.Entry, error) {
	e, err := s.Store.LoadSettled(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil && e.Present && s.mark {
		e.Record.Usability = creds.UsabilityRefreshing
	}
	if err == nil && s.awaited && s.after != nil {
		err = s.after(&e)
	}
	return e, err
}

func (s *claimStore) AwaitRefresh(ctx context.Context, key string) error {
	s.mu.Lock()
	s.awaits++
	s.awaited, s.mark = true, s.mark && s.keep
	awaiting, onAwait, err := s.awaiting, s.onAwait, s.awaitErr
	s.mu.Unlock()
	if awaiting != nil {
		awaiting <- struct{}{}
	}
	if onAwait != nil {
		onAwait()
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err != nil {
		return err
	}
	return s.Store.AwaitRefresh(ctx, key)
}

// stallRefresh saves a rotating token due for a refresh at saved and starts
// a check there whose refresh of it stalls until release, answering the
// check's error on the channel.
func stallRefresh(t *testing.T, saved *refreshingForge, store creds.Store) (release func(), done <-chan error) {
	t.Helper()
	saved.mu.Lock()
	saved.reached, saved.stall = make(chan struct{}), make(chan struct{})
	saved.mu.Unlock()
	release = sync.OnceFunc(func() { close(saved.stall) })
	t.Cleanup(release)
	tg := mustTarget(t, saved.conn(), [32]byte{}, forgeOptions...)
	now := time.Now()
	rec := tg.record(&creds.Record{
		Kind: forgeapi.CredKindRotatingOAuth, Token: masked.NewSecret("ghu_1"), RefreshToken: masked.NewSecret("ghr_1"),
		ClientID: "Iv1.client", Issued: now.Add(-8 * time.Hour), Expiry: now.Add(time.Minute), RefreshExpiry: now.Add(time.Hour),
	}, "person", settingsOf(t, `{}`))
	if _, ok, err := store.Create("forge", 0, rec); err != nil || !ok {
		t.Fatalf("Setup: Create = %v, %v", ok, err)
	}
	c := forgeConnector(t, store, nil)
	ch := make(chan error, 1)
	go func() {
		_, err := c.Check(t.Context(), person, &Draft{Key: "forge", Connection: saved.conn(), Keep: Keep{Credential: true}})
		ch <- err
	}()
	<-saved.reached
	return release, ch
}

var retargeter = Caller{Principal: person.Principal, Session: person.Session, Retarget: true}

// TestARetargetWaitsOutARefresh stalls the store's own refresh of a saved
// rotating token and retargets the token meanwhile: the retarget waits for
// the refresh, sending nothing, then sends the refreshed token.
func TestARetargetWaitsOutARefresh(t *testing.T) {
	saved, moved := newRefreshingForge(t), newForge(t, 0)
	store := &claimStore{Store: testStore(t), awaiting: make(chan struct{}, 1)}
	release, done := stallRefresh(t, saved, store)
	if e := mustLoad(t, store, "forge"); e.Record.Usability != creds.UsabilityRefreshing {
		t.Fatalf("Setup: the stored record is %s; want refreshing", e.Record.Usability)
	}
	c := forgeConnector(t, store, nil)
	retargeted := make(chan error, 1)
	go func() {
		_, err := c.Check(t.Context(), retargeter, &Draft{Key: "forge", Connection: moved.conn(), Keep: Keep{Credential: true}})
		retargeted <- err
	}()
	select {
	case <-store.awaiting:
	case err := <-retargeted:
		release()
		t.Fatalf("the retarget = %v without waiting for the refresh; want it waiting", err)
	}
	if n := len(moved.Requests()); n != 0 {
		t.Errorf("the moved forge saw %d requests while the refresh held the token; want none", n)
	}
	release()
	if err := <-retargeted; err != nil {
		t.Errorf("the retarget = %v; want it sent once the refresh landed", err)
	}
	if err := <-done; err != nil {
		t.Errorf("the refreshing Check = %v; want it answered", err)
	}
	if n := len(moved.Requests()); n == 0 {
		t.Error("the moved forge saw no request; want the refreshed token's check")
	}
	saved.mu.Lock()
	refreshes := saved.refreshes
	saved.mu.Unlock()
	if e := mustLoad(t, store, "forge"); refreshes != 1 || e.Record.Token.Reveal() != "ghu_2" {
		t.Errorf("%d refreshes, saved token %q; want the one refresh's ghu_2", refreshes, e.Record.Token.Reveal())
	}
}

// TestARetargetReleasesAClaimAStoppedWriterLeft reopens, as a restarted
// process would, a copy of a store taken while its refresh held the claim:
// the retarget's wait releases the claim, so the token, still valid, is sent.
func TestARetargetReleasesAClaimAStoppedWriterLeft(t *testing.T) {
	saved, moved := newRefreshingForge(t), newForge(t, 0)
	root := t.TempDir()
	opts := []creds.Option{creds.WithSealer(sealed.New([32]byte{9, 9, 9})), creds.WithLogger(slog.New(slog.DiscardHandler))}
	store, err := creds.OpenFileStore(filepath.Join(root, "a"), opts...)
	if err != nil {
		t.Fatalf("Setup: OpenFileStore = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	release, done := stallRefresh(t, saved, store)
	copied := filepath.Join(root, "b")
	if err := os.CopyFS(copied, os.DirFS(filepath.Join(root, "a"))); err != nil {
		t.Fatalf("Setup: copy = %v", err)
	}
	err = filepath.WalkDir(copied, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Chmod(p, 0o700)
		}
		return os.Chmod(p, 0o600)
	})
	if err != nil {
		t.Fatalf("Setup: chmod = %v", err)
	}
	release()
	if err := <-done; err != nil {
		t.Fatalf("Setup: the refreshing Check = %v", err)
	}
	restarted, err := creds.OpenFileStore(copied, opts...)
	if err != nil {
		t.Fatalf("Setup: reopen = %v", err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	if e := mustLoad(t, restarted, "forge"); e.Record.Usability != creds.UsabilityRefreshing {
		t.Fatalf("Setup: the copied record is %s; want refreshing", e.Record.Usability)
	}
	var logs strings.Builder
	c := forgeConnector(t, restarted, func(cfg *Config) { cfg.Logger = slog.New(slog.NewTextHandler(&logs, nil)) })
	_, err = c.Check(t.Context(), retargeter, &Draft{Key: "forge", Connection: moved.conn(), Keep: Keep{Credential: true}})
	if err != nil || logs.String() != "" {
		t.Errorf("Check = %v, logs %q; want the saved token checked and nothing logged", err, logs.String())
	}
	if n := len(moved.Requests()); n == 0 {
		t.Error("the moved forge saw no request; want the saved token's check")
	}
	if e := mustLoad(t, restarted, "forge"); e.Record.Usability != creds.UsabilityUnmarked || e.Record.Token.Reveal() != "ghu_1" {
		t.Errorf("the record is %s; want the claim released over the saved token", e.Record.Usability)
	}
}

// TestARetargetsWaitAnswersWhatTheStoreAnswers retargets a saved token the
// store reads as under its refresh claim and answers each outcome of the
// retarget's one wait.
func TestARetargetsWaitAnswersWhatTheStoreAnswers(t *testing.T) {
	type answer struct {
		err   error
		logs  string
		moved int
	}
	cases := []struct {
		name  string
		set   func(s *claimStore, cancel func())
		check func(t *testing.T, got answer)
	}{
		{"a refresh that lands", func(*claimStore, func()) {}, func(t *testing.T, got answer) {
			if got.err != nil || got.moved == 0 {
				t.Errorf("Check = %v with %d requests sent; want the token sent", got.err, got.moved)
			}
		}},
		{"a refresh still claimed", func(s *claimStore, _ func()) { s.keep = true }, func(t *testing.T, got answer) {
			if !errors.Is(got.err, ErrConnectionBusy) || got.moved != 0 {
				t.Errorf("Check = %v with %d requests sent; want ErrConnectionBusy and none", got.err, got.moved)
			}
		}},
		{"an entry that moved", func(s *claimStore, _ func()) {
			s.after = func(e *creds.Entry) error { e.Record.Binding++; return nil }
		}, func(t *testing.T, got answer) {
			if !errors.Is(got.err, ErrConnectionChanged) || got.moved != 0 {
				t.Errorf("Check = %v with %d requests sent; want ErrConnectionChanged and none", got.err, got.moved)
			}
		}},
		{"a wait the store fails", func(s *claimStore, _ func()) { s.awaitErr = creds.ErrStorageFailed }, func(t *testing.T, got answer) {
			fe, ok := errors.AsType[*forgeapi.Error](got.err)
			if !ok || fe.Code != forgeapi.CodeStoreFailed || !fe.Retryable || fe.Op != opCheck || got.moved != 0 {
				t.Errorf("Check = %v with %d requests sent; want a retryable store failure of Check and none", got.err, got.moved)
			}
			if !strings.Contains(got.logs, "connect credential store failed") || strings.Count(got.logs, "\n") != 1 {
				t.Errorf("logs = %q; want one store failure line", got.logs)
			}
		}},
		{"a reload the store fails", func(s *claimStore, _ func()) {
			s.after = func(*creds.Entry) error { return creds.ErrClosed }
		}, func(t *testing.T, got answer) {
			fe, ok := errors.AsType[*forgeapi.Error](got.err)
			if !ok || fe.Code != forgeapi.CodeStoreFailed || fe.Retryable || got.moved != 0 {
				t.Errorf("Check = %v with %d requests sent; want a store failure, not retryable, and none", got.err, got.moved)
			}
		}},
		{"a request that ends", func(s *claimStore, cancel func()) { s.onAwait = cancel }, func(t *testing.T, got answer) {
			if !errors.Is(got.err, context.Canceled) || got.moved != 0 {
				t.Errorf("Check = %v with %d requests sent; want context.Canceled and none", got.err, got.moved)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			saved, moved := newForge(t, 0), newForge(t, 0)
			store := &claimStore{Store: testStore(t), mark: true}
			tg := mustTarget(t, saved.conn(), [32]byte{}, forgeOptions...)
			now := time.Now()
			rec := tg.record(&creds.Record{
				Kind: forgeapi.CredKindRotatingOAuth, Token: masked.NewSecret("ghu_1"), RefreshToken: masked.NewSecret("ghr_1"),
				ClientID: "Iv1.client", Issued: now, Expiry: now.Add(time.Hour), RefreshExpiry: now.Add(24 * time.Hour),
			}, "person", settingsOf(t, `{}`))
			if _, ok, err := store.Create("forge", 0, rec); err != nil || !ok {
				t.Fatalf("Setup: Create = %v, %v", ok, err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			tc.set(store, cancel)
			var logs strings.Builder
			c := forgeConnector(t, store, func(cfg *Config) { cfg.Logger = slog.New(slog.NewTextHandler(&logs, nil)) })
			_, err := c.Check(ctx, retargeter, &Draft{Key: "forge", Connection: moved.conn(), Keep: Keep{Credential: true}})
			if store.awaits != 1 {
				t.Errorf("the retarget waited %d times; want once", store.awaits)
			}
			tc.check(t, answer{err: err, logs: logs.String(), moved: len(moved.Requests())})
		})
	}
	t.Run("a save", func(t *testing.T) {
		saved, moved := newForge(t, 0), newForge(t, 0)
		store := &claimStore{Store: testStore(t)}
		tg := mustTarget(t, saved.conn(), [32]byte{}, forgeOptions...)
		rec := tg.record(&creds.Record{Kind: forgeapi.CredKindStatic, Token: masked.NewSecret("ghp_saved")}, "person", settingsOf(t, `{}`))
		if _, ok, err := store.Create("forge", 0, rec); err != nil || !ok {
			t.Fatalf("Setup: Create = %v, %v", ok, err)
		}
		c := forgeConnector(t, store, nil)
		d := &Draft{Key: "forge", Connection: moved.conn(), Keep: Keep{Credential: true}}
		ck, err := c.Check(t.Context(), retargeter, d)
		if err != nil {
			t.Fatalf("Setup: Check = %v", err)
		}
		store.mark = true
		if _, err := c.Save(t.Context(), retargeter, d, ck.Ticket, []byte(`{}`)); err != nil || store.awaits != 1 {
			t.Errorf("Save = %v after %d waits; want it saved after one", err, store.awaits)
		}
		if e, want := mustLoad(t, store, "forge"), mustTarget(t, moved.conn(), [32]byte{}, forgeOptions...); !want.heldBy(&e.Record) {
			t.Errorf("the key holds a record for %s; want the moved destination's", e.Record.WebBaseURL)
		}
	})
}

func TestCheckAnswersTheStoresRefusal(t *testing.T) {
	f := newForge(t, 0)
	t.Run("a key the store refuses", func(t *testing.T) {
		c := forgeConnector(t, testStore(t), nil)
		d := &Draft{Key: "a\x01b", Connection: f.conn(), Keep: Keep{Credential: true}}
		if _, err := c.Check(t.Context(), person, d); !errors.Is(err, ErrDraftInvalid) {
			t.Errorf("Check = %v; want ErrDraftInvalid", err)
		}
	})
	t.Run("a closed store", func(t *testing.T) {
		store := testStore(t)
		var logs strings.Builder
		c := forgeConnector(t, store, func(cfg *Config) { cfg.Logger = slog.New(slog.NewTextHandler(&logs, nil)) })
		if err := store.Close(); err != nil {
			t.Fatalf("Setup: Close = %v", err)
		}
		_, err := c.Check(t.Context(), person, patDraft(f, "ghp_one"))
		if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeStoreFailed || fe.Op != opCheck || fe.Retryable {
			t.Errorf("Check = %v; want a store failure of Check, not retryable", err)
		}
		if !strings.Contains(logs.String(), "op=Check") || strings.Count(logs.String(), "\n") != 1 {
			t.Errorf("logs = %q; want one line for the Check", logs.String())
		}
	})
	if n := len(f.Requests()); n != 0 {
		t.Errorf("the forge saw %d requests; want none", n)
	}
}

// TestAReadBeforeAnyWriteAnswersAStoreFailure fails the load a check, a
// save's preflight and a device start read before writing anything: each
// answers a retryable store failure, never an unknown outcome.
func TestAReadBeforeAnyWriteAnswersAStoreFailure(t *testing.T) {
	foreign := errors.New("wrapper said secret-text")
	for name, fault := range map[string]error{
		"a storage failure":           creds.ErrStorageFailed,
		"an unsettled write":          creds.ErrNotAcknowledged,
		"an error naming no sentinel": foreign,
	} {
		t.Run(name, func(t *testing.T) {
			f := newForge(t, 0)
			store := newScriptedStore(testStore(t), nil)
			c := forgeConnector(t, store, nil)
			d := patDraft(f, "ghp_one")
			ticket := mustCheck(t, c, person, d).Ticket
			sent := len(f.Requests())
			store.setLoadErr(fault)
			w := newDeviceWire(codesOf(dotCom+"/login/device", 5, 900))
			dc := deviceConnector(t, store, w, nil)
			for op, run := range map[string]func() error{
				opCheck: func() error { _, err := c.Check(t.Context(), person, d); return err },
				opSave:  func() error { _, err := c.Save(t.Context(), person, d, ticket, []byte(`{}`)); return err },
				opStartDevice: func() error {
					_, err := dc.StartDevice(t.Context(), person, deviceDraft("forge"), deviceRequest)
					return err
				},
			} {
				err := run()
				fe, ok := errors.AsType[*forgeapi.Error](err)
				if !ok || fe.Code != forgeapi.CodeStoreFailed || !fe.Retryable || fe.Op != op || errors.Is(err, ErrOutcomeUnknown) {
					t.Errorf("%s = %v; want a retryable store failure of %s, never an unknown outcome", op, err, op)
				}
				if errors.Is(err, foreign) || strings.Contains(err.Error(), "secret-text") {
					t.Errorf("%s = %v; carries the wrapper's error", op, err)
				}
				if e, ok := errors.AsType[*httpwire.Error](wireError(err)); !ok || e.Code != httpwire.CodeStoreUnavailable {
					t.Errorf("%s on the wire = %v; want %s", op, wireError(err), httpwire.CodeStoreUnavailable)
				}
			}
			if store.writes() != 0 || len(f.Requests()) != sent || w.count("start") != 0 {
				t.Errorf("%d write(s), %d forge request(s), %d start(s); want none", store.writes(), len(f.Requests())-sent, w.count("start"))
			}
		})
	}
}

// TestUsableRefusesWhatARetargetCannotSend holds, by a fixed clock, each
// saved token a retarget may or may not send as saved: every end reason
// Standing answers for a token record, a token past its expiry the store
// would refresh, one a refresh holds, and the due or lapsed ones that go.
func TestUsableRefusesWhatARetargetCannotSend(t *testing.T) {
	now := time.Unix(1_900_000_000, 0)
	rotating := creds.Record{
		Kind: forgeapi.CredKindRotatingOAuth, Family: forgeapi.FamilyGitLab,
		Token: masked.NewSecret("glat_saved"), RefreshToken: masked.NewSecret("glrt_saved"),
		Issued: now.Add(-time.Hour), Expiry: now.Add(time.Hour), RefreshExpiry: now.Add(24 * time.Hour),
	}
	static := creds.Record{Kind: forgeapi.CredKindStatic, Family: forgeapi.FamilyGitLab, Token: masked.NewSecret("glpat_saved")}
	for _, test := range []struct {
		edit   func(*creds.Record)
		name   string
		reason string
		busy   bool
		from   creds.Record
	}{
		{name: "a live rotating token", from: rotating, edit: func(*creds.Record) {}},
		{name: "a static token stating no expiry", from: static, edit: func(*creds.Record) {}},
		{name: "a static token before its expiry", from: static, edit: func(r *creds.Record) { r.Expiry = now.Add(time.Minute) }},
		{name: "a token due for a refresh", from: rotating, edit: func(r *creds.Record) { r.Expiry = now.Add(time.Minute) }},
		{name: "a fresh token whose refresh token lapsed", from: rotating, edit: func(r *creds.Record) { r.RefreshExpiry = now }},
		{name: "a static token past its expiry", from: static, edit: func(r *creds.Record) { r.Expiry = now }, reason: "expired"},
		{name: "a rotating token past its expiry with no refresh token", from: rotating, edit: func(r *creds.Record) {
			r.Expiry, r.RefreshToken, r.RefreshExpiry = now, masked.Secret{}, time.Time{}
		}, reason: "expired"},
		{name: "a rotating token stating no expiry", from: rotating, edit: func(r *creds.Record) { r.Expiry = time.Time{} }, reason: "cannot_refresh"},
		{name: "a due token whose refresh token lapsed", from: rotating, edit: func(r *creds.Record) {
			r.Expiry, r.RefreshExpiry = now.Add(time.Minute), now
		}, reason: "grant_lapsed"},
		{name: "a spent token", from: rotating, edit: func(r *creds.Record) { r.Usability = creds.UsabilitySpent }, reason: "spent"},
		{name: "a token marked for reconnection", from: static, edit: func(r *creds.Record) { r.Usability = creds.UsabilityReconnectRequired }, reason: "refused"},
		{name: "a token past its expiry the store would refresh", from: rotating, edit: func(r *creds.Record) { r.Expiry = now }, reason: "expired_unrefreshed"},
		{name: "a token a refresh holds", from: rotating, edit: func(r *creds.Record) { r.Usability = creds.UsabilityRefreshing }, busy: true},
		{name: "an expired token a refresh holds", from: rotating, edit: func(r *creds.Record) {
			r.Usability, r.Expiry = creds.UsabilityRefreshing, now
		}, busy: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var logs strings.Builder
			untimed := &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
				if a.Key == slog.TimeKey {
					return slog.Attr{}
				}
				return a
			}}
			c := &Connector{now: func() time.Time { return now }, cfg: Config{Logger: slog.New(slog.NewTextHandler(&logs, untimed))}}
			rec := test.from
			test.edit(&rec)
			err := c.usable(opSave, &rec)
			switch {
			case test.busy:
				if !errors.Is(err, ErrConnectionBusy) {
					t.Errorf("usable = %v; want ErrConnectionBusy", err)
				}
			case test.reason == "":
				if err != nil {
					t.Errorf("usable = %v; want nil", err)
				}
			default:
				if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeReconnectRequired || fe.Op != opSave || fe.Family != forgeapi.FamilyGitLab {
					t.Errorf("usable = %#v; want %s of Save for gitlab", err, forgeapi.CodeReconnectRequired)
				}
			}
			want := ""
			if test.reason != "" {
				want = "level=WARN msg=\"connect retarget refused the saved token\" op=Save family=gitlab reason=" + test.reason + "\n"
			}
			if logs.String() != want {
				t.Errorf("logs = %q; want %q", logs.String(), want)
			}
		})
	}
}
