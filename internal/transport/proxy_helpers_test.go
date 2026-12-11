package transport

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	proxyName = "proxy.example.com"
	forgeURL  = "https://forge.example.com"
	forgeAddr = "forge.example.com:443"
)

// forgeIP is the public address [testDNS] answers for forge.example.com, and
// so the address a proxy tunnel asks for. No test dials it: the test proxy
// sends every tunnel to its own forge listener.
var forgeIP = netip.MustParseAddr("93.184.216.34")

// fakeDNS answers each name from its table, an IP literal as itself, as a
// system resolver does, any other as not found, and records every name it
// was asked.
type fakeDNS struct {
	names map[string][]netip.Addr
	mu    sync.Mutex
	asked []string
}

// testDNS answers the proxy's name with loopback and the forge's with forgeIP.
func testDNS() *fakeDNS {
	return &fakeDNS{names: map[string][]netip.Addr{
		proxyName:           {netip.MustParseAddr("127.0.0.1")},
		"forge.example.com": {forgeIP},
	}}
}

func (d *fakeDNS) LookupNetIP(_ context.Context, network, host string) ([]netip.Addr, error) {
	d.mu.Lock()
	d.asked = append(d.asked, host)
	d.mu.Unlock()
	answers := d.names[host]
	if a, err := netip.ParseAddr(host); err == nil {
		answers = []netip.Addr{a}
	}
	var out []netip.Addr
	for _, a := range answers {
		if network == "ip" || (network == "ip4") == a.Is4() {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return out, nil
}

func (d *fakeDNS) lookups() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.asked)
}

// resolvedBy is testOptions answering names from dns.
func resolvedBy(dns *fakeDNS) *Options {
	opts := testOptions()
	opts.Resolver = dns
	return opts
}

// testCA is one anchor signing a leaf per peer, so the connection's CABytes
// verify both the proxy and the forge.
type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newTestCA(t *testing.T) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("Setup: generating a CA key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "forgeapi test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("Setup: signing the CA: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("Setup: parsing the CA: %v", err)
	}
	return &testCA{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

func (ca *testCA) leaf(t *testing.T, host string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("Setup: generating a leaf key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: host},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if ip := net.ParseIP(host); ip != nil {
		template.IPAddresses = []net.IP{ip}
	} else {
		template.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatalf("Setup: signing a leaf for %s: %v", host, err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// helloSeen is what one TLS peer observed of one handshake.
type helloSeen struct {
	serverName string
	protos     []string
	certs      int
}

// proxyAsk is what one client asked a [testProxy]: the tunnel's authority,
// whether a SOCKS5 request named it as a domain, the login it carried (a
// Proxy-Authorization value or SOCKS5's "user:pass"), and the https proxy's
// own handshake.
type proxyAsk struct {
	target string
	auth   string
	hello  helloSeen
	named  bool
}

// proxySpec is a [testProxy]'s behaviour. leaf makes an http proxy an https
// one; refuse, when set, answers every tunnel request instead of opening it,
// as raw HTTP for http and https and as SOCKS5 reply socksReply for socks5,
// 0x02 when it is zero; hangUp
// closes every connection as soon as it is accepted; refuseLogin has a socks5
// proxy refuse the login sent, or offer no method to a client sending none.
type proxySpec struct {
	leaf        *tls.Certificate
	scheme      string
	forge       string
	refuse      string
	socksReply  byte
	hangUp      bool
	refuseLogin bool
}

// testProxy is an in-process http, https or socks5 proxy that opens every
// tunnel to its forge listener, whatever address the client asked for.
type testProxy struct {
	l        net.Listener
	spec     proxySpec
	mu       sync.Mutex
	asks     []proxyAsk
	served   sync.WaitGroup
	accepted atomic.Int32
}

func startProxy(t *testing.T, spec proxySpec) *testProxy {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Setup: listening: %v", err)
	}
	p := &testProxy{l: l, spec: spec}
	p.served.Go(func() {
		for {
			raw, err := l.Accept()
			if err != nil {
				return
			}
			p.accepted.Add(1)
			p.served.Go(func() { p.serve(raw) })
		}
	})
	t.Cleanup(func() { _ = l.Close(); p.served.Wait() })
	return p
}

// url is the proxy's URL under proxyName, which [testDNS] resolves to it.
func (p *testProxy) url() string { return p.urlAt(proxyName) }

// urlAt is the proxy's URL under host, a name the test's resolver answers
// with loopback or a loopback literal.
func (p *testProxy) urlAt(host string) string {
	_, port, _ := net.SplitHostPort(p.l.Addr().String())
	return p.spec.scheme + "://" + net.JoinHostPort(host, port)
}

func (p *testProxy) observed() []proxyAsk {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.asks)
}

func (p *testProxy) serve(raw net.Conn) {
	defer func() { _ = raw.Close() }()
	if p.spec.hangUp {
		return
	}
	_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
	conn := raw
	var ask proxyAsk
	if p.spec.leaf != nil {
		cfg := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{*p.spec.leaf}, ClientAuth: tls.RequestClientCert}
		cfg.GetConfigForClient = func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			ask.hello.serverName, ask.hello.protos = h.ServerName, slices.Clone(h.SupportedProtos)
			return nil, nil
		}
		server := tls.Server(raw, cfg)
		if err := server.Handshake(); err != nil {
			return
		}
		ask.hello.certs = len(server.ConnectionState().PeerCertificates)
		conn = server
	}
	r := bufio.NewReader(conn)
	var opened, refused []byte
	if p.spec.scheme == schemeSOCKS5 {
		if err := readSocks(r, conn, &ask, p.spec.refuseLogin); err != nil {
			return
		}
		reply := p.spec.socksReply
		if reply == 0 {
			reply = 2
		}
		opened, refused = []byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}, []byte{5, reply, 0, 1, 0, 0, 0, 0, 0, 0}
	} else {
		req, err := http.ReadRequest(r)
		if err != nil || req.Method != http.MethodConnect {
			return
		}
		ask.target, ask.auth = req.Host, req.Header.Get("Proxy-Authorization")
		opened, refused = []byte("HTTP/1.1 200 Connection established\r\n\r\n"), []byte(p.spec.refuse)
	}
	p.mu.Lock()
	p.asks = append(p.asks, ask)
	p.mu.Unlock()
	if p.spec.refuse != "" {
		_, _ = conn.Write(refused)
		return
	}
	up, err := net.Dial("tcp", p.spec.forge)
	if err != nil {
		return
	}
	defer func() { _ = up.Close() }()
	if _, err := conn.Write(opened); err != nil {
		return
	}
	_ = raw.SetDeadline(time.Time{})
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(up, r); done <- struct{}{} }()
	go func() { _, _ = io.Copy(conn, up); done <- struct{}{} }()
	<-done
}

