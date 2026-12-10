package transport

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

var proxySchemes = []string{schemeHTTP, schemeSOCKS5, schemeSOCKS5H}

// TestABaseOutsideTheAddressPolicyIsRefusedAtOpen holds FA §4.10's base rules on
// a direct connection and through each proxy mode: on a proxied connection the
// destination's host form is still the client's to check.
func TestABaseOutsideTheAddressPolicyIsRefusedAtOpen(t *testing.T) {
	cases := []struct {
		name, base, code string
	}{
		{name: "userinfo", base: "https://user@forge.example.com", code: codes.ConnectionInvalid},
		{name: "a_query", base: "https://forge.example.com/?private_token=x", code: codes.ConnectionInvalid},
		{name: "a_fragment", base: "https://forge.example.com/#top", code: codes.ConnectionInvalid},
		{name: "plain_http", base: "http://forge.example.com", code: codes.PlaintextRefused},
		{name: "a_private_literal", base: "https://10.1.2.3", code: codes.PrivateAddressRefused},
		{name: "a_private_ipv6_literal", base: "https://[fd00::1]", code: codes.PrivateAddressRefused},
		{name: "a_loopback_literal", base: "https://127.0.0.1", code: codes.PrivateAddressRefused},
		{name: "a_single_label_host", base: "https://forge", code: codes.PrivateAddressRefused},
	}
	for _, proxy := range append([]string{""}, proxySchemes...) {
		via := "direct"
		conn := Config{}
		if proxy != "" {
			via, conn.Proxy = proxy, proxy+"://proxy.example.com:1080"
		}
		t.Run(via, func(t *testing.T) {
			for _, test := range cases {
				t.Run(test.name, func(t *testing.T) {
					conn := conn
					conn.WebBaseURL = test.base
					_, err := Open(&conn, settingsFor(withCredentialSource(stubCredential{}), withLogger(discardLogger())), testOptions())
					var fe *Failure
					if !asError(err, &fe) || fe.Code != test.code {
						t.Errorf("Open(%q) = %v, want %q", test.base, err, test.code)
					}
				})
			}
			t.Run("each_private_form_under_the_opt_in", func(t *testing.T) {
				for _, base := range []string{"https://10.1.2.3", "https://forge"} {
					conn := conn
					conn.WebBaseURL = base
					c, err := Open(&conn, settingsFor(withCredentialSource(stubCredential{}), withPrivateAddresses(true), withLogger(discardLogger())), testOptions())
					if err != nil {
						t.Errorf("Open(%q) with private addresses allowed = %v, want it opened", base, err)
						continue
					}
					c.Close()
				}
			})
		})
	}
}

// TestADirectDialIsRefusedAtThePrivateAddressItDialed holds the socket half of
// the address policy: the verdict is taken on the address dialed, whatever
// name led there, and counted where it is taken.
func TestADirectDialIsRefusedAtThePrivateAddressItDialed(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Setup: listening: %v", err)
	}
	var accepted sync.WaitGroup
	accepts := 0
	accepted.Go(func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			accepts++
			_ = conn.Close()
		}
	})
	t.Cleanup(func() { _ = l.Close(); accepted.Wait() })
	_, port, _ := net.SplitHostPort(l.Addr().String())
	spy := newCounterSpy()
	c, err := Open(&Config{WebBaseURL: "https://forge.example.com:" + port}, settingsFor(
		withCredentialSource(stubCredential{}), withCounters(spy.counters()), withLogger(discardLogger()),
	), testOptions())
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	conn, err := c.wire.DialContext(t.Context(), "tcp", l.Addr().String())
	if err == nil {
		_ = conn.Close()
		t.Fatal("a dial to a loopback address on a public connection = connected, want it refused")
	}
	if code, _, _ := failureOf(err); code != codes.PrivateAddressRefused {
		t.Errorf("the refused dial = %v, read as %q, want %q", err, code, codes.PrivateAddressRefused)
	}
	if got := spy.times("AddressRefusal:dial"); got != 1 {
		t.Errorf("AddressRefusal fired %d time(s), want 1", got)
	}
	_ = l.Close()
	accepted.Wait()
	if accepts != 0 {
		t.Errorf("the loopback listener accepted %d connection(s), want 0: the policy refuses before connecting", accepts)
	}
}

