package transport

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// TestTheLastCostIsTheCallsOwnPrice holds the three properties the published price
// rests on, each of which a consumer reads as this call's cost.
//
// A price is one CALL's, so it resets with each call rather than growing under a
// poller that repeats one operation. It counts every request this library sent,
// failed attempts included, because a refused request spends the user's shared quota
// exactly as an answered one does. And a call that reached no wire publishes zero,
// because the field names the LAST call and that one spent nothing.
func TestTheLastCostIsTheCallsOwnPrice(t *testing.T) {
	t.Run("consecutive_calls_of_one_operation", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if _, err := io.WriteString(w, `{}`); err != nil {
				t.Errorf("Setup: writing the answer: %v", err)
			}
		}))
		defer srv.Close()
		c := openTestConn(t, Config{WebBaseURL: srv.URL})
		for call := 1; call <= 3; call++ {
			ctx := Call(t.Context(), "Whoami")
			if _, err := c.Do(ctx, &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err != nil {
				t.Fatalf("call %d = %v, want nil", call, err)
			}
			if got := c.BudgetState().LastCost; got != 1 {
				t.Errorf("after call %d, LastCost = %d, want 1: the figure is that call's price, not a running total over the operation's name", call, got)
			}
		}
	})
	t.Run("a_call_whose_first_attempt_was_refused", func(t *testing.T) {
		seen := &atomic.Int64{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if seen.Add(1) == 1 {
				w.WriteHeader(http.StatusBadGateway)
				if _, err := io.WriteString(w, `{"message":"gateway"}`); err != nil {
					t.Errorf("Setup: writing the gateway answer: %v", err)
				}
				return
			}
			if _, err := io.WriteString(w, `{}`); err != nil {
				t.Errorf("Setup: writing the answer: %v", err)
			}
		}))
		defer srv.Close()
		c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(2))
		ctx := Call(t.Context(), "Whoami")
		if _, err := c.Do(ctx, &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err != nil {
			t.Fatalf("a read whose first attempt answered 502 = %v, want nil after the retry", err)
		}
		if got, want := c.BudgetState().LastCost, int(seen.Load()); got != want {
			t.Errorf("LastCost = %d, want %d: the instance saw that many requests, and a refused one spends the same quota as an answered one", got, want)
		}
	})
	t.Run("two_concurrent_calls_of_one_operation", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if _, err := io.WriteString(w, `{}`); err != nil {
				t.Errorf("Setup: writing the answer: %v", err)
			}
		}))
		defer srv.Close()
		c := openTestConn(t, Config{WebBaseURL: srv.URL})
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				ctx := Call(t.Context(), "Whoami")
				if _, err := c.Do(ctx, &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err != nil {
					t.Errorf("a concurrent call = %v, want nil", err)
				}
			})
		}
		wg.Wait()
		if got := c.BudgetState().LastCost; got != 1 {
			t.Errorf("after two concurrent calls, LastCost = %d, want 1: each call sent one request, so the figure is one of the two and never their sum", got)
		}
	})
	t.Run("a_call_of_several_requests", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if _, err := io.WriteString(w, `{}`); err != nil {
				t.Errorf("Setup: writing the answer: %v", err)
			}
		}))
		defer srv.Close()
		c := openTestConn(t, Config{WebBaseURL: srv.URL})
		ctx := Call(t.Context(), "ListPRs")
		for range 3 {
			if _, err := c.Do(ctx, &Request{Op: "ListPRs", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/x"}); err != nil {
				t.Fatalf("a request of the call = %v, want nil", err)
			}
		}
		if got := c.BudgetState().LastCost; got != 3 {
			t.Errorf("LastCost = %d, want 3: every request of one call is that call's price, which is what a list plus one fold per row costs", got)
		}
	})
	// The two arms a call can leave by without reaching the wire at all. On a
	// connection that has already answered one call, a figure left standing from
	// that call reports a cost for a call that spent nothing, which is the one
	// reading the published field cannot carry.
	t.Run("a_call_whose_context_was_already_done", func(t *testing.T) {
		// The remaining figure is well above the reserve here, so what stops this
		// call is its own context and not the governor: the two arms are separate
		// cases and each has to be reached by the thing it names.
		c := answeringConn(t, "Whoami", "9999")
		done, cancel := context.WithCancel(Call(t.Context(), "Whoami"))
		cancel()
		if _, err := c.Do(done, &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("a read on a cancelled context = %v, want the context sentinel: this call is stopped by its own context rather than by the governor", err)
		}
		if got := c.BudgetState().LastCost; got != 0 {
			t.Errorf("after a call that sent nothing, LastCost = %d, want 0: the figure is what the LAST call spent, and this one reached no wire", got)
		}
	})
	t.Run("a_call_the_governor_deferred", func(t *testing.T) {
		c := answeringConn(t, "ListPRs", "1", withMutationReserve(1))
		if got := c.BudgetState().LastCost; got != 1 {
			t.Fatalf("Setup: LastCost = %d, want 1: the first call is what reads the remaining signal", got)
		}
		ctx := Call(t.Context(), "ListPRs")
		if _, err := c.Do(ctx, &Request{Op: "ListPRs", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/x"}); !IsDeferred(err) {
			t.Fatalf("a read past the mutation reserve = %v, want the deferral", err)
		}
		if got := c.BudgetState().LastCost; got != 0 {
			t.Errorf("after a deferred call, LastCost = %d, want 0: the request was never issued, so that call spent nothing", got)
		}
	})
}

