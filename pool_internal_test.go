package forgeapi

import (
	"net/http"
	"testing"

	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// TestADriverRequestIsDeclaredByItsRow holds every request a driver sends to
// its row: the row's kind, replay policy, pool and price, and a row the spec
// does not declare leaves the request undeclared, which the transport refuses
// before sending.
func TestADriverRequestIsDeclaredByItsRow(t *testing.T) {
	h := giteaNewHarness(t, map[string]string{})
	conn := h.driver.core
	req := declare(conn, "GET /user", &transport.Request{Op: "Whoami", Method: http.MethodGet})
	want := transport.Row{Name: "GET /user", Pool: PoolService, Estimate: 1}
	if req.Exchange != transport.ExchangeRead || req.Replay != transport.ReplayRead || req.Row != want {
		t.Errorf("declare(Whoami, GET /user) = %v, %v, %+v, want a read resent as a read on %+v", req.Exchange, req.Replay, req.Row, want)
	}
	for _, c := range []struct{ op, row string }{{"Whoami", "GET /nowhere"}, {"NoSuchOperation", "GET /user"}} {
		req := declare(conn, c.row, &transport.Request{Op: c.op, Method: http.MethodGet, Path: "/user"})
		if req.Exchange != 0 || req.Replay != 0 || req.Row != (transport.Row{}) {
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
