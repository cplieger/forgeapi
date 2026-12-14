package transport

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

func anonymous() option {
	return func(s *Settings) { s.Credential, s.Anonymous = nil, true }
}

func TestAnAnonymousConnectionSendsOnlyWhatItsCallIsServed(t *testing.T) {
	read := &Request{Op: "ReadRepo", Method: http.MethodGet, Path: "/repos/a/b", Exchange: ExchangeRead, Replay: ReplayRead}
	cases := []struct {
		name  string
		state []bool
		sends bool
	}{
		{name: "unstated", sends: false},
		{name: "not_served", state: []bool{false}, sends: false},
		{name: "served", state: []bool{true}, sends: true},
		{name: "served_inside_a_call_not_served", state: []bool{false, true}, sends: false},
		{name: "not_served_inside_a_served_call", state: []bool{true, false}, sends: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var sent atomic.Int32
			var auth atomic.Value
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sent.Add(1)
				auth.Store(r.Header.Get("Authorization"))
				_, _ = w.Write([]byte(`{}`))
			}))
			t.Cleanup(srv.Close)
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, anonymous())
			ctx := Call(t.Context(), read.Op)
			for _, served := range tc.state {
				ctx = WithAnonymous(ctx, served)
			}
			req := *read
			_, err := c.Do(ctx, &req)
			if tc.sends {
				if err != nil || sent.Load() != 1 || auth.Load() != "" {
					t.Errorf("Do = %v, sent %d with Authorization %q, want one request with none", err, sent.Load(), auth.Load())
				}
				return
			}
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.AnonymousRefused || fe.Status != 0 {
				t.Errorf("Do = %v, want %q, status 0", err, codes.AnonymousRefused)
			}
			if n := sent.Load(); n != 0 {
				t.Errorf("the refused call sent %d requests, want none", n)
			}
		})
	}
}

func TestOpenRefusesNeitherOrBothCredentialAndAnonymous(t *testing.T) {
	for name, edit := range map[string]option{
		"neither": func(s *Settings) { s.Credential = nil },
		"both":    func(s *Settings) { s.Anonymous = true },
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Open(&Config{WebBaseURL: "http://127.0.0.1:1"}, settingsFor(loopbackOptions(edit)...), testOptions())
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.ConnectionInvalid {
				t.Errorf("Open = %v, want %q", err, codes.ConnectionInvalid)
			}
		})
	}
}

// TestAnAnonymousClientHoldsNoMutationReserve holds that an anonymous client's
// reads at 30 and at 1 of a pool of 60 are sent, and a credentialed client's
// are deferred.
func TestAnAnonymousClientHoldsNoMutationReserve(t *testing.T) {
	for _, remaining := range []string{"30", "1"} {
		for _, tc := range []struct {
			name     string
			extra    []option
			deferred bool
		}{
			{name: "anonymous_at_" + remaining, extra: []option{anonymous()}},
			{name: "credentialed_at_" + remaining, deferred: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c, sent := pooledConn(t, map[string][3]string{"/repos/a/b": {"core", remaining, "60"}}, 50, nil, tc.extra...)
				for read := 1; read <= 2; read++ {
					ctx := WithAnonymous(Call(t.Context(), "ReadRepo"), true)
					_, err := c.Do(ctx, &Request{Op: "ReadRepo", Method: http.MethodGet, Path: "/repos/a/b", Exchange: ExchangeRead, Replay: ReplayRead})
					if read == 1 && err != nil {
						t.Fatalf("Setup: the first ReadRepo = %v, want nil", err)
					}
					if read == 2 && IsDeferred(err) != tc.deferred {
						t.Errorf("ReadRepo with %s of 60 left = %v, want deferred %v", remaining, err, tc.deferred)
					}
				}
				want := int64(2)
				if tc.deferred {
					want = 1
				}
				if got := sent("/repos/a/b"); got != want {
					t.Errorf("the instance saw %d request(s), want %d", got, want)
				}
			})
		}
	}
}
