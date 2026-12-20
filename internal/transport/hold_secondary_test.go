package transport

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/limits"
)

func secondaryOn(pool string, wait time.Duration) settlement {
	return settlement{
		name: pool, wrote: true, answered: true,
		reading: limits.Reading{Remaining: limits.RemainingUnknown, RetryAfter: wait, Limited: true, Secondary: true},
	}
}

// spentTo is a primary limit at zero until reset, answered on pool, or
// naming no pool where pool is empty.
func spentTo(pool string, reset time.Time) settlement {
	return settlement{
		name: pool, wrote: true, answered: true,
		reading: limits.Reading{Remaining: 0, Limit: 5000, Reset: reset.Unix(), Known: true, Limited: true},
	}
}

// inFlight admits one attempt on each of pools before any answer settles, as
// attempts already sent are.
func inFlight(t *testing.T, g *governor, pools ...string) []*reservation {
	t.Helper()
	out := make([]*reservation, len(pools))
	for i, p := range pools {
		res, held, ok := g.take(p, 1, 0)
		if !ok {
			t.Fatalf("Setup: an attempt on %s = held on %q, want it admitted", p, held.name)
		}
		out[i] = res
	}
	return out
}

// heldOn is the hold an attempt on pool meets, and false where it is admitted.
func heldOn(g *governor, pool string) (heldPool, bool) {
	res, held, ok := g.take(pool, 1, 0)
	if ok {
		g.release(res)
	}
	return held, !ok
}

