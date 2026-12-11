//go:build !windows

package creds

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/credfile"
	"github.com/cplieger/forgeapi/v3/internal/observe"
	"github.com/cplieger/go/filesafe"
	"github.com/cplieger/go/masked"
	"github.com/cplieger/go/sealed/v2"
)

func rotatingRecord(t *testing.T, token, refresh string) Record {
	t.Helper()
	rec := storeRecord(t, token)
	rec.Kind, rec.RefreshToken, rec.ClientID = forgeapi.CredKindRotatingOAuth, masked.NewSecret(refresh), "client"
	rec.Issued = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	rec.Expiry = rec.Issued.Add(8 * time.Hour)
	return rec
}

// successorOf is the pair a refresh of claim answered.
func successorOf(claim *Record, token, refresh string) Record {
	next := *claim
	next.Token, next.RefreshToken, next.Usability = masked.NewSecret(token), masked.NewSecret(refresh), UsabilityUnmarked
	next.Issued = claim.Issued.Add(time.Hour)
	next.Expiry = next.Issued.Add(8 * time.Hour)
	return next
}

// markedOf is claim released, where u is UsabilityUnmarked, or marked u.
func markedOf(claim *Record, u Usability) Record {
	next := *claim
	next.Usability = u
	return next
}

// refused is a publication that fails before anything is written.
func refused(publishFunc) publishFunc {
	return func(_ *credfile.Dir, name string, _ []byte, _ int64) (bool, error) {
		return false, &filesafe.WriteError{Phase: filesafe.PhaseTempWrite, Name: name, Err: syscall.EIO}
	}
}

// phaseLog names each publication of one key by the custody phase it writes,
// read from the record the file holds and the one handed in: claim, release,
// settle and mark over a claim, and write for anything else. It fails the
// next publication of a phase where a test asks.
type phaseLog struct {
	fail map[string]func(publishFunc) publishFunc
	dir  string
	key  string
	tags []string
	mu   sync.Mutex
}

func watchPhases(t *testing.T, dir, key string) *phaseLog {
	t.Helper()
	l := &phaseLog{dir: dir, key: key, fail: map[string]func(publishFunc) publishFunc{}}
	swapPublish(t, func(real publishFunc) publishFunc {
		return func(d *credfile.Dir, name string, data []byte, maxBytes int64) (bool, error) {
			tag := l.tag(data)
			l.mu.Lock()
			l.tags = append(l.tags, tag)
			swap := l.fail[tag]
			delete(l.fail, tag)
			l.mu.Unlock()
			if swap != nil {
				return swap(real)(d, name, data, maxBytes)
			}
			return real(d, name, data, maxBytes)
		}
	})
	return l
}

func (l *phaseLog) failNext(phase string, swap func(publishFunc) publishFunc) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fail[phase] = swap
}

func (l *phaseLog) phases() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.tags)
}

func (l *phaseLog) tag(next []byte) string {
	prev, err := os.ReadFile(filepath.Join(l.dir, fileName))
	if err != nil {
		return "write"
	}
	was, errWas := decodeFile(codecSealer(), prev)
	now, errNow := decodeFile(codecSealer(), next)
	if errWas != nil || errNow != nil {
		return "write"
	}
	p, held := was.records[l.key]
	n, kept := now.records[l.key]
	switch {
	case kept && n.rec.Usability == UsabilityRefreshing && (!held || p.rec.Usability != UsabilityRefreshing):
		return "claim"
	case !held || !kept || p.rec.Usability != UsabilityRefreshing || n.rec.Binding != p.rec.Binding:
		return "write"
	case n.rec.Usability == UsabilityUnmarked && n.rec.Token.Equal(p.rec.Token):
		return "release"
	case n.rec.Usability == UsabilityUnmarked:
		return "settle"
	case n.rec.Usability != UsabilityRefreshing:
		return "mark"
	}
	return "write"
}

func assertPhases(t *testing.T, l *phaseLog, want ...string) {
	t.Helper()
	if got := l.phases(); !slices.Equal(got, want) {
		t.Errorf("publications %v, want %v", got, want)
	}
}

func mustAcquire(t *testing.T, s *FileStore, key string) *custody {
	t.Helper()
	c, err := s.core.acquire(t.Context(), key)
	if err != nil {
		t.Fatalf("Setup: acquire(%q) = %v", key, err)
	}
	return c
}

// mustClaim takes key's owner, reads and claims the record, as a refresh
// does before its send; the caller leaves the owner.
func mustClaim(t *testing.T, s *FileStore, key string) (*custody, Record) {
	t.Helper()
	c := mustAcquire(t, s, key)
	var b observe.Batch
	defer b.Deliver()
	e, _, err := s.core.load(&b, c)
	if err != nil || !e.Present {
		t.Fatalf("Setup: load = %+v, %v", e, err)
	}
	claim, ok, err := s.core.claim(&b, c, &e.Record)
	if err != nil || !ok {
		t.Fatalf("Setup: claim = %v, %v", ok, err)
	}
	return c, claim
}

func owe(t *testing.T, s *FileStore, c *custody, next Record) (Record, bool, error) {
	t.Helper()
	var b observe.Batch
	defer b.Deliver()
	return s.core.owe(&b, c, &next)
}

// ownerLoad reads key as its next owner does.
func ownerLoad(t *testing.T, s *FileStore, key string) (Entry, bool, error) {
	t.Helper()
	c := mustAcquire(t, s, key)
	defer s.core.leave(c)
	var b observe.Batch
	defer b.Deliver()
	return s.core.load(&b, c)
}

