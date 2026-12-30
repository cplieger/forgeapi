package transport

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/go/httpclient/v2"
	"github.com/cplieger/go/ssrf/v2"
)

// What every library of the family says of these.
const (
	noRoute          = "The server's machine cannot be reached over the network."
	unknownAuthority = "The server's certificate comes from an authority that this app does not trust."
	notAllowed       = "The address leads to a place that is not allowed."
	notHTTP          = "The server's answer is not valid HTTP."
	proxyRefused     = "The proxy refused to connect to the server."
)

func TestTheRetryableRuleFollowsKindAndStatus(t *testing.T) {
	for _, test := range []struct {
		name   string
		kind   codes.Kind
		status int
		want   bool
	}{
		{name: "a_transport_failure", kind: codes.KindTransient, want: true},
		{name: "a_throttle", kind: codes.KindRateLimited, status: http.StatusForbidden, want: true},
		{name: "a_deferral", kind: codes.KindDeferred, want: true},
		{name: "a_server_failure_mapped_upstream", kind: codes.KindUpstream, status: http.StatusInternalServerError, want: true},
		{name: "a_timeout_status", kind: codes.KindUpstream, status: http.StatusRequestTimeout, want: true},
		{name: "a_429_mapped_forbidden", kind: codes.KindForbidden, status: http.StatusTooManyRequests, want: true},
		{name: "a_dead_credential", kind: codes.KindUnauthorized, status: http.StatusUnauthorized},
		{name: "a_missing_permission", kind: codes.KindForbidden, status: http.StatusForbidden},
		{name: "a_validation_refusal", kind: codes.KindUpstream, status: http.StatusUnprocessableEntity},
		{name: "a_local_refusal", kind: codes.KindUnknown},
		{name: "a_refused_handshake", kind: codes.KindUpstream},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := Retryable(test.kind, test.status); got != test.want {
				t.Errorf("Retryable(%v, %d) = %v, want %v", test.kind, test.status, got, test.want)
			}
		})
	}
}

// dialTimeoutError is the error net answers a dial whose own deadline passed, the one
// errors.Is reports as context.DeadlineExceeded.
func dialTimeoutError(t *testing.T) error {
	t.Helper()
	_, err := (&net.Dialer{Deadline: time.Now().Add(-time.Second)}).Dial("tcp", "192.0.2.1:443")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Setup: an expired dial = %v, want an error matching context.DeadlineExceeded", err)
	}
	return err
}

// dialFailed is ssrf's error for a dial no address answered: fixed text, the last
// address's error beneath it.
type dialFailed struct{ err error }

func (*dialFailed) Error() string   { return "dial: all 1 addresses failed" }
func (e *dialFailed) Unwrap() error { return e.err }

