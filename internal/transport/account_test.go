package transport

import (
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/limits"
)

// accountOf is a known account quota on instance with id.
func accountOf(instance string, id int64) Quota {
	return Quota{Instance: instance, Kind: QuotaAccount, ID: id}
}

// joinedGovernor is a GitHub governor under reserve on clock, joined to q
// in reg.
func joinedGovernor(clock *fakeClock, reserve int, reg *Registry, q Quota) *governor {
	g := ledgerGovernor(clock, reserve)
	g.join(q, reg.account(q))
	return g
}

func admittedAt(g *governor, floor int) bool {
	res, _, ok := g.take("ListRepos", "core", 1, floor)
	if ok {
		g.release(res)
	}
	return ok
}

// TestClientsOfOneQuotaShareItsLedger holds FA §4.5 "One account per quota":
// every client of one account counts its spend against every other's figure,
// each against its own reserve.
func TestClientsOfOneQuotaShareItsLedger(t *testing.T) {
	clock := newFakeClock()
	reset := clock.read().Add(time.Hour)
	q := accountOf("https://host", 42)
	t.Run("two_clients_at_51_the_second_held_after_the_first_spends", func(t *testing.T) {
		reg := NewRegistry()
		first, second := joinedGovernor(clock, 50, reg, q), joinedGovernor(clock, 50, reg, q)
		first.settle(mustTake(t, first, 1, 0), "ListRepos", "core", answered(51, reset))
		second.settle(mustTake(t, second, 1, 0), "ListRepos", "core", answered(51, reset))
		if !admittedAt(second, 50) {
			t.Fatal("Setup: the second client's read at 51 = held, want admitted")
		}
		first.settle(mustTake(t, first, 1, 0), "ListRepos", "core", answered(50, reset))
		if admittedAt(second, 50) {
			t.Error("the second client's read at 51 after the first spent a unit = admitted, want held")
		}
	})
	t.Run("two_clients_contend_for_one_last_unit", func(t *testing.T) {
		reg := NewRegistry()
		first, second := joinedGovernor(clock, 50, reg, q), joinedGovernor(clock, 50, reg, q)
		first.settle(mustTake(t, first, 1, 50), "ListRepos", "core", answered(52, reset))
		second.settle(mustTake(t, second, 1, 50), "ListRepos", "core", answered(51, reset))
		mustTake(t, first, 1, 50)
		if admittedAt(second, 50) {
			t.Error("a second client's read while the first holds the last unit above the reserve = admitted, want held")
		}
	})
	t.Run("reserves_50_and_10_at_30", func(t *testing.T) {
		reg := NewRegistry()
		strict, loose := joinedGovernor(clock, 50, reg, q), joinedGovernor(clock, 10, reg, q)
		strict.settle(mustTake(t, strict, 1, 0), "ListRepos", "core", answered(30, reset))
		loose.settle(mustTake(t, loose, 1, 0), "ListRepos", "core", answered(30, reset))
		if admittedAt(strict, strict.reserve) {
			t.Error("a read under reserve 50 at 30 = admitted, want held")
		}
		if !admittedAt(loose, loose.reserve) {
			t.Error("a read under reserve 10 at 30 = held, want admitted")
		}
	})
	t.Run("two_instances_are_two_quotas", func(t *testing.T) {
		reg := NewRegistry()
		a := joinedGovernor(clock, 50, reg, accountOf("https://host/a", 42))
		alsoA := joinedGovernor(clock, 50, reg, accountOf("https://host/a", 42))
		b := joinedGovernor(clock, 50, reg, accountOf("https://host/b", 42))
		limited := answered(0, reset)
		limited.reading.Limited, limited.reading.Secondary, limited.reading.RetryAfter = true, true, time.Minute
		a.settle(mustTake(t, a, 1, 50), "ListRepos", "core", limited)
		if admittedAt(alsoA, 0) {
			t.Error("a write on /a after a secondary limit on /a = admitted, want held")
		}
		if !admittedAt(b, 50) {
			t.Error("a read on /b after a secondary limit on /a = held, want admitted")
		}
	})
}

