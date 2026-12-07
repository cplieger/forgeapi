package transport

import (
	"net/http"
	"net/http/httptest"
	"path"
	"strconv"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/forgeapi/v4/internal/limits"
)

func gitlabGovernor(clock *fakeClock) *governor {
	return newGovernor(&Settings{MutationReserve: 50}, &Counters{}, ProductGitLab, clock.read, nil)
}

// limited is a settlement of an answer limited under name, waiting wait.
func limited(name string, wait time.Duration) settlement {
	return settlement{
		name: name, wrote: true, answered: true,
		reading: limits.Reading{Remaining: limits.RemainingUnknown, RetryAfter: wait, Limited: true},
	}
}

func admitted(g *governor, pool string, floor int) bool {
	_, _, ok := g.take("ListRepos", pool, 1, floor)
	return ok
}

const apiPool, filesPool = "throttle_authenticated_api", "throttle_authenticated_files_api"

// TestAStatedWaitHoldsThePoolsTheForgeCannotBeShownToHaveSpared holds FA
// §4.5 "The pool is the exchange's": an unknown label holds the attempt's own
// pool, no label holds every pool, and the hold lasts the whole stated wait.
func TestAStatedWaitHoldsThePoolsTheForgeCannotBeShownToHaveSpared(t *testing.T) {
	t.Run("an_unknown_label_holds_its_rows_pool_for_the_wait", func(t *testing.T) {
		clock := newFakeClock()
		g := gitlabGovernor(clock)
		res, _, _ := g.take("ListRepos", apiPool, 1, 50)
		g.settle(res, "ListRepos", apiPool, limited("my_throttle", time.Minute))
		_, held, ok := g.take("ListRepos", apiPool, 1, 0)
		if ok || held.name != apiPool || held.until.Sub(clock.read()) != time.Minute {
			t.Errorf("a write on %s after my_throttle's 429 = admitted %v, held on %q until +%v, want held on it for 60s", apiPool, ok, held.name, held.until.Sub(clock.read()))
		}
		if !admitted(g, filesPool, 50) {
			t.Errorf("a read on %s, a pool the refused attempt did not draw on = held, want admitted", filesPool)
		}
		clock.advance(time.Minute)
		if !admitted(g, apiPool, 50) {
			t.Error("a read once the wait has passed = held, want admitted")
		}
	})
	t.Run("an_unnamed_429_holds_every_pool", func(t *testing.T) {
		clock := newFakeClock()
		g := gitlabGovernor(clock)
		res, _, _ := g.take("ListRepos", apiPool, 1, 50)
		g.settle(res, "ListRepos", apiPool, limited("", time.Minute))
		for _, pool := range []string{apiPool, filesPool, "throttle_authenticated_packages_api"} {
			if admitted(g, pool, 50) {
				t.Errorf("a read on %s after an unnamed 429 = admitted, want held", pool)
			}
		}
	})
	t.Run("a_ninth_label_has_its_figure_dropped_and_its_wait_kept", func(t *testing.T) {
		clock := newFakeClock()
		g := gitlabGovernor(clock)
		reset := clock.read().Add(time.Hour)
		for i := range maxLabels {
			res, _, _ := g.take("ListRepos", apiPool, 1, 50)
			figure := settlement{
				name: "label" + strconv.Itoa(i), wrote: true, answered: true,
				reading: limits.Reading{Remaining: 900, Limit: 1000, Reset: reset.Unix(), Known: true},
			}
			g.settle(res, "ListRepos", apiPool, figure)
		}
		res, _, _ := g.take("ListRepos", apiPool, 1, 50)
		ninth := limited("label8", time.Minute)
		ninth.reading.Remaining, ninth.reading.Known, ninth.reading.Reset = 0, true, reset.Unix()
		g.settle(res, "ListRepos", apiPool, ninth)
		if len(g.bound.Load().acct.labels) != maxLabels {
			t.Errorf("diagnostic entries after a ninth label = %d, want %d", len(g.bound.Load().acct.labels), maxLabels)
		}
		for _, p := range g.state().Pools {
			if p.Name == "label8" {
				t.Errorf("the ninth label's figure was recorded as %+v, want it dropped", p)
			}
		}
		if _, held, ok := g.take("ListRepos", apiPool, 1, 50); ok || held.name != apiPool {
			t.Errorf("a read on %s after the ninth label's 429 = admitted %v on %q, want held on it", apiPool, ok, held.name)
		}
		if !admitted(g, filesPool, 50) {
			t.Errorf("a read on %s = held, want admitted", filesPool)
		}
	})
}