func peekOf(t *testing.T, s *FileStore, key string) view {
	t.Helper()
	var b observe.Batch
	defer b.Deliver()
	v, err := s.core.peek(&b, key)
	if err != nil {
		t.Fatalf("peek = %v", err)
	}
	return v
}

func TestAClaimIsWrittenBeforeTheSendAndSettledAfter(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	made := mustCreate(t, s, "k", 0, rotatingRecord(t, "access-1", "refresh-1"))
	l := watchPhases(t, dir, "k")
	c, claim := mustClaim(t, s, "k")
	if claim.Usability != UsabilityRefreshing || claim.Revision != made.Revision+1 || claim.Binding != made.Binding || !claim.Token.Equal(made.Token) {
		t.Errorf("claim %+v, want the read record refreshing at revision %d", claim, made.Revision+1)
	}
	assertPhases(t, l, "claim")
	if e := mustLoad(t, s, "k"); !e.Record.Equal(&claim) {
		t.Error("the file does not hold the claim before the send")
	}
	if v := peekOf(t, s, "k"); !v.sending || v.owed || v.foreign {
		t.Errorf("peek during the send = %+v, want sending alone", v)
	}
	got, ok, err := owe(t, s, c, successorOf(&claim, "access-2", "refresh-2"))
	s.core.leave(c)
	if err != nil || !ok {
		t.Fatalf("owe = %v, %v", ok, err)
	}
	assertPhases(t, l, "claim", "settle")
	if got.Usability != UsabilityUnmarked || got.Binding != made.Binding || got.Revision != made.Revision+2 || got.Token.Reveal() != "access-2" {
		t.Errorf("settled %+v, want the successor unmarked at revision %d under binding %d", got, made.Revision+2, made.Binding)
	}
	if e := mustLoad(t, s, "k"); !e.Record.Equal(&got) {
		t.Error("the store does not hold the settled successor")
	}
	if v := peekOf(t, s, "k"); v.sending || v.owed {
		t.Errorf("peek after the settlement = %+v, want nothing held", v)
	}
}

func TestAFailedClaimSendsNothing(t *testing.T) {
	t.Run("published_nothing", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		made := mustCreate(t, s, "k", 0, rotatingRecord(t, "access-1", "refresh-1"))
		before := fileOf(t, dir)
		l := watchPhases(t, dir, "k")
		l.failNext("claim", refused)
		c := mustAcquire(t, s, "k")
		var b observe.Batch
		if _, ok, err := s.core.claim(&b, c, &made); !errors.Is(err, ErrStorageFailed) || ok {
			t.Errorf("claim = %v, %v, want ErrStorageFailed", ok, err)
		}
		if _, _, err := owe(t, s, c, markedOf(&made, UsabilityUnmarked)); !errors.Is(err, ErrRecordInvalid) {
			t.Errorf("owe after a failed claim = %v, want ErrRecordInvalid: nothing is in flight", err)
		}
		s.core.leave(c)
		assertUnchanged(t, dir, before)
		if v := peekOf(t, s, "k"); v.sending || v.owed || !v.entry.Record.Equal(&made) {
			t.Errorf("peek = %+v, want the record unchanged and nothing held", v)
		}
	})
	for _, lands := range []bool{true, false} {
		name := map[bool]string{true: "not_acknowledged_and_landed", false: "not_acknowledged_and_lost"}[lands]
		t.Run(name, func(t *testing.T) {
			dir := storeDir(t)
			s := openStore(t, dir)
			made := mustCreate(t, s, "k", 0, rotatingRecord(t, "access-1", "refresh-1"))
			l := watchPhases(t, dir, "k")
			l.failNext("claim", renameUnknown(lands))
			c := mustAcquire(t, s, "k")
			var b observe.Batch
			if _, _, err := s.core.claim(&b, c, &made); !errors.Is(err, ErrNotAcknowledged) {
				t.Errorf("claim = %v, want ErrNotAcknowledged", err)
			}
			s.core.leave(c)
			if v := peekOf(t, s, "k"); !v.owed || v.sending {
				t.Errorf("peek = %+v, want the release owed", v)
			}
			e, _, err := ownerLoad(t, s, "k")
			if err != nil || e.Record.Usability != UsabilityUnmarked || !e.Record.Token.Equal(made.Token) {
				t.Fatalf("the next owner's load = %+v, %v, want the record unmarked", e.Record, err)
			}
			if lands {
				assertPhases(t, l, "claim", "release")
				if e.Record.Revision != made.Revision+2 {
					t.Errorf("revision %d, want the release at %d", e.Record.Revision, made.Revision+2)
				}
			} else {
				assertPhases(t, l, "claim")
				if !e.Record.Equal(&made) {
					t.Error("a claim that never landed left another record")
				}
			}
		})
	}
	t.Run("over_plain_http", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		rec := rotatingRecord(t, "access-1", "refresh-1")
		rec.WebBaseURL = "http://gitea.lan"
		rec.Family = forgeapi.FamilyGitea
		made := mustCreate(t, s, "k", 0, rec)
		before := fileOf(t, dir)
		c := mustAcquire(t, s, "k")
		defer s.core.leave(c)
		var b observe.Batch
		_, ok, err := s.core.claim(&b, c, &made)
		var fe *forgeapi.Error
		if !errors.As(err, &fe) || fe.Code != forgeapi.CodePlaintextRefused || ok {
			t.Errorf("claim over http = %v, %v, want CodePlaintextRefused", ok, err)
		}
		assertUnchanged(t, dir, before)
	})
}

