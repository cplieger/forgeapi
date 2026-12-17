package forgeapi

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// ghesFloor is the GHES release GET /user/{account_id} is served from, the
// floor github/owners.ReadByID's row holds.
const ghesFloor = "3.9"

const (
	ghesMetaRoute = "/api/v3/meta"
	ghesUserRoute = "/api/v3/user"
)

// readAboveFloor is a version-dependent row in the base's own tests: it
// carries ReadByID's GHES floor and sends the user route as its own request,
// so the version state's cases hold with no extension present.
func readAboveFloor(ctx context.Context, c *githubClient) error {
	const op = "ReadAboveFloor"
	ctx, version, err := c.versions.need(ctx)
	if err != nil {
		return errOf(err)
	}
	if !spec.VersionAtLeast(version, ghesFloor) {
		return errOf(c.core.Refuse(ctx, op, op, transport.SupportNo, transport.Evidence{
			Source: string(EvidenceVersion), Detail: transport.Own("served from " + ghesFloor), Floor: ghesFloor,
		}))
	}
	_, err = c.whoami(ctx)
	return errOf(err)
}

// ghesFake answers as GHES: /meta from meta in arrival order (the last again
// once they run out, each arrival reported on arrived), /versions with the
// pinned version, and /user with an account carrying userHeader.
// Clients reach it at url through wire.
type ghesFake struct {
	wire       http.RoundTripper
	arrived    chan struct{}
	userHeader http.Header
	counts     map[string]int
	url        string
	meta       []versionReply
	mu         sync.Mutex
}

// newGHESFake serves the fake on a listener.
func newGHESFake(t *testing.T, meta ...versionReply) *ghesFake {
	t.Helper()
	f := memGHESFake(t, meta...)
	server := httptest.NewServer(http.HandlerFunc(f.wire.(handlerWire)))
	t.Cleanup(server.Close)
	f.wire, f.url = server.Client().Transport, server.URL
	return f
}

// memGHESFake answers in memory, for a synctest bubble.
func memGHESFake(t *testing.T, meta ...versionReply) *ghesFake {
	t.Helper()
	f := &ghesFake{meta: meta, arrived: make(chan struct{}, 16), counts: map[string]int{}, userHeader: http.Header{}, url: "http://forge.example"}
	f.wire = handlerWire(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(githubHeaderRequestID, "ID")
		w.Header().Set("Content-Type", "application/json")
		path := r.URL.EscapedPath()
		f.mu.Lock()
		n := f.counts[path]
		f.counts[path]++
		reply := versionReply{body: `{"message":"Not Found"}`, status: http.StatusNotFound}
		switch path {
		case ghesMetaRoute:
			reply = f.meta[min(n, len(f.meta)-1)]
		case "/api/v3/versions":
			reply = versionReply{body: `["2022-11-28"]`}
		case ghesUserRoute:
			reply = versionReply{body: `{"id":1,"login":"octo","type":"User"}`}
			maps.Copy(w.Header(), f.userHeader)
		}
		f.mu.Unlock()
		if path == ghesMetaRoute {
			f.arrived <- struct{}{}
		}
		if reply.stall != nil {
			select {
			case <-reply.stall:
			case <-r.Context().Done():
				return
			}
		}
		if reply.status != 0 {
			w.WriteHeader(reply.status)
		}
		if _, err := w.Write([]byte(reply.body)); err != nil {
			t.Logf("writing the answer for %s: %v", path, err)
		}
	})
	return f
}

// sent is how many requests reached route.
func (f *ghesFake) sent(route string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.counts[route]
}

// atReserve has /user answer the core pool at the default reserve until reset.
func (f *ghesFake) atReserve(reset time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.userHeader = http.Header{
		"X-Ratelimit-Resource": {"core"}, "X-Ratelimit-Remaining": {"10"},
		"X-Ratelimit-Limit": {"5000"}, "X-Ratelimit-Reset": {strconv.FormatInt(reset.Unix(), 10)},
	}
}

func ghesVersionClient(t *testing.T, f *ghesFake, clock *versionClock, opts ...Option) *githubClient {
	t.Helper()
	base := []Option{WithWireTransport(f.wire), WithPlaintextHTTP(true), WithPrivateAddresses(true), WithRetries(0)}
	opts = append(base, opts...)
	c, err := githubOpen(staticConn(t, Connection{WebBaseURL: f.url}, githubTestToken, opts...), clock.now, opts...)
	if err != nil {
		t.Fatalf("Setup: githubOpen(%q): %v", f.url, err)
	}
	t.Cleanup(c.core.Close)
	return c
}

