package forgeapi_test

import (
	"context"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// connTracker is the last state of every connection an instance accepted, which is
// what shows whether a client released its pool: an idle keep-alive connection a
// client closes reaches StateClosed on the server's side.
type connTracker struct {
	state map[net.Conn]http.ConnState
	mu    sync.Mutex
	http1 atomic.Bool
}

// needsPool skips a case that reads a kept connection when the client spoke
// HTTP/1: a credentialed wire keeps no idle HTTP/1 connection, and speaks
// HTTP/1 wherever Go's HTTP/2 debug log cannot be ruled out.
func (ct *connTracker) needsPool(t *testing.T) {
	t.Helper()
	if ct.http1.Load() {
		t.Skip("the client spoke HTTP/1, whose credentialed wire keeps no idle connection")
	}
}

func (ct *connTracker) record(c net.Conn, s http.ConnState) {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	ct.state[c] = s
}

// accepted is the number of connections the instance has accepted: a client whose
// pool was released dials a new one for its next request, a kept one reuses its own.
func (ct *connTracker) accepted() int {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	return len(ct.state)
}

func (ct *connTracker) open() int {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	n := 0
	for _, s := range ct.state {
		if s != http.StateClosed && s != http.StateHijacked {
			n++
		}
	}
	return n
}

// closes waits a bounded time for the connection from remote to close.
func (ct *connTracker) closes(remote string) bool {
	deadline := time.Now().Add(3 * time.Second)
	for {
		ct.mu.Lock()
		closed := false
		for c, s := range ct.state {
			if c.RemoteAddr().String() == remote && (s == http.StateClosed || s == http.StateHijacked) {
				closed = true
			}
		}
		ct.mu.Unlock()
		if closed {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// settlesAt waits a bounded time for the instance to hold want connections open and
// answers the count it last saw.
func (ct *connTracker) settlesAt(want int) int {
	deadline := time.Now().Add(3 * time.Second)
	for {
		n := ct.open()
		if n == want || time.Now().After(deadline) {
			return n
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// trackedInstance is one product answering as [newProductInstance]'s does over TLS
// offering h2, with every connection's state recorded. hold, where set, runs before each answer and may
// add to its header.
func trackedInstance(t *testing.T, product detectedProduct, hold func(http.Header, *http.Request)) (*httptest.Server, *connTracker) {
	t.Helper()
	own := connectionRead(t, product.dir)
	foreign := foreignReads(t)[product.dir]
	ct := &connTracker{state: map[net.Conn]http.ConnState{}}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor == 1 {
			ct.http1.Store(true)
		}
		if _, err := io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20)); err != nil {
			t.Errorf("Setup: reading the request body: %v", err)
		}
		if hold != nil {
			hold(w.Header(), r)
		}
		path := r.URL.EscapedPath()
		answer, ok := ownAnswer(own, product.root, r.Method, path)
		if !ok {
			answer, ok = foreignAnswer(foreign, r.Method, path)
		}
		if !ok {
			answer = recordedAnswer{Status: http.StatusNotFound, Text: "Not found.\n"}
		}
		for k, v := range answer.Headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(answer.Status)
		if _, err := w.Write(answer.payload()); err != nil {
			t.Errorf("Setup: writing %s %s: %v", r.Method, path, err)
		}
	}))
	srv.Config.ConnState = ct.record
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, ct
}

// trackedConnection reaches srv, trusting its certificate, with a static
// source built for it under [ownPoolOptions], which every caller opens with.
func trackedConnection(t *testing.T, srv *httptest.Server, family forgeapi.Family) forgeapi.Connection {
	t.Helper()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	return withStatic(t, forgeapi.Connection{WebBaseURL: srv.URL, CABytes: ca, Family: family}, ownPoolOptions()...)
}

// answered reports whether a call reached the instance and was answered: the
// tracked instance serves only the connection reads, so another read is
// answered 404.
func answered(err error) bool {
	var fe *forgeapi.Error
	return err == nil || errors.As(err, &fe) && fe.Status != 0
}

// ownPoolOptions build a client over the library's own transport, whose pool is the
// one under test, with the statement a loopback instance needs.
func ownPoolOptions() []forgeapi.Option {
	return []forgeapi.Option{
		forgeapi.WithPrivateAddresses(true),
		forgeapi.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
	}
}

// A caller never holds the clients of the families detection asked and rejected, so
// Open releases them itself: on a Gitea instance the GitLab and GitHub candidates'
// connections close, and the answered client's stays open for its next call.
func TestOpenReleasesTheClientsOfTheFamiliesItRejects(t *testing.T) {
	srv, conns := trackedInstance(t, detectedProducts["Gitea"], nil)
	_, family, err := openFamily(t.Context(), trackedConnection(t, srv, forgeapi.FamilyUnknown), ownPoolOptions()...)
	if err != nil || family != forgeapi.FamilyGitea {
		t.Fatalf("Open on a Gitea instance = (%v, %v), want the Gitea family", family, err)
	}
	conns.needsPool(t)
	if n := conns.settlesAt(1); n != 1 {
		t.Errorf("Open on a Gitea instance left %d connections open, want 1, the answered client's", n)
	}
}

// The client Open answers keeps its pool: its next request reuses the connection
// detection left idle rather than dialing a new one.
func TestOpenKeepsThePoolOfTheClientItAnswers(t *testing.T) {
	srv, conns := trackedInstance(t, detectedProducts["Gitea"], nil)
	core, _, err := openFamily(t.Context(), trackedConnection(t, srv, forgeapi.FamilyUnknown), ownPoolOptions()...)
	if err != nil {
		t.Fatalf("Setup: Open on a Gitea instance = %v", err)
	}
	conns.needsPool(t)
	if n := conns.settlesAt(1); n != 1 {
		t.Fatalf("Setup: Open on a Gitea instance left %d connections open, want 1", n)
	}
	before := conns.accepted()
	_, _ = core.Whoami(t.Context())
	if after := conns.accepted(); after != before {
		t.Errorf("Whoami on the client Open answered dialed %d new connection(s), want 0: its pool was released", after-before)
	}
}

// The caller's context ending after a family's read has answered still answers its
// sentinel and no client, and that family's client, whose connection is idle in its
// pool rather than torn down with a cancelled request, is released as well.
func TestOpenReleasesTheClientWhoseReadAnsweredBeforeTheCallersContextEnded(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv, conns := trackedInstance(t, detectedProducts["Gitea"], nil)
	// The walk reads GitLab's metadata, then GitHub's, then the Gitea family's:
	// the third attempt starts once GitHub's read has answered in full.
	var attempts atomic.Int32
	afterGitHub := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(context.Context, forgeapi.Attempt) error {
		if attempts.Add(1) == 3 {
			cancel()
		}
		return nil
	}})
	opts := append(ownPoolOptions(), afterGitHub)
	core, _, err := openFamily(ctx, trackedConnection(t, srv, forgeapi.FamilyUnknown), opts...)
	if !errors.Is(err, context.Canceled) || core != nil {
		t.Fatalf("Open with the context ended after GitHub's read answered = (%v, %v), want no client and context.Canceled", core, err)
	}
	if n := conns.settlesAt(0); n != 0 {
		t.Errorf("Open whose context ended after GitHub's read answered left %d connections open, want 0", n)
	}
}