func TestAHeldPairIsStoredByTheNextCallFirst(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	mustCreate(t, s, "k", 0, rotatingRecord(t, "access-1", "refresh-1"))
	l := watchPhases(t, dir, "k")
	c, claim := mustClaim(t, s, "k")
	l.failNext("settle", refused)
	if _, ok, err := owe(t, s, c, successorOf(&claim, "access-2", "refresh-2")); !errors.Is(err, ErrStorageFailed) || ok {
		t.Errorf("owe = %v, %v, want ErrStorageFailed", ok, err)
	}
	s.core.leave(c)
	if v := peekOf(t, s, "k"); !v.owed || v.sending || v.foreign || !v.entry.Record.Equal(&claim) {
		t.Errorf("peek = %+v, want the claim stored and the pair held", v)
	}
	e, foreign, err := ownerLoad(t, s, "k")
	if err != nil || foreign || e.Record.Token.Reveal() != "access-2" || e.Record.Revision != claim.Revision+1 {
		t.Errorf("the next owner's load = %+v, %v, %v, want the held pair stored", e.Record, foreign, err)
	}
	assertPhases(t, l, "claim", "settle", "settle")
	if v := peekOf(t, s, "k"); v.owed {
		t.Error("the pair is still held after it was stored")
	}
}

func TestANotAcknowledgedSettleIsComparedByItsStampedRecord(t *testing.T) {
	for _, lands := range []bool{true, false} {
		name := map[bool]string{true: "landed", false: "lost"}[lands]
		t.Run(name, func(t *testing.T) {
			dir := storeDir(t)
			s, logged := warnings(t, dir)
			mustCreate(t, s, "k", 0, rotatingRecord(t, "access-1", "refresh-1"))
			l := watchPhases(t, dir, "k")
			c, claim := mustClaim(t, s, "k")
			l.failNext("settle", renameUnknown(lands))
			stamped, ok, err := owe(t, s, c, successorOf(&claim, "access-2", "refresh-2"))
			s.core.leave(c)
			if !errors.Is(err, ErrNotAcknowledged) || !ok || stamped.Revision != claim.Revision+1 {
				t.Fatalf("owe = %+v, %v, %v, want ErrNotAcknowledged with the stamped successor", stamped, ok, err)
			}
			e, _, err := ownerLoad(t, s, "k")
			if err != nil || !e.Record.Equal(&stamped) {
				t.Errorf("the next owner's load = %+v, %v, want the stamped successor", e.Record, err)
			}
			if line := logged.String(); strings.Contains(line, "dropped") {
				t.Errorf("the landed successor was read as superseded: %s", line)
			}
			want := []string{"claim", "settle"}
			if !lands {
				want = append(want, "settle")
			}
			assertPhases(t, l, want...)
		})
	}
}

// warnings opens a store in dir whose log lines land in the answered
// buffer.
func warnings(t *testing.T, dir string) (*FileStore, *syncBuffer) {
	t.Helper()
	var buf syncBuffer
	return openStore(t, dir, WithLogger(slog.New(slog.NewTextHandler(&buf, nil)))), &buf
}

