package creds

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/core/masked"
)

// ours stands in a step for the destination of the client the source is
// opened on.
const ours = "\x00ours"

// step is one acquisition a scripted source answers.
type step struct {
	token, identity, destination string
	installation                 int64
}

// scripted is an Acquirer answering its steps in order, then the last one
// again, counting its Acquire calls.
type scripted struct {
	ours  string
	steps []step
	calls atomic.Int32
}

func (s *scripted) Acquire(context.Context) (forgeapi.Acquisition, error) {
	n := int(s.calls.Add(1)) - 1
	st := s.steps[min(n, len(s.steps)-1)]
	if st.destination == ours {
		st.destination = s.ours
	}
	return newAcquisition(masked.NewSecret(st.token), forgeapi.SourceFacts{
		Identity: st.identity, Destination: st.destination, Installation: st.installation,
	}), nil
}

func (*scripted) Token(context.Context) (string, error) {
	return "", errors.New("an Acquirer is asked through Acquire alone")
}
func (*scripted) Kind() forgeapi.CredKind   { return forgeapi.CredKindRotatingOAuth }
func (*scripted) State() forgeapi.CredState { return forgeapi.CredValid }

// discarding is a scripted source asking for a resend after every 401.
type discarding struct{ *scripted }

func (discarding) Discard(string) bool { return true }

// recipient is a GitLab answering every request with the statuses in order,
// then 200, recording each request's Authorization.
type recipient struct {
	statuses []int
	seen     []string
	mu       sync.Mutex
}

func (r *recipient) received() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.seen)
}

// observed is what a client's attempt hook saw.
type observed struct {
	befores []forgeapi.Attempt
	afters  []forgeapi.Answer
	mu      sync.Mutex
}

func (o *observed) attempts() ([]forgeapi.Attempt, []forgeapi.Answer) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.befores), slices.Clone(o.afters)
}

// serve opens a GitLab client on src against r, setting src's own
// destination to the digest of the client's. Every answer is GitLab's empty
// last page, its X-Next-Page blank.
func (r *recipient) serve(t *testing.T, src *scripted, cred forgeapi.CredentialSource, before func(forgeapi.Attempt)) (*forgeapi.Client, *observed) {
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
		w.Header().Set("X-Next-Page", "")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `[]`)
	}))
	t.Cleanup(srv.Close)
	seen := &observed{}
	opts := []forgeapi.Option{
		forgeapi.WithWireTransport(srv.Client().Transport),
		forgeapi.WithPlaintextHTTP(true),
		forgeapi.WithPrivateAddresses(true),
		forgeapi.WithLogger(slog.New(slog.DiscardHandler)),
		forgeapi.WithAttemptHook(forgeapi.AttemptHook{
			Before: func(_ context.Context, a forgeapi.Attempt) error {
				seen.mu.Lock()
				seen.befores = append(seen.befores, a)
				seen.mu.Unlock()
				if before != nil {
					before(a)
				}
				return nil
			},
			After: func(_ context.Context, _ forgeapi.Attempt, ans forgeapi.Answer) {
				seen.mu.Lock()
				defer seen.mu.Unlock()
				seen.afters = append(seen.afters, ans)
			},
		}),
	}
	conn := forgeapi.Connection{WebBaseURL: srv.URL, Family: forgeapi.FamilyGitLab, Credential: cred}
	d, err := forgeapi.DestinationOf(conn, opts...)
	if err != nil {
		t.Fatalf("Setup: DestinationOf: %v", err)
	}
	sum := d.Digest()
	src.ours = string(sum[:])
	client, err := forgeapi.Open(t.Context(), conn, opts...)
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(client.Close)
	return client, seen
}

func read(t *testing.T, client *forgeapi.Client) error {
	t.Helper()
	_, err := client.ListRepos(t.Context(), forgeapi.WithPageBound(1))
	return err
}

