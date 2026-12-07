package transport

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"

	_ "github.com/cplieger/forgeapi/v4/internal/transport/internal/cleargodebug"
	"github.com/cplieger/go/masked"
)

const (
	plantedToken   = "planted-token-5e1c9a"
	plantedGateway = "planted-gateway-8b2d47"
	controlCanary  = "control-canary-3f60"
	http2OffLine   = "HTTP/2 is off on this connection"

	childModeEnv = "FORGEAPI_TEST_HTTP2_CHILD"
	childURLEnv  = "FORGEAPI_TEST_HTTP2_URL"
	childCAEnv   = "FORGEAPI_TEST_HTTP2_CA"
)

type plantedCredential struct{}

func (plantedCredential) Token(context.Context) (string, error) { return plantedToken, nil }
func (plantedCredential) Kind() credKind                        { return credKindStatic }
func (plantedCredential) State() credState                      { return credValid }

// TestHTTP2DebugChild is the process the cases below start; in any other run
// it skips. It logs every line to standard error, sends its reads over the
// real wire and, on the TLS fake, one control request on a plain HTTP/2
// transport whose header Go's debug log prints when it latched.
func TestHTTP2DebugChild(t *testing.T) {
	mode := os.Getenv(childModeEnv)
	if mode == "" {
		t.Skip("runs only as the child of the HTTP/2 debug cases")
	}
	base, ca := os.Getenv(childURLEnv), []byte(os.Getenv(childCAEnv))
	fmt.Printf("godebug=%q read=%t\n", os.Getenv("GODEBUG"), initialEnv.read)
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	opts := []option{withCredentialSource(plantedCredential{}), withPrivateAddresses(true), withLogger(logger)}
	reads := 3
	if mode == "echo" {
		opts, reads = append(opts, withPlaintextHTTP(true)), 2
	}
	conn := Config{WebBaseURL: base, CABytes: ca, Headers: []Header{{Name: "X-Gateway-Secret", Value: masked.NewSecret(plantedGateway)}}}
	c, err := Open(&conn, settingsFor(opts...), testOptions())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer c.Close()
	for range reads {
		read := &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/a/b"}
		if _, err := c.Do(Call(t.Context(), "ReadRepo"), read); err != nil {
			t.Fatalf("Do: %v", err)
		}
	}
	if mode != "tls" {
		return
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca)
	control := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}, ForceAttemptHTTP2: true}}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/control", http.NoBody)
	if err != nil {
		t.Fatalf("control request: %v", err)
	}
	req.Header.Set("X-Control", controlCanary)
	resp, err := control.Do(req)
	if err != nil {
		t.Fatalf("control request: %v", err)
	}
	_ = resp.Body.Close()
}

// childRun is what one child printed and what its fake saw.
type childRun struct {
	stdout, stderr string
}

func (r childRun) initialEnvRead() bool { return strings.Contains(r.stdout, "read=true") }

func runChild(t *testing.T, mode, base, ca string, env ...string) childRun {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestHTTP2DebugChild$", "-test.count=1")
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GODEBUG=") || strings.HasPrefix(kv, "FORGEAPI_TEST_")
	})
	cmd.Env = append(cmd.Env, childModeEnv+"="+mode, childURLEnv+"="+base, childCAEnv+"="+ca)
	cmd.Env = append(cmd.Env, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("Setup: the child failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	return childRun{stdout: stdout.String(), stderr: stderr.String()}
}

// received is one request the TLS fake saw.
type received struct {
	proto, remote, auth, gateway string
}

// h2Fake is a TLS forge offering h2 and http/1.1; it answers each read with an
// empty object and records every request but the child's control request.
func h2Fake(t *testing.T) (base, ca string, seen func() []received) {
	t.Helper()
	var mu sync.Mutex
	var got []received
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Control") == "" {
			mu.Lock()
			got = append(got, received{proto: r.Proto, remote: r.RemoteAddr, auth: r.Header.Get("Authorization"), gateway: r.Header.Get("X-Gateway-Secret")})
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "{}")
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	pemCA := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	return srv.URL, string(pemCA), func() []received {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(got)
	}
}

func connectionsOf(seen []received) int {
	remotes := map[string]bool{}
	for _, r := range seen {
		remotes[r.remote] = true
	}
	return len(remotes)
}

func checkNoPlantedSecret(t *testing.T, run childRun) {
	t.Helper()
	for _, planted := range []string{plantedToken, plantedGateway} {
		if strings.Contains(run.stderr, planted) {
			t.Errorf("the child's standard error holds %q:\n%s", planted, run.stderr)
		}
	}
}

