package forgeapi_test

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// heldFake is one family's instance: its witness routes, and its user route
// answering account 42.
type heldFake struct {
	header http.Header
	routes map[string]string
	name   string
	user   string
	family forgeapi.Family
}

var heldFakes = []heldFake{
	{
		name: "github", family: forgeapi.FamilyGitHub, user: "GET /api/v3/user",
		header: http.Header{"X-Github-Request-Id": {"ABCD:1234"}},
		routes: map[string]string{"GET /api/v3/meta": `{"installed_version":"3.19.0"}`, "GET /api/v3/versions": `["2026-03-10"]`},
	},
	{
		name: "gitlab", family: forgeapi.FamilyGitLab, user: "GET /api/v4/user",
		header: http.Header{"X-Gitlab-Meta": {`{"cid":"x"}`}},
		routes: map[string]string{"GET /api/v4/metadata": `{"version":"17.0.0"}`},
	},
	{
		name: "gitea", family: forgeapi.FamilyGitea, user: "GET /api/v1/user",
		routes: map[string]string{
			"GET /api/v1/version": `{"version":"1.22.0"}`, "GET /swagger.v1.json": giteaDocument,
			"GET /api/v1/settings/api": `{"max_response_items":50}`,
		},
	},
}

// serve is f's instance, counting every request it answers and answering
// the next one 429 with a 600-second Retry-After while throttle is set.
func (f *heldFake) serve(t *testing.T) (srv *httptest.Server, sent *atomic.Int32, throttle *atomic.Bool) {
	t.Helper()
	sent, throttle = new(atomic.Int32), new(atomic.Bool)
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		maps.Copy(w.Header(), f.header)
		w.Header().Set("Content-Type", "application/json")
		route := r.Method + " " + r.URL.Path
		body, ok := f.routes[route]
		switch {
		case throttle.CompareAndSwap(true, false):
			w.Header().Set("Retry-After", "600")
			w.WriteHeader(http.StatusTooManyRequests)
			body = `{"message":"rate limited"}`
		case route == f.user:
			body = `{"id":42,"login":"octo","username":"octo"}`
		case !ok:
			w.WriteHeader(http.StatusNotFound)
			body = `{"message":"404 Not Found"}`
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, sent, throttle
}

func (f *heldFake) open(t *testing.T, srv *httptest.Server, conn forgeapi.Connection, opts ...forgeapi.Option) (*forgeapi.Client, error) {
	t.Helper()
	conn.WebBaseURL = srv.URL
	client, err := forgeapi.Open(t.Context(), pin(conn, f.family), append(fakeOpts(srv), opts...)...)
	if err == nil {
		t.Cleanup(client.Close)
	}
	return client, err
}

// signedIn is the connection [heldFake.open] opens on srv, with a static
// source built for it.
func (f *heldFake) signedIn(t *testing.T, srv *httptest.Server) forgeapi.Connection {
	t.Helper()
	return withStatic(t, pin(forgeapi.Connection{WebBaseURL: srv.URL}, f.family), fakeOpts(srv)...)
}

// deferredFor fails t unless err is CodeReserveHeld for the hold's 600s.
func deferredFor(t *testing.T, err error, what string) {
	t.Helper()
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != forgeapi.CodeReserveHeld || fe.Kind != forgeapi.KindDeferred || fe.RetryAfter <= 590*time.Second || fe.RetryAfter > 600*time.Second {
		t.Errorf("%s = %v, want %q deferred for the hold's 600s", what, err, forgeapi.CodeReserveHeld)
	}
}

// TestAnAttemptAdmittedBeforeWhoamiBindsAHeldAccountSendsNothing: an attempt
// admitted while the client's account was pending, and sent after Whoami
// bound it to an account another client's answer holds, is held unsent.
func TestAnAttemptAdmittedBeforeWhoamiBindsAHeldAccountSendsNothing(t *testing.T) {
	for _, fake := range heldFakes {
		t.Run(fake.name, func(t *testing.T) {
			srv, sent, throttle := fake.serve(t)
			first, err := fake.open(t, srv, fake.signedIn(t, srv))
			if err != nil {
				t.Fatalf("Setup: Open = %v", err)
			}
			if _, err := first.Whoami(t.Context()); err != nil {
				t.Fatalf("Setup: Whoami = %v", err)
			}
			throttle.Store(true)
			if _, err := first.Whoami(t.Context()); err == nil {
				t.Fatal("Setup: Whoami = nil, want the 429 holding account 42")
			}
			var block atomic.Bool
			entered, release := make(chan struct{}), make(chan struct{})
			second, err := fake.open(t, srv, fake.signedIn(t, srv), afterOpen(forgeapi.AttemptHook{
				Before: func(context.Context, forgeapi.Attempt) error {
					if block.CompareAndSwap(true, false) {
						close(entered)
						<-release
					}
					return nil
				},
			}))
			if err != nil {
				t.Fatalf("Setup: Open = %v", err)
			}
			// A first REST read takes GitHub's version pin, which a Whoami
			// blocked in Before would hold from the one that binds.
			_, _ = second.ReadRepo(t.Context(), forgeapi.ByForgeID(3))
			block.Store(true)
			held := make(chan error, 1)
			go func() {
				_, err := second.Whoami(t.Context())
				held <- err
			}()
			<-entered
			if _, err := second.Whoami(t.Context()); err != nil {
				t.Fatalf("Setup: the Whoami binding the second client to account 42 = %v", err)
			}
			before := sent.Load()
			close(release)
			deferredFor(t, <-held, "the attempt admitted before the bind")
			if n := sent.Load() - before; n != 0 {
				t.Errorf("the instance saw %d request(s) after the bind, want none under the hold", n)
			}
		})
	}
}

// TestAnAnonymousClientOfAHeldInstanceSendsNothing: an anonymous client
// spends the instance's anonymous account from Open, so a hold another
// anonymous client's answer left holds its first attempt.
func TestAnAnonymousClientOfAHeldInstanceSendsNothing(t *testing.T) {
	for _, fake := range heldFakes {
		t.Run(fake.name, func(t *testing.T) {
			srv, sent, throttle := fake.serve(t)
			first, err := fake.open(t, srv, forgeapi.Connection{Anonymous: true})
			if err != nil {
				t.Fatalf("Setup: Open = %v", err)
			}
			throttle.Store(true)
			ref := forgeapi.RepoRef{Family: fake.family, Selector: "example/example"}
			if _, err := first.ReadRepo(t.Context(), forgeapi.ByRef(ref)); err == nil {
				t.Fatal("Setup: ReadRepo = nil, want the 429 holding the anonymous account")
			}
			before := sent.Load()
			// A pinned GitHub or GitLab Open sends nothing, so its first
			// attempt is the read after it.
			second, err := fake.open(t, srv, forgeapi.Connection{Anonymous: true})
			if err == nil {
				_, err = second.ReadRepo(t.Context(), forgeapi.ByRef(ref))
			}
			deferredFor(t, err, "the second anonymous client's first attempt")
			if n := sent.Load() - before; n != 0 {
				t.Errorf("the second anonymous client sent %d request(s), want none under the hold", n)
			}
		})
	}
}