// TestTheDeferralRendersWithNoGapWhereACauseWouldBe holds the reserve hold's
// own code and rendering: [codes.ReserveHeld], [codes.KindDeferred] with no
// status, and the text a user reads beside the diagnostic id with the code in
// its slot.
func TestTheDeferralRendersWithNoGapWhereACauseWouldBe(t *testing.T) {
	c := answeringConn(t, "ListPRs", "1", withMutationReserve(1))
	ctx := Call(t.Context(), "ListPRs")
	_, err := c.Do(ctx, &Request{Op: "ListPRs", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/x"})
	var fe *Failure
	if !asError(err, &fe) {
		t.Fatalf("a read past the mutation reserve = %v, want a *forgeapi.Error", err)
	}
	if fe.Code != codes.ReserveHeld || fe.Kind != codes.KindDeferred || fe.Status != 0 {
		t.Fatalf("the deferral = code %q kind %v status %d, want %q, deferred, no status: a spent budget keeps the forge's status, a hold has its own code",
			fe.Code, fe.Kind, fe.Status, codes.ReserveHeld)
	}
	if got, want := fe.Error(), "ListPRs: reserve_held: this read was deferred: a rate-limit pool it draws on is at or under the mutation reserve"; got != want {
		t.Errorf("the deferral renders as %q, want %q", got, want)
	}
}

// answeringConn is a connection whose instance answers every read and reports the
// remaining budget the caller names, with one call of op already made. It is the state
// both sent-nothing cases need: a figure already published by an earlier call, so a
// stale one is visible, and a remaining figure the case chooses, so the arm it means to
// reach is the arm that stops the next call.
func answeringConn(t *testing.T, op, remaining string, extra ...option) *Conn {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		setRemaining(w.Header(), remaining)
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, extra...)
	ctx := Call(t.Context(), op)
	if _, err := c.Do(ctx, &Request{Op: op, Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"}); err != nil {
		t.Fatalf("Setup: the first call = %v, want nil", err)
	}
	return c
}

// TestAZeroOperationTimeoutIsADeadlineAlreadyPassed holds the option's own clause
// against the implementation.
//
// There is one configuration door, so the zero a caller passes is the literal zero,
// and the option publishes it as a deadline that has already passed. An uncapped
// context there is the opposite of what it says: every operation on that client runs
// unbounded while the doc comment promises the strictest bound on the surface.
func TestAZeroOperationTimeoutIsADeadlineAlreadyPassed(t *testing.T) {
	seen := &atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		seen.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	defer srv.Close()
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withOperationTimeout(0))
	_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a read under a zero operation bound = %v, want the deadline sentinel: the bound has already passed", err)
	}
	if got := seen.Load(); got != 0 {
		t.Errorf("the instance saw %d request(s), want 0: a deadline already passed admits none", got)
	}
}