// The caller's context ending mid-detection answers its sentinel and no client, so
// every client Open built by then is released before it returns: GitLab's, whose
// read answered, closes its connection. GitHub's read was in flight at the
// cancel, and an HTTP/2 connection still tearing down its stream is not idle, so
// Close may leave it to the idle timeout, as Close states.
func TestOpenReleasesEveryClientItBuiltWhenTheCallersContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var mu sync.Mutex
	var gitlab string
	srv, conns := trackedInstance(t, detectedProducts["Gitea"], func(_ http.Header, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/api/v3/meta":
			cancel()
			<-r.Context().Done()
		case "/api/v4/metadata":
			mu.Lock()
			gitlab = r.RemoteAddr
			mu.Unlock()
		}
	})
	core, _, err := openFamily(ctx, trackedConnection(t, srv, forgeapi.FamilyUnknown), ownPoolOptions()...)
	if !errors.Is(err, context.Canceled) || core != nil {
		t.Fatalf("Open with the context ended during GitHub's read = (%v, %v), want no client and context.Canceled", core, err)
	}
	conns.needsPool(t)
	mu.Lock()
	defer mu.Unlock()
	if gitlab == "" {
		t.Fatalf("Setup: GitLab's metadata was never read")
	}
	if !conns.closes(gitlab) {
		t.Errorf("Open whose context ended left GitLab's connection open, want it released")
	}
}

