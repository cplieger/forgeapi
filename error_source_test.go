package forgeapi_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
)

// sourceFailure is err as a *forgeapi.Error marked as the credential source's
// at status, the status of the answer to the source's own request, with
// nothing sent.
func sourceFailure(t *testing.T, err error, status int) *forgeapi.Error {
	t.Helper()
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Fatalf("the call answered %v, want a *forgeapi.Error", err)
	}
	if !fe.Source || fe.Status != status {
		t.Errorf("the call = Source %t, Status %d, want the source's failure: Source true, Status %d", fe.Source, fe.Status, status)
	}
	return fe
}

func TestASourcesUnauthorizedKeepsItsStatusMarkedSource(t *testing.T) {
	r := &tokenRecipient{}
	client, answers := r.serve(t, scriptedSource{err: &forgeapi.Error{
		Code: forgeapi.CodeReconnectRequired, Kind: forgeapi.KindUnauthorized, Status: http.StatusUnauthorized,
	}})
	_, err := client.Whoami(t.Context())
	if fe := sourceFailure(t, err, http.StatusUnauthorized); fe.Kind != forgeapi.KindUnauthorized || fe.Code != forgeapi.CodeReconnectRequired {
		t.Errorf("Whoami = %v, want the source's %v, %q", err, forgeapi.KindUnauthorized, forgeapi.CodeReconnectRequired)
	}
	if got := r.received(); len(got) != 0 {
		t.Errorf("the instance saw %d request(s), want none", len(got))
	}
	if got := *answers; len(got) != 1 || got[0].Result != forgeapi.ResultUnsent || got[0].Dispatch != forgeapi.DispatchUnsent {
		t.Errorf("After saw %+v, want the one attempt completed unsent", got)
	}
}

// A consumer source's error naming a listed code keeps it, so a source that
// refuses an identity change is answered as one and not as a reconnect.
func TestASourcesCredentialChangedKeepsItsCode(t *testing.T) {
	r := &tokenRecipient{}
	client, _ := r.serve(t, scriptedSource{err: &forgeapi.Error{
		Code: forgeapi.CodeCredentialChanged, Kind: forgeapi.KindConflict,
	}})
	_, err := client.Whoami(t.Context())
	fe := sourceFailure(t, err, 0)
	if fe.Code != forgeapi.CodeCredentialChanged || fe.Kind != forgeapi.KindConflict || fe.Retryable {
		t.Errorf("Whoami = %v (code %q, kind %v, retryable %t), want %q, %v, not retryable",
			err, fe.Code, fe.Kind, fe.Retryable, forgeapi.CodeCredentialChanged, forgeapi.KindConflict)
	}
	if got := r.received(); len(got) != 0 {
		t.Errorf("the instance saw %d request(s), want none", len(got))
	}
}

func TestAnInnerClientsRefusalASourcePassesOnKeepsItsStatus(t *testing.T) {
	inner, _ := answering(t, http.StatusUnauthorized)
	_, refused := openGitHubWith(t, inner, &v3Source{}).Whoami(t.Context())
	if fe, ok := errors.AsType[*forgeapi.Error](refused); !ok || fe.Status != http.StatusUnauthorized || fe.Source {
		t.Fatalf("Setup: the inner Whoami = %v, want the forge's 401 with Source false", refused)
	}
	r := &tokenRecipient{}
	client, _ := r.serve(t, scriptedSource{err: refused})
	_, err := client.Whoami(t.Context())
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || !fe.Source || fe.Status != http.StatusUnauthorized || fe.Kind != forgeapi.KindUnauthorized {
		t.Errorf("Whoami = %v, want the inner client's %v at Status 401, Source true", err, forgeapi.KindUnauthorized)
	}
	if got := r.received(); len(got) != 0 {
		t.Errorf("the instance saw %d request(s), want none", len(got))
	}
}

func TestAPlainSourceErrorIsSourceFailedMarkedSource(t *testing.T) {
	r := &tokenRecipient{}
	client, _ := r.serve(t, scriptedSource{err: errBackend})
	_, err := client.Whoami(t.Context())
	if fe := sourceFailure(t, err, 0); fe.Code != forgeapi.CodeSourceFailed || fe.Kind != forgeapi.KindTransient {
		t.Errorf("Whoami = %v, want %q, %v", err, forgeapi.CodeSourceFailed, forgeapi.KindTransient)
	}
}

