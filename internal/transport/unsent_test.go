package transport

import (
	"crypto/x509"
	"errors"
	"net"
	"net/url"
	"os"
	"syscall"
	"testing"

	"github.com/cplieger/go/ssrf/v2"
)

// A failure is unsent where no part of the request could have reached the
// instance, whatever path it asked for: a lookup, a refused dial, a connect
// timeout, a TLS verdict, an address refusal, and a proxy's lookup, dial,
// timeout or unavailable answer. A reset, a proxy that closed the connection
// and an unnamed failure may pass by the next request, so they are not.
func TestAFailureIsUnsentOnlyWhereNoRequestCouldHaveReachedTheInstance(t *testing.T) {
	wrap := func(err error) error { return &url.Error{Op: "Get", URL: "https://forge.example.com/x", Err: err} }
	for _, test := range []struct {
		name   string
		err    error
		unsent bool
	}{
		{name: "a_lookup_that_found_no_host", err: wrap(&net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "forge.example.com", IsNotFound: true}}), unsent: true},
		{name: "a_dial_nothing_accepted", err: wrap(&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}), unsent: true},
		{name: "a_dial_that_timed_out", err: wrap(&net.OpError{Op: "dial", Err: os.ErrDeadlineExceeded}), unsent: true},
		{name: "a_certificate_no_root_signed", err: wrap(x509.UnknownAuthorityError{}), unsent: true},
		{name: "an_address_outside_the_policy", err: wrap(&ssrf.Error{Kind: ssrf.KindNonPublicIP}), unsent: true},
		{name: "a_proxy_lookup", err: wrap(&ssrf.ProxyError{Reason: ssrf.ProxyLookupFailed}), unsent: true},
		{name: "a_proxy_dial", err: wrap(&ssrf.ProxyError{Reason: ssrf.ProxyDialFailed}), unsent: true},
		{name: "a_proxy_timeout", err: wrap(&ssrf.ProxyError{Reason: ssrf.ProxyTimeout}), unsent: true},
		{name: "a_proxy_that_could_not_reach_the_forge", err: wrap(&ssrf.ProxyError{Reason: ssrf.ProxyUnavailable}), unsent: true},
		{name: "a_reset", err: wrap(&net.OpError{Op: "read", Err: os.NewSyscallError("read", syscall.ECONNRESET)})},
		{name: "a_proxy_that_closed_the_connection", err: wrap(&ssrf.ProxyError{Reason: ssrf.ProxyClosed})},
		{name: "an_unnamed_failure", err: wrap(errors.New("something else"))},
	} {
		t.Run(test.name, func(t *testing.T) {
			code, _, _ := failureOf(test.err)
			if got := unsentCause(test.err, code); got != test.unsent {
				t.Errorf("unsentCause(%v) = %t, want %t", test.err, got, test.unsent)
			}
		})
	}
}
