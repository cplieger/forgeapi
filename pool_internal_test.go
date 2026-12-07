package forgeapi

import (
	"net/http"
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// TestADriverRequestIsDeclaredByItsRow holds every request a driver sends to
// its row: the row's kind, replay and redirect policies, pool, price and query
// keys, and a row the spec does not declare leaves the request undeclared,
// which the transport refuses before sending.
func TestADriverRequestIsDeclaredByItsRow(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{})
	conn := h.driver.core
	for _, c := range []struct {
		op, row    string
		query      []string
		noRedirect bool
	}{
		{op: "Whoami", row: "GET /user", noRedirect: true},
		{op: "ListRepos", row: "GET /user/repos", query: []string{"page", "limit"}},
	} {
		req := declare(conn, c.row, &transport.Request{Op: c.op, Method: http.MethodGet})
		if req.Exchange != transport.ExchangeRead || req.Replay != transport.ReplayRead || req.NoRedirect != c.noRedirect {
			t.Errorf("declare(%s, %s) = %v, %v, NoRedirect %v, want a read resent as a read, NoRedirect %v", c.op, c.row, req.Exchange, req.Replay, req.NoRedirect, c.noRedirect)
		}
		if got := req.Row; got.Name != c.row || got.Pool != PoolService || got.Estimate != 1 || got.Points != 0 || !slices.Equal(got.Query, c.query) {
			t.Errorf("declare(%s, %s) = row %+v, want %s on %s at estimate 1 declaring %v", c.op, c.row, got, c.row, PoolService, c.query)
		}
	}
	for _, c := range []struct{ op, row string }{{"Whoami", "GET /nowhere"}, {"NoSuchOperation", "GET /user"}} {
		req := declare(conn, c.row, &transport.Request{Op: c.op, Method: http.MethodGet, Path: "/user"})
		if req.Exchange != 0 || req.Replay != 0 || req.NoRedirect || req.Row.Name != "" || req.Row.Pool != "" || req.Row.Query != nil {
			t.Errorf("declare(%s, %s) = %+v, want it undeclared", c.op, c.row, req)
		}
		_, err := conn.Do(t.Context(), req)
		var fe *transport.Failure
		if !giteaAsForgeError(err, &fe) || fe.Code != CodeRequestInvalid {
			t.Errorf("sending %s's undeclared %s = %v, want %s", c.op, c.row, err, CodeRequestInvalid)
		}
	}
	if got := h.instance.arrived(); len(got) != 0 {
		t.Errorf("the instance saw %v, want nothing: an undeclared request is refused before it is sent", got)
	}
}
