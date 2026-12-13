package transport

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// The canaries a request operand, a peer or a remote service can put in front of
// the transport: a host no connection names, the requested repository, an
// address no connection names, and the credential the exchange holds.
const (
	canaryHost  = "canary-peer.example.net"
	canaryOwner = "canary-owner"
	canaryRepo  = "canary-private"
	canaryIP    = "10.77.0.9"
	canaryPort  = "47931"
	canaryHeld  = "canary-held-0123"
	canaryID    = "req-canary-41"
	// canaryWord is a name with a granular permission label's letters, planted
	// where a label's resource and its action go.
	canaryWord = "Canaryname"
)

var (
	canaryPath = "/repos/" + canaryOwner + "/" + canaryRepo
	canaryAddr = net.JoinHostPort(canaryIP, canaryPort)
	// canaryURL is every canary in one address, as a peer or a remote error names it.
	canaryURL = "https://" + canaryHost + ":" + canaryPort + canaryPath + "?addr=" + canaryAddr + "&access_token=" + canaryHeld
	canaries  = []string{canaryHost, canaryOwner, canaryRepo, canaryIP, canaryPort, canaryHeld, canaryWord}
)

// canaryText is peer text behind word naming every canary.
func canaryText(word string) string { return word + " " + canaryURL }

// remoteFailure is the error a hook gets back from a remote service it calls:
// its URL and the address dialled.
func remoteFailure() error {
	return &url.Error{Op: "Post", URL: canaryURL, Err: &net.OpError{
		Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.ParseIP(canaryIP), Port: 47931}, Err: errors.New("connection refused"),
	}}
}

// hookSeen records the arguments of every Before and After call.
type hookSeen struct {
	refuse error
	seen   []string
	mu     sync.Mutex
}

func (h *hookSeen) add(s string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seen = append(h.seen, s)
}

func (h *hookSeen) hook() AttemptHook {
	return AttemptHook{
		Before: func(_ context.Context, a Attempt) error {
			h.add(fmt.Sprintf("%#v", a))
			return h.refuse
		},
		After: func(_ context.Context, a Attempt, ans Answered) { h.add(fmt.Sprintf("%#v %#v", a, ans)) },
	}
}

// canaryPeer is where a case's connection dials, and what it trusts. A stalled
// peer is an in-memory pipe that reads the handshake and never answers.
type canaryPeer struct {
	addr    string
	dial    string
	ca      []byte
	private bool
	stalled bool
}

// rawPeer answers every request with the raw response answer builds.
func rawPeer(answer func(*http.Request) string) func(*testing.T) canaryPeer {
	return func(t *testing.T) canaryPeer {
		return canaryPeer{addr: rawListener(t, answer), private: true}
	}
}

// tlsPeer is an HTTPS forge whose certificate names host, signed by a CA the
// connection trusts, answering with handler and offering HTTP/2.
func tlsPeer(host string, handler http.HandlerFunc) func(*testing.T) canaryPeer {
	return func(t *testing.T) canaryPeer {
		ca := newTestCA(t)
		srv := httptest.NewUnstartedServer(handler)
		srv.EnableHTTP2 = true
		srv.TLS = &tls.Config{Certificates: []tls.Certificate{ca.leaf(t, host)}, MinVersion: tls.VersionTLS12}
		srv.Config.ErrorLog = discardStdLogger()
		srv.StartTLS()
		t.Cleanup(srv.Close)
		return canaryPeer{addr: srv.Listener.Addr().String(), ca: ca.pem, private: true}
	}
}

