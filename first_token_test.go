package forgeapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// sequenceSource answers tokens in order, then the last one again, counting
// its Token calls.
type sequenceSource struct {
	tokens []string
	calls  atomic.Int32
}

func (s *sequenceSource) Token(context.Context) (string, error) {
	n := int(s.calls.Add(1)) - 1
	return s.tokens[min(n, len(s.tokens)-1)], nil
}
func (*sequenceSource) Kind() forgeapi.CredKind   { return forgeapi.CredKindStatic }
func (*sequenceSource) State() forgeapi.CredState { return forgeapi.CredValid }

// resendingSource is a sequenceSource asking for a resend after every 401.
type resendingSource struct{ sequenceSource }

func (*resendingSource) Discard(string) bool { return true }

// tokenRecipient is a GitLab answering GET /api/v4/user with the statuses in
// order, then 200, recording each request's Authorization.
type tokenRecipient struct {
	statuses []int
	seen     []string
	mu       sync.Mutex
}

func (r *tokenRecipient) serve(t *testing.T, src forgeapi.CredentialSource, opts ...forgeapi.Option) (*forgeapi.Client, *[]forgeapi.Answer) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.seen = append(r.seen, req.Header.Get("Authorization"))
		status := http.StatusOK
		if n := len(r.seen); n <= len(r.statuses) {
			status = r.statuses[n-1]
		}
		r.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Gitlab-Meta", `{"version":"1"}`)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"id":7,"username":"someone"}`))
	}))
	t.Cleanup(srv.Close)
	answers := new([]forgeapi.Answer)
	var mu sync.Mutex
	hook := forgeapi.WithAttemptHook(forgeapi.AttemptHook{After: func(_ context.Context, _ forgeapi.Attempt, ans forgeapi.Answer) {
		mu.Lock()
		defer mu.Unlock()
		*answers = append(*answers, ans)
	}})
	conn := pin(forgeapi.Connection{WebBaseURL: srv.URL, Credential: src}, forgeapi.FamilyGitLab)
	client, err := forgeapi.Open(t.Context(), conn, append(append(fakeOpts(srv), hook), opts...)...)
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(client.Close)
	return client, answers
}

func (r *tokenRecipient) received() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.seen)
}

func refusedForTheChange(t *testing.T, err error) {
	t.Helper()
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != forgeapi.CodeReconnectRequired || fe.Retryable || !fe.Source || fe.Status != 0 ||
		fe.Message != "the credential source changed its token; open a new client" {
		t.Errorf("Whoami = %v, want a final %q with the library's text, the source's: Source true, Status 0", err, forgeapi.CodeReconnectRequired)
	}
}

func TestASourceChangingItsTokenSendsNothingMore(t *testing.T) {
	src := &sequenceSource{tokens: []string{"token-a", "token-b"}}
	r := &tokenRecipient{}
	client, answers := r.serve(t, src)
	if _, err := client.Whoami(t.Context()); err != nil {
		t.Fatalf("the first Whoami = %v, want the account", err)
	}
	_, err := client.Whoami(t.Context())
	refusedForTheChange(t, err)
	if got := *answers; len(got) != 2 || got[1].Result != forgeapi.ResultUnsent || got[1].Dispatch != forgeapi.DispatchUnsent {
		t.Errorf("After saw %+v, want the second attempt completed unsent", got)
	}
	_, err = client.Whoami(t.Context())
	refusedForTheChange(t, err)
	if n := src.calls.Load(); n != 2 {
		t.Errorf("the source was asked %d tokens, want 2: the third read asks none", n)
	}
	if got, want := r.received(), []string{"Bearer token-a"}; !slices.Equal(got, want) {
		t.Errorf("the instance received %q, want %q", got, want)
	}
}

func TestAResendAfterA401CarryingAnotherTokenIsRefused(t *testing.T) {
	src := &resendingSource{sequenceSource{tokens: []string{"token-a", "token-b"}}}
	r := &tokenRecipient{statuses: []int{http.StatusUnauthorized, http.StatusUnauthorized, http.StatusUnauthorized}}
	client, _ := r.serve(t, src)
	_, err := client.Whoami(t.Context())
	refusedForTheChange(t, err)
	if got, want := r.received(), []string{"Bearer token-a"}; !slices.Equal(got, want) {
		t.Errorf("the instance received %q, want %q: one send, then the refusal", got, want)
	}
}

func TestASourceKeepingItsTokenSendsItOnEveryReadAndResend(t *testing.T) {
	src := &resendingSource{sequenceSource{tokens: []string{"token-a"}}}
	r := &tokenRecipient{statuses: []int{http.StatusUnauthorized}}
	client, _ := r.serve(t, src)
	for i := range 2 {
		if _, err := client.Whoami(t.Context()); err != nil {
			t.Fatalf("Whoami %d = %v, want the account", i+1, err)
		}
	}
	if got, want := r.received(), []string{"Bearer token-a", "Bearer token-a", "Bearer token-a"}; !slices.Equal(got, want) {
		t.Errorf("the instance received %q, want %q", got, want)
	}
}