// TestASecondaryLimitHoldsEveryPool holds GitHub's rule: a secondary limit
// holds every pool for its Retry-After, or to an exhausted pool's reset, or a
// minute doubling within the hour up to an hour, writes and ActionReads too.
func TestASecondaryLimitHoldsEveryPool(t *testing.T) {
	secondary := func(r limits.Reading) settlement {
		r.Limited, r.Secondary = true, true
		return settlement{name: "core", wrote: true, answered: true, reading: r}
	}
	t.Run("for_its_retry_after", func(t *testing.T) {
		clock := newFakeClock()
		g := ledgerGovernor(clock, 50)
		g.settle(mustTake(t, g, 1, 50), "ListRepos", "core", secondary(limits.Reading{Remaining: limits.RemainingUnknown, RetryAfter: 90 * time.Second}))
		_, held, ok := g.take("ListRepos", "graphql", 1, 0)
		if ok || held.until.Sub(clock.read()) != 90*time.Second {
			t.Errorf("a write on graphql after core's secondary limit = admitted %v until +%v, want held 90s", ok, held.until.Sub(clock.read()))
		}
	})
	t.Run("to_an_exhausted_pools_reset", func(t *testing.T) {
		clock := newFakeClock()
		g := ledgerGovernor(clock, 50)
		reset := clock.read().Add(20 * time.Minute)
		g.settle(mustTake(t, g, 1, 50), "ListRepos", "core", secondary(limits.Reading{Remaining: 0, Known: true, Reset: reset.Unix()}))
		if _, held, ok := g.take("ListRepos", "graphql", 1, 0); ok || !held.until.Equal(reset) {
			t.Errorf("a write on graphql = admitted %v until %v, want held to core's reset %v", ok, held.until, reset)
		}
	})
	t.Run("a_minute_doubling_to_an_hour", func(t *testing.T) {
		clock := newFakeClock()
		g := ledgerGovernor(clock, 50)
		for _, want := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour} {
			clock.advance(time.Second)
			res, _, _ := g.take("ListRepos", "core", 1, 0)
			if res == nil {
				res = &reservation{pools: []string{"core"}, units: 1}
				g.bound.Load().acct.marks[0]++
			}
			g.settle(res, "ListRepos", "core", secondary(limits.Reading{Remaining: limits.RemainingUnknown}))
			if got := g.bound.Load().acct.every.Sub(clock.read()); got != want {
				t.Errorf("a secondary limit stating no wait held %v, want %v", got, want)
			}
		}
	})
}

// TestAStatedWaitHoldsTheNextAttemptOverTheWire holds the hold end to end:
// a Forgejo 429 with Retry-After answers the next read CodeReserveHeld on
// service with the wait in RetryAfter, and nothing is sent.
func TestAStatedWaitHoldsTheNextAttemptOverTheWire(t *testing.T) {
	sent := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent++
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, testOptions())
	if err := readOp(t, c, "ListRepos", "/x"); err == nil {
		t.Fatal("Setup: the 429 = nil, want its error")
	}
	var fe *Failure
	err := readOp(t, c, "ListRepos", "/x")
	if !IsDeferred(err) || !asError(err, &fe) {
		t.Fatalf("the read after a 429 stating 120s = %v, want the deferral", err)
	}
	if fe.Pool.String() != limits.PoolService || fe.RetryAfter <= 110*time.Second || fe.RetryAfter > 120*time.Second {
		t.Errorf("the deferral = pool %q, RetryAfter %v, want service and the 120s wait", fe.Pool.String(), fe.RetryAfter)
	}
	if sent != 1 {
		t.Errorf("the instance saw %d request(s), want 1", sent)
	}
}

// TestAPrimaryPoolAtZeroHoldsWritesToItsReset holds a pool an answer read at
// zero to its reset for an attempt that needs only room above zero.
func TestAPrimaryPoolAtZeroHoldsWritesToItsReset(t *testing.T) {
	clock := newFakeClock()
	g := ledgerGovernor(clock, 50)
	reset := clock.read().Add(10 * time.Minute)
	g.settle(mustTake(t, g, 1, 0), "ListRepos", "core", answered(0, reset))
	if _, held, ok := g.take("ListRepos", "core", 1, 0); ok || !held.until.Equal(reset) {
		t.Errorf("a write at zero = admitted %v until %v, want held to the reset %v", ok, held.until, reset)
	}
	clock.advance(10 * time.Minute)
	if !admitted(g, "core", 0) {
		t.Error("a write after the reset = held, want admitted")
	}
}

