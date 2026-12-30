package creds_test

import (
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/core/masked"
)

// A client ends where its credential becomes another one, and goes on where a
// second source serves the same.
func TestAWrapperSwappingCredentialsEndsItsClient(t *testing.T) {
	f := newForge(t, true)
	account := func(s *store, token string) *creds.StoredSource {
		rec := fresh(t, f.conn(), loopback()...)
		rec.Token = masked.NewSecret(token)
		return source(t, f.conn(), s, s.Seed(t, "k", rec).Binding, loopback()...)
	}
	for name, tc := range map[string]struct {
		second func(s *store) *creds.StoredSource
		sent   bool
	}{
		"another store":   {second: func(*store) *creds.StoredSource { return account(newStore(), "account-b") }},
		"another sign-in": {second: func(s *store) *creds.StoredSource { return account(s, "account-b") }},
		"the same row read": {second: func(s *store) *creds.StoredSource {
			return source(t, f.conn(), s, s.Saved(t, "k").Binding, loopback()...)
		}, sent: true},
	} {
		t.Run(name, func(t *testing.T) {
			before, _ := f.seen()
			first := newStore()
			s := &swap{first: account(first, "account-a").Acquire}
			var u unsent
			w := wrap(s.acquire)
			w.kind = forgeapi.CredKindRotatingOAuth
			c := mustOpen(t, f.conn(), w, loopback(u.hook())...)
			if err := read(t, c); err != nil {
				t.Fatalf("the first read = %v", err)
			}
			s.then = tc.second(first).Acquire
			s.swapped.Store(true)
			err := read(t, c)
			auths, _ := f.seen()
			auths = auths[len(before):]
			if tc.sent {
				if err != nil || !slices.Equal(auths, []string{"Bearer account-a", "Bearer account-a"}) {
					t.Errorf("the read after the swap = %v, the forge saw %q, want both reads sent with the one record's token", err, auths)
				}
				return
			}
			if codeOf(err) != forgeapi.CodeReconnectRequired || u.count() == 0 {
				t.Errorf("the read after the swap = %v with %d unsent, want CodeReconnectRequired and the attempt unsent", err, u.count())
			}
			if !slices.Equal(auths, []string{"Bearer account-a"}) {
				t.Errorf("the forge saw %q, want the first account's token once", auths)
			}
		})
	}
}
