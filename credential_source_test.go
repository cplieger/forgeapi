package forgeapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// v3Source declares exactly v3's credential method set and its Discard, so a
// changed method set fails the build and a changed Discard signature, which a
// type assertion would miss, fails the test below.
type v3Source struct {
	discarded []string
	mu        sync.Mutex
}

func (*v3Source) Token(context.Context) (string, error) { return "fixture-token", nil }
func (*v3Source) Kind() forgeapi.CredKind               { return forgeapi.CredKindStatic }
func (*v3Source) State() forgeapi.CredState             { return forgeapi.CredValid }

func (s *v3Source) Discard(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.discarded = append(s.discarded, token)
	return false
}

var _ forgeapi.CredentialSource = (*v3Source)(nil)

// answering serves status to every request with the witness headers a pinned
// GitHub or GitLab connection needs, counting them.
func answering(t *testing.T, status int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.Header().Set("X-Github-Request-Id", "EXAMPLE:REQUEST:ID")
		w.Header().Set("X-Gitlab-Meta", `{"version":"1"}`)
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func openGitHubWith(t *testing.T, srv *httptest.Server, src forgeapi.CredentialSource, opts ...forgeapi.Option) *forgeapi.Client {
	t.Helper()
	conn := pin(forgeapi.Connection{WebBaseURL: srv.URL, Credential: src}, forgeapi.FamilyGitHub)
	client, err := forgeapi.Open(t.Context(), conn, append(fakeOpts(srv), opts...)...)
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(client.Close)
	return client
}

func TestAV3ShapedSourceIsToldOfEach401(t *testing.T) {
	srv, _ := answering(t, http.StatusUnauthorized)
	src := &v3Source{}
	if _, err := openGitHubWith(t, srv, src).Whoami(t.Context()); err == nil {
		t.Fatal("Whoami answered 401 = nil, want its error")
	}
	src.mu.Lock()
	defer src.mu.Unlock()
	if len(src.discarded) != 1 || src.discarded[0] != "fixture-token" {
		t.Errorf("Discard saw %q, want the refused token once", src.discarded)
	}
}

// scriptedSource answers token and err to every Token call.
type scriptedSource struct {
	err   error
	token string
}

func (s scriptedSource) Token(context.Context) (string, error) { return s.token, s.err }
func (scriptedSource) Kind() forgeapi.CredKind                 { return forgeapi.CredKindStatic }
func (scriptedSource) State() forgeapi.CredState               { return forgeapi.CredValid }

func TestAZeroTokenFromASourceIsReconnectRequiredWithNothingSent(t *testing.T) {
	srv, sent := answering(t, http.StatusOK)
	client := openGitHubWith(t, srv, scriptedSource{})
	before := sent.Load()
	_, err := client.Whoami(t.Context())
	if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Code != forgeapi.CodeReconnectRequired || !fe.Source || fe.Status != 0 {
		t.Errorf("Whoami = %v, want the source's %q: Source true, Status 0", err, forgeapi.CodeReconnectRequired)
	}
	if n := sent.Load() - before; n != 0 {
		t.Errorf("Whoami sent %d requests, want none: an authenticated call never goes out anonymous", n)
	}
}

var errBackend = errors.New("backend sentinel")

const plantedSecret = "planted-refresh-0123"

func TestAPlainSourceErrorReachesNoSink(t *testing.T) {
	srv, _ := answering(t, http.StatusOK)
	var log bytes.Buffer
	client := openGitHubWith(t, srv, scriptedSource{err: fmt.Errorf("store said %s: %w", plantedSecret, errBackend)},
		forgeapi.WithLogger(slog.New(slog.NewJSONHandler(&log, nil))))
	_, err := client.Whoami(t.Context())
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != forgeapi.CodeSourceFailed || fe.Kind != forgeapi.KindTransient || !fe.Retryable || fe.Message != "the credential source failed" {
		t.Fatalf("Whoami = %v, want a retryable %q with the fixed text", err, forgeapi.CodeSourceFailed)
	}
	if !errors.Is(err, errBackend) {
		t.Error("errors.Is does not reach the sentinel the source's error wraps")
	}
	for e := errors.Unwrap(err); e != nil; e = errors.Unwrap(e) {
		if strings.Contains(fmt.Sprintf("%v", e), plantedSecret) {
			t.Errorf("an errors.Unwrap walk reaches the source's error: %v", e)
		}
	}
	js, _ := json.Marshal(err)
	for _, rendered := range []string{err.Error(), fe.Message, string(js), fmt.Sprintf("%#v", err), log.String()} {
		if strings.Contains(rendered, plantedSecret) {
			t.Errorf("a rendering carries the planted value: %q", rendered)
		}
	}
	if !strings.Contains(log.String(), `"diag_id":"`+fe.DiagID+`"`) || fe.DiagID == "" {
		t.Errorf("the log line %q does not carry the error's diagnostic id %q", log.String(), fe.DiagID)
	}
	if len(fe.DiagID) != forgeapi.DiagIDLength {
		t.Errorf("DiagID %q has %d characters, want DiagIDLength, %d", fe.DiagID, len(fe.DiagID), forgeapi.DiagIDLength)
	}
}

func TestAConsumersKindIsKeptOnlyWhereItIsDeclared(t *testing.T) {
	srv, _ := answering(t, http.StatusOK)
	for name, test := range map[string]struct{ kind, want forgeapi.ErrorKind }{
		"deferred":    {forgeapi.KindDeferred, forgeapi.KindDeferred},
		"moved":       {forgeapi.KindMoved, forgeapi.KindMoved},
		"unsupported": {forgeapi.KindUnsupported, forgeapi.KindUnsupported},
		"undeclared":  {forgeapi.KindUnsupported + 1, forgeapi.KindUnknown},
		"negative":    {-1, forgeapi.KindUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			src := scriptedSource{err: &forgeapi.Error{Code: forgeapi.CodeReconnectRequired, Kind: test.kind}}
			_, err := openGitHubWith(t, srv, src).Whoami(t.Context())
			if fe, ok := errors.AsType[*forgeapi.Error](err); !ok || fe.Kind != test.want {
				t.Fatalf("Whoami = %#v, want kind %v", err, test.want)
			}
		})
	}
}

func TestAConsumersErrorKeepsItsValidatedFieldsWithAFreshID(t *testing.T) {
	srv, _ := answering(t, http.StatusOK)
	for name, test := range map[string]struct {
		pool string
		want string
	}{
		"a_pool_of_the_clients_rows": {pool: "core", want: "core"},
		"another_name":               {pool: plantedSecret, want: ""},
		"another_products_pool":      {pool: "service", want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			src := scriptedSource{err: &forgeapi.Error{
				Code: forgeapi.CodeReserveHeld, Kind: forgeapi.KindDeferred, Message: plantedSecret,
				Pool: test.pool, DiagID: plantedSecret, Remaining: 3,
			}}
			_, err := openGitHubWith(t, srv, src).Whoami(t.Context())
			fe, ok := errors.AsType[*forgeapi.Error](err)
			if !ok || fe.Code != forgeapi.CodeReserveHeld || fe.Kind != forgeapi.KindDeferred || fe.Remaining != 3 || fe.Pool != test.want {
				t.Fatalf("Whoami = %#v, want the code, kind and figures kept and Pool %q", err, test.want)
			}
			if fe.Message != "the credential source refused" || fe.DiagID == "" || fe.DiagID == plantedSecret || fe.Op != "Whoami" {
				t.Errorf("Message %q, DiagID %q, Op %q, want the fixed text, a fresh id and the operation", fe.Message, fe.DiagID, fe.Op)
			}
		})
	}
}