func unroutable(errno syscall.Errno) error {
	return &dialFailed{err: &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", errno)}}
}

type failureCase struct {
	err  error
	name string
	code string
	// reason is the message's words for the failure, after any "cannot reach
	// the forge: " prefix.
	reason    string
	kind      codes.Kind
	retryable bool
	// notRetried is a retryable failure the library leaves to its caller.
	notRetried bool
	// timedOut is a failure an attempt's own time bound ended.
	timedOut bool
}

func failureCases(t *testing.T) []failureCase {
	t.Helper()
	unreachable := func(name string, err error, reason string) failureCase {
		return failureCase{name: name, err: err, code: codes.Unreachable, reason: reason, kind: codes.KindTransient, retryable: true}
	}
	refused := func(name string, err error, code, reason string) failureCase {
		return failureCase{name: name, err: err, code: code, reason: reason, kind: codes.KindUpstream}
	}
	timedOut := unreachable("a_live_operations_dial_timeout", &dialFailed{err: dialTimeoutError(t)}, httpclient.CauseTimeout.Describe())
	timedOut.notRetried, timedOut.timedOut = true, true
	lookup := &net.DNSError{Err: "no such host", Name: "forge.example", IsNotFound: true}
	denied := ssrf.NewError(ssrf.KindPolicyDenied, "SSRF dial: resolved IP is not public", nil)
	return []failureCase{
		unreachable("no_route_to_host", unroutable(syscall.EHOSTUNREACH), noRoute),
		unreachable("network_unreachable", unroutable(syscall.ENETUNREACH), noRoute),
		unreachable("nothing_listening", unroutable(syscall.ECONNREFUSED), httpclient.CauseRefused.Describe()),
		unreachable("a_reset_connection", unroutable(syscall.ECONNRESET), httpclient.CauseReset.Describe()),
		unreachable("a_failed_lookup", ssrf.NewError(ssrf.KindDNSFailed, "dial: DNS lookup failed", lookup), "The server's name leads to no address."),
		timedOut,
		refused("a_policy_refusal", denied, codes.PrivateAddressRefused, notAllowed),
		refused("a_wrapped_policy_refusal", fmt.Errorf("proxy dial: %w", denied), codes.PrivateAddressRefused, notAllowed),
		refused("a_non_public_address", ssrf.NewError(ssrf.KindNonPublicIP, "", nil), codes.PrivateAddressRefused, "The address is not public, and only public ones are allowed."),
		refused("a_refused_port", ssrf.NewError(ssrf.KindBadPort, "", nil), codes.RedirectPortRefused, "The address uses a port that is not allowed."),
		refused("an_invalid_address", ssrf.NewError(ssrf.KindInvalidURL, "", nil), "", "The address is not a valid web address."),
		refused("an_untrusted_certificate", &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}, codes.TLSRefused, unknownAuthority),
		refused("a_peer_that_is_not_tls", tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}, codes.TLSRefused, "The secure connection to the server failed."),
		refused("a_plaintext_answer", http.ErrSchemeMismatch, codes.TLSRefused, "The server answers in plain HTTP where HTTPS is expected."),
		refused("a_peer_alert", &net.OpError{Op: "remote error", Err: errors.New("tls: certificate required")}, codes.TLSRefused, "The server ended the secure connection: certificate required."),
		refused("a_bare_unknown_authority", x509.UnknownAuthorityError{}, codes.TLSRefused, unknownAuthority),
		refused("a_bare_hostname_mismatch", x509.HostnameError{Certificate: &x509.Certificate{}, Host: "forge.example"}, codes.TLSRefused, "The server's certificate has no list of names (SAN), and needs one."),
		refused("a_bare_invalid_certificate", x509.CertificateInvalidError{Cert: &x509.Certificate{}, Reason: x509.Expired}, codes.TLSRefused, "The server's certificate has expired, or is not valid yet."),
	}
}

// failingConn answers every attempt with err from beneath the retry layer, as the
// wire would, and counts the attempts.
func failingConn(t *testing.T, err error, extra ...option) (*Conn, *atomic.Int64) {
	t.Helper()
	attempts := &atomic.Int64{}
	wire := roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts.Add(1)
		return nil, err
	})
	opts := append([]option{withWireTransport(wire)}, extra...)
	return openTestConn(t, Config{WebBaseURL: "http://forge.example"}, opts...), attempts
}

func TestATransportFailureIsClassifiedByWhatAnotherAttemptCanChange(t *testing.T) {
	for _, test := range failureCases(t) {
		t.Run(test.name, func(t *testing.T) {
			c, _ := failingConn(t, test.err, withRetries(0))
			_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("Do over %v = %v, want a *forgeapi.Error", test.err, err)
			}
			if fe.Code != test.code || fe.Kind != test.kind || fe.Status != 0 || fe.Retryable != test.retryable {
				t.Errorf("Do over %v = (code %q, kind %v, status %d, retryable %v), want (%q, %v, 0, %v)",
					test.err, fe.Code, fe.Kind, fe.Status, fe.Retryable, test.code, test.kind, test.retryable)
			}
			if fe.TimedOut != test.timedOut {
				t.Errorf("Do over %v = TimedOut %t, want %t", test.err, fe.TimedOut, test.timedOut)
			}
			want := test.reason
			if test.code == codes.Unreachable {
				want = "cannot reach the forge: " + want
			}
			if got := fe.Message.String(); got != want {
				t.Errorf("Do over %v = message %q, want %q", test.err, got, want)
			}
		})
	}
	t.Run("the_operations_deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			wire := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				<-r.Context().Done()
				return nil, r.Context().Err()
			})
			c := openTestConn(t, Config{WebBaseURL: "http://forge.example"},
				withWireTransport(wire), withRetries(0), withOperationTimeout(10*time.Millisecond))
			_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
			if !errors.Is(err, context.DeadlineExceeded) || errors.As(err, new(*Failure)) {
				t.Errorf("Do past the operation deadline = %v, want the bare deadline sentinel", err)
			}
		})
	})
	t.Run("the_callers_cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		wire := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			cancel()
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
		c := openTestConn(t, Config{WebBaseURL: "http://forge.example"}, withWireTransport(wire), withRetries(0))
		_, err := c.Do(ctx, &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
		if !errors.Is(err, context.Canceled) || errors.As(err, new(*Failure)) {
			t.Errorf("Do after the caller cancelled = %v, want the bare cancellation sentinel", err)
		}
	})
}