// TestAHoldIsSecondaryExactlyWhenASecondaryLimitSetItsEnd holds the rule:
// a held attempt reads secondary when the hold whose end it reads was set to
// that end by a secondary limit, and never otherwise.
func TestAHoldIsSecondaryExactlyWhenASecondaryLimitSetItsEnd(t *testing.T) {
	t.Run("a_secondary_limit_holds_every_pool_as_secondary", func(t *testing.T) {
		clock := newFakeClock()
		g := ledgerGovernor(clock, 50)
		rs := inFlight(t, g, "core")
		g.settle(rs[0], "ListRepos", "core", secondaryOn("core", 90*time.Second))
		held, ok := heldOn(g, "graphql")
		if !ok || !held.secondary || held.until.Sub(clock.read()) != 90*time.Second {
			t.Errorf("graphql after core's secondary limit = held %t until +%v, secondary %t, want held 90s, secondary", ok, held.until.Sub(clock.read()), held.secondary)
		}
	})
	t.Run("a_pools_own_later_hold_is_not_secondary", func(t *testing.T) {
		clock := newFakeClock()
		g := ledgerGovernor(clock, 50)
		rs := inFlight(t, g, "core", "graphql")
		g.settle(rs[0], "ListRepos", "core", spentTo("core", clock.read().Add(10*time.Minute)))
		g.settle(rs[1], "ListMyPRs", "graphql", secondaryOn("graphql", time.Minute))
		if held, ok := heldOn(g, "core"); !ok || held.secondary || held.until.Sub(clock.read()) != 10*time.Minute {
			t.Errorf("core, whose own hold outlasts the secondary one = held %t until +%v, secondary %t, want its own 10m, not secondary", ok, held.until.Sub(clock.read()), held.secondary)
		}
		if held, ok := heldOn(g, "search"); !ok || !held.secondary || held.until.Sub(clock.read()) != time.Minute {
			t.Errorf("search, held by the secondary limit alone = held %t until +%v, secondary %t, want 1m, secondary", ok, held.until.Sub(clock.read()), held.secondary)
		}
	})
	t.Run("a_tie_with_the_pools_own_end_reads_the_pools_own", func(t *testing.T) {
		clock := newFakeClock()
		g := ledgerGovernor(clock, 50)
		reset := clock.read().Add(10 * time.Minute)
		rs := inFlight(t, g, "core", "core")
		g.settle(rs[0], "ListRepos", "core", spentTo("core", reset))
		secondary := spentTo("core", reset)
		secondary.reading.Secondary = true
		g.settle(rs[1], "ListRepos", "core", secondary)
		if held, ok := heldOn(g, "core"); !ok || held.secondary || !held.until.Equal(reset) {
			t.Errorf("core, its own end equal to the secondary one = held %t until %v, secondary %t, want its own end %v, not secondary", ok, held.until, held.secondary, reset)
		}
		if held, ok := heldOn(g, "graphql"); !ok || !held.secondary || !held.until.Equal(reset) {
			t.Errorf("graphql = held %t until %v, secondary %t, want %v, secondary", ok, held.until, held.secondary, reset)
		}
	})
	t.Run("the_every_pool_end_reads_the_cause_that_set_it", func(t *testing.T) {
		for _, tc := range []struct {
			name          string
			first, second func(clock *fakeClock) settlement
			end           time.Duration
			secondary     bool
		}{
			{"a_later_unnamed_limit_after_a_secondary", secondaryAfter(time.Minute), unnamedAfter(10 * time.Minute), 10 * time.Minute, false},
			{"a_later_secondary_after_an_unnamed_limit", unnamedAfter(time.Minute), secondaryAfter(10 * time.Minute), 10 * time.Minute, true},
			{"an_earlier_unnamed_limit_after_a_secondary", secondaryAfter(10 * time.Minute), unnamedAfter(time.Minute), 10 * time.Minute, true},
			{"an_earlier_secondary_after_an_unnamed_limit", unnamedAfter(10 * time.Minute), secondaryAfter(time.Minute), 10 * time.Minute, false},
			{"a_secondary_at_an_unnamed_limits_end", unnamedAfter(time.Minute), secondaryAfter(time.Minute), time.Minute, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				clock := newFakeClock()
				g := ledgerGovernor(clock, 50)
				rs := inFlight(t, g, "core", "core")
				g.settle(rs[0], "ListRepos", "core", tc.first(clock))
				g.settle(rs[1], "ListRepos", "core", tc.second(clock))
				if held, ok := heldOn(g, "graphql"); !ok || held.secondary != tc.secondary || held.until.Sub(clock.read()) != tc.end {
					t.Errorf("graphql = held %t until +%v, secondary %t, want +%v, secondary %t", ok, held.until.Sub(clock.read()), held.secondary, tc.end, tc.secondary)
				}
			})
		}
	})
	t.Run("a_joined_pending_accounts_hold_keeps_its_cause", func(t *testing.T) {
		for _, tc := range []struct {
			name           string
			known, pending func(clock *fakeClock) settlement
			end            time.Duration
			secondary      bool
		}{
			{"a_pending_secondary_hold", nil, secondaryAfter(time.Minute), time.Minute, true},
			{"a_known_later_unnamed_limit", unnamedAfter(10 * time.Minute), secondaryAfter(time.Minute), 10 * time.Minute, false},
			{"a_pending_later_secondary", unnamedAfter(time.Minute), secondaryAfter(10 * time.Minute), 10 * time.Minute, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				clock := newFakeClock()
				reg, q := NewRegistry(), accountOf("https://host", 42)
				known := joinedGovernor(clock, 50, reg, q)
				if tc.known != nil {
					known.settle(inFlight(t, known, "core")[0], "ListRepos", "core", tc.known(clock))
				}
				pending := ledgerGovernor(clock, 50)
				pending.settle(inFlight(t, pending, "core")[0], "ListRepos", "core", tc.pending(clock))
				pending.join(q, reg.account(q))
				if held, ok := heldOn(known, "graphql"); !ok || held.secondary != tc.secondary || held.until.Sub(clock.read()) != tc.end {
					t.Errorf("the known client after the join = held %t until +%v, secondary %t, want +%v, secondary %t", ok, held.until.Sub(clock.read()), held.secondary, tc.end, tc.secondary)
				}
			})
		}
	})
	t.Run("a_reserve_hold_is_not_secondary", func(t *testing.T) {
		clock := newFakeClock()
		g := ledgerGovernor(clock, 50)
		g.settle(inFlight(t, g, "core")[0], "ListRepos", "core", answered(30, clock.read().Add(time.Hour)))
		if _, held, ok := g.take("core", 1, 50); ok || held.secondary || held.serial || !held.until.IsZero() {
			t.Errorf("a read at 30 under a reserve of 50 = admitted %t, %+v, want held at the reserve, not secondary", ok, held)
		}
	})
	t.Run("a_one_at_a_time_hold_is_serial_and_not_secondary", func(t *testing.T) {
		clock := newFakeClock()
		g := ledgerGovernor(clock, 50)
		g.settle(inFlight(t, g, "core")[0], "ListRepos", "core", answered(4000, clock.read().Add(time.Hour)))
		g.settle(inFlight(t, g, "core")[0], "ListRepos", "core", settlement{name: "core", wrote: true})
		inFlight(t, g, "core")
		if held, ok := heldOn(g, "core"); !ok || !held.serial || held.secondary {
			t.Errorf("a second attempt while one is in flight after an unanswered request = held %t, %+v, want held one at a time, not secondary", ok, held)
		}
	})
}

func secondaryAfter(wait time.Duration) func(*fakeClock) settlement {
	return func(*fakeClock) settlement { return secondaryOn("core", wait) }
}