// refusedAs fails t unless err is code from the source, final, with no status.
func refusedAs(t *testing.T, err error, code string) {
	t.Helper()
	fe, ok := errors.AsType[*forgeapi.Error](err)
	if !ok || fe.Code != code || fe.Retryable || !fe.Source || fe.Status != 0 {
		t.Errorf("the read = %v, want a final %q from the source, Status 0", err, code)
	}
}

func TestAVouchedIdentitySendsBothTokens(t *testing.T) {
	src := &scripted{steps: []step{{"token-a", "identity-i", ours, 0}, {"token-b", "identity-i", ours, 0}}}
	r := &recipient{}
	client, seen := r.serve(t, src, src, nil)
	for i := range 2 {
		if err := read(t, client); err != nil {
			t.Fatalf("read %d = %v, want a page", i+1, err)
		}
	}
	if got, want := r.received(), []string{"Bearer token-a", "Bearer token-b"}; !slices.Equal(got, want) {
		t.Errorf("the instance received %q, want %q", got, want)
	}
	befores, afters := seen.attempts()
	if len(befores) != 2 || befores[0].Quota != befores[1].Quota {
		t.Errorf("the attempts carried %+v, want two on one quota", befores)
	}
	for _, ans := range afters {
		if ans.Result == forgeapi.ResultUnsent {
			t.Errorf("After saw %+v, want every attempt sent", ans)
		}
	}
}

func TestAnIdentityChangeEndsTheClient(t *testing.T) {
	for name, second := range map[string]step{
		"another_identity":                       {"token-b", "identity-j", ours, 0},
		"no_identity":                            {"token-b", "", ours, 0},
		"the_first_token_under_another_identity": {"token-a", "identity-j", ours, 0},
	} {
		t.Run(name, func(t *testing.T) {
			src := &scripted{steps: []step{{"token-a", "identity-i", ours, 0}, second}}
			r := &recipient{}
			client, seen := r.serve(t, src, src, nil)
			if err := read(t, client); err != nil {
				t.Fatalf("the first read = %v, want a page", err)
			}
			refusedAs(t, read(t, client), forgeapi.CodeReconnectRequired)
			refusedAs(t, read(t, client), forgeapi.CodeReconnectRequired)
			if got, want := r.received(), []string{"Bearer token-a"}; !slices.Equal(got, want) {
				t.Errorf("the instance received %q, want %q", got, want)
			}
			if n := src.calls.Load(); n != 2 {
				t.Errorf("Acquire was called %d times, want 2: the third read acquires nothing", n)
			}
			if _, afters := seen.attempts(); len(afters) < 2 || afters[1].Result != forgeapi.ResultUnsent || afters[1].Dispatch != forgeapi.DispatchUnsent {
				t.Errorf("After saw %+v, want the second attempt completed unsent", afters)
			}
		})
	}
}

func TestADiscarderResendUnderTheSameIdentitySends(t *testing.T) {
	src := &scripted{steps: []step{{"token-a", "identity-i", ours, 0}, {"token-b", "identity-i", ours, 0}}}
	r := &recipient{statuses: []int{http.StatusUnauthorized}}
	client, _ := r.serve(t, src, discarding{src}, nil)
	if err := read(t, client); err != nil {
		t.Fatalf("the read = %v, want the resend's page", err)
	}
	if got, want := r.received(), []string{"Bearer token-a", "Bearer token-b"}; !slices.Equal(got, want) {
		t.Errorf("the instance received %q, want %q", got, want)
	}
}

