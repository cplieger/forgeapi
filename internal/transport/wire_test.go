package transport

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/go/httpclient/v2"
)

// framing is what an HTTP/1.1 request says about its body on the wire.
type framing struct {
	line, contentLength, transferEncoding, body string
}

// framingOf reads one raw request: its request line, its two framing headers
// as written and the bytes after its header block.
func framingOf(raw []byte) framing {
	head, body, _ := bytes.Cut(raw, []byte("\r\n\r\n"))
	lines := strings.Split(string(head), "\r\n")
	f := framing{line: strings.SplitN(lines[0], " ", 2)[0], body: string(body)}
	for _, l := range lines[1:] {
		name, value, _ := strings.Cut(l, ": ")
		switch strings.ToLower(name) {
		case "content-length":
			f.contentLength = value
		case "transfer-encoding":
			f.transferEncoding = value
		}
	}
	return f
}

// listen accepts connections on l and serves each with serve, numbered from
// 1, until the test ends, when it closes every connection a client still holds.
func listen(t *testing.T, l net.Listener, serve func(n int, conn net.Conn)) {
	t.Helper()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var open []net.Conn
	t.Cleanup(func() {
		_ = l.Close()
		mu.Lock()
		for _, conn := range open {
			_ = conn.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	wg.Go(func() {
		for n := 1; ; n++ {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			open = append(open, conn)
			mu.Unlock()
			wg.Go(func() {
				defer conn.Close()
				serve(n, conn)
			})
		}
	})
}

func loopback(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Setup: listening: %v", err)
	}
	return l
}

const closingAnswer = "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}"

// rawHTTP1 answers every request with closingAnswer and hands each one's raw
// bytes to seen.
func rawHTTP1(t *testing.T, seen chan<- []byte) string {
	t.Helper()
	l := loopback(t)
	listen(t, l, func(_ int, conn net.Conn) {
		var raw bytes.Buffer
		req, err := http.ReadRequest(bufio.NewReader(io.TeeReader(conn, &raw)))
		if err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, req.Body)
		seen <- raw.Bytes()
		_, _ = io.WriteString(conn, closingAnswer)
	})
	return "http://" + l.Addr().String()
}

type wireCase struct {
	name, method string
	payload      map[string]string
}

var wireCases = []wireCase{
	{name: "a_get", method: http.MethodGet},
	{name: "a_delete", method: http.MethodDelete},
	{name: "a_post_with_no_payload", method: http.MethodPost},
	{name: "a_patch_with_no_payload", method: http.MethodPatch},
	{name: "a_post_with_a_payload", method: http.MethodPost, payload: map[string]string{"a": "b"}},
	{name: "a_put_with_a_payload", method: http.MethodPut, payload: map[string]string{"a": "b"}},
}

// request declares c as the transport's own callers do: a GET a read, any
// other method a write.
func (c wireCase) request() *Request {
	req := &Request{Op: "Op", Method: c.method, Exchange: ExchangeWrite, Replay: ReplayNone, Path: "/repos/a/b"}
	if c.method == http.MethodGet {
		req.Exchange, req.Replay = ExchangeRead, ReplayRead
	}
	if c.payload != nil {
		req.Body = c.payload
	}
	return req
}

// v3Framing sends c as v3 built it, a payload rewindable through GetBody and
// none a nil Body, and reads its framing.
func v3Framing(t *testing.T, c wireCase) framing {
	t.Helper()
	seen := make(chan []byte, 1)
	url := rawHTTP1(t, seen)
	var body io.Reader
	var data []byte
	if c.payload != nil {
		data, _ = marshal(c.payload)
		body = bytes.NewReader(data)
	}
	r, err := http.NewRequestWithContext(t.Context(), c.method, url+"/api/v1/repos/a/b", body)
	if err != nil {
		t.Fatalf("Setup: building v3's request: %v", err)
	}
	if data != nil {
		r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }
	}
	resp, err := (&http.Transport{}).RoundTrip(r)
	if err != nil {
		t.Fatalf("Setup: sending v3's request: %v", err)
	}
	_ = resp.Body.Close()
	return framingOf(<-seen)
}