// A dial timeout is retryable but not retried: a second attempt timing out too ends
// as the operation's own deadline, which names no host.
func TestTheLibraryRetriesExactlyTheTransportFailuresItCallsRetryable(t *testing.T) {
	cases := append(failureCases(t),
		failureCase{name: "its_own_refusal_from_beneath_the_call", err: &Failure{Code: codes.RedirectHopCap, Kind: codes.KindUpstream}},
	)
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, attempts := failingConn(t, test.err, withRetries(1), withOperationTimeout(time.Hour))
				_, _ = c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
				want := int64(1)
				if test.retryable && !test.notRetried {
					want = 2
				}
				if got := attempts.Load(); got != want {
					t.Errorf("Do over %v made %d attempt(s), want %d", test.err, got, want)
				}
			})
		})
	}
}

// handshakeCounter starts a TLS server that counts the handshakes it is offered.
func handshakeCounter(t *testing.T, cfg *tls.Config) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	offered := &atomic.Int64{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	cfg.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		offered.Add(1)
		return nil, nil
	}
	srv.TLS = cfg
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, offered
}

func tlsConn(t *testing.T, conn *Config) *Conn {
	t.Helper()
	c, err := Open(conn, settingsFor(
		withCredentialSource(stubCredential{}),
		withPrivateAddresses(true),
		withRetries(2),
		withLogger(discardLogger()),
	), testOptions())
	if err != nil {
		t.Fatalf("Setup: Open(%q): %v", conn.WebBaseURL, err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestAnUntrustedCertificateIsRefusedOnce(t *testing.T) {
	srv, offered := handshakeCounter(t, &tls.Config{MinVersion: tls.VersionTLS12})
	c := tlsConn(t, &Config{WebBaseURL: srv.URL})
	_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.TLSRefused || fe.Retryable {
		t.Fatalf("a read from an instance whose certificate no trusted CA signed = %v, want code %q, not retryable", err, codes.TLSRefused)
	}
	if got := offered.Load(); got != 1 {
		t.Errorf("the instance was offered %d handshake(s), want 1: another attempt meets the same certificate", got)
	}
}

func TestAPeerThatRefusesTheHandshakeIsRefusedOnce(t *testing.T) {
	srv, offered := handshakeCounter(t, &tls.Config{MinVersion: tls.VersionTLS12, ClientAuth: tls.RequireAndVerifyClientCert})
	c := tlsConn(t, &Config{
		WebBaseURL: srv.URL,
		CABytes:    pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}),
	})
	_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.TLSRefused || fe.Retryable {
		t.Fatalf("a read from an instance requiring a client certificate it was not given = %v, want code %q, not retryable", err, codes.TLSRefused)
	}
	if got := offered.Load(); got != 1 {
		t.Errorf("the instance was offered %d handshake(s), want 1: another attempt meets the same refusal", got)
	}
}

// A dial that times out on every address while the operation has time left answers
// unreachable, rather than ending as the operation's own deadline.
func TestABlackholedDialAnswersUnreachable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := openPipedConn(t, "http://forge.example", drain, withRetries(2), withOperationTimeout(time.Hour))
		dials := &atomic.Int64{}
		c.wire.open.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			dials.Add(1)
			timer := time.NewTimer(dialTimeout)
			defer timer.Stop()
			select {
			case <-timer.C:
				return nil, &dialFailed{err: &net.OpError{Op: "dial", Net: "tcp", Err: context.DeadlineExceeded}}
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		started := time.Now()
		_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
		var fe *Failure
		if !asError(err, &fe) || fe.Code != codes.Unreachable || !fe.Retryable {
			t.Fatalf("a read whose every dial timed out = %v, want code %q, retryable", err, codes.Unreachable)
		}
		if got, want := fe.Message.String(), "cannot reach the forge: "+httpclient.CauseTimeout.Describe(); got != want {
			t.Errorf("the failure = message %q, want %q", got, want)
		}
		if got := dials.Load(); got != 1 {
			t.Errorf("the read dialled %d time(s), want 1", got)
		}
		if waited := time.Since(started); waited != dialTimeout {
			t.Errorf("the read failed after %v, want the one dial's %v", waited, dialTimeout)
		}
	})
}

// cutBody is a body the connection dropped partway through.
type cutBody struct{ sent bool }

func (b *cutBody) Read(p []byte) (int, error) {
	if b.sent {
		return 0, io.ErrUnexpectedEOF
	}
	b.sent = true
	return copy(p, "{"), nil
}

