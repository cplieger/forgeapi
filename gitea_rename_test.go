package forgeapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// giteaMovedSelector is the selector the canonical repository moved to in these cases.
const giteaMovedSelector = giteaTestOwner + "/" + giteaTestRepo + "-moved"

// giteaMovedRow is the repository record the moved repository's new home answers.
const giteaMovedRow = `{"id":7,"full_name":"` + giteaMovedSelector + `","html_url":"https://forge.example/` + giteaMovedSelector + `","default_branch":"main"}`

// giteaReply is what one route of a moved instance answers: a redirect to location,
// path and query of the request kept, where location is set, and body otherwise.
type giteaReply struct {
	header   http.Header
	location string
	body     string
	status   int
}

// giteaMovedServer is an instance answering each "METHOD escaped-path" from replies and
// recording every request that arrived, so a case can name a write that should
// never have been sent.
type giteaMovedServer struct {
	server  *httptest.Server
	replies map[string]giteaReply
	sent    []string
	mu      sync.Mutex
}

func giteaNewMovedServer(t *testing.T, replies map[string]giteaReply) *giteaMovedServer {
	t.Helper()
	m := &giteaMovedServer{replies: replies}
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
		case answer.status != 0:
			w.WriteHeader(answer.status)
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
func (m *giteaMovedServer) clientAt(t *testing.T, web string) *Client {
	t.Helper()
	opts := []Option{
		WithWireTransport(m.server.Client().Transport),
		WithPlaintextHTTP(true),
		WithPrivateAddresses(true),
		WithMutations(true),
		WithLogger(slog.New(slog.DiscardHandler)),
	}
	client, err := giteaOpen(staticConn(t, Connection{WebBaseURL: web}, giteaTestToken, opts...), time.Now, opts...)
	if err != nil {
		t.Fatalf("Setup: New(%q): %v", web, err)
	}
	client.maxItems = giteaTestMaxItems
	return &Client{d: client}
}

// giteaStaleRefusal is the refusal err carries, reporting one that is not the
// stale reference's. Any other error answers a zero Error, so the case's later
// checks still run.
func giteaStaleRefusal(t *testing.T, call string, err error) *Error {
	t.Helper()
	var fe *Error
	if !giteaAsError(err, &fe) {
		fe = &Error{}
	}
	if fe.Code != CodeRepoRefStale || fe.Kind != KindMoved {
		t.Errorf("%s = error %v, want code %q on %v", call, err, CodeRepoRefStale, KindMoved)
	}
	return fe
}