type syncBuffer struct {
	b  bytes.Buffer
	mu sync.Mutex
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func TestAReleaseThatComparesFalseHandsOutNoToken(t *testing.T) {
	supersede := map[string]func(t *testing.T, s *FileStore, claim *Record){
		"a_remove": func(t *testing.T, s *FileStore, claim *Record) {
			if ok, err := s.Remove("conn-7", *claim); err != nil || !ok {
				t.Fatalf("Setup: Remove = %v, %v", ok, err)
			}
		},
		"a_new_secret_replace": func(t *testing.T, s *FileStore, claim *Record) {
			next := rotatingRecord(t, "access-new", "refresh-new")
			if _, ok, err := s.Replace("conn-7", *claim, next); err != nil || !ok {
				t.Fatalf("Setup: Replace = %v, %v", ok, err)
			}
		},
	}
	verdicts := map[string]func(claim *Record) Record{
		"release": func(claim *Record) Record { return markedOf(claim, UsabilityUnmarked) },
		"settle":  func(claim *Record) Record { return successorOf(claim, "access-2", "refresh-2") },
		"mark":    func(claim *Record) Record { return markedOf(claim, UsabilitySpent) },
	}
	for name, change := range supersede {
		for verdict, next := range verdicts {
			t.Run(name+"_before_the_"+verdict, func(t *testing.T) {
				dir := storeDir(t)
				s, logged := warnings(t, dir)
				made := mustCreate(t, s, "conn-7", 0, rotatingRecord(t, "access-1", "refresh-1"))
				c, claim := mustClaim(t, s, "conn-7")
				change(t, s, &claim)
				stored := mustLoad(t, s, "conn-7")
				got, ok, err := owe(t, s, c, next(&claim))
				s.core.leave(c)
				if err != nil || ok || !got.Token.IsZero() || !got.RefreshToken.IsZero() {
					t.Errorf("owe = %+v, %v, %v, want false and no token", got, ok, err)
				}
				if e := mustLoad(t, s, "conn-7"); !e.Record.Equal(&stored.Record) || e.Present != stored.Present {
					t.Error("the superseding write did not survive the custody's write")
				}
				if e, _, err := ownerLoad(t, s, "conn-7"); err != nil || e.Present && e.Record.Binding == made.Binding {
					t.Errorf("the next owner's load = %+v, %v, want the replacement or nothing", e.Record, err)
				}
				line := logged.String()
				for _, secret := range []string{"access-1", "refresh-1", "access-2", "refresh-2", "conn-7"} {
					if strings.Contains(line, secret) {
						t.Errorf("the log names %q: %s", secret, line)
					}
				}
				wantDrop := verdict == "settle"
				if got := strings.Contains(line, "refreshed credential dropped") && strings.Contains(line, "instance=https://github.com") && strings.Contains(line, "family=github"); got != wantDrop {
					t.Errorf("the dropped-pair line logged %t, want %t: %s", got, wantDrop, line)
				}
			})
		}
	}
}

func TestAnInconclusiveReleaseIsOwed(t *testing.T) {
	failures := map[string]func(publishFunc) publishFunc{
		"published_nothing":           refused,
		"not_acknowledged_and_landed": renameUnknown(true),
		"not_acknowledged_and_lost":   renameUnknown(false),
	}
	for name, failure := range failures {
		for _, removed := range []bool{true, false} {
			t.Run(name+map[bool]string{true: "_then_a_remove", false: ""}[removed], func(t *testing.T) {
				dir := storeDir(t)
				s := openStore(t, dir)
				made := mustCreate(t, s, "k", 0, rotatingRecord(t, "access-1", "refresh-1"))
				l := watchPhases(t, dir, "k")
				c, claim := mustClaim(t, s, "k")
				l.failNext("release", failure)
				got, _, err := owe(t, s, c, markedOf(&claim, UsabilityUnmarked))
				s.core.leave(c)
				if err == nil {
					t.Fatalf("owe = %+v, want the failure", got)
				}
				if v := peekOf(t, s, "k"); !v.owed {
					t.Errorf("peek = %+v, want the release owed", v)
				}
				if removed {
					done := make(chan error, 1)
					go func() {
						e, err := s.Load("k")
						if err == nil {
							_, err = s.Remove("k", e.Record)
						}
						done <- err
					}()
					if err := <-done; err != nil {
						t.Fatalf("Setup: the second goroutine's Remove = %v", err)
					}
				}
				e, _, err := ownerLoad(t, s, "k")
				switch {
				case err != nil:
					t.Errorf("the next owner's load = %v", err)
				case removed && e.Present:
					t.Errorf("the next owner's load = %+v, want the key absent", e.Record)
				case !removed && (e.Record.Usability != UsabilityUnmarked || e.Record.Revision != made.Revision+2 || !e.Record.Token.Equal(made.Token)):
					t.Errorf("the next owner's load = %+v, want the committed release", e.Record)
				}
			})
		}
	}
}

func TestARetainedSecretReplaceOverAClaimIsRefreshInFlight(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	mustCreate(t, s, "k", 0, rotatingRecord(t, "access-1", "refresh-1"))
	other := mustCreate(t, s, "other", 0, storeRecord(t, "other-token"))
	l := watchPhases(t, dir, "k")
	c, claim := mustClaim(t, s, "k")
	defer s.core.leave(c)
	before := fileOf(t, dir)
	settings := codecSettings(t, `{"slot":2}`)
	builds := map[string]func() Record{
		"copying_the_claims_mark": func() Record {
			next := claim
			next.Settings = settings
			return next
		},
		"unmarked": func() Record {
			next := claim
			next.Settings, next.Usability = settings, UsabilityUnmarked
			return next
		},
		"under_a_new_binding": func() Record {
			next := claim
			next.Settings, next.Binding = settings, 0
			return next
		},
		"keeping_the_refresh_token_alone": func() Record {
			next := claim
			next.Token, next.Binding = masked.NewSecret("access-other"), 0
			return next
		},
	}
	for name, build := range builds {
		t.Run(name, func(t *testing.T) {
			if _, ok, err := s.Replace("k", claim, build()); !errors.Is(err, ErrRefreshInFlight) || ok {
				t.Errorf("Replace = %v, %v, want ErrRefreshInFlight", ok, err)
			}
		})
	}
	t.Run("a_foreign_binding_first", func(t *testing.T) {
		next := builds["copying_the_claims_mark"]()
		next.Binding = other.Binding
		if _, ok, err := s.Replace("k", claim, next); !errors.Is(err, ErrRecordInvalid) || ok {
			t.Errorf("Replace = %v, %v, want ErrRecordInvalid", ok, err)
		}
	})
	assertUnchanged(t, dir, before)
	assertPhases(t, l, "claim")
}

// inFlight is a refresh of key on another goroutine, as a source makes one:
// owner, read and claim, then an exchange that waits for answer.
type inFlight struct {
	answer chan func(claim *Record) Record
	done   chan inFlightResult
	claim  Record
}

type inFlightResult struct {
	err error
	rec Record
	ok  bool
}

func startRefresh(t *testing.T, s *FileStore, key string) *inFlight {
	t.Helper()
	f := &inFlight{answer: make(chan func(*Record) Record), done: make(chan inFlightResult, 1)}
	claimed := make(chan error, 1)
	go func() {
		c, err := s.core.acquire(t.Context(), key)
		if err != nil {
			claimed <- err
			return
		}
		defer s.core.leave(c)
		var b observe.Batch
		defer b.Deliver()
		e, _, err := s.core.load(&b, c)
		if err == nil {
			f.claim, _, err = s.core.claim(&b, c, &e.Record)
		}
		claimed <- err
		if err != nil {
			return
		}
		next := (<-f.answer)(&f.claim)
		var r inFlightResult
		r.rec, r.ok, r.err = s.core.owe(&b, c, &next)
		f.done <- r
	}()
	if err := <-claimed; err != nil {
		t.Fatalf("Setup: the refresh's claim = %v", err)
	}
	return f
}

// settle answers the exchange with the successor and waits for its write.
func (f *inFlight) settle(t *testing.T) inFlightResult {
	t.Helper()
	f.answer <- func(claim *Record) Record { return successorOf(claim, "access-2", "refresh-2") }
	return <-f.done
}

func TestAwaitRefreshReturnsAfterTheSettlement(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	mustCreate(t, s, "k", 0, rotatingRecord(t, "access-1", "refresh-1"))
	f := startRefresh(t, s, "k")
	save := func(prev Record) (Record, bool, error) {
		next := prev
		next.Settings = codecSettings(t, `{"slot":2}`)
		return s.Replace("k", prev, next)
	}
	if _, _, err := save(mustLoad(t, s, "k").Record); !errors.Is(err, ErrRefreshInFlight) {
		t.Fatalf("the save during the refresh = %v, want ErrRefreshInFlight", err)
	}
	short, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := s.AwaitRefresh(short, "k"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("AwaitRefresh bounded below the refresh = %v, want its context's error", err)
	}
	awaited := make(chan error, 1)
	go func() { awaited <- s.AwaitRefresh(t.Context(), "k") }()
	if r := f.settle(t); r.err != nil || !r.ok {
		t.Fatalf("the refresh's settlement = %v, %v", r.ok, r.err)
	}
	if err := <-awaited; err != nil {
		t.Fatalf("AwaitRefresh = %v", err)
	}
	reloaded := mustLoad(t, s, "k").Record
	if reloaded.Token.Reveal() != "access-2" || reloaded.Usability != UsabilityUnmarked {
		t.Fatalf("the reloaded record %+v, want the successor", reloaded)
	}
	got, ok, err := save(reloaded)
	if err != nil || !ok || got.Token.Reveal() != "access-2" || got.RefreshToken.Reveal() != "refresh-2" {
		t.Errorf("the save again = %+v, %v, %v, want it committed with the new pair kept", got, ok, err)
	}
	if err := s.AwaitRefresh(t.Context(), "absent"); err != nil {
		t.Errorf("AwaitRefresh of a key holding nothing = %v", err)
	}
	if err := s.AwaitRefresh(t.Context(), ""); !errors.Is(err, ErrRecordInvalid) {
		t.Errorf("AwaitRefresh of an invalid key = %v, want ErrRecordInvalid", err)
	}
}

// endedClaim leaves in dir a claim of a writer that has ended: one that
// claimed key and closed without its outcome.
func endedClaim(t *testing.T, dir, key string) Record {
	t.Helper()
	w, err := OpenFileStore(dir, WithSealer(codecSealer()))
	if err != nil {
		t.Fatalf("Setup: OpenFileStore = %v", err)
	}
	mustCreate(t, w, key, 0, rotatingRecord(t, "access-1", "refresh-1"))
	c, claim := mustClaim(t, w, key)
	w.core.leave(c)
	closeStore(t, w)
	return claim
}

func TestAClaimNotInCustodyIsMarkedSpent(t *testing.T) {
	t.Run("by_the_owners_read", func(t *testing.T) {
		dir := storeDir(t)
		claim := endedClaim(t, dir, "k")
		var logged syncBuffer
		var outcomes []string
		s := openStore(t, dir, WithLogger(slog.New(slog.NewTextHandler(&logged, nil))), WithCounters(forgeapi.Counters{
			RefreshOutcome: func(family forgeapi.Family, state forgeapi.CredState) {
				outcomes = append(outcomes, family.String()+" "+state.String())
			},
		}))
		l := watchPhases(t, dir, "k")
		if v := peekOf(t, s, "k"); !v.foreign || v.owed || v.sending || !v.entry.Record.Equal(&claim) {
			t.Errorf("peek = %+v, want the ended writer's claim, foreign", v)
		}
		assertPhases(t, l)
		e, foreign, err := ownerLoad(t, s, "k")
		if err != nil || !foreign || e.Record.Usability != UsabilitySpent || e.Record.Revision != claim.Revision+1 {
			t.Errorf("the owner's load = %+v, %v, %v, want the claim marked spent", e.Record, foreign, err)
		}
		assertPhases(t, l, "mark")
		if line := logged.String(); !strings.Contains(line, "a refresh of an ended process may have been processed") || !strings.Contains(line, "state=reconnect_required") {
			t.Errorf("the log = %q, want the ended refresh's line", line)
		}
		if e, foreign, err := ownerLoad(t, s, "k"); err != nil || foreign || e.Record.Usability != UsabilitySpent {
			t.Errorf("a second load = %+v, %v, %v, want the spent record, nothing marked again", e.Record, foreign, err)
		}
		assertPhases(t, l, "mark")
		if want := []string{"github reconnect_required"}; !slices.Equal(outcomes, want) {
			t.Errorf("RefreshOutcome ran for %q, want %q", outcomes, want)
		}
	})
	t.Run("by_AwaitRefresh", func(t *testing.T) {
		dir := storeDir(t)
		endedClaim(t, dir, "k")
		s := openStore(t, dir)
		l := watchPhases(t, dir, "k")
		if err := s.AwaitRefresh(t.Context(), "k"); err != nil {
			t.Fatalf("AwaitRefresh = %v", err)
		}
		assertPhases(t, l, "mark")
		if e := mustLoad(t, s, "k"); e.Record.Usability != UsabilitySpent {
			t.Errorf("the record is %s, want spent", e.Record.Usability)
		}
	})
	t.Run("left_by_its_own_owner", func(t *testing.T) {
		dir := storeDir(t)
		s := openStore(t, dir)
		mustCreate(t, s, "k", 0, rotatingRecord(t, "access-1", "refresh-1"))
		l := watchPhases(t, dir, "k")
		c, _ := mustClaim(t, s, "k")
		s.core.leave(c)
		if v := peekOf(t, s, "k"); !v.owed || v.sending || v.foreign {
			t.Errorf("peek = %+v, want the spent mark owed", v)
		}
		if e, _, err := ownerLoad(t, s, "k"); err != nil || e.Record.Usability != UsabilitySpent {
			t.Errorf("the next owner's load = %+v, %v, want the claim marked spent", e.Record, err)
		}
		assertPhases(t, l, "claim", "mark")
	})
}

func TestACustodyWriteKeepsItsLineage(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	mustCreate(t, s, "k", 0, rotatingRecord(t, "access-1", "refresh-1"))
	other := mustCreate(t, s, "other", 0, storeRecord(t, "other-token"))
	c, claim := mustClaim(t, s, "k")
	defer s.core.leave(c)
	before := fileOf(t, dir)
	changes := map[string]func(*Record){
		"settings":     func(r *Record) { r.Settings = codecSettings(t, `{"slot":2}`) },
		"destination":  func(r *Record) { r.Destination = DestinationDigest{sum: [32]byte{2}} },
		"grant_digest": func(r *Record) { r.GrantDigest = [32]byte{2} },
		"family":       func(r *Record) { r.Family = forgeapi.FamilyGitLab },
		"web_base_url": func(r *Record) { r.WebBaseURL = "https://other.example" },
		"kind":         func(r *Record) { r.Kind = forgeapi.CredKindStatic },
		"client_id":    func(r *Record) { r.ClientID = "another" },
		"account":      func(r *Record) { r.Account = "another" },
		"binding":      func(r *Record) { r.Binding = other.Binding },
		"refreshing":   func(r *Record) { r.Usability = UsabilityRefreshing },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			next := successorOf(&claim, "access-2", "refresh-2")
			change(&next)
			if _, ok, err := owe(t, s, c, next); !errors.Is(err, ErrRecordInvalid) || ok {
				t.Errorf("owe changing %s = %v, %v, want ErrRecordInvalid", name, ok, err)
			}
		})
	}
	t.Run("a_successor_the_file_cannot_hold", func(t *testing.T) {
		next := successorOf(&claim, strings.Repeat("t", maxTokenBytes+1), "refresh-2")
		if _, ok, err := owe(t, s, c, next); !errors.Is(err, ErrRecordInvalid) || ok {
			t.Errorf("owe = %v, %v, want ErrRecordInvalid", ok, err)
		}
		if v := peekOf(t, s, "k"); v.owed || !v.sending {
			t.Errorf("peek = %+v, want the claim still in flight, nothing owed", v)
		}
	})
	assertUnchanged(t, dir, before)
	next := successorOf(&claim, "access-2", "refresh-2")
	next.Scopes, next.IssuerCreated, next.RefreshExpiry = []string{"api"}, next.Issued, next.Expiry.Add(time.Hour)
	if _, ok, err := owe(t, s, c, next); err != nil || !ok {
		t.Errorf("owe changing what a refresh changes = %v, %v, want it committed", ok, err)
	}
}

