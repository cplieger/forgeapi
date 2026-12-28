package creds_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/httpclient/v2"
)

// reply is one answer a grant wire gives: a status and body, or err, which
// it gives after writing the request where written is set.
type reply struct {
	err     error
	header  []string
	body    string
	status  int
	written bool
	// cut answers the status and blocks the body's read until the request's
	// context ends.
	cut bool
	// stall writes the request and answers nothing until its context ends.
	stall bool
}

// grantSent is one request that left for the grant wire.
type grantSent struct {
	at     time.Time
	header http.Header
	form   url.Values
	path   string
}

// grantWire is an issuer in process, through forgeapi.WithWireTransport: it
// answers the device-code request with start and each poll with the next of
// polls, the last repeating, and records every request that left.
type grantWire struct {
	gate    chan struct{} // where set, an answered poll waits on it
	entered chan struct{}
	sent    []grantSent
	polls   []reply
	start   reply
	n       int
	mu      sync.Mutex
}

func newGrantWire(start string, polls ...reply) *grantWire {
	return &grantWire{start: reply{status: http.StatusOK, body: start}, polls: polls}
}

func (w *grantWire) RoundTrip(r *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(body))
	w.mu.Lock()
	rep := w.start
	poll := r.URL.Path != "/login/device/code" && r.URL.Path != "/oauth/authorize_device" &&
		!strings.HasSuffix(r.URL.Path, "/oauth/authorize_device")
	if poll && len(w.polls) > 0 {
		rep = w.polls[min(w.n, len(w.polls)-1)]
		w.n++
	}
	if rep.err == nil || rep.written {
		w.sent = append(w.sent, grantSent{at: time.Now(), header: r.Header.Clone(), form: form, path: r.URL.Path})
	}
	gate, entered := w.gate, w.entered
	w.mu.Unlock()
	if rep.err != nil && !rep.written {
		return failedDial(r, rep.err)
	}
	if trace := httptrace.ContextClientTrace(r.Context()); trace != nil && trace.WroteHeaderField != nil {
		trace.WroteHeaderField("Host", []string{r.Host})
	}
	if rep.stall {
		<-r.Context().Done()
		return nil, r.Context().Err()
	}
	if rep.err != nil {
		return nil, rep.err
	}
	if poll && gate != nil {
		entered <- struct{}{}
		<-gate
	}
	h := http.Header{"Content-Type": {"application/json"}}
	for i := 0; i+1 < len(rep.header); i += 2 {
		h.Set(rep.header[i], rep.header[i+1])
	}
	rc := io.NopCloser(strings.NewReader(rep.body))
	if rep.cut {
		rc = &blockedBody{ctx: r.Context()}
	}
	return &http.Response{StatusCode: rep.status, Header: h, Body: rc, Request: r, ContentLength: -1}, nil
}

// blockedBody is a body whose read ends only when its request's context does.
type blockedBody struct{ ctx context.Context }

func (b *blockedBody) Read([]byte) (int, error) {
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func (*blockedBody) Close() error { return nil }

// polled is every poll that left, in order.
func (w *grantWire) polled() []grantSent {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []grantSent
	for _, s := range w.sent {
		if s.form.Get("grant_type") == "urn:ietf:params:oauth:grant-type:device_code" {
			out = append(out, s)
		}
	}
	return out
}

func (w *grantWire) requests() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.sent)
}

// hold makes every later answered poll wait until release.
func (w *grantWire) hold() (entered <-chan struct{}, release func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.gate, w.entered = make(chan struct{}), make(chan struct{}, 1)
	gate := w.gate
	return w.entered, sync.OnceFunc(func() { close(gate) })
}

const grantWeb = "https://forge.example"

// githubCodes is a GitHub device-code answer with interval and expires_in in
// seconds.
func githubCodes(interval, expires int64) string {
	return `{"device_code":"device-1","user_code":"WDJB-MJHT","verification_uri":"` + grantWeb + `/login/device","expires_in":` +
		itoa(expires) + `,"interval":` + itoa(interval) + `}`
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func pending() reply {
	return reply{status: http.StatusBadRequest, body: `{"error":"authorization_pending"}`}
}

func githubToken() reply {
	return reply{status: http.StatusOK, body: `{"access_token":"ghu_1","refresh_token":"ghr_1","expires_in":28800,"refresh_token_expires_in":15897600,"token_type":"bearer","scope":"repo"}`}
}

// failedDial answers r as a transport whose dial fails with err does: with
// the proof that nothing of it left, which no error alone carries.
func failedDial(r *http.Request, err error) (*http.Response, error) {
	return httpclient.WitnessSend(&http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) { return nil, err },
	}).RoundTrip(r)
}

// refusedDial and timedOutDial fail before the request leaves; reset fails
// after it was written, and stalled outlasts the call after it.
var (
	refusedDial  = reply{err: &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}}
	timedOutDial = reply{err: &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}}
	reset        = reply{err: &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}, written: true}
	stalled      = reply{stall: true}
)

func grantOpts(w http.RoundTripper, extra ...forgeapi.Option) []forgeapi.Option {
	return append([]forgeapi.Option{forgeapi.WithWireTransport(w), forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler))}, extra...)
}

func grantConn(family forgeapi.Family) forgeapi.Connection {
	return forgeapi.Connection{WebBaseURL: grantWeb, Family: family}
}

// startGrant starts a GitHub grant over w, failing t where it does not start.
func startGrant(t *testing.T, w *grantWire, extra ...forgeapi.Option) *creds.DeviceGrant {
	t.Helper()
	g, err := creds.StartDeviceGrant(t.Context(), grantConn(forgeapi.FamilyGitHub), forgeapi.FamilyGitHub,
		creds.GrantRequest{ClientID: "client-1", Scopes: []string{"repo"}}, grantOpts(w, extra...)...)
	if err != nil {
		t.Fatalf("Setup: StartDeviceGrant = %v", err)
	}
	t.Cleanup(g.Close)
	return g
}

// grantErr is err's *forgeapi.Error, failing t where it is not code or not
// the grant's own: Source true and status, the status of the issuer's answer
// to the grant's own request, zero where it read none, and Anonymous false:
// no client built it.
func grantErr(t *testing.T, err error, code string, status int) *forgeapi.Error {
	t.Helper()
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Errorf("error %v, want a *forgeapi.Error with %q", err, code)
		return &forgeapi.Error{}
	}
	if fe.Code != code || !fe.Source || fe.Status != status || fe.Anonymous {
		t.Errorf("error %v (code %q, Source %v, Status %d, Anonymous %v), want %q from the grant at Status %d, Anonymous false", err, fe.Code, fe.Source, fe.Status, fe.Anonymous, code, status)
	}
	return fe
}
