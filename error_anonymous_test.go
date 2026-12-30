package forgeapi_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/masked"
)

// Expected values: Error.Anonymous's godoc: the client that built an error
// says whether it was opened with
// Connection.Anonymous, Open's detection and witness reads included; an
// error no client built reads false. GitHub's rate-limit answer is its REST
// page "Rate limits for the REST API"
// (https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api).

// errRefused is the hook's refusal of every attempt.
var errRefused = errors.New("the hook refuses every attempt")

// postures are the two a connection takes, named for a subtest.
var postures = map[string]bool{"anonymous": true, "credentialed": false}

// posed is conn as posture: anonymous, or with a static token.
func posed(t *testing.T, conn forgeapi.Connection, anonymous bool, opts ...forgeapi.Option) forgeapi.Connection {
	t.Helper()
	if anonymous {
		conn.Anonymous = true
		return conn
	}
	return withStatic(t, conn, opts...)
}

// throttled is the code of an instance's throttle: none, its kind
// [forgeapi.KindRateLimited] saying what it is.
const throttled = ""

// wantPosture fails t unless err is a *forgeapi.Error with code, of kind
// [forgeapi.KindRateLimited] where code is [throttled], and Anonymous
// anonymous.
func wantPosture(t *testing.T, what string, err error, code string, anonymous bool) *forgeapi.Error {
	t.Helper()
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != code || code == throttled && fe.Kind != forgeapi.KindRateLimited || fe.Anonymous != anonymous {
		t.Fatalf("%s = %v, want code %q (a throttle where empty) with Anonymous %v", what, err, code, anonymous)
	}
	return fe
}

// throttledGitHub is a GitHub whose core pool is spent for the next hour: it
// answers every request 403 with no remaining figure, as GitHub answers an
// exhausted primary limit.
func throttledGitHub(t *testing.T) *httptest.Server {
	t.Helper()
	reset := time.Now().Add(time.Hour).Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Github-Request-Id", "EXAMPLE:REQUEST:ID")
		w.Header().Set("X-Ratelimit-Limit", "60")
		w.Header().Set("X-Ratelimit-Remaining", "0")
		w.Header().Set("X-Ratelimit-Reset", strconv.FormatInt(reset, 10))
		w.Header().Set("X-Ratelimit-Resource", "core")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"message":"API rate limit exceeded for 203.0.113.7."}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// throttledClient is a client of posture on srv, pinned to GitHub.
func throttledClient(t *testing.T, srv *httptest.Server, anonymous bool) *forgeapi.Client {
	t.Helper()
	opts := fakeOpts(srv)
	conn := posed(t, pin(forgeapi.Connection{WebBaseURL: srv.URL, APIBaseURL: srv.URL + "/api/v3"}, forgeapi.FamilyGitHub), anonymous, opts...)
	client, err := forgeapi.Open(t.Context(), conn, opts...)
	if err != nil {
		t.Fatalf("Setup: forgeapi.Open: %v", err)
	}
	t.Cleanup(client.Close)
	return client
}

// A client's error carries its posture on each path one takes: the forge's
// throttle, the governor's hold of the spent pool, a driver's cursor
// refusal and an anonymous client's grant read.
func TestAClientsErrorCarriesItsPostureOnEveryPath(t *testing.T) {
	repo, err := forgeapi.RepoAt(forgeapi.FamilyGitHub, "octocat/Hello-World")
	if err != nil {
		t.Fatalf("Setup: RepoAt: %v", err)
	}
	for name, anonymous := range postures {
		t.Run(name, func(t *testing.T) {
			client := throttledClient(t, throttledGitHub(t), anonymous)
			_, err := client.ReadRepo(t.Context(), forgeapi.ByRef(repo))
			if fe := wantPosture(t, "ReadRepo against a spent pool", err, throttled, anonymous); fe.Status != http.StatusForbidden {
				t.Errorf("ReadRepo against a spent pool = status %d, want the forge's 403", fe.Status)
			}
			_, err = client.ReadRepo(t.Context(), forgeapi.ByRef(repo))
			wantPosture(t, "ReadRepo while the pool is held", err, forgeapi.CodeReserveHeld, anonymous)
			_, err = client.ListRepos(t.Context(), forgeapi.WithAfter("not a cursor"))
			wantPosture(t, "ListRepos from a foreign continuation", err, forgeapi.CodeCursorInvalid, anonymous)
			if anonymous {
				_, err = client.GrantCaps(t.Context())
				wantPosture(t, "GrantCaps on an anonymous client", err, forgeapi.CodeAnonymousRefused, true)
			}
		})
	}
}

// ListAll hands on the error its page call answered, which carries that
// client's posture; the refusal it builds from a page's own marker no client
// built, so it reads false.
func TestListAllKeepsAPageCallsPosture(t *testing.T) {
	repo, err := forgeapi.RepoAt(forgeapi.FamilyGitHub, "octocat/Hello-World")
	if err != nil {
		t.Fatalf("Setup: RepoAt: %v", err)
	}
	client := throttledClient(t, throttledGitHub(t), true)
	read := func(ctx context.Context, _ ...forgeapi.ListOption) (forgeapi.Page[forgeapi.Repository], error) {
		r, err := client.ReadRepo(ctx, forgeapi.ByRef(repo))
		return forgeapi.Page[forgeapi.Repository]{Items: []forgeapi.Repository{r}}, err
	}
	_, err = forgeapi.ListAll(t.Context(), read, func(r forgeapi.Repository) int64 { return r.ForgeID })
	wantPosture(t, "ListAll over an anonymous client's throttle", err, throttled, true)
	marked := func(context.Context, ...forgeapi.ListOption) (forgeapi.Page[int], error) {
		return forgeapi.Page[int]{Items: []int{1}, Next: "c2", Partial: &forgeapi.Partial{Reason: forgeapi.PartialRateLimited, Fetched: 1}}, nil
	}
	_, err = forgeapi.ListAll(t.Context(), marked, func(v int) int { return v })
	wantPosture(t, "ListAll's own refusal of a throttled page", err, forgeapi.CodeListIncomplete, false)
}