// errorOfAnswer is err as a *Error, failing the test on any other error.
func errorOfAnswer(t *testing.T, err error) *Error {
	t.Helper()
	e, ok := errors.AsType[*Error](err)
	if !ok {
		t.Fatalf("err = %v (%T), want a *forgeapi.Error", err, err)
	}
	return e
}

func ghesState(c *githubClient) VersionState {
	return (&Client{d: c}).Caps().VersionState
}

var (
	ghes39      = versionReply{body: `{"installed_version":"3.9.0"}`}
	ghesFailure = versionReply{body: `{"message":"Service Unavailable"}`, status: http.StatusServiceUnavailable}
)

// The floor: a version below it refuses the row with nothing of its own
// sent, and a day later the row still refreshes the version first.
func TestAVersionBelowTheFloorRefusesTheRow(t *testing.T) {
	f := newGHESFake(t, versionReply{body: `{"installed_version":"3.8.2"}`}, ghes39)
	clock := newVersionClock()
	c := ghesVersionClient(t, f, clock)
	err := readAboveFloor(t.Context(), c)
	e := errorOfAnswer(t, err)
	if e.Kind != KindUnsupported || e.Code != CodeCapabilityUnsupported || e.Evidence.Floor != ghesFloor || f.sent(ghesUserRoute) != 0 {
		t.Errorf("below the floor = %v, %q, floor %q after %d user reads, want unsupported, %q, %q after none",
			e.Kind, e.Code, e.Evidence.Floor, f.sent(ghesUserRoute), CodeCapabilityUnsupported, ghesFloor)
	}
	clock.advance(versionReadWindow)
	if err := readAboveFloor(t.Context(), c); err != nil || f.sent(ghesMetaRoute) != 2 || f.sent(ghesUserRoute) != 1 {
		t.Errorf("a day later = %v after %d version reads and %d user reads, want nil after 2 and 1",
			err, f.sent(ghesMetaRoute), f.sent(ghesUserRoute))
	}
}

// Case 1: a failed detection read holds the failure from Open, the row a
// second later sends nothing, and the row 10 minutes later reads again.
func TestAFailedDetectionHoldsTheRowTenMinutes(t *testing.T) {
	f := newGHESFake(t, ghesFailure, ghes39)
	clock := newVersionClock()
	c := ghesVersionClient(t, f, clock)
	if _, err := c.connectionCaps(t.Context()); err != nil {
		t.Fatalf("Setup: connectionCaps = %v", err)
	}
	clock.advance(time.Second)
	err := readAboveFloor(t.Context(), c)
	if e := errorOfAnswer(t, err); !e.Retryable || e.Evidence.Source != EvidenceMetadata || e.Evidence.Detail != versionFailedDetail {
		t.Errorf("at t+1s = %+v, want the held retryable failure with its evidence", e)
	}
	if f.sent(ghesMetaRoute) != 1 || f.sent(ghesUserRoute) != 0 {
		t.Errorf("at t+1s: %d version reads, %d user reads, want 1 and 0", f.sent(ghesMetaRoute), f.sent(ghesUserRoute))
	}
	clock.advance(versionHeldWindow - time.Second)
	if err := readAboveFloor(t.Context(), c); err != nil || f.sent(ghesMetaRoute) != 2 || f.sent(ghesUserRoute) != 1 {
		t.Errorf("at t+10m = %v after %d version reads and %d user reads, want nil after 2 and 1",
			err, f.sent(ghesMetaRoute), f.sent(ghesUserRoute))
	}
	if state := ghesState(c); state != VersionRead {
		t.Errorf("Caps().VersionState = %v, want read", state)
	}
}

