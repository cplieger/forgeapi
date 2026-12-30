package transport

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/go/core/masked"
)

// storeOn is a file store answering with h on a loopback port, asking each
// peer for a certificate and showing one for name, and its address.
func storeOn(t *testing.T, ca *testCA, name string, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{ca.leaf(t, name)}, ClientAuth: tls.RequestClientCert}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}

// TestAStoredFileIsReadWithNothingThatIsTheForges reads over the wire Open
// builds: the store sees neither the token, a connection header nor the
// client certificate, and the connection's own anchors verify it.
func TestAStoredFileIsReadWithNothingThatIsTheForges(t *testing.T) {
	ca := newTestCA(t)
	var seen http.Header
	var shown int
	host := storeOn(t, ca, "127.0.0.1", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			http.Redirect(w, r, "/moved/below", http.StatusFound)
			return
		}
		seen, shown = r.Header.Clone(), len(r.TLS.PeerCertificates)
		_, _ = io.WriteString(w, r.URL.RequestURI())
	})
	certPEM, keyPEM := clientPair(t)
	opts := testOptions()
	opts.StoreHost = host
	c := openConnWith(t, Config{
		WebBaseURL: forgeURL, CABytes: ca.pem, ClientCert: certPEM, ClientKey: masked.NewSecret(string(keyPEM)),
		Headers: []Header{{Name: "X-Gateway", Value: masked.NewSecret("gateway-key")}},
	}, opts, withWireTransport(nil))

	got, err := c.ReadStored(t.Context(), "op", "https://"+host+"/a/b.sn?sig=s%2Fs", 1<<10)
	if err != nil || string(got) != "/a/b.sn?sig=s%2Fs" {
		t.Fatalf("ReadStored = (%q, %v), want the file at the address as the answer spelled it", got, err)
	}
	if seen.Get("Authorization") != "" || seen.Get("X-Gateway") != "" || shown != 0 {
		t.Errorf("the store saw %v and %d client certificates, want neither the forge's token, header nor certificate", seen, shown)
	}
	if _, err := c.ReadStored(t.Context(), "op", "https://"+host+"/a?sig=s", 3); failureOfErr(t, err).Code != codes.ResponseTooLarge {
		t.Errorf("a file past the bound = %v, want %s", err, codes.ResponseTooLarge)
	}
	if _, err := c.ReadStored(t.Context(), "op", "https://"+host+"/moved", 1<<10); failureOfErr(t, err).Code != codes.RedirectRefused {
		t.Errorf("a file the store sends on = %v, want %s", err, codes.RedirectRefused)
	}
}

// TestAFileOffTheStoreIsNotRead: the address is compared whole, so another
// port, a port left out, a name around the store's and a login are all
// another place, and a connection whose forge keeps no files reads none.
func TestAFileOffTheStoreIsNotRead(t *testing.T) {
	ca := newTestCA(t)
	asked := 0
	host := storeOn(t, ca, "127.0.0.1", func(http.ResponseWriter, *http.Request) { asked++ })
	opts := testOptions()
	opts.StoreHost = host
	c := openConnWith(t, Config{WebBaseURL: forgeURL, CABytes: ca.pem}, opts, withWireTransport(nil))
	none := openConnWith(t, Config{WebBaseURL: forgeURL, CABytes: ca.pem}, testOptions(), withWireTransport(nil))
	for _, address := range []string{
		"", "://", "/a", "https:a", "http://" + host + "/a", "https://127.0.0.1/a", "https://x." + host + "/a",
		"https://" + host + ".evil.example/a", "https://u:p@" + host + "/a", "https://" + host + "\\@evil.example/a", forgeURL + "/a",
	} {
		if _, err := c.ReadStored(t.Context(), "op", address, 1<<10); failureOfErr(t, err).Code != codes.AnswerMismatch {
			t.Errorf("ReadStored(%q) = %v, want %s", address, err, codes.AnswerMismatch)
		}
	}
	if _, err := none.ReadStored(t.Context(), "op", "https://"+host+"/a", 1<<10); failureOfErr(t, err).Code != codes.AnswerMismatch {
		t.Errorf("a connection with no store: %v, want %s", err, codes.AnswerMismatch)
	}
	if asked != 0 {
		t.Errorf("the store was asked %d times, want none", asked)
	}
}

// TestAStoredFileTakesTheConnectionsProxyByName: the tunnel names the store,
// so a proxy that allows by name can admit it.
func TestAStoredFileTakesTheConnectionsProxyByName(t *testing.T) {
	const host = "store.example.com"
	ca := newTestCA(t)
	at := storeOn(t, ca, host, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "file") })
	proxy := startProxy(t, proxySpec{scheme: schemeHTTP, forge: at})
	opts := resolvedBy(testDNS())
	opts.StoreHost = host
	c := openConnWith(t, Config{WebBaseURL: forgeURL, CABytes: ca.pem, Proxy: proxy.url(), ProxyUsername: "ada", ProxyPassword: masked.NewSecret("proxy-login")}, opts, withWireTransport(nil))
	got, err := c.ReadStored(t.Context(), "op", "https://"+host+"/a?sig=s", 1<<10)
	if err != nil || string(got) != "file" {
		t.Fatalf("ReadStored through the proxy = (%q, %v), want the file", got, err)
	}
	if asks := proxy.observed(); len(asks) != 1 || asks[0].target != host+":443" || asks[0].auth == "" {
		t.Errorf("the proxy was asked %+v, want one tunnel to %s:443 with the login", asks, host)
	}
}

// TestAStoredFileKeepsTheConnectionsBounds: its address policy and its
// operation time hold for the store as for the forge.
func TestAStoredFileKeepsTheConnectionsBounds(t *testing.T) {
	ca := newTestCA(t)
	host := storeOn(t, ca, "127.0.0.1", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	opts := testOptions()
	opts.StoreHost = host
	c := openConnWith(t, Config{WebBaseURL: forgeURL, CABytes: ca.pem}, opts, withWireTransport(nil), withOperationTimeout(50*time.Millisecond))
	if _, err := c.ReadStored(t.Context(), "op", "https://"+host+"/a", 1<<10); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a store that never answers = %v, want the operation's own end", err)
	}

	public := resolvedBy(testDNS())
	public.StoreHost = proxyName
	c = openConnWith(t, Config{WebBaseURL: forgeURL, CABytes: ca.pem}, public, withWireTransport(nil), withPrivateAddresses(false))
	if _, err := c.ReadStored(t.Context(), "op", "https://"+proxyName+"/a", 1<<10); failureOfErr(t, err).Code != codes.PrivateAddressRefused {
		t.Errorf("a store at a loopback address = %v, want %s", err, codes.PrivateAddressRefused)
	}
}