// A source whose remote issuer failed hands back that service's URL and the
// address it dialled; neither reaches a rendering, an error of the chain, the
// log or a hook argument, and errors.Is still reaches the issuer's error.
func TestASourcesRemoteFailureNamesNoneOfItsAddresses(t *testing.T) {
	const host, path, addr, secret = "issuer.canary.example.net", "/tokens/canary-private", "10.77.0.9:47931", "canary-held-0123"
	remote := &url.Error{Op: "Post", URL: "https://" + host + path + "?key=" + secret, Err: &net.OpError{
		Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.ParseIP("10.77.0.9"), Port: 47931}, Err: errBackend,
	}}
	srv := gitHubOnly(t)
	var logged bytes.Buffer
	var mu sync.Mutex
	var hooked []string
	hook := forgeapi.AttemptHook{
		Before: func(_ context.Context, a forgeapi.Attempt) error {
			mu.Lock()
			defer mu.Unlock()
			hooked = append(hooked, fmt.Sprintf("%#v", a))
			return nil
		},
		After: func(_ context.Context, a forgeapi.Attempt, ans forgeapi.Answer) {
			mu.Lock()
			defer mu.Unlock()
			hooked = append(hooked, fmt.Sprintf("%#v %#v", a, ans))
		},
	}
	conn := pin(forgeapi.Connection{WebBaseURL: srv.URL, Credential: scriptedSource{err: remote}}, forgeapi.FamilyGitHub)
	client, err := forgeapi.Open(t.Context(), conn, append(fakeOpts(srv),
		forgeapi.WithAttemptHook(hook), forgeapi.WithLogger(slog.New(slog.NewJSONHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))))...)
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(client.Close)
	_, err = client.Whoami(t.Context())
	if fe := sourceFailure(t, err, 0); fe.Code != forgeapi.CodeSourceFailed {
		t.Errorf("Whoami = %v, want %q", err, forgeapi.CodeSourceFailed)
	}
	if !errors.Is(err, errBackend) {
		t.Error("errors.Is(the source's failure, the issuer's error) = false, want true")
	}
	if _, ok := errors.AsType[*url.Error](err); ok {
		t.Error("errors.As reaches the issuer's *url.Error, want only the library's wrapper")
	}
	said := renderings(t, err, &logged)
	for e := errors.Unwrap(err); e != nil; e = errors.Unwrap(e) {
		said = append(said, fmt.Sprintf("%#v", e), e.Error())
	}
	mu.Lock()
	said = append(said, hooked...)
	mu.Unlock()
	for _, text := range said {
		for _, canary := range []string{host, path, addr, secret} {
			if strings.Contains(text, canary) {
				t.Errorf("a sink of the source's failure carries %q: %s", canary, text)
			}
		}
	}
}

func TestASourcesHeldThrottleKeepsItsEmptyCodeMarkedSource(t *testing.T) {
	r := &tokenRecipient{}
	client, _ := r.serve(t, scriptedSource{err: &forgeapi.Error{
		Kind: forgeapi.KindRateLimited, RetryAfter: time.Minute, Status: http.StatusTooManyRequests,
	}})
	_, err := client.Whoami(t.Context())
	if fe := sourceFailure(t, err, http.StatusTooManyRequests); fe.Code != "" || fe.Kind != forgeapi.KindRateLimited || fe.RetryAfter != time.Minute {
		t.Errorf("Whoami = %v, want the source's %v with no code and its minute's wait", err, forgeapi.KindRateLimited)
	}
}

// A consumer source's Status outside the HTTP status range is not an answer's
// status, so the client answers none.
func TestASourcesStatusThatIsNoHTTPStatusIsDropped(t *testing.T) {
	for _, status := range []int{-1, 99, 600} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			r := &tokenRecipient{}
			client, _ := r.serve(t, scriptedSource{err: &forgeapi.Error{
				Code: forgeapi.CodeReconnectRequired, Kind: forgeapi.KindUnauthorized, Status: status,
			}})
			_, err := client.Whoami(t.Context())
			sourceFailure(t, err, 0)
		})
	}
	for _, status := range []int{100, 599} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			r := &tokenRecipient{}
			client, _ := r.serve(t, scriptedSource{err: &forgeapi.Error{
				Code: forgeapi.CodeReconnectRequired, Kind: forgeapi.KindUnauthorized, Status: status,
			}})
			_, err := client.Whoami(t.Context())
			sourceFailure(t, err, status)
		})
	}
}