func TestEachRequestKeepsV3sHTTP1Framing(t *testing.T) {
	for _, tc := range wireCases {
		t.Run(tc.name, func(t *testing.T) {
			seen := make(chan []byte, 1)
			c := openTestConn(t, Config{WebBaseURL: rawHTTP1(t, seen)}, withMutations(true))
			if _, err := c.Do(Call(t.Context(), "Op"), tc.request()); err != nil {
				t.Fatalf("Do = %v", err)
			}
			got, want := framingOf(<-seen), v3Framing(t, tc)
			if got != want {
				t.Errorf("framing %+v, want v3's %+v", got, want)
			}
			switch {
			case tc.payload != nil:
				if got.contentLength != fmt.Sprint(len(got.body)) || got.transferEncoding != "" {
					t.Errorf("a payload framed %+v, want its Content-Length and no chunking", got)
				}
			case tc.method == http.MethodGet || tc.method == http.MethodDelete:
				if got.contentLength != "" || got.transferEncoding != "" || got.body != "" {
					t.Errorf("a %s framed %+v, want neither a body nor a length", tc.method, got)
				}
			default:
				if got.contentLength != "0" || got.transferEncoding != "" {
					t.Errorf("a bodyless %s framed %+v, want Content-Length: 0 (RFC 9110 §8.6)", tc.method, got)
				}
			}
		})
	}
}

func TestTheWireGetsAOneShotBodyNoLayerCanRewind(t *testing.T) {
	for _, tc := range wireCases {
		t.Run(tc.name, func(t *testing.T) {
			var body []byte
			var nilBody, rewind bool
			var length int64
			wire := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				nilBody, rewind, length = r.Body == nil, r.GetBody != nil, r.ContentLength
				if r.Body != nil {
					body, _ = io.ReadAll(r.Body)
				}
				return jsonAnswer(r, http.StatusOK, `{}`), nil
			})
			c := openTestConn(t, Config{WebBaseURL: "http://127.0.0.1:1"}, withMutations(true), withWireTransport(wire))
			if _, err := c.Do(Call(t.Context(), "Op"), tc.request()); err != nil {
				t.Fatalf("Do = %v", err)
			}
			if rewind {
				t.Errorf("the wire's request carries GetBody, want a body nothing can rewind")
			}
			want, _ := marshal(tc.payload)
			switch {
			case tc.payload != nil:
				if nilBody || !bytes.Equal(body, want) || length != int64(len(want)) {
					t.Errorf("body %q of length %d, want %q of length %d", body, length, want, len(want))
				}
			case tc.method == http.MethodGet || tc.method == http.MethodDelete:
				if nilBody || len(body) != 0 || length != 0 {
					t.Errorf("a %s carried nil=%v %q of length %d, want an empty one-shot body", tc.method, nilBody, body, length)
				}
			default:
				if !nilBody {
					t.Errorf("a bodyless %s carried a body, want nil so Go sends Content-Length: 0", tc.method)
				}
			}
		})
	}
}

// h2Frame is one client frame on a request stream: its type and whether it
// ends the stream, and a DATA frame's length.
type h2Frame struct {
	typ  byte
	end  bool
	size int
}

func (f h2Frame) String() string {
	end := ""
	if f.end {
		end = "+END_STREAM"
	}
	if f.typ == 0 {
		return fmt.Sprintf("DATA(%d)%s", f.size, end)
	}
	return "HEADERS" + end
}

const h2Preface = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"

func writeFrame(w io.Writer, typ, flags byte, stream uint32, payload []byte) {
	head := make([]byte, 9, 9+len(payload))
	head[0], head[1], head[2] = byte(len(payload)>>16), byte(len(payload)>>8), byte(len(payload))
	head[3], head[4] = typ, flags
	binary.BigEndian.PutUint32(head[5:], stream)
	_, _ = w.Write(append(head, payload...))
}

// h2Answer is ":status: 200" and "content-type: application/json" in HPACK,
// the status from the static table (index 8) and the type a literal with an
// indexed name (index 31), RFC 7541 §6.1 and §6.2.2.
var h2Answer = append([]byte{0x88, 0x0f, 0x10, 0x10}, "application/json"...)

// serveH2 speaks just enough HTTP/2 to one client: it acknowledges its
// settings, hands each HEADERS and DATA frame of a request stream to frame and
// calls open when a stream's HEADERS arrive and end when the stream ends.
func serveH2(conn net.Conn, frame func(h2Frame), open, end func(stream uint32)) {
	br := bufio.NewReader(conn)
	if _, err := io.ReadFull(br, make([]byte, len(h2Preface))); err != nil {
		return
	}
	writeFrame(conn, 4, 0, 0, nil)
	for {
		head := make([]byte, 9)
		if _, err := io.ReadFull(br, head); err != nil {
			return
		}
		size := int(head[0])<<16 | int(head[1])<<8 | int(head[2])
		typ, flags, stream := head[3], head[4], binary.BigEndian.Uint32(head[5:])&0x7fffffff
		if _, err := io.ReadFull(br, make([]byte, size)); err != nil {
			return
		}
		switch {
		case typ == 4 && flags&1 == 0:
			writeFrame(conn, 4, 1, 0, nil)
		case (typ == 0 || typ == 1) && stream != 0:
			frame(h2Frame{typ: typ, end: flags&1 != 0, size: size})
			if typ == 1 {
				open(stream)
			}
			if flags&1 != 0 {
				end(stream)
			}
		}
	}
}