// Swaps the package's random source, so it must not run beside a test that reads it.
func TestADiagnosticIDRendersBitsFromTheRandomSource(t *testing.T) {
	source := rand.Reader
	t.Cleanup(func() { rand.Reader = source })
	rand.Reader = bytes.NewReader([]byte{0, 1, 2, 3, 4, 5, 6, 7})
	if got, want := diagID(), "AAAQEAYEAUDAO"; got != want {
		t.Errorf("diagID() over the bytes 0 to 7 = %q, want %q", got, want)
	}
}

type fakeClock struct {
	now time.Time
	mu  sync.Mutex
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)} }

func (c *fakeClock) read() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// TestADeferralEndsWhenTheReportedWindowRenews holds the reserve to the window the
// instance named: a read deferred at the reserve stays deferred until Reset, and from
// Reset on it is sent, because only a response can report the renewed budget.
func TestADeferralEndsWhenTheReportedWindowRenews(t *testing.T) {
	clock := newFakeClock()
	sent := &atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		w.Header().Set("Content-Type", "application/json")
		setPool(w.Header(), "core", "1", "5000", clock.read().Add(time.Minute))
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	defer srv.Close()
	opts := pooledOptions()
	opts.Clock = clock.read
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, opts, withMutationReserve(1))
	read := func() error {
		_, err := c.Do(Call(t.Context(), "ListPRs"), &Request{Op: "ListPRs", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/x"})
		return err
	}
	if err := read(); err != nil {
		t.Fatalf("Setup: the first read = %v, want nil", err)
	}
	clock.advance(59 * time.Second)
	if err := read(); !IsDeferred(err) {
		t.Fatalf("a read at the reserve one second before Reset = %v, want the deferral", err)
	}
	clock.advance(time.Second)
	if err := read(); err != nil {
		t.Fatalf("a read at Reset = %v, want it sent: the window it was deferred against has renewed", err)
	}
	if got := sent.Load(); got != 2 {
		t.Errorf("the instance saw %d request(s), want 2: the deferred read sends nothing and the read at Reset is sent", got)
	}
	if got, want := c.BudgetState(), clock.read().Add(time.Minute); got.Remaining != 1 || !got.Reset.Equal(want) {
		t.Errorf("BudgetState after the read at Reset = (Remaining %d, Reset %v), want (1, %v): its response reports the renewed window", got.Remaining, got.Reset, want)
	}
}

func pooledConn(t *testing.T, pools map[string][3]string, reserve int, parent budgetParent, extra ...option) (*Conn, func(path string) int64) {
	t.Helper()
	var mu sync.Mutex
	sent := map[string]int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/v1")
		mu.Lock()
		sent[path]++
		mu.Unlock()
		p := pools[path]
		w.Header().Set("Content-Type", "application/json")
		setPool(w.Header(), p[0], p[1], p[2], time.Now().Add(time.Minute))
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	opts := pooledOptions()
	opts.PoolParent = parent
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, opts, append([]option{withMutationReserve(reserve)}, extra...)...)
	return c, func(path string) int64 {
		mu.Lock()
		defer mu.Unlock()
		return sent[path]
	}
}

func readOp(t *testing.T, c *Conn, op, path string) error {
	t.Helper()
	_, err := c.Do(Call(t.Context(), op), &Request{Op: op, Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: path})
	return err
}