func TestAClaimOverAValueUnderNoKeyIsRefused(t *testing.T) {
	dir := storeDir(t)
	w, err := OpenFileStore(dir, WithSealer(codecSealer()))
	if err != nil {
		t.Fatalf("Setup: OpenFileStore = %v", err)
	}
	made := mustCreate(t, w, "k", 0, rotatingRecord(t, "access-1", "refresh-1"))
	closeStore(t, w)
	data := fileOf(t, dir)
	held := decoded(t, codecSealer(), data).records["k"].sealed[fieldRefreshToken]
	putFile(t, dir, edit(t, data, held, sealFor(t, sealed.NewEphemeral(), made.Family, made.WebBaseURL, fieldRefreshToken, "refresh-1")))
	s := openStore(t, dir)
	before := fileOf(t, dir)
	c := mustAcquire(t, s, "k")
	defer s.core.leave(c)
	var b observe.Batch
	e, _, err := s.core.load(&b, c)
	if err != nil || !e.Unopenable {
		t.Fatalf("Setup: load = %+v, %v, want the entry unopenable", e, err)
	}
	if _, ok, err := s.core.claim(&b, c, &e.Record); !errors.Is(err, ErrRecordInvalid) || ok {
		t.Errorf("claim = %v, %v, want ErrRecordInvalid", ok, err)
	}
	assertUnchanged(t, dir, before)
}