// Open's refusal of its arguments comes before any client exists and reads
// false; a detection read a client asked, refused by the hook, reads that
// client's posture.
func TestOpenStampsItsReadsAndNotItsArguments(t *testing.T) {
	srv, _ := countingInstance(t, http.StatusNotFound, nil)
	conn := forgeapi.Connection{WebBaseURL: srv.URL, Anonymous: true, Headers: []forgeapi.Header{{Name: "X-Gateway-Key", Value: masked.NewSecret("gateway-secret")}}}
	_, err := forgeapi.Open(t.Context(), conn, openOptions(srv)...)
	wantPosture(t, "Open of an anonymous connection carrying a header", err, forgeapi.CodeConnectionInvalid, false)
	refuse := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(context.Context, forgeapi.Attempt) error { return errRefused }})
	for name, anonymous := range postures {
		t.Run(name, func(t *testing.T) {
			opts := append(openOptions(srv), refuse)
			_, err := forgeapi.Open(t.Context(), posed(t, forgeapi.Connection{WebBaseURL: srv.URL}, anonymous, opts...), opts...)
			wantPosture(t, "Open with its first detection read refused", err, forgeapi.CodeAttemptRefused, anonymous)
		})
	}
}

// Open's two reads that answer for the connection carry its posture: a pinned
// Gitea family's witness throttled, and a walk whose last read, the Gitea
// family's, was throttled after GitLab and GitHub answered 404.
func TestOpensThrottledReadsCarryTheConnectionsPosture(t *testing.T) {
	header := http.Header{"Ratelimit": {"r=0;t=60"}, "Retry-After": {"30"}}
	for name, anonymous := range postures {
		t.Run(name, func(t *testing.T) {
			witness, _ := countingInstance(t, http.StatusForbidden, header)
			opts := fakeOpts(witness)
			_, err := forgeapi.Open(t.Context(), posed(t, pin(forgeapi.Connection{WebBaseURL: witness.URL}, forgeapi.FamilyGitea), anonymous, opts...), opts...)
			if fe := wantPosture(t, "Open with a pinned Gitea family's witness throttled", err, throttled, anonymous); fe.Op != "Open" {
				t.Errorf("Open with a pinned Gitea family's witness throttled = op %q, want Open", fe.Op)
			}
			walk := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/version" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Ratelimit", "r=0;t=60")
				w.WriteHeader(http.StatusTooManyRequests)
			}))
			t.Cleanup(walk.Close)
			opts = fakeOpts(walk)
			_, err = forgeapi.Open(t.Context(), posed(t, forgeapi.Connection{WebBaseURL: walk.URL}, anonymous, opts...), opts...)
			if fe := wantPosture(t, "Open over a walk whose last read was throttled", err, forgeapi.CodeFamilyUndetected, anonymous); fe.Kind != forgeapi.KindRateLimited {
				t.Errorf("Open over a walk whose last read was throttled = kind %v, want %v", fe.Kind, forgeapi.KindRateLimited)
			}
		})
	}
}

// A walk whose every read outlived its operation deadline is refused with the
// connection's posture too, though no read was answered.
func TestTheUndetectedTimeoutCarriesTheConnectionsPosture(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		wire := forgeapi.HandlerWire(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
		opts := []forgeapi.Option{
			forgeapi.WithWireTransport(wire), forgeapi.WithPlaintextHTTP(true),
			forgeapi.WithLogger(slog.New(slog.DiscardHandler)), forgeapi.WithOperationTimeout(200 * time.Millisecond),
		}
		_, err := forgeapi.Open(t.Context(), forgeapi.Connection{WebBaseURL: "http://forge.example", Anonymous: true}, opts...)
		if fe := wantPosture(t, "Open on an instance that answers no read", err, forgeapi.CodeFamilyUndetected, true); fe.Status != 0 {
			t.Errorf("Open on an instance that answers no read = status %d, want 0: no read was answered", fe.Status)
		}
	})
}

// A hook that refuses the retry of the last family's read with its own
// deadline leaves that read's answer standing: the refusal carries the 503
// and the hook's error, never the walk's timeout.
func TestAHooksDeadlineOnTheLastReadsRetryKeepsItsAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		wire := forgeapi.HandlerWire(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
		})
		hook := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
			if a.Try > 1 {
				return context.DeadlineExceeded
			}
			return nil
		}})
		opts := []forgeapi.Option{
			forgeapi.WithWireTransport(wire), forgeapi.WithPlaintextHTTP(true), forgeapi.WithRetries(1),
			forgeapi.WithLogger(slog.New(slog.DiscardHandler)), hook,
		}
		_, err := forgeapi.Open(t.Context(), forgeapi.Connection{WebBaseURL: "http://forge.example", Anonymous: true}, opts...)
		fe := wantPosture(t, "Open with every read's retry refused by the hook's deadline", err, forgeapi.CodeFamilyUndetected, true)
		if fe.Status != http.StatusServiceUnavailable || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Open with every read's retry refused by the hook's deadline = status %d, reaching the hook's error %v; want 503, reaching it",
				fe.Status, errors.Is(err, context.DeadlineExceeded))
		}
	})
}