func (*cutBody) Close() error { return nil }

func bodyAnswer(status int, body func() io.ReadCloser) roundTripFunc {
	return func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
			Body: body(), Request: r,
		}, nil
	}
}

// readCut is the error a body read meets when the route to the instance goes
// mid-answer: net's own, naming both ends of the socket.
var readCut = &net.OpError{
	Op: "read", Net: "tcp",
	Source: &net.TCPAddr{IP: net.IPv4(10, 9, 8, 7), Port: 41234},
	Addr:   &net.TCPAddr{IP: net.IPv4(140, 82, 112, 3), Port: 443},
	Err:    os.NewSyscallError("read", syscall.EHOSTUNREACH),
}

// failingBody answers its first read with err.
type failingBody struct{ err error }

func (b failingBody) Read([]byte) (int, error) { return 0, b.err }

func (failingBody) Close() error { return nil }

func TestABodyFailureIsClassifiedApartFromReachability(t *testing.T) {
	over := func(n int) func() io.ReadCloser {
		return func() io.ReadCloser { return io.NopCloser(strings.NewReader(strings.Repeat("a", n+1))) }
	}
	cut := func() io.ReadCloser { return &cutBody{} }
	unrouted := func() io.ReadCloser { return failingBody{err: readCut} }
	for _, test := range []struct {
		name      string
		wire      roundTripFunc
		code      string
		message   string
		kind      codes.Kind
		retryable bool
	}{
		{name: "an_api_answer_over_its_bound", wire: bodyAnswer(http.StatusOK, over(16)), code: codes.ResponseTooLarge, message: "response body exceeds 16 bytes", kind: codes.KindUpstream},
		{name: "an_api_answer_cut_short", wire: bodyAnswer(http.StatusOK, cut), message: "lost the answer from the forge: " + httpclient.CauseReset.Describe(), kind: codes.KindTransient, retryable: true},
		{name: "an_api_answer_whose_route_went", wire: bodyAnswer(http.StatusOK, unrouted), message: "lost the answer from the forge: " + noRoute, kind: codes.KindTransient, retryable: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var buf bytes.Buffer
			c := openTestConn(t, Config{WebBaseURL: "http://forge.example"}, withWireTransport(test.wire), withLogger(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))))
			_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user", MaxBytes: 16})
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("the read = %v, want a *forgeapi.Error", err)
			}
			if fe.Code != test.code || fe.Kind != test.kind || fe.Status != http.StatusOK || fe.Retryable != test.retryable {
				t.Errorf("the read = (code %q, kind %v, status %d, retryable %v), want (%q, %v, 200, %v)",
					fe.Code, fe.Kind, fe.Status, fe.Retryable, test.code, test.kind, test.retryable)
			}
			if got := fe.Message.String(); got != test.message {
				t.Errorf("the read = message %q, want %q", got, test.message)
			}
			if !strings.Contains(buf.String(), test.message) {
				t.Errorf("the log = %s, want a line carrying %q", buf.String(), test.message)
			}
			if got := strings.Contains(buf.String(), `"cause":"`+fe.Word+`"`); got != (fe.Word != "") {
				t.Errorf("the log = %s, want the cause %q", buf.String(), fe.Word)
			}
			for _, end := range []string{"10.9.8.7", "41234", "140.82.112.3"} {
				if strings.Contains(buf.String(), end) {
					t.Errorf("the log = %s, want no %q", buf.String(), end)
				}
			}
		})
	}
}

// A refusal whose body was not read still carries its answer's own figures, read off
// the headers that arrived, so its remaining figure never reads a spent budget it did
// not state.
func TestABodyFailureCarriesItsAnswersFigures(t *testing.T) {
	answering := func(body func() io.ReadCloser) roundTripFunc {
		return func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusForbidden, Header: http.Header{"Content-Type": {"application/json"}, "Ratelimit": {"r=4000;t=60"}},
				Body: body(), Request: r,
			}, nil
		}
	}
	over := func() io.ReadCloser { return io.NopCloser(strings.NewReader(strings.Repeat("a", 17))) }
	c := openTestConn(t, Config{WebBaseURL: "http://forge.example"}, withWireTransport(answering(over)))
	_, err := c.Do(t.Context(), &Request{Op: "Whoami", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user", MaxBytes: 16})
	var fe *Failure
	if !asError(err, &fe) || fe.Status != http.StatusForbidden || fe.Remaining != 4000 || fe.Reset.IsZero() {
		t.Errorf("a 403 over its bound = %v, want status 403 with the answer's remaining 4000 and its reset", err)
	}
}