// TestAProxyIsHandedTheDestinationsNameUnresolved holds the proxy's half of the
// split: the socket goes to the proxy, and every mode, socks5 included, hands
// the proxy the destination's name to resolve (Go's transport treats socks5 as
// socks5h, net/http/transport.go Transport.Proxy, go1.27.4).
func TestAProxyIsHandedTheDestinationsNameUnresolved(t *testing.T) {
	for _, scheme := range proxySchemes {
		t.Run(scheme, func(t *testing.T) {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("Setup: listening: %v", err)
			}
			targets := make(chan string, 4)
			var served sync.WaitGroup
			served.Go(func() {
				for {
					conn, err := l.Accept()
					if err != nil {
						return
					}
					targets <- refuseProxied(scheme, conn)
				}
			})
			t.Cleanup(func() { _ = l.Close(); served.Wait() })
			c, err := Open(&Config{WebBaseURL: "https://forge.example.com", Proxy: scheme + "://proxy.example.com:1080"},
				settingsFor(withCredentialSource(stubCredential{}), withRetries(0), withLogger(discardLogger())), testOptions())
			if err != nil {
				t.Fatalf("Setup: Open: %v", err)
			}
			t.Cleanup(c.Close)
			var mu sync.Mutex
			var dialed []string
			// The proxy's name stands for a public host; the dial is moved to the
			// fake so the test sees what the client asks of a proxy.
			c.wire.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				mu.Lock()
				dialed = append(dialed, addr)
				mu.Unlock()
				return (&net.Dialer{}).DialContext(ctx, network, l.Addr().String())
			}
			if _, err := c.Do(Call(t.Context(), "ReadRepo"), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/o/r"}); err == nil {
				t.Fatal("a read the proxy refused = nil, want its failure")
			}
			mu.Lock()
			defer mu.Unlock()
			if len(dialed) != 1 || dialed[0] != "proxy.example.com:1080" {
				t.Errorf("the client dialed %v, want only the proxy, proxy.example.com:1080", dialed)
			}
			if got := <-targets; got != "forge.example.com:443" {
				t.Errorf("the proxy was asked for %q, want the destination's name forge.example.com:443", got)
			}
		})
	}
}

// refuseProxied reads the target a client asks conn's proxy for, as the name
// or address it was sent as, and refuses it.
func refuseProxied(scheme string, conn net.Conn) string {
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	if scheme == schemeHTTP {
		req, err := http.ReadRequest(r)
		if err != nil || req.Method != http.MethodConnect {
			return "not a CONNECT"
		}
		_, _ = io.WriteString(conn, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n")
		return req.Host
	}
	target, err := socksTarget(r, conn)
	// RFC 1928 section 6: reply 0x02, connection not allowed by ruleset.
	_, _ = conn.Write([]byte{5, 2, 0, 1, 0, 0, 0, 0, 0, 0})
	if err != nil {
		return err.Error()
	}
	return target
}

// socksTarget reads an RFC 1928 greeting, accepts no authentication, and
// answers the request's destination: a name for ATYP 3, an address otherwise.
func socksTarget(r *bufio.Reader, w io.Writer) (string, error) {
	head := make([]byte, 2)
	if _, err := io.ReadFull(r, head); err != nil || head[0] != 5 {
		return "", errors.New("not a SOCKS5 greeting")
	}
	if _, err := io.ReadFull(r, make([]byte, head[1])); err != nil {
		return "", err
	}
	if _, err := w.Write([]byte{5, 0}); err != nil {
		return "", err
	}
	req := make([]byte, 4)
	if _, err := io.ReadFull(r, req); err != nil {
		return "", err
	}
	var host string
	switch req[3] {
	case 3:
		n, err := r.ReadByte()
		if err != nil {
			return "", err
		}
		name := make([]byte, n)
		if _, err := io.ReadFull(r, name); err != nil {
			return "", err
		}
		host = string(name)
	case 1, 4:
		addr := make([]byte, map[byte]int{1: 4, 4: 16}[req[3]])
		if _, err := io.ReadFull(r, addr); err != nil {
			return "", err
		}
		host = "address " + net.IP(addr).String()
	default:
		return "", errors.New("unknown address type")
	}
	port := make([]byte, 2)
	if _, err := io.ReadFull(r, port); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port)))), nil
}
