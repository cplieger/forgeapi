package transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/callmark"
	"github.com/cplieger/forgeapi/v3/internal/limits"
)

// ledgerGovernor is a GitHub governor under reserve on clock, with no parent.
func ledgerGovernor(clock *fakeClock, reserve int) *governor {
	return newGovernor(&Settings{MutationReserve: reserve}, &Counters{}, ProductGitHub, clock.read, nil)
}

// answered is a settlement reading remaining of the core pool, its window
// ending at reset.
func answered(remaining int, reset time.Time) settlement {
	return settlement{
		name: "core", wrote: true, answered: true,
		reading: limits.Reading{Remaining: remaining, Limit: 5000, Reset: reset.Unix(), Known: true},
	}
}

func mustTake(t *testing.T, g *governor, units, floor int) *reservation {
	t.Helper()
	res, held, ok := g.take("ListRepos", "core", units, floor)
	if !ok {
		t.Fatalf("Setup: admission held on %s at %d, want it admitted", held.name, held.remaining)
	}
	return res
}

func coreRemaining(g *governor) int {
	for _, p := range g.state().Pools {
		if p.Name == "core" {
			return p.Remaining
		}
	}
	return budgetRemainingUnknown
}

// TestAdmissionReservesEachEstimateBeforeItSends holds admission to the whole
// estimate against the figure less every reservation (FA §4.5 "Admission
// reserves before it sends").
func TestAdmissionReservesEachEstimateBeforeItSends(t *testing.T) {
	clock := newFakeClock()
	reset := clock.read().Add(time.Hour)
	t.Run("two_reads_at_51_share_one_unit_above_the_reserve", func(t *testing.T) {
		g := ledgerGovernor(clock, 50)
		g.settle(mustTake(t, g, 1, 50), "ListRepos", "core", answered(51, reset))
		mustTake(t, g, 1, 50)
		if _, held, ok := g.take("ListRepos", "core", 1, 50); ok || held.name != "core" {
			t.Errorf("a second read at 51 with one unit reserved = admitted %v on %q, want it held on core", ok, held.name)
		}
	})
	t.Run("a_three_point_document_is_held_at_one", func(t *testing.T) {
		g := ledgerGovernor(clock, 50)
		g.settle(mustTake(t, g, 1, 0), "ListRepos", "core", answered(1, reset))
		if _, _, ok := g.take("ListRepos", "core", 3, 0); ok {
			t.Error("a 3-point attempt at 1 remaining above zero = admitted, want it held")
		}
		if _, _, ok := g.take("ListRepos", "core", 1, 0); !ok {
			t.Error("a 1-point attempt at 1 remaining above zero = held, want it admitted")
		}
	})
	t.Run("a_released_reservation_spends_nothing", func(t *testing.T) {
		g := ledgerGovernor(clock, 50)
		g.settle(mustTake(t, g, 1, 50), "ListRepos", "core", answered(51, reset))
		g.release(mustTake(t, g, 1, 50))
		g.settle(mustTake(t, g, 1, 50), "ListRepos", "core", settlement{})
		if _, _, ok := g.take("ListRepos", "core", 1, 50); !ok {
			t.Error("a read at 51 after a refused and an unsent attempt = held, want it admitted: neither left")
		}
	})
}