// familyClients are the three families, each paired with the product its
// connection read is recorded on.
var familyClients = []struct {
	product string
	family  forgeapi.Family
}{
	{product: "GitLab", family: forgeapi.FamilyGitLab},
	{product: "GitHub", family: forgeapi.FamilyGitHub},
	{product: "Gitea", family: forgeapi.FamilyGitea},
}

// Open takes the connection's trust anchors when it is called: a caller that
// overwrites its CABytes afterwards changes nothing the client trusts.
func TestAConnectionSnapshotKeepsItsTrustAnchors(t *testing.T) {
	for _, family := range familyClients {
		t.Run(family.product, func(t *testing.T) {
			srv, _ := trackedInstance(t, detectedProducts[family.product], nil)
			conn := trackedConnection(t, srv, family.family)
			client, err := forgeapi.Open(t.Context(), conn, ownPoolOptions()...)
			if err != nil {
				t.Fatalf("Setup: %s's client: %v", family.product, err)
			}
			t.Cleanup(client.Close)
			clear(conn.CABytes)
			if _, err := client.Whoami(t.Context()); !answered(err) {
				t.Errorf("%s Whoami after the caller cleared its CABytes = %v, want an answer: the anchors are copied at Open", family.product, err)
			}
		})
	}
}

// Close is a client's disconnect obligation: it releases the connection's pool, so the
// keep-alive connection a read left idle closes.
func TestCloseReleasesTheClientsPool(t *testing.T) {
	for _, family := range familyClients {
		t.Run(family.product, func(t *testing.T) {
			srv, conns := trackedInstance(t, detectedProducts[family.product], nil)
			client, err := forgeapi.Open(t.Context(), trackedConnection(t, srv, family.family), ownPoolOptions()...)
			if err != nil {
				t.Fatalf("Setup: %s's client: %v", family.product, err)
			}
			if _, err := client.Whoami(t.Context()); !answered(err) {
				t.Fatalf("Setup: %s's read = %v, want an answer", family.product, err)
			}
			conns.needsPool(t)
			if n := conns.settlesAt(1); n != 1 {
				t.Fatalf("Setup: %s's read left %d connections open, want its one idle connection", family.product, n)
			}
			client.Close()
			if n := conns.settlesAt(0); n != 0 {
				t.Errorf("%s Close left %d connections open, want 0", family.product, n)
			}
		})
	}
}

// Close adds no closed state: a call after it dials afresh, and a further Close
// releases that connection as well.
func TestACallAfterCloseDialsAfresh(t *testing.T) {
	for _, family := range familyClients {
		t.Run(family.product, func(t *testing.T) {
			srv, conns := trackedInstance(t, detectedProducts[family.product], nil)
			client, err := forgeapi.Open(t.Context(), trackedConnection(t, srv, family.family), ownPoolOptions()...)
			if err != nil {
				t.Fatalf("Setup: %s's client: %v", family.product, err)
			}
			client.Close()
			if _, err := client.Whoami(t.Context()); !answered(err) {
				t.Fatalf("%s Whoami after Close = %v, want an answer", family.product, err)
			}
			client.Close()
			if n := conns.settlesAt(0); n != 0 {
				t.Errorf("%s second Close left %d connections open, want 0", family.product, n)
			}
		})
	}
}

// The client Open answers is a Core, and Core carries Close, so a caller that
// detected its family releases what it holds without knowing which family that is.
func TestTheClientOpenAnswersReleasesItsPoolWithClose(t *testing.T) {
	srv, conns := trackedInstance(t, detectedProducts["Gitea"], nil)
	core, _, err := openFamily(t.Context(), trackedConnection(t, srv, forgeapi.FamilyUnknown), ownPoolOptions()...)
	if err != nil {
		t.Fatalf("Setup: Open on a Gitea instance = %v", err)
	}
	core.Close()
	if n := conns.settlesAt(0); n != 0 {
		t.Errorf("Close on the client Open answered left %d connections open, want 0", n)
	}
}
