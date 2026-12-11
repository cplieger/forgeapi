package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/go/masked"
)

// installationToken answers one token with the facts naming installation 42.
type installationToken struct{}

func (installationToken) Token(context.Context) (Acquired, error) {
	return Acquired{Token: masked.NewSecret("installation-token"), Facts: SourceFacts{Installation: 42, App: 7}}, nil
}

func (installationToken) Ready() bool { return true }

func reservedOn(a *quotaAccount) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, p := range a.pools {
		n += p.outstanding
	}
	return n
}

func TestATokenNamingAnInstallationJoinsTheReservationItWasAskedFor(t *testing.T) {
	reached, gate := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached <- struct{}{}
		<-gate
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	opts := testOptions()
	opts.Registry = NewRegistry()
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, opts, func(s *Settings) { s.Credential = installationToken{} })
	pending := c.gov.bound.Load().acct
	errs := make(chan error, 1)
	go func() { errs <- handoffRead(t.Context(), c) }()
	<-reached
	q := c.gov.quota()
	if q.Kind != QuotaInstallation || q.ID != 42 {
		t.Errorf("the quota once the token answered = %+v, want installation 42: the installation outranks the App", q)
	}
	if n := reservedOn(opts.Registry.account(q)); n != 1 {
		t.Errorf("reservations on installation 42 while the attempt is in flight = %d, want its 1", n)
	}
	if pending.moved != opts.Registry.account(q) {
		t.Error("the pending account was not moved into installation 42's")
	}
	close(gate)
	if err := <-errs; err != nil {
		t.Fatalf("the read = %v, want answered", err)
	}
	if n := reservedOn(opts.Registry.account(q)); n != 0 {
		t.Errorf("reservations on installation 42 after the answer = %d, want 0: it settled where it was moved", n)
	}
}