// Cases 2 and 6: a detection read or a row's version read the reserve
// defers answers the deferral, holds nothing, and once the hold lifts the
// next row sends its own read.
func TestADeferredVersionReadHoldsNothing(t *testing.T) {
	for _, tc := range []struct {
		send func(context.Context, *githubClient) error
		name string
	}{
		{name: "detection", send: func(ctx context.Context, c *githubClient) error {
			_, err := c.connectionCaps(ctx)
			return errOf(err)
		}},
		{name: "row", send: func(ctx context.Context, c *githubClient) error {
			err := readAboveFloor(ctx, c)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGHESFake(t, ghes39)
			clock := newVersionClock()
			c := ghesVersionClient(t, f, clock)
			f.atReserve(clock.now().Add(time.Second))
			if _, err := c.whoami(t.Context()); err != nil {
				t.Fatalf("Setup: whoami = %v", err)
			}
			e := errorOfAnswer(t, tc.send(t.Context(), c))
			if e.Code != CodeReserveHeld || f.sent(ghesMetaRoute) != 0 {
				t.Errorf("at the reserve = %q after %d version reads, want %q after none", e.Code, f.sent(ghesMetaRoute), CodeReserveHeld)
			}
			if state := ghesState(c); state != VersionUnread {
				t.Errorf("Caps().VersionState = %v, want unread", state)
			}
			clock.advance(time.Second)
			if err := readAboveFloor(t.Context(), c); err != nil || f.sent(ghesMetaRoute) != 1 {
				t.Errorf("after the reset = %v after %d version reads, want its own read's answer after 1", err, f.sent(ghesMetaRoute))
			}
		})
	}
}

// Case 3: a day-old version is read again, and a failed refresh keeps it,
// the row answering from it inside the hold with no further read.
func TestARowRefreshesADayOldVersion(t *testing.T) {
	f := newGHESFake(t, ghes39, versionReply{body: `{"message":"Bad Gateway"}`, status: http.StatusBadGateway})
	clock := newVersionClock()
	c := ghesVersionClient(t, f, clock)
	if err := readAboveFloor(t.Context(), c); err != nil {
		t.Fatalf("Setup: readAboveFloor = %v", err)
	}
	for _, step := range []struct {
		name        string
		after       time.Duration
		meta, user  int
		wantedState VersionState
	}{
		{"failed_refresh", versionReadWindow, 2, 2, VersionFailed},
		{"inside_the_hold", time.Minute, 2, 3, VersionFailed},
	} {
		clock.advance(step.after)
		if err := readAboveFloor(t.Context(), c); err != nil {
			t.Errorf("%s: readAboveFloor = %v, want the held version's answer", step.name, err)
		}
		if f.sent(ghesMetaRoute) != step.meta || f.sent(ghesUserRoute) != step.user {
			t.Errorf("%s: %d version reads, %d user reads, want %d and %d", step.name, f.sent(ghesMetaRoute), f.sent(ghesUserRoute), step.meta, step.user)
		}
		if caps := (&Client{d: c}).Caps(); caps.Version != "3.9.0" || caps.VersionState != step.wantedState {
			t.Errorf("%s: Caps() = %q, %v, want 3.9.0, %v", step.name, caps.Version, caps.VersionState, step.wantedState)
		}
	}
}

// Case 4 on GHES: /meta refusing the credential holds the 401's mapping,
// answered with none of the row's own requests, its evidence needing a
// sign-in.
func TestARefusedVersionReadRefusesTheRow(t *testing.T) {
	f := newGHESFake(t, versionReply{body: `{"message":"Bad credentials"}`, status: http.StatusUnauthorized}, ghes39)
	clock := newVersionClock()
	c := ghesVersionClient(t, f, clock)
	for _, step := range []struct {
		name  string
		after time.Duration
		meta  int
	}{{"refused", 0, 1}, {"inside_the_window", versionHeldWindow - time.Second, 1}} {
		clock.advance(step.after)
		err := readAboveFloor(t.Context(), c)
		e := errorOfAnswer(t, err)
		if e.Kind != KindUnauthorized || e.Needs != nil || !slices.Equal(e.Evidence.Needs, []string{NeedSignIn}) ||
			e.Evidence.Source != EvidenceMetadata || e.Evidence.Detail != versionRefusedDetail {
			t.Errorf("%s: %v with needs %q and evidence %+v, want unauthorized, no needs, metadata evidence needing [%q]",
				step.name, e.Kind, e.Needs, e.Evidence, NeedSignIn)
		}
		if f.sent(ghesMetaRoute) != step.meta || f.sent(ghesUserRoute) != 0 {
			t.Errorf("%s: %d version reads, %d user reads, want %d and 0", step.name, f.sent(ghesMetaRoute), f.sent(ghesUserRoute), step.meta)
		}
		if state := ghesState(c); state != VersionRefused {
			t.Errorf("%s: Caps().VersionState = %v, want refused", step.name, state)
		}
	}
	clock.advance(time.Second)
	if err := readAboveFloor(t.Context(), c); err != nil || f.sent(ghesMetaRoute) != 2 {
		t.Errorf("after the window = %v after %d version reads, want nil after 2", err, f.sent(ghesMetaRoute))
	}
}