// TestAPollIntervalHoldsTheNextReadOfThatRouteWhole holds FA §4.5's
// x-poll-interval rule: the next read of the same operation on the same
// repository is held, nothing sent, for the whole interval however long, with
// CodePollIntervalHeld and RetryAfter; another repository is read.
func TestAPollIntervalHoldsTheNextReadOfThatRouteWhole(t *testing.T) {
	clock := newFakeClock()
	sent := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent[path.Base(path.Dir(r.URL.Path))]++
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Poll-Interval", strconv.Itoa(int((2 * time.Hour).Seconds())))
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(srv.Close)
	opts := testOptions()
	opts.Clock = clock.read
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, opts)
	const events, other = "/repos/o/r/events", "/repos/o/s/events"
	if err := readOp(t, c, "ListEvents", events); err != nil {
		t.Fatalf("Setup: the first read = %v, want nil", err)
	}
	clock.advance(time.Hour)
	var fe *Failure
	err := readOp(t, c, "ListEvents", events)
	if !asError(err, &fe) || fe.Code != codes.PollIntervalHeld || fe.Kind != codes.KindRateLimited || fe.Status != 0 {
		t.Fatalf("the read an hour into a two-hour interval = %v, want CodePollIntervalHeld", err)
	}
	if fe.RetryAfter != time.Hour {
		t.Errorf("RetryAfter = %v, want the hour left of the interval", fe.RetryAfter)
	}
	if IsDeferred(err) || !IsHeld(err) {
		t.Errorf("IsDeferred = %v, IsHeld = %v, want false and true", IsDeferred(err), IsHeld(err))
	}
	if err := readOp(t, c, "ListEvents", other); err != nil {
		t.Errorf("a read of another repository = %v, want nil", err)
	}
	clock.advance(time.Hour)
	if err := readOp(t, c, "ListEvents", events); err != nil {
		t.Errorf("the read once the interval has passed = %v, want nil", err)
	}
	if sent["r"] != 2 || sent["s"] != 1 {
		t.Errorf("sent %v, want the held route twice and the other once", sent)
	}
}

// TestAGitHubDocumentLimitedAt200HoldsAsARESTLimitDoes holds FA §4.5 "A
// throttle is classified": a document answered 200 with errors, no data and
// the secondary message holds every pool, as a REST secondary limit does, and
// reads ResultLimited; the same errors beside data hold nothing.
func TestAGitHubDocumentLimitedAt200HoldsAsARESTLimitDoes(t *testing.T) {
	for _, test := range []struct {
		name, body string
		held       bool
	}{
		{"errors_and_no_data", `{"data":null,"errors":[{"message":"You have exceeded a secondary rate limit."}]}`, true},
		{"errors_beside_data", `{"data":{"viewer":{"login":"a"}},"errors":[{"message":"You have exceeded a secondary rate limit."}]}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			sent := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				sent++
				w.Header().Set("X-RateLimit-Remaining", "4000")
				w.Header().Set("X-RateLimit-Resource", "graphql")
				_, _ = w.Write([]byte(test.body))
			}))
			t.Cleanup(srv.Close)
			var ends attemptEnds
			c := openConnWith(t, Config{WebBaseURL: srv.URL}, pooledOptions(), ends.hook())
			doc := &Request{Op: "ListMyPRs", Method: http.MethodPost, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/graphql", Document: true, Body: map[string]string{"query": "{viewer{login}}"}}
			if _, err := c.Do(Call(t.Context(), "ListMyPRs"), doc); err != nil {
				t.Fatalf("Setup: the document = %v, want its answer", err)
			}
			if got, want := ends.all()[0].Result, map[bool]Result{true: ResultLimited, false: ResultOK}[test.held]; got != want {
				t.Errorf("the document's Result = %v, want %v", got, want)
			}
			err := readOp(t, c, "ListRepos", "/user/repos")
			var fe *Failure
			if got := IsDeferred(err); got != test.held {
				t.Fatalf("a REST read after the document = %v, want held %t", err, test.held)
			}
			if test.held && (!asError(err, &fe) || fe.RetryAfter <= 50*time.Second || fe.RetryAfter > time.Minute) {
				t.Errorf("the deferral's RetryAfter = %v, want the minute a secondary limit stating no wait holds", fe.RetryAfter)
			}
			if want := map[bool]int{true: 1, false: 2}[test.held]; sent != want {
				t.Errorf("the instance saw %d request(s), want %d", sent, want)
			}
		})
	}
}