func checkSentWithSecrets(t *testing.T, seen []received) {
	t.Helper()
	for i, r := range seen {
		if !strings.Contains(r.auth, plantedToken) || r.gateway != plantedGateway {
			t.Errorf("request %d carried Authorization %q and gateway %q, want both planted values", i, r.auth, r.gateway)
		}
	}
}

func TestASecretBearingWireSpeaksHTTP1WhileGoMayLogHTTP2Headers(t *testing.T) {
	for _, test := range []struct {
		name string
		env  []string
	}{
		{name: "with_http2debug_set", env: []string{"GODEBUG=http2debug=2"}},
		{name: "with_http2debug_cleared_by_an_earlier_initializer", env: []string{"GODEBUG=http2debug=2", "FORGEAPI_TEST_CLEAR_GODEBUG=1"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			base, ca, seen := h2Fake(t)
			run := runChild(t, "tls", base, ca, test.env...)
			if strings.Contains(test.name, "cleared") && !strings.Contains(run.stdout, `godebug=""`) {
				t.Fatalf("Setup: the child read GODEBUG as set, want it cleared before the transport's initializer: %s", run.stdout)
			}
			if !strings.Contains(run.stderr, controlCanary) {
				t.Fatalf("Setup: Go's HTTP/2 debug log printed no header of the control request, want it latched on:\n%s", run.stderr)
			}
			checkNoPlantedSecret(t, run)
			got := seen()
			if len(got) != 3 {
				t.Fatalf("the fake saw %d reads, want 3", len(got))
			}
			checkSentWithSecrets(t, got)
			for i, r := range got {
				if r.proto != "HTTP/1.1" {
					t.Errorf("read %d arrived over %s, want HTTP/1.1", i, r.proto)
				}
			}
			if n := strings.Count(run.stderr, http2OffLine); n != 1 {
				t.Errorf("the child logged %q %d times, want once", http2OffLine, n)
			}
		})
	}
}

func TestASecretBearingWireKeepsHTTP2WhereGoCannotLogIt(t *testing.T) {
	base, ca, seen := h2Fake(t)
	run := runChild(t, "tls", base, ca)
	checkNoPlantedSecret(t, run)
	got := seen()
	if len(got) != 3 {
		t.Fatalf("the fake saw %d reads, want 3", len(got))
	}
	checkSentWithSecrets(t, got)
	proto, conns, offLines := "HTTP/2.0", 1, 0
	if !run.initialEnvRead() {
		proto, conns, offLines = "HTTP/1.1", 3, 1
	}
	for i, r := range got {
		if r.proto != proto {
			t.Errorf("read %d arrived over %s, want %s (initial environment read: %t)", i, r.proto, proto, run.initialEnvRead())
		}
	}
	if n := connectionsOf(got); n != conns {
		t.Errorf("the reads arrived on %d connections, want %d", n, conns)
	}
	if n := strings.Count(run.stderr, http2OffLine); n != offLines {
		t.Errorf("the child logged %q %d times, want %d", http2OffLine, n, offLines)
	}
}

// TestAnEchoOnAnIdleHTTP1ConnectionIsNeverRead holds that a secret-bearing
// wire keeps no idle HTTP/1 connection, whose unsolicited bytes Go logs
// (readLoopPeekFailLocked in net/http/transport.go).
func TestAnEchoOnAnIdleHTTP1ConnectionIsNeverRead(t *testing.T) {
	const answer = "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 2\r\n\r\n{}"
	const echo = "HTTP/1.1 200 OK\r\nContent-Length: 0\r\nX-Echo: Bearer " + plantedToken + "\r\n\r\n"
	var mu sync.Mutex
	var on []int
	l := loopback(t)
	listen(t, l, func(n int, conn net.Conn) {
		br := bufio.NewReader(conn)
		for {
			req, err := http.ReadRequest(br)
			if err != nil {
				return
			}
			_, _ = io.Copy(io.Discard, req.Body)
			mu.Lock()
			on = append(on, n)
			mu.Unlock()
			_, _ = io.WriteString(conn, answer+echo)
		}
	})
	run := runChild(t, "echo", "http://"+l.Addr().String(), "")
	checkNoPlantedSecret(t, run)
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(on, []int{1, 2}) {
		t.Errorf("the reads arrived on connections %v, want [1 2]: each on a new connection", on)
	}
}