func TestThePublicWritesCannotForgeOrClearAMark(t *testing.T) {
	dir := storeDir(t)
	s := openStore(t, dir)
	mustCreate(t, s, "k", 0, rotatingRecord(t, "access-1", "refresh-1"))
	c, claim := mustClaim(t, s, "k")
	spent, _, err := owe(t, s, c, markedOf(&claim, UsabilitySpent))
	s.core.leave(c)
	if err != nil {
		t.Fatalf("Setup: the spent mark = %v", err)
	}
	before := fileOf(t, dir)
	refreshing := rotatingRecord(t, "access-x", "refresh-x")
	refreshing.Usability = UsabilityRefreshing
	if _, ok, err := s.Create("j", 0, refreshing); !errors.Is(err, ErrRecordInvalid) || ok {
		t.Errorf("Create marked refreshing = %v, %v, want ErrRecordInvalid", ok, err)
	}
	refreshing.Binding = 0
	if _, ok, err := s.Replace("k", spent, refreshing); !errors.Is(err, ErrRecordInvalid) || ok {
		t.Errorf("Replace marking refreshing = %v, %v, want ErrRecordInvalid", ok, err)
	}
	for name, binding := range map[string]uint64{"kept": spent.Binding, "new": 0} {
		t.Run("clearing_spent_under_a_"+name+"_binding", func(t *testing.T) {
			cleared := markedOf(&spent, UsabilityUnmarked)
			cleared.Binding = binding
			if _, ok, err := s.Replace("k", spent, cleared); !errors.Is(err, ErrRecordInvalid) || ok {
				t.Errorf("Replace = %v, %v, want ErrRecordInvalid", ok, err)
			}
		})
	}
	assertUnchanged(t, dir, before)
	fresh := rotatingRecord(t, "access-new", "refresh-new")
	got, ok, err := s.Replace("k", spent, fresh)
	if err != nil || !ok || got.Usability != UsabilityUnmarked || got.Binding == spent.Binding {
		t.Errorf("a new-secret Replace over the spent record = %+v, %v, %v, want it committed unmarked under a new binding", got, ok, err)
	}
}

