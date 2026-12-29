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
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"

	_ "github.com/cplieger/forgeapi/v3/internal/transport/internal/cleargodebug"
	"github.com/cplieger/go/core/masked"
)

const (
	plantedToken   = "planted-token-5e1c9a"
	plantedGateway = "planted-gateway-8b2d47"
	plantedCode    = "planted-code-71d0e4"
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
	switch mode {
	case "anonymous":
		childAnonymous(t, base, ca, logger)
		return
	case "credentialless":
		childCredentialless(t, base, ca, logger)
		return
	}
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

// childAnonymous sends, on an anonymous connection, a read, two reads
// carrying a planted code in their path, and another read.
func childAnonymous(t *testing.T, base string, ca []byte, logger *slog.Logger) {
	set := settingsFor(withPrivateAddresses(true), withLogger(logger), func(s *Settings) { s.Anonymous = true })
	c, err := Open(&Config{WebBaseURL: base, CABytes: ca}, set, testOptions())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer c.Close()
	secret := masked.NewSecret(plantedCode)
	for _, path := range []string{"/repos/a/b", "/app-manifests/" + plantedCode + "/conversions", "/app-manifests/" + plantedCode + "/conversions", "/repos/a/b"} {
		read := &Request{Op: "Read", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: path}
		if path != "/repos/a/b" {
			read.Secrets = []masked.Secret{secret}
		}
		if _, err := c.Do(WithAnonymous(Call(t.Context(), "Read"), true), read); err != nil {
			t.Fatalf("Do: %v", err)
		}
	}
}

// childCredentialless sends, on a credential's own connection, a device
// code request, whose answer is the secret, and a refresh form carrying a
// planted token.
func childCredentialless(t *testing.T, base string, ca []byte, logger *slog.Logger) {
	opts := testOptions()
	opts.Credentialless = true
	c, err := Open(&Config{WebBaseURL: base, CABytes: ca}, settingsFor(withPrivateAddresses(true), withLogger(logger)), opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer c.Close()
	start := formRequest(url.Values{"client_id": {"client"}})
	start.Path = "/login/device/code"
	refresh := formRequest(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {plantedToken}})
	refresh.Secrets = []masked.Secret{masked.NewSecret(plantedToken)}
	for _, form := range []*Request{start, refresh} {
		if _, err := c.Do(Call(t.Context(), "Refresh"), form); err != nil {
			t.Fatalf("Do: %v", err)
		}
	}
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
	proto, remote, auth, gateway, path string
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
			got = append(got, received{proto: r.Proto, remote: r.RemoteAddr, auth: r.Header.Get("Authorization"), gateway: r.Header.Get("X-Gateway-Secret"), path: r.URL.Path})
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
	for _, planted := range []string{plantedToken, plantedGateway, plantedCode} {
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
	for _, test := range tracedEnvs {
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
	if !run.initialEnvRead() {
		t.Errorf("the child read no initial environment, want /proc/self/environ read:\n%s", run.stdout)
	}
	for i, r := range got {
		if r.proto != "HTTP/2.0" {
			t.Errorf("read %d arrived over %s, want HTTP/2.0", i, r.proto)
		}
	}
	if n := connectionsOf(got); n != 1 {
		t.Errorf("the reads arrived on %d connections, want 1", n)
	}
	if n := strings.Count(run.stderr, http2OffLine); n != 0 {
		t.Errorf("the child logged %q %d times, want never", http2OffLine, n)
	}
}

func TestASecretBearingWireSpeaksHTTP1WhereTheInitialEnvironmentWasNotRead(t *testing.T) {
	held := initialEnv
	initialEnv = envRecord{}
	t.Cleanup(func() { initialEnv = held })
	t.Setenv("GODEBUG", "")
	base, ca, seen := h2Fake(t)
	var logs bytes.Buffer
	set := settingsFor(withCredentialSource(plantedCredential{}), withPrivateAddresses(true), withLogger(slog.New(slog.NewTextHandler(&logs, nil))))
	conn := Config{WebBaseURL: base, CABytes: []byte(ca), Headers: []Header{{Name: "X-Gateway-Secret", Value: masked.NewSecret(plantedGateway)}}}
	c, err := Open(&conn, set, testOptions())
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	for range 3 {
		read := &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/repos/a/b"}
		if _, err := c.Do(Call(t.Context(), "ReadRepo"), read); err != nil {
			t.Fatalf("Do: %v", err)
		}
	}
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
	if n := connectionsOf(got); n != 3 {
		t.Errorf("the reads arrived on %d connections, want 3", n)
	}
	if n := strings.Count(logs.String(), http2OffLine); n != 1 {
		t.Errorf("the connection logged %q %d times, want once", http2OffLine, n)
	}
}

// tracedEnvs are the two child environments under which Go's HTTP/2 debug
// log may print: the setting itself, and the setting an earlier package's
// initializer clears after Go's HTTP/2 package latched it.
var tracedEnvs = []struct {
	name string
	env  []string
}{
	{name: "with_http2debug_set", env: []string{"GODEBUG=http2debug=2"}},
	{name: "with_http2debug_cleared_by_an_earlier_initializer", env: []string{"GODEBUG=http2debug=2", "FORGEAPI_TEST_CLEAR_GODEBUG=1"}},
}

func TestAnExchangeCarryingASecretTakesAProtectedWireOnAnAnonymousConnection(t *testing.T) {
	for _, test := range tracedEnvs {
		t.Run(test.name, func(t *testing.T) {
			base, ca, seen := h2Fake(t)
			run := runChild(t, "anonymous", base, ca, test.env...)
			checkNoPlantedSecret(t, run)
			got := seen()
			if len(got) != 4 {
				t.Fatalf("the fake saw %d requests, want 4", len(got))
			}
			open, secret := []received{got[0], got[3]}, []received{got[1], got[2]}
			for _, r := range open {
				if r.proto != "HTTP/2.0" || r.remote != got[0].remote {
					t.Errorf("the read of %s arrived over %s from %s, want HTTP/2.0 on the first read's connection %s", r.path, r.proto, r.remote, got[0].remote)
				}
			}
			for i, r := range secret {
				if r.proto != "HTTP/1.1" || r.remote == got[0].remote {
					t.Errorf("secret read %d arrived over %s from %s, want HTTP/1.1 off the open wire's connection", i, r.proto, r.remote)
				}
			}
			if secret[0].remote == secret[1].remote {
				t.Errorf("both secret reads arrived on connection %s, want each on a new one", secret[0].remote)
			}
			if n := strings.Count(run.stderr, http2OffLine); n != 1 {
				t.Errorf("the child logged %q %d times, want once, when the protected wire was built", http2OffLine, n)
			}
		})
	}
}

func TestACredentialsOwnConnectionSpeaksHTTP1WhileGoMayLogHTTP2(t *testing.T) {
	for _, test := range tracedEnvs {
		t.Run(test.name, func(t *testing.T) {
			base, ca, seen := h2Fake(t)
			run := runChild(t, "credentialless", base, ca, test.env...)
			checkNoPlantedSecret(t, run)
			got := seen()
			if len(got) != 2 {
				t.Fatalf("the fake saw %d requests, want 2", len(got))
			}
			for i, r := range got {
				if r.proto != "HTTP/1.1" {
					t.Errorf("form %d arrived over %s, want HTTP/1.1", i, r.proto)
				}
			}
			if n := connectionsOf(got); n != 2 {
				t.Errorf("the forms arrived on %d connections, want 2: none kept idle", n)
			}
		})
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