func unnamedAfter(wait time.Duration) func(*fakeClock) settlement {
	return func(clock *fakeClock) settlement { return spentTo("", clock.read().Add(wait)) }
}

// TestADeferralNamesItsHoldsCause holds each held attempt's words and its
// Secondary fact: the reserve, a pool short of the estimate, the
// one-at-a-time hold and a stated hold, secondary only where a secondary
// limit set that hold's end.
func TestADeferralNamesItsHoldsCause(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("the instance was reached, want nothing sent")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	clock := newFakeClock()
	opts := pooledOptions()
	opts.Clock = clock.read
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, opts)
	end := clock.read().Add(time.Minute)
	const (
		reserveRead  = "this read was deferred: it would leave a rate-limit pool it draws on under its reserve"
		reserveWrite = "this write was deferred: outside a person's action, it would leave a rate-limit pool it draws on under its reserve"
		spent        = "this attempt was deferred: a rate-limit pool it draws on has less left than it needs"
		serial       = "this attempt was deferred: a rate-limit pool it draws on admits one attempt at a time after a request went unanswered"
		stated       = "this attempt was deferred: a rate limit an answer stated holds a pool it draws on"
	)
	for _, tc := range []struct {
		name      string
		words     string
		held      heldPool
		kind      ExchangeKind
		secondary bool
	}{
		{"a_read_at_the_reserve", reserveRead, heldPool{name: "core", remaining: 40}, ExchangeRead, false},
		{"a_write_at_the_reserve", reserveWrite, heldPool{name: "core", remaining: 40}, ExchangeWrite, false},
		{"a_pool_short_of_the_estimate", spent, heldPool{name: "core", spent: true}, ExchangeWrite, false},
		{"one_attempt_at_a_time", serial, heldPool{name: "core", remaining: 4000, serial: true}, ExchangeRead, false},
		{"one_attempt_at_a_time_for_a_persons_write", serial, heldPool{name: "core", remaining: 4000, serial: true, spent: true}, ExchangeWrite, false},
		{"a_stated_hold", stated, heldPool{name: "core", remaining: budgetRemainingUnknown, until: end, spent: true}, ExchangeRead, false},
		{"a_secondary_limits_hold", stated, heldPool{name: "core", remaining: budgetRemainingUnknown, until: end, spent: true, secondary: true}, ExchangeRead, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fe := c.deferred("ListRepos", tc.kind, &tc.held)
			if fe.Code != codes.ReserveHeld || fe.Kind != codes.KindDeferred || fe.Status != 0 {
				t.Errorf("the deferral = code %q kind %v status %d, want %q, deferred, no status", fe.Code, fe.Kind, fe.Status, codes.ReserveHeld)
			}
			if got, want := fe.Error(), "ListRepos: reserve_held: "+tc.words; got != want {
				t.Errorf("the deferral renders as %q, want %q", got, want)
			}
			if fe.Secondary != tc.secondary {
				t.Errorf("Secondary = %t, want %t", fe.Secondary, tc.secondary)
			}
			if !tc.held.until.IsZero() && (!fe.Reset.Equal(end) || fe.RetryAfter != time.Minute) {
				t.Errorf("a stated hold's deferral = Reset %v RetryAfter %v, want the hold's end %v and the minute to it", fe.Reset, fe.RetryAfter, end)
			}
		})
	}
}