func TestAForgesRefusalOfThePresentedTokenIsNotMarkedSource(t *testing.T) {
	for _, family := range []forgeapi.Family{forgeapi.FamilyGitHub, forgeapi.FamilyGitLab} {
		t.Run(family.String(), func(t *testing.T) {
			srv, sent := answering(t, http.StatusUnauthorized)
			conn := pin(forgeapi.Connection{WebBaseURL: srv.URL}, family)
			conn.Credential = mustStatic(t, conn, fakeOpts(srv)...)
			client, err := forgeapi.Open(t.Context(), conn, fakeOpts(srv)...)
			if err != nil {
				t.Fatalf("Setup: Open: %v", err)
			}
			t.Cleanup(client.Close)
			before := sent.Load()
			_, err = client.Whoami(t.Context())
			fe, ok := errors.AsType[*forgeapi.Error](err)
			if !ok || fe.Kind != forgeapi.KindUnauthorized || fe.Status != http.StatusUnauthorized || fe.Source {
				t.Errorf("Whoami = %#v, want the forge's 401: %v, Status 401, Source false", err, forgeapi.KindUnauthorized)
			}
			if n := sent.Load() - before; n == 0 {
				t.Error("Whoami sent nothing, want the token presented")
			}
		})
	}
}

// errSourceDeadline is a source's own backend deadline, the caller's context
// still live.
var errSourceDeadline = fmt.Errorf("token backend: %w", context.DeadlineExceeded)

// failingOnce answers a token to every Token call but the at-th, which answers err.
type failingOnce struct {
	err   error
	calls *atomic.Int32
	at    int32
}

func (s failingOnce) Token(context.Context) (string, error) {
	if s.calls.Add(1) == s.at {
		return "", s.err
	}
	return "fixture-token", nil
}
func (failingOnce) Kind() forgeapi.CredKind   { return forgeapi.CredKindStatic }
func (failingOnce) State() forgeapi.CredState { return forgeapi.CredValid }

// gitHubOnly answers 200 with an empty object and GitHub's witness header alone.
func gitHubOnly(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Github-Request-Id", "EXAMPLE:REQUEST:ID")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A source's failure says nothing of the instance's family, so detection
// answers it rather than asking the next family or reading it as no family.
func TestASourceFailureAtDetectionIsTheSourcesFailure(t *testing.T) {
	unauthorized := &forgeapi.Error{Code: forgeapi.CodeReconnectRequired, Kind: forgeapi.KindUnauthorized, Status: http.StatusUnauthorized}
	both := func(t *testing.T) *httptest.Server { srv, _ := answering(t, http.StatusOK); return srv }
	for name, test := range map[string]struct {
		server func(*testing.T) *httptest.Server
		err    error
		at     int32
		code   string
		status int
	}{
		"gitlabs_metadata_read":                    {server: both, err: errBackend, at: 1, code: forgeapi.CodeSourceFailed},
		"githubs_metadata_read":                    {server: gitHubOnly, err: errBackend, at: 2, code: forgeapi.CodeSourceFailed},
		"githubs_versions_read":                    {server: gitHubOnly, err: unauthorized, at: 3, code: forgeapi.CodeReconnectRequired, status: http.StatusUnauthorized},
		"a_refusing_instance":                      {server: func(t *testing.T) *httptest.Server { srv, _ := answering(t, http.StatusUnauthorized); return srv }, err: errBackend, at: 1, code: forgeapi.CodeSourceFailed},
		"gitlabs_read_at_the_sources_own_deadline": {server: both, err: errSourceDeadline, at: 1, code: forgeapi.CodeSourceFailed},
		"githubs_read_at_the_sources_own_deadline": {server: gitHubOnly, err: errSourceDeadline, at: 2, code: forgeapi.CodeSourceFailed},
	} {
		t.Run(name, func(t *testing.T) {
			srv := test.server(t)
			src := failingOnce{err: test.err, at: test.at, calls: new(atomic.Int32)}
			client, err := forgeapi.Open(t.Context(), forgeapi.Connection{WebBaseURL: srv.URL, Credential: src}, fakeOpts(srv)...)
			if err == nil {
				client.Close()
				t.Fatal("Open = a client, want the source's failure")
			}
			if fe := sourceFailure(t, err, test.status); fe.Code != test.code {
				t.Errorf("Open = %v, want the source's %q", err, test.code)
			}
		})
	}
}
