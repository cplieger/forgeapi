package transport

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
)

// marks records, per attempt the hook saw, its Attempt.Write.
type marks struct {
	seen []bool
	mu   sync.Mutex
}

func (m *marks) hook() option {
	return withAttemptHook(AttemptHook{Before: func(_ context.Context, a Attempt) error {
		m.mu.Lock()
		m.seen = append(m.seen, a.Write)
		m.mu.Unlock()
		return nil
	}})
}

func (m *marks) all() []bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.seen)
}

// askedCredential keeps the context it is asked for a token on, which a source
// minting over the wire would send its mint on.
type askedCredential struct {
	asked *atomic.Pointer[context.Context]
}

func (c askedCredential) Token(ctx context.Context) (string, error) {
	c.asked.Store(&ctx)
	return "transport-placeholder", nil
}
func (askedCredential) Kind() credKind   { return credKindStatic }
func (askedCredential) State() credState { return credValid }

func answeringServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestEachAttemptIsMarkedAWriteExactlyWhereItChangesForgeState(t *testing.T) {
	for _, test := range []struct {
		req  Request
		name string
		want bool
	}{
		{name: "a_rest_read", req: Request{Op: "ReadPR", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/pulls/1"}},
		{name: "a_rest_write", req: Request{Op: "ClosePR", Method: http.MethodPatch, Exchange: ExchangeWrite, Replay: ReplayNone, Path: "/pulls/1"}, want: true},
		{name: "a_rest_delete", req: Request{Op: "RemoveLabels", Method: http.MethodDelete, Exchange: ExchangeWrite, Replay: ReplayNone, Path: "/issues/1/labels/x"}, want: true},
		{name: "a_document_query", req: Request{Op: "ListPRs", Method: http.MethodPost, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/graphql", Document: true}},
		{name: "a_document_mutation", req: Request{Op: "MergePR", Method: http.MethodPost, Path: "/graphql", Document: true, Exchange: ExchangeWrite, Replay: ReplayNone}, want: true},
		{name: "a_writes_preflight", req: Request{Op: "MergePR", Method: http.MethodGet, Exchange: ExchangePreflight, Replay: ReplayRead, Path: "/pulls/1"}},
		{name: "a_credential_mint", req: Request{Op: "Mint", Method: http.MethodPost, Path: "/app/installations/1/access_tokens", Exchange: ExchangeMint, Replay: ReplayNone}},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := &marks{}
			c := openTestConn(t, Config{WebBaseURL: answeringServer(t).URL}, m.hook())
			req := test.req
			if _, err := c.Do(Preflights(Call(t.Context(), req.Op), 1), &req); err != nil {
				t.Fatalf("%s %s = %v, want it sent", req.Method, req.Path, err)
			}
			if got := m.all(); !slices.Equal(got, []bool{test.want}) {
				t.Errorf("Attempt.Write over the attempts of %s %s = %v, want [%t]", req.Method, req.Path, got, test.want)
			}
		})
	}
}

func TestARetriedReadIsNeverMarked(t *testing.T) {
	var answered atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if answered.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
		}
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	m := &marks{}
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(1), m.hook())
	if _, err := c.Do(Call(t.Context(), "ReadPR"), &Request{Op: "ReadPR", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/pulls/1"}); err != nil {
		t.Fatalf("a read whose first attempt answered 502 = %v, want the retry's answer", err)
	}
	if got := m.all(); !slices.Equal(got, []bool{false, false}) {
		t.Errorf("Attempt.Write over a retried read's attempts = %v, want [false false]", got)
	}
}

// A write operation's preflight passes the reserve within its allowance, and
// still changes nothing, so the hook reads it as a read.
func TestAWritesOwnReadIsNotMarked(t *testing.T) {
	m := &marks{}
	c := openTestConn(t, Config{WebBaseURL: answeringServer(t).URL}, m.hook())
	ctx := Preflights(Call(t.Context(), "MergePR"), 1)
	if _, err := c.Do(ctx, &Request{Op: "MergePR", Method: http.MethodGet, Exchange: ExchangePreflight, Replay: ReplayRead, Path: "/pulls/1"}); err != nil {
		t.Fatalf("the merge's read = %v, want it sent", err)
	}
	if _, err := c.Do(ctx, &Request{Op: "MergePR", Method: http.MethodPut, Exchange: ExchangeWrite, Replay: ReplayNone, Path: "/pulls/1/merge"}); err != nil {
		t.Fatalf("the merge = %v, want it sent", err)
	}
	if got := m.all(); !slices.Equal(got, []bool{false, true}) {
		t.Errorf("Attempt.Write over a merge's read then its write = %v, want [false true]", got)
	}
}

// A source asked for a write's token mints on the context it was asked on, and
// its mint is marked from its own declaration, never from that context.
func TestTheCredentialIsAskedOnAnUnmarkedContext(t *testing.T) {
	asked := &atomic.Pointer[context.Context]{}
	m := &marks{}
	c := openTestConn(t, Config{WebBaseURL: answeringServer(t).URL}, withCredentialSource(askedCredential{asked: asked}), m.hook())
	if _, err := c.Do(Call(t.Context(), "ClosePR"), &Request{Op: "ClosePR", Method: http.MethodPatch, Exchange: ExchangeWrite, Replay: ReplayNone, Path: "/pulls/1"}); err != nil {
		t.Fatalf("the write = %v, want it sent", err)
	}
	ctx := asked.Load()
	if ctx == nil {
		t.Fatal("the credential source was never asked for the write's token")
	}
	if _, err := c.Do(Call(context.WithoutCancel(*ctx), "Mint"), &Request{Op: "Mint", Method: http.MethodPost, Path: "/app/installations/1/access_tokens", Exchange: ExchangeMint, Replay: ReplayNone}); err != nil {
		t.Fatalf("a mint on the context the write's token was asked on = %v, want it sent", err)
	}
	if got := m.all(); !slices.Equal(got, []bool{true, false}) {
		t.Errorf("Attempt.Write over the write then a mint on its token's context = %v, want [true false]: a token minted over the wire is not a write", got)
	}
}

func TestAReadOnlyClientMarksNothing(t *testing.T) {
	m := &marks{}
	c := openTestConn(t, Config{WebBaseURL: answeringServer(t).URL},
		withMutations(false), m.hook())
	if _, err := c.Do(Call(t.Context(), "ClosePR"), &Request{Op: "ClosePR", Method: http.MethodPatch, Exchange: ExchangeWrite, Replay: ReplayNone, Path: "/pulls/1"}); err == nil {
		t.Fatal("a write on a read-only client = nil error, want the refusal")
	}
	if _, err := c.Do(Call(t.Context(), "ReadPR"), &Request{Op: "ReadPR", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/pulls/1"}); err != nil {
		t.Fatalf("a read on a read-only client = %v, want it sent", err)
	}
	if got := m.all(); !slices.Equal(got, []bool{false}) {
		t.Errorf("Attempt.Write over a read-only client's attempts = %v, want [false], the read alone", got)
	}
}