func TestEachRequestsHTTP2FramesEndTheStreamAsDesigned(t *testing.T) {
	want := map[string]string{
		"a_get":                   "HEADERS DATA(0)+END_STREAM",
		"a_delete":                "HEADERS DATA(0)+END_STREAM",
		"a_post_with_no_payload":  "HEADERS+END_STREAM",
		"a_patch_with_no_payload": "HEADERS+END_STREAM",
		"a_post_with_a_payload":   "HEADERS DATA(9)+END_STREAM",
		"a_put_with_a_payload":    "HEADERS DATA(9)+END_STREAM",
	}
	for _, tc := range wireCases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var frames []string
			l := loopback(t)
			listen(t, l, func(_ int, conn net.Conn) {
				serveH2(conn, func(f h2Frame) {
					mu.Lock()
					defer mu.Unlock()
					frames = append(frames, f.String())
				}, func(uint32) {}, func(stream uint32) {
					writeFrame(conn, 1, 4, stream, h2Answer)
					writeFrame(conn, 0, 1, stream, []byte(`{}`))
				})
			})
			var protocols http.Protocols
			protocols.SetUnencryptedHTTP2(true)
			c := openTestConn(t, Config{WebBaseURL: "http://" + l.Addr().String()}, withMutations(true), withWireTransport(&http.Transport{Protocols: &protocols}))
			if _, err := c.Do(Call(t.Context(), "Op"), tc.request()); err != nil {
				t.Fatalf("Do = %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if got := strings.Join(frames, " "); got != want[tc.name] {
				t.Errorf("frames %q, want %q", got, want[tc.name])
			}
		})
	}
}

// TestAnAttemptDialsNoThirdConnectionForAStreamGOAWAYDropped holds the dial
// bound direct and through each proxy, where https dials reach the wire
// through DialTLSContext rather than DialContext.
func TestAnAttemptDialsNoThirdConnectionForAStreamGOAWAYDropped(t *testing.T) {
	for _, via := range append([]string{"direct"}, proxySchemes...) {
		t.Run(via, func(t *testing.T) {
			checkNoThirdDial(t, via)
		})
	}
}

