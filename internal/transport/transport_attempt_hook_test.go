package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/codes"
)

// heldRefusal stands in for a consumer's own refusal type, which the call's error
// must reach through errors.As.
type heldRefusal struct{ pool string }

func (r *heldRefusal) Error() string { return "the " + r.pool + " pool is held" }

// refusingHook's Before answers refusal for every attempt from the from-th on,
// and counts the attempts it saw and the Afters it was told of.
type refusingHook struct {
	refusal error
	calls   atomic.Int32
	afters  atomic.Int32
	from    int32
}

func (h *refusingHook) hook() AttemptHook {
	return AttemptHook{
		Before: func(context.Context, Attempt) error {
			if h.calls.Add(1) >= h.from {
				return h.refusal
			}
			return nil
		},
		After: func(context.Context, Attempt, Answered) { h.afters.Add(1) },
	}
}

// failingServer answers 502 to every request, which the retry layer retries, and
// counts the requests it saw.
func failingServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var sent atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(srv.Close)
	return srv, &sent
}

func checkRefused(t *testing.T, err error, op string, refusal error) {
	t.Helper()
	var fe *Failure
	if !asError(err, &fe) {
		t.Fatalf("the refused call = %v (%T), want a *forgeapi.Error", err, err)
	}
	if fe.Code != codes.AttemptRefused || fe.Kind != codes.KindUnknown || fe.Retryable || fe.Status != 0 {
		t.Errorf("the refused call = code %q kind %v retryable %t status %d, want %q, unknown, false, 0",
			fe.Code, fe.Kind, fe.Retryable, fe.Status, codes.AttemptRefused)
	}
	if fe.Op != op || fe.DiagID == "" {
		t.Errorf("the refused call = op %q diag %q, want op %q and a diagnostic id", fe.Op, fe.DiagID, op)
	}
	checkKept(t, err, fe, refusal)
}

// checkKept holds a refused attempt's Refusal to errors.Is alone: it renders
// the library's words for every verb, and errors.As never reaches the hook's
// own error.
func checkKept(t *testing.T, err error, fe *Failure, refusal error) {
	t.Helper()
	if !errors.Is(err, refusal) {
		t.Errorf("errors.Is(%v, the hook's own error) = false, want true", err)
	}
	if fe.Refusal == nil {
		t.Fatal("Error.Refusal = nil, want the hook's refusal kept")
	}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		if rendered := fmt.Sprintf(verb, fe.Refusal); rendered != textAttemptRefused {
			t.Errorf("Error.Refusal under %s renders %q, want only %q", verb, rendered, textAttemptRefused)
		}
	}
	if js, jsErr := json.Marshal(fe.Refusal); jsErr != nil || string(js) != `"`+textAttemptRefused+`"` {
		t.Errorf("json.Marshal(Error.Refusal) = %s, %v, want the library's words", js, jsErr)
	}
	var unwrapper interface{ Unwrap() error }
	if errors.As(fe.Refusal, &unwrapper) {
		t.Errorf("Error.Refusal %T answers Unwrap, which would reach the hook's own error", unwrapper)
	}
	if _, held := errors.AsType[*heldRefusal](err); held {
		t.Error("errors.As reaches the hook's own *heldRefusal through the call's error")
	}
}

