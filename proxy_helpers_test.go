package forgeapi_test

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"slices"
	"sync"
	"testing"
)

// connectProxy is an in-process http proxy at the returned URL. It records each
// tunnel request's authority and opens the tunnel to forge, or refuses it with
// refusal's status line when forge is empty.
type connectProxy struct {
	url     string
	refusal string
	mu      sync.Mutex
	asked   []string
	served  sync.WaitGroup
}

func startConnectProxy(t *testing.T, forge string) *connectProxy {
	t.Helper()
	return serveConnectProxy(t, forge, "403 Forbidden")
}

// startRefusingProxy is a connectProxy answering every tunnel request with status.
func startRefusingProxy(t *testing.T, status string) *connectProxy {
	t.Helper()
	return serveConnectProxy(t, "", status)
}

func serveConnectProxy(t *testing.T, forge, refusal string) *connectProxy {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Setup: listening: %v", err)
	}
	p := &connectProxy{url: "http://" + l.Addr().String(), refusal: refusal}
	p.served.Go(func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			p.served.Go(func() { p.tunnel(conn, forge) })
		}
	})
	t.Cleanup(func() { _ = l.Close(); p.served.Wait() })
	return p
}

func (p *connectProxy) tunnel(conn net.Conn, forge string) {
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	req, err := http.ReadRequest(r)
	if err != nil || req.Method != http.MethodConnect {
		return
	}
	p.mu.Lock()
	p.asked = append(p.asked, req.Host)
	p.mu.Unlock()
	if forge == "" {
		_, _ = io.WriteString(conn, "HTTP/1.1 "+p.refusal+"\r\nContent-Length: 0\r\n\r\n")
		return
	}
	up, err := net.Dial("tcp", forge)
	if err != nil {
		return
	}
	defer func() { _ = up.Close() }()
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(up, r); done <- struct{}{} }()
	go func() { _, _ = io.Copy(conn, up); done <- struct{}{} }()
	<-done
}

func (p *connectProxy) targets() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.asked)
}