// TestAReadIsHeldAgainstThePoolItsOperationDrewOn holds the reserve to the pool a
// read draws on where the product names its pools: the last response's figure may be
// another route's pool, and holding a read against it defers a read whose own pool
// has budget to spare.
func TestAReadIsHeldAgainstThePoolItsOperationDrewOn(t *testing.T) {
	c, sent := pooledConn(t, map[string][3]string{
		"/main":   {"core", "1990", "2000"},
		"/narrow": {"search", "5", "1000"},
	}, 10, nil)
	if err := readOp(t, c, "ListPRs", "/main"); err != nil {
		t.Fatalf("Setup: the first ListPRs = %v, want nil", err)
	}
	if err := readOp(t, c, "ListRepos", "/narrow"); err != nil {
		t.Fatalf("Setup: the first ListRepos = %v, want nil: no answer has placed the operation yet", err)
	}
	if got := c.BudgetState().Remaining; got != 5 {
		t.Fatalf("Setup: BudgetState.Remaining = %d, want 5, the last response's pool", got)
	}
	if err := readOp(t, c, "ListPRs", "/main"); err != nil {
		t.Errorf("ListPRs after another route's pool reached the reserve = %v, want it sent: its own pool has 1990 left", err)
	}
	if err := readOp(t, c, "ListPRs", "/main"); err != nil {
		t.Fatalf("Setup: ListPRs = %v, want nil", err)
	}
	if err := readOp(t, c, "ListRepos", "/narrow"); !IsDeferred(err) {
		t.Errorf("ListRepos with its own pool at 5 under a reserve of 10 = %v, want the deferral", err)
	}
	if got := c.BudgetState().Remaining; got != 5 {
		t.Errorf("BudgetState.Remaining after the deferral = %d, want 5, the figure of the pool that held the read", got)
	}
	if got, want := sent("/main")+sent("/narrow"), int64(4); got != want {
		t.Errorf("the instance saw %d request(s), want %d: only the deferred ListRepos is held back", got, want)
	}
}

// TestAPoolWhoseLimitIsUnderTheReserveIsNotHeld holds a pool too small to keep the
// reserve, as gitlab.com's 100-a-minute pool on its project listings is beside a
// reserve of 250, to half its own limit: holding it at the client's reserve
// would defer its every read after the first of each window.
func TestAPoolWhoseLimitIsUnderTheReserveIsNotHeld(t *testing.T) {
	c, sent := pooledConn(t, map[string][3]string{"/projects": {"code_search", "99", "100"}}, 250, nil)
	for read := 1; read <= 2; read++ {
		if err := readOp(t, c, "ListRepos", "/projects"); err != nil {
			t.Fatalf("ListRepos %d of 2 from a pool of 100 under a reserve of 250 = %v, want it sent", read, err)
		}
	}
	if got := sent("/projects"); got != 2 {
		t.Errorf("the instance saw %d request(s), want 2", got)
	}
}

// TestAnUnnamedPoolHoldsEveryRead holds the product that reports one figure for every
// route to it: every read, an operation not answered yet included, is held against
// that figure.
func TestAnUnnamedPoolHoldsEveryRead(t *testing.T) {
	c, sent := pooledConn(t, map[string][3]string{"/user": {"", "5", "1000"}, "/labels": {"", "5", "1000"}}, 10, nil)
	if err := readOp(t, c, "Whoami", "/user"); err != nil {
		t.Fatalf("Setup: Whoami = %v, want nil", err)
	}
	if err := readOp(t, c, "ListLabels", "/labels"); !IsDeferred(err) {
		t.Errorf("a first ListLabels under the one figure at 5 with a reserve of 10 = %v, want the deferral", err)
	}
	if got := sent("/labels"); got != 0 {
		t.Errorf("the instance saw %d ListLabels request(s), want 0", got)
	}
}

// apiParent is a product whose burst pool overlaps its API-wide pool, which every
// read, the burst pool's included, counts against.
func apiParent(name string) string {
	if name == "core" {
		return ""
	}
	return "core"
}