func checkNoThirdDial(t *testing.T, via string) {
	t.Helper()
	cert := httptest.NewUnstartedServer(nil)
	cert.StartTLS()
	cfg := cert.TLS.Clone()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate().Raw})
	cert.Close()
	cfg.NextProtos = []string{"h2"}
	l := tls.NewListener(loopback(t), cfg)
	var dialed, streams atomic.Int64
	listen(t, l, func(_ int, conn net.Conn) {
		dialed.Add(1)
		serveH2(conn, func(h2Frame) {}, func(uint32) {
			streams.Add(1)
			// A graceful GOAWAY whose last stream is 0 leaves every stream
			// unprocessed, which Go resends (RFC 9113 §6.8).
			writeFrame(conn, 7, 0, 0, make([]byte, 8))
		}, func(uint32) {})
	})
	conn := Config{WebBaseURL: "https://" + l.Addr().String(), CABytes: ca}
	var proxy *testProxy
	if via != "direct" {
		spec := proxySpec{scheme: via, forge: l.Addr().String()}
		if via == schemeHTTPS {
			proxyCA := newTestCA(t)
			leaf := proxyCA.leaf(t, proxyName)
			spec.leaf = &leaf
			conn.CABytes = append(conn.CABytes, proxyCA.pem...)
		}
		proxy = startProxy(t, spec)
		conn.Proxy = proxy.url()
	}
	var befores, afters []Answered
	var mu sync.Mutex
	c, err := Open(&conn, settingsFor(
		withCredentialSource(stubCredential{}),
		withPrivateAddresses(true),
		withLogger(discardLogger()),
		withMutations(true),
		withAttemptHook(AttemptHook{
			Before: func(context.Context, Attempt) error {
				mu.Lock()
				defer mu.Unlock()
				befores = append(befores, Answered{})
				return nil
			},
			After: func(_ context.Context, _ Attempt, ans Answered) {
				mu.Lock()
				defer mu.Unlock()
				afters = append(afters, ans)
			},
		}),
	), resolvedBy(testDNS()))
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	_, err = c.Do(Call(t.Context(), "Op"), wireCases[2].request())
	if err == nil {
		t.Fatalf("Do = nil, want the attempt ended at its third dial")
	}
	if got := dialed.Load(); got != 2 {
		t.Errorf("the forge saw %d connections, want 2", got)
	}
	if got := streams.Load(); got != 2 {
		t.Errorf("the forge saw %d streams, want 2: one per connection", got)
	}
	if proxy != nil {
		if got := proxy.accepted.Load(); got != 2 {
			t.Errorf("the proxy accepted %d connections, want 2", got)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(befores) != 1 || len(afters) != 1 {
		t.Fatalf("%d Before and %d After, want one attempt", len(befores), len(afters))
	}
	if afters[0].Dispatch != DispatchPossible || afters[0].Result != ResultLost {
		t.Errorf("After saw %v and %v, want DispatchPossible and ResultLost: a dropped stream may have been processed", afters[0].Dispatch, afters[0].Result)
	}
}

func TestADialWithNoAttemptOnItsContextIsNotCounted(t *testing.T) {
	var dials int
	dial := boundDials(func(context.Context, string, string) (net.Conn, error) {
		dials++
		return nil, errors.New("dialed")
	})
	for range 3 {
		_, _ = dial(t.Context(), "tcp", "127.0.0.1:1")
	}
	attempt := context.WithValue(t.Context(), dialsKey{}, new(atomic.Int32))
	var third error
	for range 3 {
		_, third = dial(attempt, "tcp", "127.0.0.1:1")
	}
	if dials != 5 || !errors.Is(third, errThirdDial) {
		t.Errorf("%d dials and a third attempt dial answering %v, want 5 and %v", dials, third, errThirdDial)
	}
}

// TestAReadOnAReusedConnectionTheServerClosedIsResentOnlyAsANewAttempt holds
// that Go's own resend of a replayable request (shouldRetryRequest in
// net/http/transport.go) never sends a read the hook did not admit.
func TestAReadOnAReusedConnectionTheServerClosedIsResentOnlyAsANewAttempt(t *testing.T) {
	var requests atomic.Int64
	secondOn := make(chan int, 1)
	l := loopback(t)
	listen(t, l, func(n int, conn net.Conn) {
		br := bufio.NewReader(conn)
		for {
			req, err := http.ReadRequest(br)
			if err != nil {
				return
			}
			_, _ = io.Copy(io.Discard, req.Body)
			if requests.Add(1) == 2 {
				secondOn <- n
				return
			}
			_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 2\r\n\r\n{}")
		}
	})
	var befores atomic.Int64
	c := openTestConn(t, Config{WebBaseURL: "http://" + l.Addr().String()}, withRetries(1), withAttemptHook(AttemptHook{
		Before: func(context.Context, Attempt) error { befores.Add(1); return nil },
	}))
	read := func() *Request {
		return &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/a/b"}
	}
	if _, err := c.Do(Call(t.Context(), "ReadRepo"), read()); err != nil {
		t.Fatalf("Setup: the first read = %v", err)
	}
	if _, err := c.Do(Call(t.Context(), "ReadRepo"), read()); err != nil {
		t.Fatalf("the second read = %v, want the transport's retry answered", err)
	}
	if n := <-secondOn; n != 1 {
		t.Fatalf("Setup: the second request arrived on connection %d, want the reused first", n)
	}
	if got, want := requests.Load(), befores.Load(); got != 3 || want != 3 {
		t.Errorf("the forge saw %d requests under %d Before calls, want 3 and 3: every send admitted", got, want)
	}
}

func TestARefusedThirdDialKeepsTheEstimateWhateverWasWritten(t *testing.T) {
	var afters []Answered
	// The transport itself proves that nothing of the last try left, which says
	// nothing of the two before.
	wire := httpclient.WitnessSend(&http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) { return nil, errThirdDial },
	})
	c := openTestConn(t, Config{WebBaseURL: "http://127.0.0.1:1"}, withMutations(true), withWireTransport(wire), withAttemptHook(AttemptHook{
		After: func(_ context.Context, _ Attempt, ans Answered) { afters = append(afters, ans) },
	}))
	if _, err := c.Do(Call(t.Context(), "Op"), wireCases[2].request()); err == nil {
		t.Fatalf("Do = nil, want the refused dial's failure")
	}
	if len(afters) != 1 || afters[0].Dispatch != DispatchPossible || afters[0].Result != ResultLost {
		t.Errorf("After saw %+v, want one DispatchPossible and ResultLost: an earlier connection may have carried the stream", afters)
	}
}