// errLoginRefused ends a SOCKS5 exchange whose login the proxy refused.
var errLoginRefused = errors.New("login refused")

// readSocks reads an RFC 1928 greeting and request into ask, running RFC
// 1929's username and password method when the client offers it; refuseLogin
// refuses that login, or answers no acceptable method to a client offering none.
func readSocks(r *bufio.Reader, w io.Writer, ask *proxyAsk, refuseLogin bool) error {
	head := make([]byte, 2)
	if _, err := io.ReadFull(r, head); err != nil || head[0] != 5 {
		return errors.New("not a SOCKS5 greeting")
	}
	methods := make([]byte, head[1])
	if _, err := io.ReadFull(r, methods); err != nil {
		return err
	}
	if slices.Contains(methods, 2) {
		if _, err := w.Write([]byte{5, 2}); err != nil {
			return err
		}
		user, pass, err := readSocksLogin(r)
		if err != nil {
			return err
		}
		ask.auth = user + ":" + pass
		if refuseLogin {
			_, _ = w.Write([]byte{1, 1})
			return errLoginRefused
		}
		if _, err := w.Write([]byte{1, 0}); err != nil {
			return err
		}
	} else if refuseLogin {
		_, _ = w.Write([]byte{5, 0xff})
		return errLoginRefused
	} else if _, err := w.Write([]byte{5, 0}); err != nil {
		return err
	}
	req := make([]byte, 4)
	if _, err := io.ReadFull(r, req); err != nil {
		return err
	}
	var host string
	switch req[3] {
	case 3:
		n, err := r.ReadByte()
		if err != nil {
			return err
		}
		name := make([]byte, n)
		if _, err := io.ReadFull(r, name); err != nil {
			return err
		}
		host, ask.named = string(name), true
	case 1, 4:
		addr := make([]byte, map[byte]int{1: 4, 4: 16}[req[3]])
		if _, err := io.ReadFull(r, addr); err != nil {
			return err
		}
		host = net.IP(addr).String()
	default:
		return errors.New("unknown address type")
	}
	port := make([]byte, 2)
	if _, err := io.ReadFull(r, port); err != nil {
		return err
	}
	ask.target = net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port))))
	return nil
}

func readSocksLogin(r *bufio.Reader) (user, pass string, err error) {
	field := func() (string, error) {
		n, err := r.ReadByte()
		if err != nil {
			return "", err
		}
		b := make([]byte, n)
		_, err = io.ReadFull(r, b)
		return string(b), err
	}
	if _, err := r.ReadByte(); err != nil {
		return "", "", err
	}
	if user, err = field(); err != nil {
		return "", "", err
	}
	pass, err = field()
	return user, pass, err
}