// TestAReadUnderANarrowerPoolSpendsTheParentItOverlaps holds the reserve to the
// API-wide pool where an answer names only the narrower pool it also drew on: each
// such answer spends one of the parent's last figure, and once that reaches the
// reserve every read is held, the narrower pool's own and one not answered yet.
func TestAReadUnderANarrowerPoolSpendsTheParentItOverlaps(t *testing.T) {
	c, sent := pooledConn(t, map[string][3]string{
		"/user":     {"core", "252", "2000"},
		"/projects": {"code_search", "90", "100"},
	}, 250, apiParent)
	if err := readOp(t, c, "Whoami", "/user"); err != nil {
		t.Fatalf("Setup: Whoami = %v, want nil", err)
	}
	for read := 1; read <= 2; read++ {
		if err := readOp(t, c, "ListRepos", "/projects"); err != nil {
			t.Fatalf("ListRepos %d of 2 with the parent at %d = %v, want it sent", read, 253-read, err)
		}
	}
	if err := readOp(t, c, "ListRepos", "/projects"); !IsDeferred(err) {
		t.Errorf("ListRepos after two answers took the parent from 252 to 250 under a reserve of 250 = %v, want the deferral", err)
	}
	if got := c.BudgetState().Remaining; got != 250 {
		t.Errorf("BudgetState.Remaining after the deferral = %d, want 250, the parent that held the read", got)
	}
	if err := readOp(t, c, "ListPRs", "/prs"); !IsDeferred(err) {
		t.Errorf("a first ListPRs with the parent at the reserve = %v, want the deferral", err)
	}
	if got := sent("/projects") + sent("/prs"); got != 2 {
		t.Errorf("the instance saw %d listing request(s), want 2", got)
	}
}

// TestEveryAnswerUnderANarrowerPoolSpendsTheParent holds the parent's count to the
// requests the instance answered rather than the reads asked for: a retried
// attempt and a followed redirect hop each spent the parent exactly once, so one
// read answered twice takes the parent from 252 to 250, the reserve of 250 holds
// the next read and a reserve of 249 sends it.
func TestEveryAnswerUnderANarrowerPoolSpendsTheParent(t *testing.T) {
	for _, test := range []struct {
		name  string
		first func(w http.ResponseWriter)
	}{
		{name: "a_retried_attempt", first: func(w http.ResponseWriter) {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusBadGateway)
		}},
		{name: "a_followed_redirect_hop", first: func(w http.ResponseWriter) {
			w.Header().Set("Location", "/api/v1/projects-moved")
			w.WriteHeader(http.StatusFound)
		}},
	} {
		t.Run(test.name+"_holds_at_a_reserve_of_250", func(t *testing.T) {
			c, prs := twiceAnsweredListing(t, test.first, 250)
			if err := readOp(t, c, "ListPRs", "/prs"); !IsDeferred(err) {
				t.Errorf("ListPRs after two answers took the parent from 252 to 250 under a reserve of 250 = %v, want the deferral", err)
			}
			if got := prs.Load(); got != 0 {
				t.Errorf("the instance saw %d ListPRs request(s), want 0", got)
			}
		})
		t.Run(test.name+"_sends_at_a_reserve_of_249", func(t *testing.T) {
			c, prs := twiceAnsweredListing(t, test.first, 249)
			if err := readOp(t, c, "ListPRs", "/prs"); err != nil {
				t.Errorf("ListPRs after two answers took the parent from 252 to 250 under a reserve of 249 = %v, want it sent", err)
			}
			if got := prs.Load(); got != 1 {
				t.Errorf("the instance saw %d ListPRs request(s), want 1", got)
			}
		})
	}
}