// TestAJoinMovesThePendingAccountIntoTheKnownOne holds FA §4.5 "How a client
// learns its quota": everything a pending account counts moves into the
// known account in one step, and nothing it spent goes uncounted.
func TestAJoinMovesThePendingAccountIntoTheKnownOne(t *testing.T) {
	clock := newFakeClock()
	reset := clock.read().Add(time.Hour)
	q := accountOf("https://host", 42)
	t.Run("a_settled_pending_unit_counts_against_the_known_figure", func(t *testing.T) {
		reg := NewRegistry()
		known := joinedGovernor(clock, 50, reg, q)
		known.settle(mustTake(t, known, 1, 50), "ListRepos", "core", answered(51, reset))
		pending := ledgerGovernor(clock, 50)
		pending.settle(mustTake(t, pending, 1, 50), "ListRepos", "core", answered(4000, reset))
		if !admittedAt(known, 50) {
			t.Fatal("Setup: the known client's read at 51 before the join = held, want admitted")
		}
		pending.join(q, reg.account(q))
		if admittedAt(known, 50) {
			t.Error("the known client's read at 51 after a joined unit = admitted, want held")
		}
		if got := pending.quota(); got != q {
			t.Errorf("the joined client's quota = %+v, want %+v", got, q)
		}
	})
	t.Run("an_attempt_in_flight_settles_where_the_join_moved_it", func(t *testing.T) {
		reg := NewRegistry()
		known := joinedGovernor(clock, 50, reg, q)
		for range 7 {
			known.settle(mustTake(t, known, 1, 0), "ListRepos", "core", answered(60, reset))
		}
		pending := ledgerGovernor(clock, 50)
		for range 2 {
			pending.settle(mustTake(t, pending, 1, 0), "ListRepos", "core", answered(4000, reset))
		}
		late := mustTake(t, pending, 1, 0)
		pending.join(q, reg.account(q))
		known.settle(mustTake(t, known, 1, 0), "ListRepos", "core", answered(60, reset))
		pending.settle(late, "ListRepos", "core", answered(51, reset))
		if admittedAt(pending, 50) {
			t.Error("the moved client's read after its late answer read 51 = admitted, want held: units committed after the join count")
		}
		if n := reg.account(q).pools["core"].outstanding; n != 0 {
			t.Errorf("reservations outstanding after the moved attempt settled = %d, want 0", n)
		}
	})
	t.Run("the_known_spend_already_pruned_counts_against_a_joined_figure", func(t *testing.T) {
		reg := NewRegistry()
		known := joinedGovernor(clock, 50, reg, q)
		for _, remaining := range []int{4000, 3999, 3998} {
			known.settle(mustTake(t, known, 1, 0), "ListRepos", "core", answered(remaining, reset))
		}
		pending := ledgerGovernor(clock, 50)
		pending.settle(mustTake(t, pending, 1, 0), "ListRepos", "core", answered(53, reset))
		pending.join(q, reg.account(q))
		if admittedAt(pending, 50) {
			t.Error("the joined client's read at 53 after three known units in the window = admitted, want held")
		}
	})
	t.Run("a_reservation_moves_with_the_join", func(t *testing.T) {
		reg := NewRegistry()
		known := joinedGovernor(clock, 50, reg, q)
		known.settle(mustTake(t, known, 1, 0), "ListRepos", "core", answered(51, reset))
		pending := ledgerGovernor(clock, 50)
		mustTake(t, pending, 1, 0)
		if !admittedAt(known, 50) {
			t.Fatal("Setup: the known client's read at 51 before the join = held, want admitted")
		}
		pending.join(q, reg.account(q))
		if admittedAt(known, 50) {
			t.Error("the known client's read at 51 beside a moved reservation = admitted, want held")
		}
	})
	t.Run("holds_keep_the_later_deadline", func(t *testing.T) {
		reg := NewRegistry()
		known := joinedGovernor(clock, 50, reg, q)
		pending := ledgerGovernor(clock, 50)
		limited := settlement{name: "core", wrote: true, answered: true, reading: limits.Reading{Limited: true, RetryAfter: 10 * time.Minute, Remaining: limits.RemainingUnknown}}
		pending.settle(mustTake(t, pending, 1, 0), "ListRepos", "core", limited)
		pending.join(q, reg.account(q))
		if _, held, ok := known.take("ListRepos", "core", 1, 0); ok || held.until.Sub(clock.read()) != 10*time.Minute {
			t.Errorf("the known client's write after a joined 10-minute hold = admitted %v until +%v, want held 10m", ok, held.until.Sub(clock.read()))
		}
	})
	t.Run("a_known_client_never_joins_again", func(t *testing.T) {
		reg := NewRegistry()
		g := joinedGovernor(clock, 50, reg, q)
		other := accountOf("https://host", 7)
		g.join(other, reg.account(other))
		if got := g.quota(); got != q {
			t.Errorf("a known client's quota after a second join = %+v, want %+v kept", got, q)
		}
	})
}

// TestAConnBuiltByHandKeepsAnAccountOfItsOwn holds the nil registry: a
// connection with none spends accounts no other connection shares.
func TestAConnBuiltByHandKeepsAnAccountOfItsOwn(t *testing.T) {
	var reg *Registry
	q := accountOf("https://host", 42)
	if first, second := reg.account(q), reg.account(q); first == second {
		t.Error("a nil registry answered one account twice, want an account of its own each time")
	}
}