// onlyHTTP2 answers a request that is not HTTP/2 with a success, so a case
// planting an HTTP/2 failure fails as no failure where the wire spoke HTTP/1.
func onlyHTTP2(w http.ResponseWriter, r *http.Request) bool {
	if r.ProtoMajor == 2 {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{}`)
	return true
}

// TestNoCanaryReachesASinkOnAnyFailureClass plants the canaries in every input a
// peer, a hook or a credential source controls, the request's own path naming the
// repository, and fails each class of failure the transport answers: a refusal, a
// refusal whose request id is the credential, a throttle, a decode, a compressed body that is not compressed, an HTTP/2 stream
// reset, a certificate naming another host, a redirect off the origin, an address
// the policy refuses, a stalled handshake, a hook's refusal and a source's failure.
// No sink may carry one: each field of the failure, its renderings and JSON, each
// error of its chain, every attribute of every line and every argument of both
// hooks. The dialled address is a canary too, since no connection names it.
func TestNoCanaryReachesASinkOnAnyFailureClass(t *testing.T) {
	refusalBody := `{"message":"` + canaryText("said") + `","error":"insufficient_scope","error_description":"` +
		canaryText("described") + `","scope":"` + canaryText("scoped") + `"}`
	figures := func(remaining string) []string {
		return []string{
			"Content-Type: application/json", "X-RateLimit-Remaining: " + remaining, "X-RateLimit-Resource: " + canaryText("pool"),
			"X-Accepted-OAuth-Scopes: repo, " + canaryText("scope"), "X-GitHub-Request-Id: " + canaryID,
			"X-Needs: Private project: " + canaryWord,
			"X-Needs: " + canaryWord + " project: Read",
		}
	}
	for _, test := range []struct {
		peer   func(*testing.T) canaryPeer
		into   any
		refuse error
		name   string
		web    string
		code   string
		id     string
		bubble bool
	}{
		{
			name: "refusal", id: canaryID,
			peer: rawPeer(func(*http.Request) string {
				return rawAnswer("403 "+canaryText("reason"), figures("5"), refusalBody)
			}),
		},
		{
			name: "throttle", id: canaryID,
			peer: rawPeer(func(*http.Request) string {
				return rawAnswer("429 Too Many Requests", append(figures("0"), "Retry-After: 1"), refusalBody)
			}),
		},
		{
			name: "request_id_holding_the_credential",
			peer: rawPeer(func(*http.Request) string {
				return rawAnswer("403 Forbidden", []string{"Content-Type: application/json", "X-Request-Id: " + canaryHeld}, refusalBody)
			}),
		},
		{
			name: "github_request_id_holding_the_credential",
			peer: rawPeer(func(*http.Request) string {
				return rawAnswer("403 Forbidden", []string{"Content-Type: application/json", "X-GitHub-Request-Id: " + canaryHeld}, refusalBody)
			}),
		},
		{
			name: "decode", code: codes.Validation, into: &struct {
				At time.Time `json:"at"`
			}{},
			peer: rawPeer(func(*http.Request) string {
				return rawAnswer("200 OK", []string{"Content-Type: application/json; charset=" + canaryHost, "X-Request-Id: " + canaryText("id")}, `{"at":"`+canaryText("at")+`"}`)
			}),
		},
		{
			name: "compressed_body_that_is_not", into: &struct{}{},
			peer: rawPeer(func(*http.Request) string {
				return rawAnswer("200 OK", []string{"Content-Type: application/json", "Content-Encoding: gzip"}, canaryText("body"))
			}),
		},
		{
			name: "http2_stream_reset", web: "https://forge.example.com", into: &struct{}{},
			peer: tlsPeer("forge.example.com", func(w http.ResponseWriter, r *http.Request) {
				if onlyHTTP2(w, r) {
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Request-Id", canaryText("id"))
				_, _ = io.WriteString(w, `{"at":"`+canaryText("partial"))
				w.(http.Flusher).Flush()
				panic(http.ErrAbortHandler)
			}),
		},
		{
			name: "http2_reset_before_its_head", web: "https://forge.example.com",
			peer: tlsPeer("forge.example.com", func(w http.ResponseWriter, r *http.Request) {
				if !onlyHTTP2(w, r) {
					panic(http.ErrAbortHandler)
				}
			}),
		},
		{
			name: "certificate_naming_another_host", web: "https://forge.example.com", code: codes.TLSRefused,
			peer: tlsPeer(canaryHost, func(http.ResponseWriter, *http.Request) {}),
		},
		{
			name: "redirect_off_the_origin", code: codes.RedirectRefused,
			peer: rawPeer(func(*http.Request) string {
				return rawAnswer("302 Found", []string{"Location: https://" + canaryHost + canaryPath + "/" + canaryAddr}, canaryText("moved"))
			}),
		},
		{
			name: "address_the_policy_refuses", code: codes.PrivateAddressRefused,
			peer: func(*testing.T) canaryPeer { return canaryPeer{dial: net.JoinHostPort(canaryIP, "80")} },
		},
		{
			name: "stalled_handshake", web: "https://forge.example.com", code: codes.Unreachable, bubble: true,
		},
		{
			name: "hook_refusal", code: codes.AttemptRefused, refuse: remoteFailure(),
			peer: rawPeer(func(*http.Request) string { return rawAnswer("200 OK", nil, `{}`) }),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			run := func(t *testing.T) {
				var buf bytes.Buffer
				hooks := &hookSeen{refuse: test.refuse}
				peer := canaryPeer{stalled: test.bubble}
				if test.peer != nil {
					peer = test.peer(t)
				}
				c := openCanaryConn(t, cmpOr(test.web, "http://forge.example.com"), peer, hooks.hook(), &buf)
				_, err := c.Do(t.Context(), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: canaryPath, Into: test.into})
				var fe *Failure
				if !asError(err, &fe) {
					t.Fatalf("Do = %v, want a *forgeapi.Error", err)
				}
				if test.code != "" && fe.Code != test.code {
					t.Errorf("Do = code %q, want %q: the class this case plants", fe.Code, test.code)
				}
				lines := records(t, &buf)
				sinks := canarySinks(err, lines, hooks)
				planted := canaries
				if peer.addr != "" {
					planted = append(slices.Clone(canaries), peer.addr)
				}
				for name, text := range sinks {
					for _, canary := range planted {
						if strings.Contains(text, canary) {
							t.Errorf("%s = %q, want no %q", name, text, canary)
						}
					}
				}
				if test.id != "" {
					checkLoggedID(t, lines, test.id)
				}
				if len(hooks.seen) == 0 {
					t.Error("no hook was called, want both hooks' arguments among the sinks")
				}
			}
			if test.bubble {
				synctest.Test(t, run)
				return
			}
			run(t)
		})
	}
}

// openCanaryConn opens a connection to web at peer's port holding canaryHeld,
// every dial landing on peer, with one retry, the hooks and buf's logger.
func openCanaryConn(t *testing.T, web string, peer canaryPeer, hook AttemptHook, buf *bytes.Buffer) *Conn {
	t.Helper()
	if _, port, err := net.SplitHostPort(peer.addr); err == nil {
		web += ":" + port
	}
	conn := Config{WebBaseURL: web, CABytes: peer.ca}
	c, err := Open(&conn, settingsFor(
		withCredentialSource(heldCredential(canaryHeld)),
		withPlaintextHTTP(true),
		withPrivateAddresses(peer.private),
		withRetries(1),
		withOperationTimeout(time.Hour),
		withAttemptHook(hook),
		withLogger(recordingLogger(buf)),
	), canaryOptions())
	if err != nil {
		t.Fatalf("Setup: Open(%q): %v", web, err)
	}
	t.Cleanup(c.Close)
	dial := c.wire.open.DialContext
	c.wire.open.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		if peer.stalled {
			client, server := net.Pipe()
			go drain(server)
			return client, nil
		}
		return dial(ctx, network, cmpOr(peer.dial, peer.addr))
	}
	return c
}

