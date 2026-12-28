package transport

import (
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/go/ssrf/v2"
)

// A failure is unsent where no part of the request could have reached the
// instance's HTTP layer, whatever path it asked for: a lookup, a failed dial,
// a TLS verdict, an address refusal, and a proxy's lookup, dial, timeout or
// unavailable answer. A failure after the headers were written is not, except
// a TLS verdict. A reset after the dial, a proxy that closed the connection and
// any other failure may pass by the next request.
func TestAFailureIsUnsentOnlyWhereNoRequestCouldHaveReachedTheInstance(t *testing.T) {
	wrap := func(err error) error { return &url.Error{Op: "Get", URL: "https://forge.example.com/x", Err: err} }
	for _, test := range []struct {
		name   string
		err    error
		wrote  bool
		unsent bool
	}{
		{name: "a_lookup_that_found_no_host", err: wrap(&net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "forge.example.com", IsNotFound: true}}), unsent: true},
		{name: "a_dial_nothing_accepted", err: wrap(&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}), unsent: true},
		{name: "a_dial_with_no_route_to_the_host", err: wrap(&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.EHOSTUNREACH)}), unsent: true},
		{name: "a_dial_on_an_unreachable_network", err: wrap(&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ENETUNREACH)}), unsent: true},
		{name: "a_dial_that_timed_out", err: wrap(&net.OpError{Op: "dial", Err: os.ErrDeadlineExceeded}), unsent: true},
		{name: "a_certificate_no_root_signed", err: wrap(x509.UnknownAuthorityError{}), unsent: true},
		{name: "an_address_outside_the_policy", err: wrap(&ssrf.Error{Kind: ssrf.KindNonPublicIP}), unsent: true},
		{name: "a_proxy_lookup", err: wrap(&ssrf.ProxyError{Reason: ssrf.ProxyLookupFailed}), unsent: true},
		{name: "a_proxy_dial", err: wrap(&ssrf.ProxyError{Reason: ssrf.ProxyDialFailed}), unsent: true},
		{name: "a_proxy_timeout", err: wrap(&ssrf.ProxyError{Reason: ssrf.ProxyTimeout}), unsent: true},
		{name: "a_proxy_that_could_not_reach_the_forge", err: wrap(&ssrf.ProxyError{Reason: ssrf.ProxyUnavailable}), unsent: true},
		{name: "a_certificate_refused_after_the_headers_were_written", err: wrap(x509.UnknownAuthorityError{}), wrote: true, unsent: true},
		{name: "an_answer_that_timed_out_after_the_headers_were_written", err: wrap(&net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}), wrote: true},
		{name: "a_refused_dial_reported_after_a_write", err: wrap(&net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}), wrote: true},
		{name: "a_reset", err: wrap(&net.OpError{Op: "read", Err: os.NewSyscallError("read", syscall.ECONNRESET)})},
		{name: "a_proxy_that_closed_the_connection", err: wrap(&ssrf.ProxyError{Reason: ssrf.ProxyClosed})},
		{name: "an_unnamed_failure", err: wrap(errors.New("something else"))},
	} {
		t.Run(test.name, func(t *testing.T) {
			code, _, _ := failureOf(test.err)
			if got := unsentCause(test.err, code, test.wrote); got != test.unsent {
				t.Errorf("unsentCause(%v, wrote %t) = %t, want %t", test.err, test.wrote, got, test.unsent)
			}
		})
	}
}

// transportError marks a failure unsent from the latest attempt's own write:
// a timeout after the headers were written is the instance's answer running
// late, and the same timeout at the dial never reached it.
func TestTransportErrorReadsTheLatestAttemptsWrite(t *testing.T) {
	c := openTestConn(t, Config{WebBaseURL: "https://forge.example.com"})
	for _, test := range []struct {
		name   string
		err    error
		wrote  bool
		unsent bool
	}{
		{name: "a_timeout_after_the_headers_were_written", err: &url.Error{Op: "Get", Err: &net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}}, wrote: true},
		{name: "a_timeout_at_the_dial", err: &url.Error{Op: "Get", Err: &net.OpError{Op: "dial", Err: os.ErrDeadlineExceeded}}, unsent: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := withTries(t.Context())
			triesOf(ctx).ended(nil, test.err, nil, nil, test.wrote)
			got := c.transportError(ctx, &Request{Op: "Read", Method: http.MethodGet, Path: "/x"}, test.err, time.Now())
			fe, ok := errors.AsType[*Failure](got)
			if !ok {
				t.Fatalf("transportError = %v, want a *Failure", got)
			}
			if fe.Unsent != test.unsent {
				t.Errorf("transportError(wrote %t) Unsent = %t, want %t", test.wrote, fe.Unsent, test.unsent)
			}
		})
	}
}

// Go can write the first header of a cancelled HTTP/2 request after RoundTrip
// has returned. The watch hears of such an attempt as it ends, and never
// later, when the next attempt may be the one it is asked about.
func TestAWatchHearsOfAnAttemptBeforeItEndsAndNeverLater(t *testing.T) {
	var late func()
	wire := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		trace := httptrace.ContextClientTrace(r.Context())
		late = func() { trace.WroteHeaderField("Host", []string{r.Host}) }
		return nil, errors.New("cancelled while the header was being written")
	})
	c := openTestConn(t, Config{WebBaseURL: "http://127.0.0.1:1"}, withMutations(true), withWireTransport(wire))
	told := 0
	ctx, _ := WatchUnsent(Call(t.Context(), "Write"), func() { told++ })
	if _, err := c.Do(ctx, writeRequest()); err == nil {
		t.Fatal("Do = nil, want the failure")
	}
	if told != 1 {
		t.Errorf("the watch was told %d times by the end of the attempt, want once", told)
	}
	late()
	if told != 1 {
		t.Errorf("a header written after the end told the watch again, %d times in all", told)
	}
}