// TestAFigureCountsEverySpendSettledAfterItsAttemptWasAdmitted holds a
// figure to its send watermark: spend settled after its attempt was admitted
// counts against it however late it arrives, and an attempt in flight at
// that watermark counts against it once settled, so a unit may count twice
// and never not at all.
func TestAFigureCountsEverySpendSettledAfterItsAttemptWasAdmitted(t *testing.T) {
	clock := newFakeClock()
	reset := clock.read().Add(time.Hour)
	g := ledgerGovernor(clock, 0)
	g.settle(mustTake(t, g, 1, 0), "ListRepos", "core", answered(60, reset))
	late := mustTake(t, g, 1, 0)
	early := mustTake(t, g, 1, 0)
	g.settle(early, "ListRepos", "core", answered(58, reset))
	g.settle(late, "ListRepos", "core", answered(59, reset))
	if got := coreRemaining(g); got != 57 {
		t.Errorf("core = %d, want 57: 58 less the unit in flight when its request left, below 59 less the unit settled after", got)
	}
	first, second := mustTake(t, g, 1, 0), mustTake(t, g, 1, 0)
	g.settle(first, "ListRepos", "core", answered(56, reset))
	g.settle(second, "ListRepos", "core", answered(55, reset))
	if got := coreRemaining(g); got != 54 {
		t.Errorf("core after two reads in flight answered 56 then 55 = %d, want 54: the 55 is stamped before the first settled", got)
	}
	older := mustTake(t, g, 1, 0)
	g.settle(mustTake(t, g, 1, 0), "ListRepos", "core", answered(52, reset))
	g.settle(older, "ListRepos", "core", answered(53, reset))
	if got := coreRemaining(g); got != 51 {
		t.Errorf("core after an older attempt's figure of 53 arrived late = %d, want 51: 52 less the older unit in flight when its request left, never raised by the late 53", got)
	}
}

// TestALostAttemptStaysSpentAndSerializesItsPool holds a request that left
// with no answer to its estimate, kept through GitHub's hour, with its pool
// admitting one attempt at a time until a later figure.
func TestALostAttemptStaysSpentAndSerializesItsPool(t *testing.T) {
	clock := newFakeClock()
	reset := clock.read().Add(time.Minute)
	g := ledgerGovernor(clock, 0)
	g.settle(mustTake(t, g, 1, 0), "ListRepos", "core", answered(100, reset))
	g.settle(mustTake(t, g, 3, 0), "ListRepos", "core", settlement{wrote: true})
	if got := coreRemaining(g); got != 97 {
		t.Errorf("core after a lost 3-point attempt = %d, want 97", got)
	}
	first := mustTake(t, g, 1, 0)
	if _, _, ok := g.take("ListRepos", "core", 1, 0); ok {
		t.Error("a second attempt beside one in flight after the lost one = admitted, want it held until a later figure")
	}
	g.settle(first, "ListRepos", "core", answered(99, reset))
	if got := coreRemaining(g); got != 96 {
		t.Errorf("core after a later figure of 99 = %d, want 96: no figure clears the lost estimate", got)
	}
	mustTake(t, g, 1, 0)
	if _, _, ok := g.take("ListRepos", "core", 1, 0); !ok {
		t.Error("a second attempt beside one in flight after a later figure = held, want it admitted")
	}
	clock.advance(2 * time.Minute)
	g.settle(mustTake(t, g, 1, 0), "ListRepos", "core", answered(5000, clock.read().Add(time.Hour)))
	if got := coreRemaining(g); got != 4997 {
		t.Errorf("core in the next window = %d, want 4997: GitHub bills a lost attempt within the hour", got)
	}
	clock.advance(time.Hour)
	g.settle(mustTake(t, g, 1, 0), "ListRepos", "core", answered(4990, clock.read().Add(time.Hour)))
	if got := coreRemaining(g); got != 4990 {
		t.Errorf("core an hour after the lost attempt = %d, want 4990", got)
	}
}