// twiceAnsweredListing opens a connection under the given reserve whose parent
// reads 252, then sends one ListRepos the instance answers twice, first with
// first, and returns the connection and the instance's ListPRs count.
func twiceAnsweredListing(t *testing.T, first func(w http.ResponseWriter), reserve int) (*Conn, *atomic.Int32) {
	t.Helper()
	var listings, prs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/user":
			setPool(w.Header(), "core", "252", "2000", time.Now().Add(time.Minute))
		case "/api/v1/prs":
			prs.Add(1)
		default:
			setPool(w.Header(), "code_search", strconv.Itoa(int(90-listings.Load())), "100", time.Now().Add(time.Minute))
			if listings.Add(1) == 1 {
				first(w)
				return
			}
		}
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	opts := pooledOptions()
	opts.PoolParent = apiParent
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, opts, withMutationReserve(reserve))
	if err := readOp(t, c, "Whoami", "/user"); err != nil {
		t.Fatalf("Setup: Whoami = %v, want nil", err)
	}
	if err := readOp(t, c, "ListRepos", "/projects"); err != nil {
		t.Fatalf("ListRepos with the parent at 252 = %v, want it sent", err)
	}
	if got := listings.Load(); got != 2 {
		t.Fatalf("Setup: the instance answered %d listing request(s), want 2", got)
	}
	return c, &prs
}