func TestAttemptHookRefusalSendsNothing(t *testing.T) {
	read := Request{Op: "ReadPR", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/pulls/1"}
	write := Request{Op: "ClosePR", Method: http.MethodPatch, Exchange: ExchangeWrite, Replay: ReplayNone, Path: "/pulls/1"}
	for _, test := range []struct {
		refusal error
		req     Request
		name    string
		from    int32
		sent    int32
	}{
		{name: "a_read", req: read, from: 1, refusal: &heldRefusal{pool: "core"}},
		{name: "a_write", req: write, from: 1, refusal: &heldRefusal{pool: "core"}},
		{name: "a_read_refused_on_its_retry", req: read, from: 2, sent: 1, refusal: &heldRefusal{pool: "core"}},
		{name: "a_refusal_that_is_a_forgeapi_error", req: read, from: 1, refusal: &Failure{
			Code: codes.Unreachable, Kind: codes.KindTransient, Retryable: true,
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv, sent := failingServer(t)
			hook := &refusingHook{refusal: test.refusal, from: test.from}
			var retried atomic.Int32
			c := openTestConn(t, Config{WebBaseURL: srv.URL}, withRetries(2),
				withAttemptHook(hook.hook()),
				withCounters(Counters{Retried: func(Product, Quoted) { retried.Add(1) }}))
			ctx := Call(t.Context(), test.req.Op)
			req := test.req
			_, err := c.Do(ctx, &req)
			if test.sent == 0 {
				checkRefused(t, err, req.Op, test.refusal)
			} else {
				checkPrevious(t, err, http.StatusBadGateway, test.refusal)
			}
			if got := sent.Load(); got != test.sent {
				t.Errorf("the instance saw %d request(s), want %d: a refused attempt sends nothing", got, test.sent)
			}
			if got := hook.calls.Load(); got != test.from {
				t.Errorf("the hook saw %d attempt(s), want %d: a refused attempt is never retried", got, test.from)
			}
			if got := hook.afters.Load(); got != test.from-1 {
				t.Errorf("After ran %d time(s), want %d: a refused attempt has no After", got, test.from-1)
			}
			if got := retried.Load(); got != test.from-1 {
				t.Errorf("Counters.Retried fired %d time(s), want %d", got, test.from-1)
			}
			if got := c.BudgetState().LastCost; got != int(test.sent) {
				t.Errorf("LastCost = %d, want %d: a refused attempt costs nothing", got, test.sent)
			}
		})
	}
}

// A wire failure beneath a hook that admitted the attempt is no refusal: the
// attempt was sent, its After is told no answer arrived, and it is retried as any
// other.
func TestAFailureBelowTheAttemptHookIsNoRefusal(t *testing.T) {
	// Port 1 is given to nobody, as a closed server's port can be.
	const base = "http://127.0.0.1:1"
	var calls atomic.Int32
	var statuses []int
	var mu sync.Mutex
	hook := AttemptHook{
		Before: func(context.Context, Attempt) error { calls.Add(1); return nil },
		After: func(_ context.Context, _ Attempt, ans Answered) {
			mu.Lock()
			defer mu.Unlock()
			statuses = append(statuses, ans.Status)
		},
	}
	c := openTestConn(t, Config{WebBaseURL: base}, withRetries(2), withAttemptHook(hook))
	_, err := c.Do(Call(t.Context(), "ReadPR"), &Request{Op: "ReadPR", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/pulls/1"})
	var fe *Failure
	if !asError(err, &fe) || fe.Code != codes.Unreachable || fe.Refusal != nil {
		t.Fatalf("a read the wire failed below the hook = %v, want %q with no refusal", err, codes.Unreachable)
	}
	if got := calls.Load(); got != 3 {
		t.Errorf("the hook saw %d attempt(s), want 3: a sent attempt that failed is retried", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(statuses, []int{0, 0, 0}) {
		t.Errorf("After was told statuses %v, want [0 0 0]: no answer arrived for any attempt", statuses)
	}
}

// TestARefusalCarriesLibraryTextNotTheHooks holds the refusal's rendering to the
// library's own words, so the hook's error text never reaches Error(), a log line
// or a wire encoder.
func TestARefusalCarriesLibraryTextNotTheHooks(t *testing.T) {
	const planted = "planted-hook-secret-0123"
	var buf bytes.Buffer
	srv, _ := failingServer(t)
	refusal := errors.New("held: " + planted)
	c := openTestConn(t, Config{WebBaseURL: srv.URL}, withLogger(recordingLogger(&buf)),
		withAttemptHook(AttemptHook{Before: func(context.Context, Attempt) error { return refusal }}))
	_, err := c.Do(Call(t.Context(), "ReadPR"), &Request{Op: "ReadPR", Method: http.MethodGet, Exchange: ExchangeRead, Replay: ReplayRead, Path: "/pulls/1"})
	checkRefused(t, err, "ReadPR", refusal)
	if strings.Contains(err.Error(), planted) || strings.Contains(buf.String(), planted) {
		t.Errorf("the refusal renders %q and logs %q, want neither carrying the hook's own text", err.Error(), buf.String())
	}
}

// TestAnAttemptHookCannotAlterAnExchange holds the hook to reading: Before and
// After that write to every field of their Attempt and Answer copies change
// neither what the caller receives, nor what the cache holds, nor the next
// attempt's numbering.
func TestAnAttemptHookCannotAlterAnExchange(t *testing.T) {
	o := newOrigin(`{"login":"octo"}`, `"v1"`)
	var seen []Attempt
	var mu sync.Mutex
	hook := AttemptHook{
		Before: func(_ context.Context, a Attempt) error {
			mu.Lock()
			seen = append(seen, a)
			mu.Unlock()
			a.Op, a.Try, a.Seq, a.Write, a.Family = "Forged", 99, 0, true, ProductGitHub
			return nil
		},
		After: func(_ context.Context, a Attempt, ans Answered) {
			a.Op, a.Try = "Forged", 99
			ans.Status, ans.NotModified, ans.Pool = http.StatusTeapot, true, quotedForTest("forged")
			ans.Reading.Remaining = 0
		},
	}
	c := openTestConn(t, Config{WebBaseURL: serveOrigin(t, o).URL}, withAttemptHook(hook))
	for i := range 2 {
		got, resp, err := read(t, c, nil)
		if err != nil || got.Login != "octo" || resp.Status != http.StatusOK || resp.Revalidated != (i == 1) {
			t.Fatalf("read %d behind a writing hook = %+v, %+v, %v, want the instance's answer, revalidated on the second", i, got, resp, err)
		}
	}
	if got := c.BudgetState().ReadCache; got.Hits != 1 || got.Bytes == 0 {
		t.Errorf("ReadCache behind a writing hook = %+v, want one hit and the answer held", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || seen[0].Op != "Whoami" || seen[1].Op != "Whoami" || seen[0].Try != 1 || seen[1].Try != 1 || seen[0].Seq == seen[1].Seq {
		t.Errorf("the hook was told %+v, want two Whoami first attempts with their own Seq, unaffected by its writes", seen)
	}
}