// TestTwoConcurrentReadsAt51SendOne holds the reservation across the wire:
// with core at 51 and the reserve at 50, a read in flight holds the one unit
// above the reserve, so a second read is deferred until the reset.
func TestTwoConcurrentReadsAt51SendOne(t *testing.T) {
	arrived, release := make(chan struct{}), make(chan struct{})
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 2 {
			arrived <- struct{}{}
			<-release
		}
		w.Header().Set("Content-Type", "application/json")
		setPool(w.Header(), "core", "51", "5000", time.Now().Add(time.Hour))
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, pooledOptions(), withMutationReserve(50))
	if err := readOp(t, c, "ListRepos", "/x"); err != nil {
		t.Fatalf("Setup: the first read = %v, want nil", err)
	}
	done := make(chan error, 1)
	go func() { done <- readOp(t, c, "ListRepos", "/x") }()
	<-arrived
	var fe *Failure
	if err := readOp(t, c, "ListRepos", "/x"); !IsDeferred(err) || !asError(err, &fe) {
		t.Errorf("a read at 51 beside one in flight = %v, want the deferral", err)
	} else if fe.RetryAfter <= 0 || fe.RetryAfter > time.Hour {
		t.Errorf("the deferral's RetryAfter = %v, want the wait to core's reset, within the hour", fe.RetryAfter)
	}
	close(release)
	if err := <-done; err != nil {
		t.Errorf("the read in flight = %v, want nil", err)
	}
	if got := n.Load(); got != 2 {
		t.Errorf("the instance saw %d request(s), want 2", got)
	}
}

// TestARefusedAttemptGivesItsAllowanceBack holds Before's refusal to an
// attempt that never left: the action's one read past the reserve is given
// back, so the action's next read still passes.
func TestARefusedAttemptGivesItsAllowanceBack(t *testing.T) {
	var refused atomic.Bool
	hook := AttemptHook{Before: func(context.Context, Attempt) error {
		if refused.CompareAndSwap(false, true) {
			return errors.New("not now")
		}
		return nil
	}}
	c, sent := pooledConn(t, map[string][3]string{"/x": {"core", "10", "5000"}}, 50, nil, withAttemptHook(hook))
	refused.Store(true)
	if err := readOp(t, c, "ListRepos", "/x"); err != nil {
		t.Fatalf("Setup: the first read = %v, want nil", err)
	}
	refused.Store(false)
	ctx := callmark.WithPersonAction(t.Context(), 1)
	req := &Request{Op: "ListRepos", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/x"}
	if _, err := c.Do(Call(ctx, "ListRepos"), req); !IsRefused(err) {
		t.Fatalf("Setup: the refused read = %v, want the hook's refusal", err)
	}
	if _, err := c.Do(Call(ctx, "ListRepos"), req); err != nil {
		t.Errorf("the action's read after its first was refused = %v, want it sent on the allowance given back", err)
	}
	if got := sent("/x"); got != 2 {
		t.Errorf("the instance saw %d request(s), want 2", got)
	}
}

// TestASmallPoolKeepsHalfItsLimitBesideItsParent holds a pool too small to
// keep the client's reserve at half its own limit, whatever its parent has to
// spare: a burst pool of 100 under a reserve of 250 holds at 50.
func TestASmallPoolKeepsHalfItsLimitBesideItsParent(t *testing.T) {
	c, sent := pooledConn(t, map[string][3]string{
		"/user":     {"core", "1990", "2000"},
		"/projects": {"code_search", "51", "100"},
		"/narrow":   {"search", "50", "100"},
	}, 250, apiParent)
	if err := readOp(t, c, "Whoami", "/user"); err != nil {
		t.Fatalf("Setup: Whoami = %v, want nil", err)
	}
	if err := readOp(t, c, "ListRepos", "/projects"); err != nil {
		t.Fatalf("Setup: the first ListRepos = %v, want nil", err)
	}
	if err := readOp(t, c, "ListRepos", "/projects"); err != nil {
		t.Errorf("ListRepos with its pool of 100 at 51 = %v, want it sent: one unit leaves 50, half its limit", err)
	}
	if err := readOp(t, c, "ListPRs", "/narrow"); err != nil {
		t.Fatalf("Setup: the first ListPRs = %v, want nil", err)
	}
	if err := readOp(t, c, "ListPRs", "/narrow"); !IsDeferred(err) {
		t.Errorf("ListPRs with its pool of 100 at 50 under a reserve of 250 = %v, want the deferral at half its limit", err)
	}
	if got := sent("/projects") + sent("/narrow"); got != 3 {
		t.Errorf("the instance saw %d listing request(s), want 3", got)
	}
}
