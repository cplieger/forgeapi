package gitea

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v4"
)

// movedSelector is the selector the canonical repository moved to in these cases.
const movedSelector = testOwner + "/" + testRepo + "-moved"

// reply is what one route of a moved instance answers: a redirect to location,
// path and query of the request kept, where location is set, and body otherwise.
type reply struct {
	location string
	body     string
}

// movedServer is an instance answering each "METHOD escaped-path" from replies and
// recording every request that arrived, so a case can name a write that should
// never have been sent.
type movedServer struct {
	server  *httptest.Server
	replies map[string]reply
	sent    []string
	mu      sync.Mutex
}

func newMovedServer(t *testing.T, replies map[string]reply) *movedServer {
	t.Helper()
	m := &movedServer{replies: replies}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20)); err != nil {
			t.Errorf("Setup: reading the body of %s %s: %v", r.Method, r.URL.EscapedPath(), err)
		}
		key := r.Method + " " + r.URL.EscapedPath()
		m.mu.Lock()
		m.sent = append(m.sent, key)
		answer, ok := m.replies[key]
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case !ok:
			w.WriteHeader(http.StatusNotFound)
			answer.body = `{"message":"no route for ` + key + `"}`
		case answer.location != "":
			location := answer.location
			if r.URL.RawQuery != "" {
				location += "?" + r.URL.RawQuery
			}
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusMovedPermanently)
			return
		}
		if _, err := io.WriteString(w, answer.body); err != nil {
			t.Errorf("Setup: writing the answer for %s: %v", key, err)
		}
	}))
	t.Cleanup(m.server.Close)
	return m
}

// clientAt is a client of the moved instance whose connection names web as its web
// base, which is how a case puts the instance under a relative root.
func (m *movedServer) clientAt(t *testing.T, web string) *Client {
	t.Helper()
	client, err := open(&forgeapi.Connection{WebBaseURL: web}, time.Now,
		forgeapi.WithWireTransport(m.server.Client().Transport),
		forgeapi.WithCredentialSource(testCredential{}),
		forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true),
		forgeapi.WithMutations(true),
		forgeapi.WithLogger(slog.New(slog.DiscardHandler)),
	)
	if err != nil {
		t.Fatalf("Setup: New(%q): %v", web, err)
	}
	client.maxItems = testMaxItems
	return client
}

// staleRefusal is the refusal err carries, which must be the stale reference's.
func staleRefusal(t *testing.T, call string, err error) *forgeapi.Error {
	t.Helper()
	var fe *forgeapi.Error
	if !asForgeError(err, &fe) || fe.Code != forgeapi.CodeRepoRefStale {
		t.Fatalf("%s = error %v, want code %q", call, err, forgeapi.CodeRepoRefStale)
	}
	return fe
}
