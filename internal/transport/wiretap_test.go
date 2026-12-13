package transport

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// tapLog is every record a wire tap was told of.
type tapLog struct {
	records []WireRecord
	mu      sync.Mutex
}

func (l *tapLog) option() option {
	return func(s *Settings) {
		s.WireTap = func(r WireRecord) {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.records = append(l.records, r)
		}
	}
}

func (l *tapLog) read() []WireRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]WireRecord(nil), l.records...)
}

// counted is a server that counts what it receives, answering 200.
func counted(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var got atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		got.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

// The tap sits on the wire the transport built, so the redirect policy
// still runs above it: a hop off the exchange's boundary, the API root, is
// refused, and the tap holds the one request answered with its 302 while
// the hop's target receives nothing.
func TestTheWireTapSeesARefusedRedirectsFirstRequestAlone(t *testing.T) {
	var target atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/user" {
			w.Header().Set("Location", "/elsewhere/user")
			w.WriteHeader(http.StatusFound)
			return
		}
		target.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	log := &tapLog{}
	c := openConnWith(t, Config{WebBaseURL: srv.URL}, pooledOptions(),
		withCredentialSource(stubCredential{}), withPlaintextHTTP(true), withPrivateAddresses(true), withLogger(discardLogger()), log.option())
	var fe *Failure
	if err := readUser(t.Context(), c); !asError(err, &fe) || fe.Code != codes.RedirectRefused {
		t.Fatalf("the read = %v, want %q", err, codes.RedirectRefused)
	}
	if got := log.read(); len(got) != 1 || got[0] != (WireRecord{Method: http.MethodGet, Path: "/api/v1/user", Status: http.StatusFound}) {
		t.Errorf("the tap recorded %+v, want the first request answered 302 alone", got)
	}
	if target.Load() != 0 {
		t.Errorf("the redirect's target received %d request(s), want none", target.Load())
	}
}

// The address policy still runs at the dial beneath the tap: a forge name
// resolving to a private address is refused there, and the tap records the
// request with no status while the server listening there receives nothing.
func TestTheWireTapSeesAPrivateAddressRefusedAtTheDial(t *testing.T) {
	srv, received := counted(t)
	addr, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	dns := testDNS()
	dns.names["forge.example.com"] = []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	opts := testOptions()
	opts.Resolver = dns
	log := &tapLog{}
	c, err := Open(&Config{WebBaseURL: "https://forge.example.com:" + addr.Port()}, settingsFor(
		withCredentialSource(stubCredential{}), withLogger(discardLogger()), log.option(),
	), opts)
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	var fe *Failure
	if err := readUser(t.Context(), c); !asError(err, &fe) || fe.Code != codes.PrivateAddressRefused {
		t.Fatalf("the read = %v, want %q", err, codes.PrivateAddressRefused)
	}
	if got := log.read(); len(got) != 1 || got[0] != (WireRecord{Method: http.MethodGet, Path: "/api/v1/user"}) {
		t.Errorf("the tap recorded %+v, want the one request with no status", got)
	}
	if received.Load() != 0 {
		t.Errorf("the server at the private address received %d request(s), want none", received.Load())
	}
}