// canaryOptions are pooledOptions whose mapping reads a scope refusal's labels
// from its scope member and its X-Needs header, as a family's mapping reads them.
func canaryOptions() *Options {
	opts := pooledOptions()
	opts.Mapper = func(op string, status int, header http.Header, member Member) Verdict {
		if status == http.StatusForbidden && member.Error == "insufficient_scope" {
			needs := append(strings.Fields(member.Scope), header.Values("X-Needs")...)
			return Verdict{Kind: codes.KindForbidden, Code: codes.ScopeInsufficient, Needs: needs}
		}
		return testMapper(op, status, header, member)
	}
	return opts
}

// canarySinks is every sink a failed request wrote, by name: each field of the
// failure, each rendering and the JSON of every error of its chain, every
// attribute of every line, and every argument a hook was handed.
func canarySinks(err error, lines []map[string]any, hooks *hookSeen) map[string]string {
	sinks := map[string]string{}
	for i, e := range chainOf(err) {
		at := "chain " + strconv.Itoa(i) + " "
		for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
			sinks[at+verb] = fmt.Sprintf(verb, e)
		}
		sinks[at+"Error()"] = e.Error()
		if raw, jsonErr := json.Marshal(e); jsonErr == nil {
			sinks[at+"JSON"] = string(raw)
		}
		if fe, ok := e.(*Failure); ok {
			v := reflect.ValueOf(*fe)
			for f := range v.NumField() {
				sinks[at+"Error."+v.Type().Field(f).Name] = fmt.Sprintf("%#v", v.Field(f).Interface())
			}
		}
	}
	for i, line := range lines {
		for key, value := range line {
			sinks["line "+strconv.Itoa(i)+" "+key] = fmt.Sprint(value)
		}
	}
	for i, seen := range hooks.seen {
		sinks["hook call "+strconv.Itoa(i)] = seen
	}
	return sinks
}

// chainOf is err and every error beneath it that Unwrap reaches, either form.
func chainOf(err error) []error {
	var chain []error
	for queue := []error{err}; len(queue) > 0; queue = queue[1:] {
		e := queue[0]
		if e == nil {
			continue
		}
		chain = append(chain, e)
		switch u := e.(type) {
		case interface{ Unwrap() error }:
			queue = append(queue, u.Unwrap())
		case interface{ Unwrap() []error }:
			queue = append(queue, u.Unwrap()...)
		}
	}
	return chain
}

// checkLoggedID fails unless a line's upstream_request_id is id itself.
func checkLoggedID(t *testing.T, lines []map[string]any, id string) {
	t.Helper()
	for _, line := range lines {
		if line["upstream_request_id"] == id {
			return
		}
	}
	t.Errorf("no line's upstream_request_id is %q, want the answer's own request id: %v", id, lines)
}

// discardStdLogger keeps a test server's own complaints out of the test's output.
func discardStdLogger() *log.Logger { return log.New(io.Discard, "", 0) }