// reserveFile opens a store on a file at seq 1 holding rotating records r0
// to r(n-1) and, where target is above 0, padding that leaves the file at
// most 16 bytes below target.
func reserveFile(t *testing.T, n, target int, edit func(*fileState)) (*FileStore, string) {
	t.Helper()
	st := &fileState{records: map[string]*row{}, absent: map[string]uint64{}, store: [storeIDBytes]byte{9}, seq: 1}
	for i := range n {
		rec := rotatingRecord(t, "access-1", "refresh-1")
		rec.Binding, rec.Revision, rec.SettingsRevision = uint64(i+1), 1, 1
		st.records[fmt.Sprintf("r%d", i)] = &row{rec: rec}
	}
	st.nextBinding = uint64(n + 1)
	if edit != nil {
		edit(st)
	}
	if target > 0 {
		fill(t, st, target)
	}
	dir := privateDir(t)
	putFile(t, dir, encoded(t, codecSealer(), st))
	return openStore(t, dir), dir
}

// fill adds padded records to st and one filler whose settings are sized so
// the file is at most 16 bytes below target.
func fill(t *testing.T, st *fileState, target int) {
	t.Helper()
	s := codecSealer()
	add := func(key string, pad int) {
		rec := storeRecord(t, "token")
		rec.Settings = codecSettings(t, `{"pad":"`+strings.Repeat("p", pad)+`"}`)
		rec.Binding, rec.Revision, rec.SettingsRevision = st.nextBinding, 1, 1
		st.nextBinding++
		st.records[key] = &row{rec: rec}
	}
	base := len(encoded(t, s, st))
	add("p000", 60<<10)
	one := len(encoded(t, s, st)) - base
	for i := 1; base+(i+1)*one <= target-1024; i++ {
		add(fmt.Sprintf("p%03d", i), 60<<10)
	}
	pad := 1
	add("zz", pad)
	for range 40 {
		gap := target - len(encoded(t, s, st))
		if gap >= 0 && gap <= 16 {
			return
		}
		pad = max(1, pad+gap*3/4)
		st.nextBinding--
		delete(st.records, "zz")
		add("zz", pad)
	}
	t.Fatalf("Setup: the file did not reach %d bytes", target)
}

// growthOf is what a claim's owed write may add over the claim of a record
// rotatingRecord built, by the bound of each member the write may change:
// both tokens sealed at 8192 bytes, 4096 one-byte scopes, the four times at
// 30 characters with the two it lacks added, and reconnect_required in
// place of refreshing.
func growthOf() int {
	tokens := 2*sealed.AtRestLen(maxTokenBytes) - sealed.AtRestLen(len("access-1")) - sealed.AtRestLen(len("refresh-1"))
	scopes := (2 + 4096*3 + 4095) - len(`["repo"]`)
	times := 2*(30-len("2026-01-02T03:04:05Z")) + 2*len(`,"issuer_created":"9999-12-31T23:59:59.999999999Z"`)
	return tokens + scopes + times + len("reconnect_required") - len("refreshing")
}

// claimGrowth is what a claim itself adds to its record.
const claimGrowth = len(`,"usability":"refreshing"`)

func claimOf(t *testing.T, s *FileStore, key string) (*custody, Record, bool, error) {
	t.Helper()
	c := mustAcquire(t, s, key)
	var b observe.Batch
	defer b.Deliver()
	e, _, err := s.core.load(&b, c)
	if err != nil {
		t.Fatalf("Setup: load = %v", err)
	}
	claim, ok, err := s.core.claim(&b, c, &e.Record)
	return c, claim, ok, err
}