// TestTheDeferralNamesThePoolItHeld holds the governor's deferral to the
// figures of the pool it held the read against: Error.Pool, Error.Remaining
// and Error.Reset are that pool's, as BudgetState then reports them.
func TestTheDeferralNamesThePoolItHeld(t *testing.T) {
	clock := newFakeClock()
	reset := clock.read().Add(time.Minute)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		setPool(w.Header(), "core", "1", "5000", reset)
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	defer srv.Close()
	opts := pooledOptions()
	opts.Clock = clock.read
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, opts, withMutationReserve(1))
	read := func() error {
		_, err := c.Do(Call(t.Context(), "ListPRs"), &Request{Op: "ListPRs", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/x"})
		return err
	}
	if err := read(); err != nil {
		t.Fatalf("Setup: the first read = %v, want nil", err)
	}
	var fe *Failure
	if err := read(); !IsDeferred(err) || !asError(err, &fe) {
		t.Fatalf("a read at the reserve = %v, want the deferral", err)
	}
	if fe.Pool.String() != "core" || fe.Remaining != 1 || !fe.Reset.Equal(reset) {
		t.Errorf("the deferral = pool %q, remaining %d, reset %v, want pool core, remaining 1, reset %v", fe.Pool.String(), fe.Remaining, fe.Reset, reset)
	}
}

// TestADeferralCounterMayReadTheBudget holds the Deferred counter outside the
// account's lock: a metrics callback exporting the remaining budget on each
// deferral reads BudgetState, which takes that lock.
func TestADeferralCounterMayReadTheBudget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		setPool(w.Header(), "core", "1", "5000", time.Now().Add(time.Minute))
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	defer srv.Close()
	var c *Conn
	seen := make(chan int, 1)
	counters := Counters{Deferred: func(Product, Quoted) { seen <- c.BudgetState().Remaining }}
	c = openConnWith(t, Config{WebBaseURL: srv.URL}, pooledOptions(), withMutationReserve(1), withCounters(counters))
	if err := readOp(t, c, "ListPRs", "/x"); err != nil {
		t.Fatalf("Setup: the first read = %v, want nil", err)
	}
	done := make(chan error, 1)
	go func() { done <- readOp(t, c, "ListPRs", "/x") }()
	select {
	case err := <-done:
		if !IsDeferred(err) {
			t.Fatalf("a read at the reserve = %v, want the deferral", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the deferred read did not return within 5s: its Deferred callback blocked on BudgetState")
	}
	if got := <-seen; got != 1 {
		t.Errorf("BudgetState.Remaining read from the callback = %d, want 1", got)
	}
}

// TestBudgetStatePools holds BudgetState.Pools to each pool's own last answer:
// two pools answered keep their figures apart, in name order, the slice a
// caller holds is its own copy, and once a window renews neither its pool nor
// the scalar figure reports it.
func TestBudgetStatePools(t *testing.T) {
	clock := newFakeClock()
	coreReset, searchReset := clock.read().Add(time.Hour), clock.read().Add(time.Minute)
	answers := map[string][4]string{
		"/core":   {"core", "4990", "5000", strconv.FormatInt(coreReset.Unix(), 10)},
		"/search": {"search", "29", "30", strconv.FormatInt(searchReset.Unix(), 10)},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := answers[strings.TrimPrefix(r.URL.Path, "/api/v1")]
		w.Header().Set("Content-Type", "application/json")
		h := w.Header()
		h.Set("X-RateLimit-Resource", a[0])
		h.Set("X-RateLimit-Remaining", a[1])
		h.Set("X-RateLimit-Limit", a[2])
		h.Set("X-RateLimit-Reset", a[3])
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	defer srv.Close()
	opts := pooledOptions()
	opts.Clock = clock.read
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, opts)
	if got := c.BudgetState().Pools; len(got) != 0 {
		t.Errorf("Pools before any answer = %v, want none", got)
	}
	if err := readOp(t, c, "Search", "/search"); err != nil {
		t.Fatalf("Setup: Search = %v, want nil", err)
	}
	if err := readOp(t, c, "ListPRs", "/core"); err != nil {
		t.Fatalf("Setup: ListPRs = %v, want nil", err)
	}
	got := c.BudgetState().Pools
	want := []PoolState{
		{Name: "core", Remaining: 4990, Limit: 5000, Reset: coreReset.UTC()},
		{Name: "search", Remaining: 29, Limit: 30, Reset: searchReset.UTC()},
	}
	if len(got) != len(want) {
		t.Fatalf("Pools = %v, want %v", got, want)
	}
	for i := range want {
		if got[i].Name != want[i].Name || got[i].Remaining != want[i].Remaining ||
			got[i].Limit != want[i].Limit || !got[i].Reset.Equal(want[i].Reset) {
			t.Errorf("Pools[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	got[0].Remaining = 0
	if again := c.BudgetState().Pools; again[0].Remaining != 4990 {
		t.Errorf("Pools[0].Remaining after the caller wrote its copy = %d, want 4990", again[0].Remaining)
	}
	clock.advance(time.Minute)
	if renewed := c.BudgetState().Pools; len(renewed) != 1 || renewed[0].Name != "core" {
		t.Errorf("Pools once search's window renewed = %v, want core alone: only an answer reports the renewed figure", renewed)
	}
	clock.advance(time.Hour)
	if got := c.BudgetState(); len(got.Pools) != 0 || got.Remaining != budgetRemainingUnknown || !got.Reset.IsZero() {
		t.Errorf("BudgetState once core's window renewed = (Pools %v, Remaining %d, Reset %v), want (none, budgetRemainingUnknown, the zero time)",
			got.Pools, got.Remaining, got.Reset)
	}
}

// TestAFreeAnswerSpendsNothing holds settlement to what the forge billed: with
// core at 52 and the reserve at 50, GitHub's 304s to an authorized
// conditional read cost nothing, so every read after them is still sent.
func TestAFreeAnswerSpendsNothing(t *testing.T) {
	o := newOrigin(`{"login":"octo"}`, `"v1"`)
	setPool(o.header, "core", "52", "5000", time.Now().Add(time.Hour))
	opts := pooledOptions()
	opts.FreeNotModified = true
	c := openConnWith(t, Config{WebBaseURL: serveOrigin(t, o).URL}, opts, withMutationReserve(50))
	req := func() *Request {
		return &Request{Op: "ListRepos", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/x"}
	}
	for i := range 4 {
		if _, _, err := read(t, c, req()); err != nil {
			t.Fatalf("read %d = %v, want nil: a free 304 spends nothing", i+1, err)
		}
	}
	o.mu.Lock()
	got := slices.Clone(o.got)
	o.mu.Unlock()
	if len(got) != 4 || got[3].Get("If-None-Match") == "" {
		t.Fatalf("Setup: the instance saw %d request(s), want 4, the last three conditional", len(got))
	}
	if pools := c.BudgetState().Pools; len(pools) != 1 || pools[0].Remaining != 52 {
		t.Errorf("Pools after a 200 and three free 304s at 52 = %v, want core at 52", pools)
	}
}