// Case 5: AttemptHook.Before refusing the version read answers the refusal
// unchanged and holds nothing.
func TestARefusedVersionAttemptHoldsNothing(t *testing.T) {
	f := newGHESFake(t, ghes39)
	refusal := errors.New("refused by the gate")
	var mu sync.Mutex
	refusing := true
	hook := WithAttemptHook(AttemptHook{Before: func(_ context.Context, a Attempt) error {
		mu.Lock()
		defer mu.Unlock()
		if refusing && a.Variant == spec.VersionRead {
			refusing = false
			return refusal
		}
		return nil
	}})
	c := ghesVersionClient(t, f, newVersionClock(), hook)
	err := readAboveFloor(t.Context(), c)
	if e := errorOfAnswer(t, err); e.Code != CodeAttemptRefused || !errors.Is(err, refusal) {
		t.Errorf("readAboveFloor = %v, want %q carrying the hook's refusal", err, CodeAttemptRefused)
	}
	if state := ghesState(c); state != VersionUnread || f.sent(ghesMetaRoute) != 0 {
		t.Errorf("Caps().VersionState = %v after %d version reads, want unread after none", state, f.sent(ghesMetaRoute))
	}
	if err := readAboveFloor(t.Context(), c); err != nil || f.sent(ghesMetaRoute) != 1 {
		t.Errorf("the next row = %v after %d version reads, want its own read's answer after 1", err, f.sent(ghesMetaRoute))
	}
}

// Case 7: a waiting row whose context ends answers it while the read goes
// on and is held; a sending row whose context ends leaves the waiter to send
// its own read.
func TestAWaitingRowAnswersItsOwnContext(t *testing.T) {
	t.Run("waiter_cancelled", func(t *testing.T) {
		release := make(chan struct{})
		f := newGHESFake(t, versionReply{body: ghes39.body, stall: release})
		c := ghesVersionClient(t, f, newVersionClock())
		sent := make(chan error, 1)
		go func() {
			err := readAboveFloor(t.Context(), c)
			sent <- err
		}()
		<-f.arrived
		ctx, cancel := context.WithCancel(t.Context())
		waiting := newJoinSignal(ctx)
		waited := make(chan error, 1)
		go func() {
			err := readAboveFloor(waiting, c)
			waited <- err
		}()
		<-waiting.joined
		cancel()
		if err := <-waited; !errors.Is(err, context.Canceled) {
			t.Errorf("waiter = %v, want context.Canceled", err)
		}
		close(release)
		if err := <-sent; err != nil {
			t.Errorf("sender = %v, want nil", err)
		}
		if state := ghesState(c); state != VersionRead || f.sent(ghesMetaRoute) != 1 {
			t.Errorf("Caps().VersionState = %v after %d version reads, want read after 1", state, f.sent(ghesMetaRoute))
		}
	})
	t.Run("sender_cancelled", func(t *testing.T) {
		f := newGHESFake(t, versionReply{body: ghes39.body, stall: make(chan struct{})}, ghes39)
		c := ghesVersionClient(t, f, newVersionClock())
		ctx, cancel := context.WithCancel(t.Context())
		sent := make(chan error, 1)
		go func() {
			err := readAboveFloor(ctx, c)
			sent <- err
		}()
		<-f.arrived
		waiting := newJoinSignal(t.Context())
		waited := make(chan error, 1)
		go func() {
			err := readAboveFloor(waiting, c)
			waited <- err
		}()
		<-waiting.joined
		cancel()
		if err := <-sent; !errors.Is(err, context.Canceled) {
			t.Errorf("sender = %v, want context.Canceled", err)
		}
		if err := <-waited; err != nil || f.sent(ghesMetaRoute) != 2 {
			t.Errorf("waiter = %v after %d version reads, want its own read's answer after 2", err, f.sent(ghesMetaRoute))
		}
	})
}