// largestSuccessor is the largest pair a refresh of claim may store.
func largestSuccessor(claim *Record) Record {
	next := successorOf(claim, strings.Repeat("~", maxTokenBytes), strings.Repeat(`\`, maxTokenBytes))
	next.Scopes = slices.Repeat([]string{"s"}, maxScopeBytes)
	latest := time.Date(9999, 12, 31, 23, 59, 59, 999_999_999, time.UTC)
	next.Issued, next.IssuerCreated, next.Expiry, next.RefreshExpiry = latest, latest, latest, latest
	return next
}

func TestTheClaimReserveCountsEveryClaim(t *testing.T) {
	t.Run("the_sequence_of_an_unrelated_write", func(t *testing.T) {
		s, _ := reserveFile(t, 1, 0, func(st *fileState) { st.seq = maxSafeInteger - 2 })
		c, claim, ok, err := claimOf(t, s, "r0")
		defer s.core.leave(c)
		if err != nil || !ok || s.Mark().Seq != maxSafeInteger-1 {
			t.Fatalf("claim = %v, %v at seq %d, want it committed at 2^53-2", ok, err, s.Mark().Seq)
		}
		if err := createOne(t, s); !errors.Is(err, ErrStoreExhausted) {
			t.Errorf("an unrelated Create = %v, want ErrStoreExhausted", err)
		}
		if _, ok, err := owe(t, s, c, successorOf(&claim, "access-2", "refresh-2")); err != nil || !ok || s.Mark().Seq != maxSafeInteger {
			t.Errorf("the settlement = %v, %v at seq %d, want it committed at 2^53-1", ok, err, s.Mark().Seq)
		}
	})
	t.Run("the_sequence_of_a_second_claim", func(t *testing.T) {
		s, dir := reserveFile(t, 2, 0, func(st *fileState) { st.seq = maxSafeInteger - 3 })
		c, _, ok, err := claimOf(t, s, "r0")
		defer s.core.leave(c)
		if err != nil || !ok {
			t.Fatalf("Setup: the first claim = %v, %v", ok, err)
		}
		before := fileOf(t, dir)
		c1, _, ok, err := claimOf(t, s, "r1")
		defer s.core.leave(c1)
		if !errors.Is(err, ErrStoreExhausted) || ok {
			t.Errorf("a second claim = %v, %v, want ErrStoreExhausted", ok, err)
		}
		assertUnchanged(t, dir, before)
	})
	for _, c := range []struct {
		name     string
		revision uint64
		claims   bool
	}{{"a_revision_with_room_for_both", maxSafeInteger - 2, true}, {"a_revision_without", maxSafeInteger - 1, false}} {
		t.Run(c.name, func(t *testing.T) {
			s, dir := reserveFile(t, 1, 0, func(st *fileState) { st.records["r0"].rec.Revision = c.revision })
			before := fileOf(t, dir)
			cu, claim, ok, err := claimOf(t, s, "r0")
			defer s.core.leave(cu)
			if !c.claims {
				if !errors.Is(err, ErrStoreExhausted) || ok {
					t.Errorf("claim = %v, %v, want ErrStoreExhausted", ok, err)
				}
				assertUnchanged(t, dir, before)
				return
			}
			if err != nil || !ok {
				t.Fatalf("claim = %v, %v", ok, err)
			}
			if got, ok, err := owe(t, s, cu, successorOf(&claim, "access-2", "refresh-2")); err != nil || !ok || got.Revision != maxSafeInteger {
				t.Errorf("the settlement = %d, %v, %v, want revision 2^53-1", got.Revision, ok, err)
			}
		})
	}
	needed := claimGrowth + growthOf()
	t.Run("a_claim_whose_successor_passes_the_hard_cap", func(t *testing.T) {
		s, dir := reserveFile(t, 1, maxFileBytes-needed+40, nil)
		before := fileOf(t, dir)
		c, _, ok, err := claimOf(t, s, "r0")
		defer s.core.leave(c)
		if !errors.Is(err, ErrStoreFull) || ok {
			t.Errorf("claim = %v, %v, want ErrStoreFull", ok, err)
		}
		assertUnchanged(t, dir, before)
	})
	t.Run("a_claim_whose_largest_successor_fits", func(t *testing.T) {
		s, _ := reserveFile(t, 1, maxFileBytes-needed, nil)
		c, claim, ok, err := claimOf(t, s, "r0")
		defer s.core.leave(c)
		if err != nil || !ok {
			t.Fatalf("claim = %v, %v, want it committed", ok, err)
		}
		if _, ok, err := owe(t, s, c, largestSuccessor(&claim)); err != nil || !ok {
			t.Errorf("the largest successor = %v, %v, want it committed", ok, err)
		}
	})
	t.Run("a_second_claim_counts_the_first", func(t *testing.T) {
		s, dir := reserveFile(t, 2, maxFileBytes-2*needed+40, nil)
		c, claim, ok, err := claimOf(t, s, "r0")
		defer s.core.leave(c)
		if err != nil || !ok {
			t.Fatalf("Setup: the first claim = %v, %v", ok, err)
		}
		before := fileOf(t, dir)
		c1, _, ok, err := claimOf(t, s, "r1")
		defer s.core.leave(c1)
		if !errors.Is(err, ErrStoreFull) || ok {
			t.Errorf("the second claim = %v, %v, want ErrStoreFull", ok, err)
		}
		assertUnchanged(t, dir, before)
		if _, ok, err := owe(t, s, c, largestSuccessor(&claim)); err != nil || !ok {
			t.Errorf("the first claim's largest successor = %v, %v, want it committed", ok, err)
		}
	})
	t.Run("a_public_create_under_another_claims_reserve", func(t *testing.T) {
		probe := &fileState{records: map[string]*row{}, absent: map[string]uint64{}, store: [storeIDBytes]byte{9}, seq: 1, nextBinding: 1}
		empty := len(encoded(t, codecSealer(), probe))
		rec := storeRecord(t, "token")
		rec.Binding, rec.Revision, rec.SettingsRevision = 1, 1, 1
		probe.records["new"], probe.nextBinding = &row{rec: rec}, 2
		created := len(encoded(t, codecSealer(), probe)) - empty
		s, _ := reserveFile(t, 1, publicFileBytes-claimGrowth-created-growthOf()/2, nil)
		c, claim, ok, err := claimOf(t, s, "r0")
		defer s.core.leave(c)
		if err != nil || !ok {
			t.Fatalf("Setup: claim = %v, %v", ok, err)
		}
		if err := createOne(t, s); !errors.Is(err, ErrStoreFull) {
			t.Errorf("Create inside the claim's reserve = %v, want ErrStoreFull", err)
		}
		if _, ok, err := owe(t, s, c, markedOf(&claim, UsabilityUnmarked)); err != nil || !ok {
			t.Fatalf("Setup: the release = %v, %v", ok, err)
		}
		if err := createOne(t, s); err != nil {
			t.Errorf("Create once the claim was released = %v, want it committed", err)
		}
	})
}