func TestAnotherDestinationIsRefusedWithNothingSent(t *testing.T) {
	other, err := forgeapi.DestinationOf(forgeapi.Connection{WebBaseURL: "https://gitlab.example.com", Family: forgeapi.FamilyGitLab})
	if err != nil {
		t.Fatalf("Setup: DestinationOf: %v", err)
	}
	sum := other.Digest()
	for name, steps := range map[string][]step{
		"another_connections":           {{"token-a", "identity-i", string(sum[:]), 0}},
		"none":                          {{"token-a", "identity-i", "", 0}},
		"another_after_a_first_of_ours": {{"token-a", "identity-i", ours, 0}, {"token-a", "identity-i", string(sum[:]), 0}},
	} {
		t.Run(name, func(t *testing.T) {
			src := &scripted{steps: steps}
			r := &recipient{}
			client, _ := r.serve(t, src, src, nil)
			if len(steps) > 1 {
				if err := read(t, client); err != nil {
					t.Fatalf("the first read = %v, want a page", err)
				}
			}
			refusedAs(t, read(t, client), forgeapi.CodeConnectionInvalid)
			refusedAs(t, read(t, client), forgeapi.CodeConnectionInvalid)
			if got := r.received(); len(got) != len(steps)-1 {
				t.Errorf("the instance received %q, want only the reads of our destination", got)
			}
			if n := src.calls.Load(); int(n) != len(steps) {
				t.Errorf("Acquire was called %d times, want %d: a read after the refusal acquires nothing", n, len(steps))
			}
		})
	}
}

func TestTheFirstAcquisitionNamingAnInstallationJoinsItsQuota(t *testing.T) {
	src := &scripted{steps: []step{{"token-a", "identity-i", ours, 42}}}
	r := &recipient{}
	paused, release := make(chan struct{}), make(chan struct{})
	var first atomic.Bool
	client, seen := r.serve(t, src, src, func(a forgeapi.Attempt) {
		if a.Quota.Kind == forgeapi.QuotaPending && first.CompareAndSwap(false, true) {
			close(paused)
			<-release
		}
	})
	held := make(chan error, 1)
	go func() { held <- read(t, client) }()
	<-paused
	if err := read(t, client); err != nil {
		t.Fatalf("the read beside the paused one = %v, want a page", err)
	}
	close(release)
	if err := <-held; err != nil {
		t.Fatalf("the paused read = %v, want a page", err)
	}
	if err := read(t, client); err != nil {
		t.Fatalf("the read after both = %v, want a page", err)
	}
	befores, _ := seen.attempts()
	if len(befores) != 3 {
		t.Fatalf("the hook saw %d attempts, want 3", len(befores))
	}
	pending := befores[0].Quota
	known := forgeapi.Quota{Instance: pending.Instance, Kind: forgeapi.QuotaInstallation, ID: 42}
	if befores[1].Quota != pending {
		t.Errorf("the second Before = %+v, want the pending quota %+v: no acquisition had answered", befores[1].Quota, pending)
	}
	if befores[2].Quota != known || befores[2].Joined != pending {
		t.Errorf("the Before after the join = quota %+v joined %+v, want %+v joined from %+v", befores[2].Quota, befores[2].Joined, known, pending)
	}
	if got := len(r.received()); got != 3 {
		t.Errorf("the instance received %d requests, want 3: each sent once", got)
	}
}

func TestAWritesDispatchUnderTheVouchedIdentitySendsOnce(t *testing.T) {
	src := &scripted{steps: []step{{"token-a", "identity-i", ours, 0}, {"token-b", "identity-i", ours, 0}}}
	r := &recipient{}
	client, _ := r.serve(t, src, src, nil)
	wire := link.ConnOf(client).Wire()
	ctx := transport.Preflights(transport.Call(t.Context(), "Write"), 1)
	preflight := &transport.Request{Op: "Write", Method: http.MethodGet, Path: "/projects/1", Exchange: transport.ExchangePreflight, Replay: transport.ReplayRead}
	if _, err := wire.Do(ctx, preflight); err != nil {
		t.Fatalf("the preflight = %v, want answered", err)
	}
	write := &transport.Request{Op: "Write", Method: http.MethodPost, Path: "/projects/1/labels", Body: map[string]string{"name": "x"}, Exchange: transport.ExchangeWrite, Replay: transport.ReplayNone}
	if _, err := wire.Do(ctx, write); err != nil {
		t.Fatalf("the write = %v, want answered", err)
	}
	if got, want := r.received(), []string{"Bearer token-a", "Bearer token-b"}; !slices.Equal(got, want) {
		t.Errorf("the instance received %q, want %q: one preflight, one write", got, want)
	}
}