// Case 8: the sender's own context ending after the instance received the
// read holds nothing and starts no window, whatever came back.
func TestASendersEndedContextHoldsNothing(t *testing.T) {
	t.Run("deadline_before_the_answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := memGHESFake(t, versionReply{body: ghes39.body, stall: make(chan struct{})}, ghes39)
			c := ghesVersionClient(t, f, newVersionClock())
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			if err := readAboveFloor(ctx, c); !errors.Is(err, context.DeadlineExceeded) || f.sent(ghesMetaRoute) != 1 {
				t.Errorf("readAboveFloor = %v after %d version reads, want context.DeadlineExceeded after 1", err, f.sent(ghesMetaRoute))
			}
			if state := ghesState(c); state != VersionUnread {
				t.Errorf("Caps().VersionState = %v, want unread", state)
			}
			if err := readAboveFloor(t.Context(), c); err != nil || f.sent(ghesMetaRoute) != 2 {
				t.Errorf("the next row = %v after %d version reads, want its own read's answer after 2", err, f.sent(ghesMetaRoute))
			}
		})
	})
	t.Run("ended_after_the_answer", func(t *testing.T) {
		f := newGHESFake(t, versionReply{body: `{"installed_version":"3.8.0"}`}, ghes39)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		c := ghesVersionClient(t, f, newVersionClock())
		var once sync.Once
		read := c.versions.read
		c.versions.read = func(ctx context.Context) (versionAnswer, error) {
			got, err := read(ctx)
			once.Do(cancel)
			return got, err
		}
		if err := readAboveFloor(ctx, c); !errors.Is(err, context.Canceled) {
			t.Errorf("readAboveFloor = %v, want context.Canceled", err)
		}
		if caps := (&Client{d: c}).Caps(); caps.VersionState != VersionUnread || caps.Version != "" {
			t.Errorf("Caps() = %q, %v, want nothing held", caps.Version, caps.VersionState)
		}
		if err := readAboveFloor(t.Context(), c); err != nil || f.sent(ghesMetaRoute) != 2 {
			t.Errorf("the next row = %v after %d version reads, want its own read's answer after 2", err, f.sent(ghesMetaRoute))
		}
	})
}

// Case 9: a stalled instance spends the read's own bound, held failed as
// KindTransient and CodeUnreachable, the next row inside the window
// answering the same error with nothing sent.
func TestAStalledVersionReadIsHeldFailed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := memGHESFake(t, versionReply{body: ghes39.body, stall: make(chan struct{})})
		c := ghesVersionClient(t, f, newVersionClock(), WithOperationTimeout(50*time.Millisecond))
		first := readAboveFloor(t.Context(), c)
		second := readAboveFloor(t.Context(), c)
		for i, err := range []error{first, second} {
			e := errorOfAnswer(t, err)
			if e.Kind != KindTransient || e.Code != CodeUnreachable || !e.Retryable || errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("answer %d = %v (%v, %q, retryable %v), want KindTransient, %q, retryable, no sentinel", i, err, e.Kind, e.Code, e.Retryable, CodeUnreachable)
			}
			if want := "cannot reach the forge: the version read outlived its bound of 50ms"; e.Message != want {
				t.Errorf("answer %d message = %q, want %q", i, e.Message, want)
			}
		}
		if e1, e2 := errorOfAnswer(t, first), errorOfAnswer(t, second); e1.Message != e2.Message || e1.DiagID != e2.DiagID {
			t.Errorf("second answer = %q (%s), want the held %q (%s)", e2.Message, e2.DiagID, e1.Message, e1.DiagID)
		}
		if state := ghesState(c); state != VersionFailed || f.sent(ghesMetaRoute) != 1 || f.sent(ghesUserRoute) != 0 {
			t.Errorf("Caps().VersionState = %v after %d version reads and %d user reads, want failed after 1 and 0",
				state, f.sent(ghesMetaRoute), f.sent(ghesUserRoute))
		}
	})
}

// TestAHeldErrorIsACopy edits the first dependent row's held denial, its
// Error.Evidence.Needs, and reads the second row's: the held refusal is shared
// by every caller, so the second answer must be the held one.
func TestAHeldErrorIsACopy(t *testing.T) {
	f := newGHESFake(t, versionReply{body: `{"message":"Bad credentials"}`, status: http.StatusUnauthorized}, ghes39)
	c := ghesVersionClient(t, f, newVersionClock())
	err := readAboveFloor(t.Context(), c)
	first := errorOfAnswer(t, err)
	first.Evidence.Needs[0] = "edited"
	again := readAboveFloor(t.Context(), c)
	if next := errorOfAnswer(t, again); !slices.Equal(next.Evidence.Needs, []string{NeedSignIn}) {
		t.Errorf("the second row's Evidence.Needs = %q, want [%q]", next.Evidence.Needs, NeedSignIn)
	}
}
