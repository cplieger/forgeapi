package transport

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v4/internal/codes"
	"github.com/cplieger/go/masked"
)

// The two origins a containment case needs. They share one PORT and differ in host,
// because the port allowlist would otherwise refuse the hop before the origin
// comparison this library's own policy exists to make, and Go's default policy gets
// exactly that comparison wrong: its match is the hostname alone.
type origins struct {
	named        *httptest.Server
	other        *httptest.Server
	namedSaw     *record
	otherSaw     *record
	otherAddress string
}

// record is what one origin observed.
type record struct {
	requests []string
	auth     []string
	custom   []string
	bodies   []string
	mu       sync.Mutex
}

func (r *record) see(req *http.Request, body string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, req.Method+" "+req.URL.EscapedPath())
	r.auth = append(r.auth, req.Header.Get("Authorization"))
	r.custom = append(r.custom, req.Header.Get("X-Gateway-Secret"))
	r.bodies = append(r.bodies, body)
}

func (r *record) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

func (r *record) last() (auth, custom, body string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.requests) == 0 {
		return "", "", ""
	}
	i := len(r.requests) - 1
	return r.auth[i], r.custom[i], r.bodies[i]
}

// twoOrigins starts two servers on one port at two loopback hosts. The named one
// answers the redirect the case is about; the other one records whatever reaches it,
// which for a refused hop must be nothing at all.
func twoOrigins(t *testing.T, redirect func(*record) http.Handler) *origins {
	t.Helper()
	first, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Setup: listening on 127.0.0.1: %v", err)
	}
	port := strconv.Itoa(first.Addr().(*net.TCPAddr).Port)
	second, err := net.Listen("tcp", net.JoinHostPort("127.0.0.2", port))
	if err != nil {
		if cerr := first.Close(); cerr != nil {
			t.Errorf("Setup: closing the first listener: %v", cerr)
		}
		t.Skipf("a second loopback host on port %s is unavailable here: %v", port, err)
	}

	o := &origins{namedSaw: &record{}, otherSaw: &record{}, otherAddress: net.JoinHostPort("127.0.0.2", port)}
	o.named = httptest.NewUnstartedServer(redirect(o.namedSaw))
	o.named.Listener = first
	o.named.Start()
	t.Cleanup(o.named.Close)

	o.other = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.otherSaw.see(r, readBody(t, r))
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{"login":"other-origin"}`); err != nil {
			t.Errorf("Setup: writing the other origin's answer: %v", err)
		}
	}))
	o.other.Listener = second
	o.other.Start()
	t.Cleanup(o.other.Close)
	return o
}

func readBody(t *testing.T, r *http.Request) string {
	t.Helper()
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		t.Errorf("Setup: reading a request body: %v", err)
	}
	return string(body)
}

// TestCredentialsAndConsumerHeadersAreDroppedOffOrigin holds what Go's own
// default policy does not: its same-host test is the hostname alone, so a
// subdomain, scheme or port change forwards every sensitive header. This policy
// compares scheme, host and port together and refuses the hop, so neither the
// credential nor a consumer header reaches the other origin, and no answer of
// its reads as the instance's.
func TestCredentialsAndConsumerHeadersAreDroppedOffOrigin(t *testing.T) {
	o := twoOrigins(t, func(saw *record) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			saw.see(r, readBody(t, r))
			http.Redirect(w, r, "http://"+addressOfOther(r)+"/api/v1/user", http.StatusFound)
		})
	})
	conn := connWithHeaders(o.named.URL)
	c := openTestConn(t, conn)
	_, err := c.Do(t.Context(), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.RedirectRefused || fe.Kind != codes.KindUpstream || fe.Status != 0 {
		t.Fatalf("a read across an off-origin hop = %v, want %q, upstream, no status", err, codes.RedirectRefused)
	}
	if auth, custom, _ := o.namedSaw.last(); auth == "" || custom == "" {
		t.Errorf("the named instance saw Authorization %q and X-Gateway-Secret %q, want both: a header only reaches the instance the connection names", auth, custom)
	}
	if n := o.otherSaw.count(); n != 0 {
		t.Errorf("the other origin saw %d request(s), want none: the hop is refused before it is sent", n)
	}
}

// TestAMutatingRequestIsNotReplayedOffOrigin holds the hop the rewrite refusal cannot
// reach.
//
// A 307 and a 308 carry the method AND the body forward, so following one off origin
// sends the caller's creation, merge or close to a host the consumer never named and
// returns that host's answer as the operation's own. Dropping the credential is not
// enough there: the request itself is the thing that must not travel.
func TestAMutatingRequestIsNotReplayedOffOrigin(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			o := twoOrigins(t, func(saw *record) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					saw.see(r, readBody(t, r))
					http.Redirect(w, r, "http://"+addressOfOther(r)+"/api/v1/repos/example/example/issues", status)
				})
			})
			c := openTestConn(t, connWithHeaders(o.named.URL))
			_, err := c.Do(t.Context(), &Request{
				Op: "CreateIssue", Method: http.MethodPost, Exchange: ExchangeWrite, Replay: ReplayNone,
				Path: "/repos/example/example/issues", Body: map[string]any{"title": "t"},
			})
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("a mutation across an off-origin %d = %v, want a refusal", status, err)
			}
			if fe.Code != codes.RepoRefStale {
				t.Errorf("the refusal = code %q, want %q", fe.Code, codes.RepoRefStale)
			}
			if o.otherSaw.count() != 0 {
				_, _, body := o.otherSaw.last()
				t.Errorf("the other origin saw %d request(s) carrying %q, want none: the caller's mutation must not be replayed at a host the consumer never named", o.otherSaw.count(), body)
			}
		})
	}
}

// TestARewritableHopIsRefused holds the other half of that rule: net/http downgrades
// a mutation to a bodyless read across these three statuses, so following one would
// answer 2xx from a read that merged nothing and the caller would read that as a
// merge.
func TestARewritableHopIsRefused(t *testing.T) {
	for _, status := range []int{http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			o := twoOrigins(t, func(saw *record) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					saw.see(r, readBody(t, r))
					http.Redirect(w, r, "http://"+addressOfOther(r)+"/api/v1/repos/example/example/issues", status)
				})
			})
			c := openTestConn(t, connWithHeaders(o.named.URL))
			_, err := c.Do(t.Context(), &Request{
				Op: "CreateIssue", Method: http.MethodPost, Exchange: ExchangeWrite, Replay: ReplayNone,
				Path: "/repos/example/example/issues", Body: map[string]any{"title": "t"},
			})
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("a mutation across a %d = %v, want a refusal", status, err)
			}
			if fe.Code != codes.RepoRefStale {
				t.Errorf("the refusal = code %q, want %q", fe.Code, codes.RepoRefStale)
			}
		})
	}
}

// A refused hop is the one failure answered beside a response: the answer that asked
// for the hop and the address it would have gone to, which is where a family reads a
// moved repository's successor off a write it did not send again. A failure no
// answer arrived for has no such response.
func TestARefusedHopIsAnsweredBesideItsRefusalWithWhereItWouldHaveGone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/api/v1/repos/example/example-moved/issues/1", http.StatusMovedPermanently)
	}))
	defer srv.Close()
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withMutations(true), withRetries(0))

	resp, err := c.Do(t.Context(), &Request{
		Op: "CloseIssue", Method: http.MethodPatch, Exchange: ExchangeWrite, Replay: ReplayNone,
		Path: "/repos/example/example/issues/1", Body: map[string]any{"state": "closed"},
	})

	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.RepoRefStale {
		t.Fatalf("Do(PATCH) across a 301 = error %v, want code %q", err, codes.RepoRefStale)
	}
	if resp == nil {
		t.Fatal("Do(PATCH) across a 301 = no response, want the answer that asked for the refused hop")
	}
	if want := srv.URL + "/api/v1/repos/example/example-moved/issues/1"; resp.Refused != want {
		t.Errorf("Do(PATCH) across a 301 = Refused %q, want %q: the location resolved against the request it answered", resp.Refused, want)
	}
	if resp.Status != http.StatusMovedPermanently {
		t.Errorf("Do(PATCH) across a 301 = Status %d, want %d", resp.Status, http.StatusMovedPermanently)
	}

	srv.Close()
	resp, err = c.Do(t.Context(), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	if err == nil || resp != nil {
		t.Errorf("Do(GET) on a closed listener = (%+v, %v), want a failure and no response: no answer arrived", resp, err)
	}
}

// TestEveryRedirectRefusalCarriesItsOwnCode holds the field a consumer branches on.
//
// The policy builds a correct refusal, net/http wraps whatever a policy returns in
// *url.Error, and a mapper that stringified that chain would hand the caller an empty
// code, a transient kind and a retryable true: the four refusal codes the policy owns
// would be unreachable, and a permanent containment refusal would be reported as
// something worth retrying, which is exactly the failure mode having its own code
// exists to avoid.
func TestEveryRedirectRefusalCarriesItsOwnCode(t *testing.T) {
	for _, test := range []struct {
		name     string
		location func(*http.Request) string
		code     string
		counter  string
	}{
		{
			name:     "a_chain_over_the_hop_cap",
			location: func(r *http.Request) string { return "http://" + r.Host + "/api/v1/user" },
			code:     codes.RedirectHopCap,
			counter:  "RedirectHopCapExceeded",
		},
		{
			name: "a_hop_outside_the_port_allowlist",
			location: func(r *http.Request) string {
				return "http://" + net.JoinHostPort(hostOnly(r.Host), "9") + "/api/v1/user"
			},
			code:    codes.RedirectPortRefused,
			counter: "RedirectPortRefused",
		},
		{
			name:     "a_hop_with_no_host",
			location: func(*http.Request) string { return "http:///api/v1/user" },
			code:     codes.ConnectionInvalid,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, test.location(r), http.StatusFound)
			}))
			defer srv.Close()
			spy := newCounterSpy()
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, withCounters(spy.counters()))
			_, err := c.Do(t.Context(), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
			var fe *Failure
			if !asError(err, &fe) {
				t.Fatalf("the refused chain = %v, want a *forgeapi.Error", err)
			}
			if fe.Code != test.code {
				t.Errorf("the refusal = code %q, want %q: a refusal whose code the caller cannot read is one it cannot branch on", fe.Code, test.code)
			}
			if fe.Retryable {
				t.Error("the refusal = retryable true, want false: a containment refusal is permanent, and reporting it as transient tells the caller to retry it")
			}
			if fe.Kind == codes.KindTransient {
				t.Errorf("the refusal = kind %v, want a kind that is not transient", fe.Kind)
			}
			if fe.Op != "ReadRepo" {
				t.Errorf("the refusal = op %q, want %q: the operation is filled in by the request that made it", fe.Op, "ReadRepo")
			}
			if test.counter != "" && spy.times(test.counter) != 1 {
				t.Errorf("the refusal fired %s %d time(s), want 1: a containment refusal is counted where it is reached", test.counter, spy.times(test.counter))
			}
		})
	}
}

// TestADowngradeIsRefusedWhateverThePlaintextStatement holds the one refusal that
// does not depend on the connection's own posture: a downgrade mid-request is not a
// deployment shape anyone chose.
func TestADowngradeIsRefusedWhateverThePlaintextStatement(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://"+r.Host+"/api/v1/user", http.StatusFound)
	}))
	defer srv.Close()
	c, err := Open(&Config{WebBaseURL: srv.URL}, settingsFor(
		withWireTransport(srv.Client().Transport),
		withCredentialSource(stubCredential{}),
		withPlaintextHTTP(true),
		withPrivateAddresses(true),
		withLogger(discardLogger()),
	), testOptions())
	if err != nil {
		t.Fatalf("Setup: Open(%q): %v", srv.URL, err)
	}
	_, err = c.Do(t.Context(), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	var fe *Failure
	if !asError(err, &fe) {
		t.Fatalf("a downgrade hop = %v, want a refusal", err)
	}
	if fe.Code != codes.PlaintextRefused {
		t.Errorf("the refusal = code %q, want %q", fe.Code, codes.PlaintextRefused)
	}
}

func TestAFollowedHopIsRecordedWithWhereTheExchangeEnded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/repos/example/old" {
			http.Redirect(w, r, "/api/v1/repos/example/new", http.StatusMovedPermanently)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	defer srv.Close()
	c := openTestConn(t, Config{WebBaseURL: srv.URL})
	for _, test := range []struct {
		name       string
		path       string
		redirected bool
		ended      string
	}{
		{name: "a_moved_repository", path: "/repos/example/old", redirected: true, ended: srv.URL + "/api/v1/repos/example/new"},
		{name: "a_repository_in_place", path: "/repos/example/new", ended: srv.URL + "/api/v1/repos/example/new"},
	} {
		t.Run(test.name, func(t *testing.T) {
			resp, err := c.Do(t.Context(), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: test.path})
			if err != nil {
				t.Fatalf("Do(GET %s) = %v, want nil", test.path, err)
			}
			if resp.Redirected != test.redirected {
				t.Errorf("Do(GET %s) = Redirected %v, want %v", test.path, resp.Redirected, test.redirected)
			}
			if resp.Ended != test.ended {
				t.Errorf("Do(GET %s) = Ended %q, want %q", test.path, resp.Ended, test.ended)
			}
		})
	}
}

func TestAMutationIsFollowedAcrossAMethodPreservingHopOnItsOwnOrigin(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			saw := &record{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/repos/example/old/issues" {
					http.Redirect(w, r, "/api/v1/repos/example/new/issues", status)
					return
				}
				saw.see(r, readBody(t, r))
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusCreated)
				if _, err := io.WriteString(w, `{}`); err != nil {
					t.Errorf("Setup: writing the answer: %v", err)
				}
			}))
			defer srv.Close()
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, withMutations(true))
			resp, err := c.Do(t.Context(), &Request{
				Op: "CreateIssue", Method: http.MethodPost, Exchange: ExchangeWrite, Replay: ReplayNone,
				Path: "/repos/example/old/issues", Body: map[string]any{"title": "t"},
			})
			if err != nil {
				t.Fatalf("a mutation across a same-origin %d = %v, want nil", status, err)
			}
			if resp.Status != http.StatusCreated {
				t.Errorf("a mutation across a same-origin %d = status %d, want %d", status, resp.Status, http.StatusCreated)
			}
			if _, _, body := saw.last(); body != `{"title":"t"}` {
				t.Errorf("the hop's destination saw body %q, want the mutation's own", body)
			}
		})
	}
}

func hopUnderTheDefaultPosture(t *testing.T, spy *counterSpy, location string) (reached []string, err error) {
	t.Helper()
	var mu sync.Mutex
	wire := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		reached = append(reached, r.URL.Host)
		mu.Unlock()
		if r.URL.Host == "forge.example.com" {
			resp := jsonAnswer(r, http.StatusFound, "")
			resp.Header.Set("Location", location)
			return resp, nil
		}
		return jsonAnswer(r, http.StatusOK, `{}`), nil
	})
	c, err := Open(&Config{WebBaseURL: "https://forge.example.com"}, settingsFor(
		withWireTransport(wire),
		withCredentialSource(stubCredential{}),
		withCounters(spy.counters()),
		withLogger(discardLogger()),
	), testOptions())
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	_, err = c.Do(t.Context(), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
	mu.Lock()
	defer mu.Unlock()
	return slices.Clone(reached), err
}

func TestAHopToAPrivateAddressIsRefusedUnderTheDefaultPosture(t *testing.T) {
	spy := newCounterSpy()
	reached, err := hopUnderTheDefaultPosture(t, spy, "https://127.0.0.1/api/v1/user")
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.PrivateAddressRefused {
		t.Fatalf("a read across a hop to a loopback literal = %v, want code %q", err, codes.PrivateAddressRefused)
	}
	if !slices.Equal(reached, []string{"forge.example.com"}) {
		t.Errorf("a read across a refused hop reached %v, want nothing past the named instance", reached)
	}
	if fired := spy.timesAny("AddressRefusal:"); fired != 1 {
		t.Errorf("the refused hop fired AddressRefusal %d time(s), want 1", fired)
	}
}

// A hop to another public host passes the address policy and is still refused:
// it leaves the request's origin.
func TestAHopToAnotherPublicHostIsFollowedUnderTheDefaultPosture(t *testing.T) {
	reached, err := hopUnderTheDefaultPosture(t, newCounterSpy(), "https://mirror.example.com/api/v1/user")
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.RedirectRefused {
		t.Fatalf("a read across a hop to another public host = %v, want %q", err, codes.RedirectRefused)
	}
	if !slices.Equal(reached, []string{"forge.example.com"}) {
		t.Errorf("a read across a hop to another public host reached %v, want nothing past the named instance", reached)
	}
}

// addressOfOther is the other loopback host at the port the request arrived on.
func addressOfOther(r *http.Request) string {
	return net.JoinHostPort("127.0.0.2", portOnly(r.Host))
}

func portOnly(hostport string) string {
	_, port, err := net.SplitHostPort(hostport)
	if err != nil {
		return "80"
	}
	return port
}

func hostOnly(hostport string) string {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		return hostport
	}
	return host
}

// connWithHeaders is a connection carrying one consumer header, so a hop's drop is
// observable on a name this library does not write itself.
func connWithHeaders(base string) Config {
	return Config{
		WebBaseURL: base,
		Headers:    []Header{{Name: "X-Gateway-Secret", Value: masked.NewSecret("gateway-literal")}},
	}
}

// stubCredential is the mandatory credential source, holding a placeholder.
type stubCredential struct{}

func (stubCredential) Token(context.Context) (string, error) { return "transport-placeholder", nil }
func (stubCredential) Kind() credKind                        { return credKindStatic }
func (stubCredential) State() credState                      { return credValid }

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// asError reports whether err is this library's own error type.
func asError(err error, out **Failure) bool {
	fe, ok := err.(*Failure)
	if !ok {
		return false
	}
	*out = fe
	return true
}

func TestAChainOfFiveHopsIsFollowedAndASixthIsRefused(t *testing.T) {
	for _, test := range []struct {
		name string
		hops int
	}{
		{name: "five_hops", hops: 5},
		{name: "six_hops", hops: 6},
	} {
		t.Run(test.name, func(t *testing.T) {
			saw := &record{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				saw.see(r, "")
				if saw.count() <= test.hops {
					http.Redirect(w, r, "/api/v1/user", http.StatusFound)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if _, err := io.WriteString(w, `{}`); err != nil {
					t.Errorf("Setup: writing the answer: %v", err)
				}
			}))
			defer srv.Close()
			spy := newCounterSpy()
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, withCounters(spy.counters()))
			_, err := c.Do(t.Context(), &Request{Op: "ReadRepo", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/user"})
			if test.hops == 5 {
				if err != nil {
					t.Fatalf("a chain of 5 hops = %v, want nil", err)
				}
				if saw.count() != 6 {
					t.Errorf("a chain of 5 hops reached the instance %d time(s), want 6", saw.count())
				}
				return
			}
			var fe *Failure
			if !asError(err, &fe) || fe.Code != codes.RedirectHopCap {
				t.Fatalf("a chain of 6 hops = %v, want code %q", err, codes.RedirectHopCap)
			}
			if saw.count() != 6 {
				t.Errorf("a chain of 6 hops reached the instance %d time(s), want 6", saw.count())
			}
			if spy.times("RedirectHopCapExceeded") != 1 {
				t.Errorf("a chain of 6 hops fired RedirectHopCapExceeded %d time(s), want 1", spy.times("RedirectHopCapExceeded"))
			}
		})
	}
}