// TestAHeldAttemptSaysASecondaryLimitSetItsHoldOverTheWire: after GitHub
// answers a secondary limit, the next read is deferred with Secondary and
// its Reset at the hold's end, nothing sent; a poll interval still answers
// its own hold first, and a limit naming no pool holds with Secondary false.
func TestAHeldAttemptSaysASecondaryLimitSetItsHoldOverTheWire(t *testing.T) {
	clock := newFakeClock()
	open := func(t *testing.T, limit func(h http.Header) (int, string)) (*Conn, func(path string) int) {
		t.Helper()
		var mu sync.Mutex
		sent := map[string]int{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v1")
			mu.Lock()
			sent[path]++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			switch path {
			case "/limited":
				status, body := limit(w.Header())
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
			case "/repos/o/r/events":
				w.Header().Set("X-Poll-Interval", strconv.Itoa(int((2 * time.Hour).Seconds())))
				_, _ = w.Write([]byte("[]"))
			default:
				_, _ = w.Write([]byte("[]"))
			}
		}))
		t.Cleanup(srv.Close)
		opts := pooledOptions()
		opts.Clock = clock.read
		return openConnWith(t, Config{WebBaseURL: srv.URL}, opts), func(path string) int {
			mu.Lock()
			defer mu.Unlock()
			return sent[path]
		}
	}
	deferral := func(t *testing.T, err error, code string) *Failure {
		t.Helper()
		var fe *Failure
		if !asError(err, &fe) || fe.Code != code || fe.Kind != codes.KindDeferred || fe.Status != 0 {
			t.Fatalf("the held read = %v, want %q with nothing sent", err, code)
		}
		return fe
	}
	t.Run("a_secondary_limit", func(t *testing.T) {
		c, sent := open(t, func(h http.Header) (int, string) {
			h.Set("Retry-After", "60")
			return http.StatusForbidden, `{"message":"You have exceeded a secondary rate limit."}`
		})
		if err := readOp(t, c, "ListEvents", "/repos/o/r/events"); err != nil {
			t.Fatalf("Setup: the first events read = %v, want nil", err)
		}
		if err := readOp(t, c, "ListRepos", "/limited"); err == nil {
			t.Fatal("Setup: the secondary limit = nil, want its refusal")
		}
		if fe := deferral(t, readOp(t, c, "ListEvents", "/repos/o/r/events"), codes.PollIntervalHeld); fe.Secondary {
			t.Error("the poll interval's hold inside the secondary one = Secondary true, want false: the interval answers it")
		}
		fe := deferral(t, readOp(t, c, "ListRepos", "/x"), codes.ReserveHeld)
		if !fe.Secondary || !fe.Reset.Equal(clock.read().Add(time.Minute)) || fe.RetryAfter != time.Minute {
			t.Errorf("the read inside the secondary limit's hold = Secondary %t Reset %v RetryAfter %v, want true, the hold's end %v and its minute", fe.Secondary, fe.Reset, fe.RetryAfter, clock.read().Add(time.Minute))
		}
		clock.advance(time.Minute)
		if err := readOp(t, c, "ListRepos", "/x"); err != nil {
			t.Errorf("the read once the hold has passed = %v, want nil", err)
		}
		if got := [...]int{sent("/limited"), sent("/repos/o/r/events"), sent("/x")}; got != [...]int{1, 1, 1} {
			t.Errorf("the limit, the events read and the last read were sent %v times, want once each", got)
		}
	})
	t.Run("a_limit_naming_no_pool", func(t *testing.T) {
		reset := clock.read().Add(10 * time.Minute)
		c, _ := open(t, func(h http.Header) (int, string) {
			h.Set("X-RateLimit-Remaining", "0")
			h.Set("X-RateLimit-Limit", "5000")
			h.Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
			return http.StatusForbidden, `{"message":"API rate limit exceeded"}`
		})
		if err := readOp(t, c, "ListRepos", "/limited"); err == nil {
			t.Fatal("Setup: the spent answer = nil, want its refusal")
		}
		fe := deferral(t, readOp(t, c, "ListRepos", "/x"), codes.ReserveHeld)
		if fe.Secondary || !fe.Reset.Equal(reset) {
			t.Errorf("the read inside a primary limit's every-pool hold = Secondary %t Reset %v, want false and %v", fe.Secondary, fe.Reset, reset)
		}
	})
}

// TestATokenJoiningAnAccountASecondaryLimitHoldsSaysSo holds the check at the
// send ([governor.standing]): a client whose first token names an account a
// GitHub secondary limit holds is deferred with Secondary and the hold's wait.
func TestATokenJoiningAnAccountASecondaryLimitHoldsSaysSo(t *testing.T) {
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)
	opts := pooledOptions()
	opts.Registry = NewRegistry()
	token := func(s *Settings) { s.Credential = installationToken{} }
	if err := readOp(t, openConnWith(t, Config{WebBaseURL: srv.URL}, opts, token), "ListRepos", "/x"); err == nil {
		t.Fatal("Setup: the secondary limit = nil, want its refusal")
	}
	err := readOp(t, openConnWith(t, Config{WebBaseURL: srv.URL}, opts, token), "ListRepos", "/x")
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.ReserveHeld || fe.Kind != codes.KindDeferred {
		t.Fatalf("the first read of a client joining the held installation = %v, want %q", err, codes.ReserveHeld)
	}
	if !fe.Secondary || fe.RetryAfter <= 590*time.Second || fe.RetryAfter > 600*time.Second {
		t.Errorf("the deferral = Secondary %t RetryAfter %v, want true and the 600s wait", fe.Secondary, fe.RetryAfter)
	}
	if n := sent.Load(); n != 1 {
		t.Errorf("the instance saw %d request(s), want the first client's 1", n)
	}
}
