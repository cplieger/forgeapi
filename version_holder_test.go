package forgeapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v4/internal/spec"
	"github.com/cplieger/forgeapi/v4/internal/transport"
)

// versionClock is a clock a test moves by hand.
type versionClock struct {
	t  time.Time
	mu sync.Mutex
}

func (c *versionClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *versionClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// versionReply is how the fake answers one version read.
type versionReply struct {
	body   string
	status int
	// stall holds the answer until it is closed or the request ends.
	stall chan struct{}
}

// versionFake answers each request on its version route from replies, in
// arrival order, the last reply again once they run out, and reports each
// arrival on arrived.
type versionFake struct {
	server  *httptest.Server
	arrived chan int
	route   string
	replies []versionReply
	reads   int
	mu      sync.Mutex
}

func newVersionFake(t *testing.T, route string, replies ...versionReply) *versionFake {
	t.Helper()
	f := &versionFake{route: route, replies: replies, arrived: make(chan int, 16)}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != f.route {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		f.mu.Lock()
		n := f.reads
		f.reads++
		reply := f.replies[min(n, len(f.replies)-1)]
		f.mu.Unlock()
		f.arrived <- n
		if reply.stall != nil {
			select {
			case <-reply.stall:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(gitlabHeaderMeta, `{"version":"1"}`)
		if reply.status != 0 {
			w.WriteHeader(reply.status)
		}
		if _, err := w.Write([]byte(reply.body)); err != nil {
			t.Logf("writing the version answer: %v", err)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *versionFake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

func versionOptions(f *versionFake, opts ...Option) []Option {
	return append([]Option{
		WithWireTransport(f.server.Client().Transport),
		WithPlaintextHTTP(true),
		WithPrivateAddresses(true),
		WithRetries(0),
	}, opts...)
}

func newVersionClock() *versionClock {
	return &versionClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

// gitlabVersionClient is a GitLab client over f on clock, its version unread.
func gitlabVersionClient(t *testing.T, f *versionFake, clock *versionClock, opts ...Option) *gitlabClient {
	t.Helper()
	c, err := gitlabOpen(&Connection{WebBaseURL: f.server.URL, Credential: gitlabTestCredential{}}, clock.now, versionOptions(f, opts...)...)
	if err != nil {
		t.Fatalf("Setup: gitlabOpen(%q): %v", f.server.URL, err)
	}
	t.Cleanup(c.core.Close)
	return c
}

const gitlabVersionRoute = "/api/v4/metadata"

// heldFailureOf is err as the held failure, failing the test on any other error.
func heldFailureOf(t *testing.T, err error) *transport.Failure {
	t.Helper()
	fe, ok := errors.AsType[*transport.Failure](err)
	if !ok {
		t.Fatalf("err = %v (%T), want a *transport.Failure", err, err)
	}
	return fe
}

func TestAReadVersionIsHeldForADay(t *testing.T) {
	f := newVersionFake(t, gitlabVersionRoute, versionReply{body: `{"version":"17.10.1-ee"}`})
	clock := newVersionClock()
	c := gitlabVersionClient(t, f, clock)
	for _, step := range []struct {
		name  string
		after time.Duration
		reads int
	}{{"first", 0, 1}, {"inside_the_day", 24*time.Hour - time.Second, 1}, {"after_the_day", time.Second, 2}} {
		clock.advance(step.after)
		_, version, err := c.versions.need(t.Context())
		if err != nil || version != "17.10.1-ee" {
			t.Errorf("%s: need = %q, %v, want 17.10.1-ee, nil", step.name, version, err)
		}
		if got := f.count(); got != step.reads {
			t.Errorf("%s: version reads = %d, want %d", step.name, got, step.reads)
		}
	}
	if version, state := c.versions.held(); version != "17.10.1-ee" || state != VersionRead {
		t.Errorf("held = %q, %v, want 17.10.1-ee, read", version, state)
	}
}

// Case 1: a failed read holds VersionFailed for 10 minutes, a dependent read
// inside them sending nothing and answering the held failure; a refused body
// is held not retryable, since the same body comes again.
func TestAFailedVersionReadIsHeldTenMinutes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		reply     versionReply
		code      string
		retryable bool
	}{
		{name: "unavailable", reply: versionReply{body: `{"message":"503"}`, status: http.StatusServiceUnavailable}, retryable: true},
		{name: "not_found", reply: versionReply{body: `{"message":"404"}`, status: http.StatusNotFound}, code: CodeRepoOrPRNotVisible, retryable: true},
		{name: "no_version", reply: versionReply{body: `{"revision":"abc"}`}, retryable: true},
		{name: "repeated_member", reply: versionReply{body: `{"version":"1.0.0","version":"2.0.0"}`}, code: CodeValidation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newVersionFake(t, gitlabVersionRoute, tc.reply, versionReply{body: `{"version":"17.11.0"}`})
			clock := newVersionClock()
			c := gitlabVersionClient(t, f, clock)
			_, _, first := c.versions.need(t.Context())
			clock.advance(time.Second)
			_, _, err := c.versions.need(t.Context())
			if got := f.count(); got != 1 {
				t.Errorf("version reads after the second need = %d, want 1", got)
			}
			for i, err := range []error{first, err} {
				fe := heldFailureOf(t, err)
				if fe.Code != tc.code || fe.Retryable != tc.retryable {
					t.Errorf("answer %d: code %q, retryable %v, want %q, %v", i, fe.Code, fe.Retryable, tc.code, tc.retryable)
				}
				if fe.Evidence.Source != string(EvidenceMetadata) || fe.Evidence.Detail.String() != versionFailedDetail || fe.Evidence.Needs != nil {
					t.Errorf("answer %d: evidence %+v, want metadata, %q, no needs", i, fe.Evidence, versionFailedDetail)
				}
			}
			if _, state := c.versions.held(); state != VersionFailed {
				t.Errorf("state = %v, want failed", state)
			}
			clock.advance(versionHeldWindow - time.Second)
			if _, version, err := c.versions.need(t.Context()); err != nil || version != "17.11.0" {
				t.Errorf("need after the window = %q, %v, want 17.11.0, nil", version, err)
			}
			if got := f.count(); got != 2 {
				t.Errorf("version reads after the window = %d, want 2", got)
			}
		})
	}
}

// Case 3: a refresh of a day-old version that fails keeps the version, and
// the failure beside it holds the next refresh for 10 minutes.
func TestAFailedRefreshKeepsTheHeldVersion(t *testing.T) {
	f := newVersionFake(t, gitlabVersionRoute, versionReply{body: `{"version":"17.10.1"}`})
	clock := newVersionClock()
	c := gitlabVersionClient(t, f, clock)
	if _, _, err := c.versions.need(t.Context()); err != nil {
		t.Fatalf("Setup: need = %v", err)
	}
	f.mu.Lock()
	f.replies = []versionReply{{body: `{"message":"502"}`, status: http.StatusBadGateway}, {body: `{"version":"17.11.0"}`}}
	f.reads = 0
	f.mu.Unlock()
	clock.advance(versionReadWindow)
	for _, step := range []struct {
		name    string
		after   time.Duration
		reads   int
		version string
		state   VersionState
	}{
		{"failed_refresh", 0, 1, "17.10.1", VersionFailed},
		{"inside_the_hold", versionHeldWindow - time.Second, 1, "17.10.1", VersionFailed},
		{"after_the_hold", time.Second, 2, "17.11.0", VersionRead},
	} {
		clock.advance(step.after)
		_, version, err := c.versions.need(t.Context())
		if err != nil || version != step.version {
			t.Errorf("%s: need = %q, %v, want %q, nil", step.name, version, err, step.version)
		}
		if got := f.count(); got != step.reads {
			t.Errorf("%s: refresh reads = %d, want %d", step.name, got, step.reads)
		}
		if held, state := c.versions.held(); held != step.version || state != step.state {
			t.Errorf("%s: held = %q, %v, want %q, %v", step.name, held, state, step.version, step.state)
		}
	}
}

// Case 4's base half: a refused read holds the denial with the needs the
// refusal named or, where it named none, the row's requirement in the form
// the refusal shows.
func TestARefusedVersionReadNamesWhatItNeeds(t *testing.T) {
	const (
		granular = `{"error":"insufficient_granular_scope","error_description":"Access denied."}`
		legacy   = `{"error":"insufficient_scope","error_description":"Insufficient scope."}`
		scoped   = `{"error":"insufficient_scope","scope":"read_api read_user"}`
	)
	for _, tc := range []struct {
		name          string
		reply         versionReply
		kind          ErrorKind
		errNeeds, evs []string
	}{
		{"unauthorized", versionReply{body: `{"message":"401 Unauthorized"}`, status: http.StatusUnauthorized}, KindUnauthorized, nil, []string{"read_api", "Metadata: Read"}},
		{"granular_unnamed", versionReply{body: granular, status: http.StatusForbidden}, KindForbidden, nil, []string{"Metadata: Read"}},
		{"legacy_unnamed", versionReply{body: legacy, status: http.StatusForbidden}, KindForbidden, nil, []string{"read_api"}},
		{"legacy_named", versionReply{body: scoped, status: http.StatusForbidden}, KindForbidden, []string{"read_api", "read_user"}, []string{"read_api", "read_user"}},
		{"plain_forbidden", versionReply{body: `{"message":"403 Forbidden"}`, status: http.StatusForbidden}, KindForbidden, nil, []string{"read_api", "Metadata: Read"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newVersionFake(t, gitlabVersionRoute, tc.reply)
			clock := newVersionClock()
			c := gitlabVersionClient(t, f, clock)
			_, _, err := c.versions.need(t.Context())
			e := errorOf(heldFailureOf(t, err), nil)
			if e.Kind != tc.kind || !slices.Equal(e.Needs, tc.errNeeds) {
				t.Errorf("Error = %v, %q, want %v, %q", e.Kind, e.Needs, tc.kind, tc.errNeeds)
			}
			if e.Evidence.Source != EvidenceMetadata || e.Evidence.Detail != versionRefusedDetail || !slices.Equal(e.Evidence.Needs, tc.evs) {
				t.Errorf("Error.Evidence = %+v, want metadata, %q, %q", e.Evidence, versionRefusedDetail, tc.evs)
			}
			if _, state := c.versions.held(); state != VersionRefused {
				t.Errorf("state = %v, want refused", state)
			}
			clock.advance(versionHeldWindow - time.Second)
			if _, _, again := c.versions.need(t.Context()); errorOf(heldFailureOf(t, again), nil).Kind != tc.kind || f.count() != 1 {
				t.Errorf("need inside the window = %v after %d reads, want the held denial after 1", again, f.count())
			}
			clock.advance(time.Second)
			if _, _, _ = c.versions.need(t.Context()); f.count() != 2 {
				t.Errorf("version reads after the window = %d, want 2", f.count())
			}
		})
	}
}

// On GHES and the Gitea family a refusal names nothing, so a refused read
// needs a credential the instance accepts.
func TestARefusedVersionReadNeedsASignInOffGitLab(t *testing.T) {
	unauthorized := versionReply{body: `{"message":"Bad credentials"}`, status: http.StatusUnauthorized}
	for _, tc := range []struct {
		open  func(*Connection, func() time.Time, ...Option) (*versionHolder, error)
		name  string
		route string
	}{
		{name: "ghes", route: "/api/v3/meta", open: func(conn *Connection, now func() time.Time, opts ...Option) (*versionHolder, error) {
			c, err := githubOpen(conn, now, opts...)
			if err != nil {
				return nil, err
			}
			return c.versions, nil
		}},
		{name: "gitea", route: "/api/v1/version", open: func(conn *Connection, now func() time.Time, opts ...Option) (*versionHolder, error) {
			c, err := giteaOpen(conn, now, opts...)
			if err != nil {
				return nil, err
			}
			return c.versions, nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newVersionFake(t, tc.route, unauthorized)
			h, err := tc.open(&Connection{WebBaseURL: f.server.URL, Credential: gitlabTestCredential{}}, newVersionClock().now, versionOptions(f)...)
			if err != nil {
				t.Fatalf("Setup: open: %v", err)
			}
			t.Cleanup(h.conn.Close)
			_, _, err = h.need(t.Context())
			e := errorOf(heldFailureOf(t, err), nil)
			if e.Kind != KindUnauthorized || !slices.Equal(e.Evidence.Needs, []string{NeedSignIn}) {
				t.Errorf("Error = %v with evidence needs %q, want unauthorized, [%q]", e.Kind, e.Evidence.Needs, NeedSignIn)
			}
		})
	}
}

// Cases 5 and 6 and the limit answer: a read that reached nothing, or met a
// limit, answers its sender unchanged and holds nothing, so the next sends
// its own.
func TestAVersionReadNotAttemptedHoldsNothing(t *testing.T) {
	refuse := errors.New("refused by the gate")
	for _, tc := range []struct {
		name  string
		reply versionReply
		hook  bool
		code  string
		kind  ErrorKind
	}{
		{name: "hook_refusal", reply: versionReply{body: `{"version":"17.11.0"}`}, hook: true, code: CodeAttemptRefused, kind: KindUnknown},
		{name: "limit_answer", reply: versionReply{body: `{"message":"Retry later"}`, status: http.StatusTooManyRequests}, kind: KindRateLimited},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newVersionFake(t, gitlabVersionRoute, tc.reply, versionReply{body: `{"version":"17.11.0"}`})
			var gate sync.Mutex
			refusing := tc.hook
			hook := WithAttemptHook(AttemptHook{Before: func(context.Context, Attempt) error {
				gate.Lock()
				defer gate.Unlock()
				if refusing {
					refusing = false
					return refuse
				}
				return nil
			}})
			c := gitlabVersionClient(t, f, newVersionClock(), hook)
			_, _, err := c.versions.need(t.Context())
			fe := heldFailureOf(t, err)
			if fe.Code != tc.code || ErrorKind(fe.Kind) != tc.kind {
				t.Errorf("need = %q, %v, want %q, %v", fe.Code, fe.Kind, tc.code, tc.kind)
			}
			if _, state := c.versions.held(); state != VersionUnread {
				t.Errorf("state = %v, want unread", state)
			}
			if _, version, err := c.versions.need(t.Context()); err != nil || version != "17.11.0" {
				t.Errorf("the next need = %q, %v, want its own read's 17.11.0", version, err)
			}
		})
	}
}

// A read that failed before anything was written is not attempted; one whose
// connection broke after the request was written is failed.
func TestAVersionReadSentAndBrokenIsFailed(t *testing.T) {
	t.Run("dial_refused", func(t *testing.T) {
		f := newVersionFake(t, gitlabVersionRoute, versionReply{body: `{}`})
		c := gitlabVersionClient(t, f, newVersionClock())
		f.server.Close()
		_, _, err := c.versions.need(t.Context())
		if fe := heldFailureOf(t, err); fe.Code != CodeUnreachable || fe.Wrote {
			t.Errorf("need = %q, wrote %v, want %q unwritten", fe.Code, fe.Wrote, CodeUnreachable)
		}
		if _, state := c.versions.held(); state != VersionUnread {
			t.Errorf("state = %v, want unread", state)
		}
	})
	t.Run("broken_after_sending", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Errorf("Setup: Hijack: %v", err)
				return
			}
			if err := conn.Close(); err != nil {
				t.Errorf("Setup: closing: %v", err)
			}
		}))
		t.Cleanup(server.Close)
		f := &versionFake{server: server}
		c := gitlabVersionClient(t, f, newVersionClock())
		_, _, err := c.versions.need(t.Context())
		if fe := heldFailureOf(t, err); !fe.Retryable || fe.Evidence.Detail.String() != versionFailedDetail {
			t.Errorf("need = %+v, want the held retryable failure", fe)
		}
		if _, state := c.versions.held(); state != VersionFailed {
			t.Errorf("state = %v, want failed", state)
		}
	})
}

// Case 7: a waiter whose own context ends answers it while the read goes on
// and is held; a sender whose context ends leaves the next waiter to send
// its own read.
func TestAVersionWaiterAnswersItsOwnContext(t *testing.T) {
	t.Run("waiter_cancelled", func(t *testing.T) {
		release := make(chan struct{})
		f := newVersionFake(t, gitlabVersionRoute, versionReply{body: `{"version":"17.11.0"}`, stall: release})
		c := gitlabVersionClient(t, f, newVersionClock())
		sent := make(chan error, 1)
		go func() {
			_, _, err := c.versions.need(t.Context())
			sent <- err
		}()
		<-f.arrived
		ctx, cancel := context.WithCancel(t.Context())
		waiting := newJoinSignal(ctx)
		waited := make(chan error, 1)
		go func() {
			_, _, err := c.versions.need(waiting)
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
		if version, state := c.versions.held(); version != "17.11.0" || state != VersionRead || f.count() != 1 {
			t.Errorf("held = %q, %v after %d reads, want 17.11.0, read after 1", version, state, f.count())
		}
	})
	t.Run("sender_cancelled", func(t *testing.T) {
		f := newVersionFake(t, gitlabVersionRoute,
			versionReply{body: `{"version":"17.10.0"}`, stall: make(chan struct{})},
			versionReply{body: `{"version":"17.11.0"}`})
		c := gitlabVersionClient(t, f, newVersionClock())
		ctx, cancel := context.WithCancel(t.Context())
		sent := make(chan error, 1)
		go func() {
			_, _, err := c.versions.need(ctx)
			sent <- err
		}()
		<-f.arrived
		waiting := newJoinSignal(t.Context())
		waited := make(chan string, 1)
		go func() {
			_, version, err := c.versions.need(waiting)
			if err != nil {
				t.Errorf("waiter = %v, want nil", err)
			}
			waited <- version
		}()
		<-waiting.joined
		cancel()
		if err := <-sent; !errors.Is(err, context.Canceled) {
			t.Errorf("sender = %v, want context.Canceled", err)
		}
		if version := <-waited; version != "17.11.0" || f.count() != 2 {
			t.Errorf("waiter = %q after %d reads, want its own read's 17.11.0 after 2", version, f.count())
		}
	})
}

// joinSignal is a context that reports the first wait on its Done, which a
// version waiter makes only once it has joined the read in flight.
type joinSignal struct {
	context.Context
	joined chan struct{}
	once   sync.Once
}

func newJoinSignal(ctx context.Context) *joinSignal {
	return &joinSignal{Context: ctx, joined: make(chan struct{})}
}

func (j *joinSignal) Done() <-chan struct{} {
	j.once.Do(func() { close(j.joined) })
	return j.Context.Done()
}

// Case 8: a sender's own deadline ending after the read was sent holds
// nothing. Case 9: the read's own bound expiring with the sender live is held
// failed, KindTransient and CodeUnreachable, never a context sentinel.
func TestAVersionReadsBoundIsItsOwn(t *testing.T) {
	t.Run("sender_deadline", func(t *testing.T) {
		f := newVersionFake(t, gitlabVersionRoute,
			versionReply{body: `{"version":"17.10.0"}`, stall: make(chan struct{})},
			versionReply{body: `{"version":"17.11.0"}`})
		c := gitlabVersionClient(t, f, newVersionClock())
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		if _, _, err := c.versions.need(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("need = %v, want context.DeadlineExceeded", err)
		}
		if _, state := c.versions.held(); state != VersionUnread {
			t.Errorf("state = %v, want unread", state)
		}
		if _, version, err := c.versions.need(t.Context()); err != nil || version != "17.11.0" {
			t.Errorf("the next need = %q, %v, want 17.11.0", version, err)
		}
	})
	t.Run("stalled_instance", func(t *testing.T) {
		f := newVersionFake(t, gitlabVersionRoute, versionReply{body: `{"version":"17.10.0"}`, stall: make(chan struct{})})
		c := gitlabVersionClient(t, f, newVersionClock(), WithOperationTimeout(50*time.Millisecond))
		_, _, first := c.versions.need(t.Context())
		_, _, second := c.versions.need(t.Context())
		for i, err := range []error{first, second} {
			e := errorOf(heldFailureOf(t, err), nil)
			if e.Kind != KindTransient || e.Code != CodeUnreachable || !e.Retryable || errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("answer %d = %v (%v, %q, retryable %v), want KindTransient, %q, retryable, no sentinel", i, err, e.Kind, e.Code, e.Retryable, CodeUnreachable)
			}
		}
		if _, state := c.versions.held(); state != VersionFailed || f.count() != 1 {
			t.Errorf("state = %v after %d reads, want failed after 1", state, f.count())
		}
	})
}

// A read and a write's preflight overlapping each send their own row's read,
// each answers its own, and the held version is the later-admitted flight's
// whichever answer lands first.
func TestTheHeldVersionIsTheLaterAdmittedFlights(t *testing.T) {
	for _, tc := range []struct {
		name           string
		preflightFirst bool
		releaseFirst   int
	}{
		{"preflight_admitted_first_answered_last", true, 1},
		{"preflight_admitted_first_answered_first", true, 0},
		{"read_admitted_first_answered_last", false, 1},
		{"read_admitted_first_answered_first", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stalls := []chan struct{}{make(chan struct{}), make(chan struct{})}
			f := newVersionFake(t, gitlabVersionRoute,
				versionReply{body: `{"version":"17.10.0"}`, stall: stalls[0]},
				versionReply{body: `{"version":"17.11.0"}`, stall: stalls[1]})
			var variants []string
			var mu sync.Mutex
			hook := WithAttemptHook(AttemptHook{Before: func(_ context.Context, a Attempt) error {
				mu.Lock()
				defer mu.Unlock()
				variants = append(variants, a.Variant)
				return nil
			}})
			c := gitlabVersionClient(t, f, newVersionClock(), hook)
			type got struct {
				version string
				err     error
			}
			answers := make([]chan got, 2)
			start := func(i int, preflight bool) {
				answers[i] = make(chan got, 1)
				go func() {
					ask := c.versions.need
					if preflight {
						ask = c.versions.fresh
					}
					_, version, err := ask(t.Context())
					answers[i] <- got{version, err}
				}()
				<-f.arrived
			}
			start(0, tc.preflightFirst)
			start(1, !tc.preflightFirst)
			close(stalls[tc.releaseFirst])
			first := <-answers[tc.releaseFirst]
			close(stalls[1-tc.releaseFirst])
			second := <-answers[1-tc.releaseFirst]
			byArrival := []got{first, second}
			if tc.releaseFirst == 1 {
				byArrival = []got{second, first}
			}
			for i, want := range []string{"17.10.0", "17.11.0"} {
				if byArrival[i].version != want || byArrival[i].err != nil {
					t.Errorf("flight %d = %q, %v, want its own answer %q", i, byArrival[i].version, byArrival[i].err, want)
				}
			}
			if version, _ := c.versions.held(); version != "17.11.0" {
				t.Errorf("held = %q, want the later-admitted flight's 17.11.0", version)
			}
			want := []string{spec.VersionPreflight, spec.VersionRead}
			if !tc.preflightFirst {
				want = []string{spec.VersionRead, spec.VersionPreflight}
			}
			if !slices.Equal(variants, want) {
				t.Errorf("variants sent = %q, want %q", variants, want)
			}
		})
	}
}

// A write's fresh read never answers from a held version.
func TestAWriteReadsTheVersionFresh(t *testing.T) {
	f := newVersionFake(t, gitlabVersionRoute, versionReply{body: `{"version":"17.10.0"}`}, versionReply{body: `{"version":"17.11.0"}`})
	c := gitlabVersionClient(t, f, newVersionClock())
	if _, _, err := c.versions.need(t.Context()); err != nil {
		t.Fatalf("Setup: need = %v", err)
	}
	if _, version, err := c.versions.fresh(t.Context()); err != nil || version != "17.11.0" || f.count() != 2 {
		t.Errorf("fresh = %q, %v after %d reads, want its own read's 17.11.0 after 2", version, err, f.count())
	}
}

// Every held failure answered is a copy: a caller editing its slices changes
// nothing the next caller reads.
func TestAHeldVersionFailureIsACopy(t *testing.T) {
	f := newVersionFake(t, gitlabVersionRoute, versionReply{body: `{"error":"insufficient_scope","scope":"read_api"}`, status: http.StatusForbidden})
	c := gitlabVersionClient(t, f, newVersionClock())
	_, _, err := c.versions.need(t.Context())
	fe := heldFailureOf(t, err)
	fe.Needs[0], fe.Evidence.Needs[0] = transport.Own("edited"), transport.Own("edited")
	_, _, again := c.versions.need(t.Context())
	next := heldFailureOf(t, again)
	if next.Needs[0].String() != "read_api" || next.Evidence.Needs[0].String() != "read_api" {
		t.Errorf("next answer needs %q, evidence %q, want read_api in both", next.Needs, next.Evidence.Needs)
	}
}

// Open's detection read publishes into the holder, so its window starts at
// Open: a failed detection answers a dependent read with nothing sent.
func TestDetectionPublishesIntoTheHolder(t *testing.T) {
	f := newVersionFake(t, gitlabVersionRoute, versionReply{body: `{"message":"503"}`, status: http.StatusServiceUnavailable})
	clock := newVersionClock()
	c := gitlabVersionClient(t, f, clock)
	if _, err := c.connectionCaps(t.Context()); err != nil {
		t.Fatalf("Setup: connectionCaps = %v", err)
	}
	clock.advance(time.Second)
	_, _, err := c.versions.need(t.Context())
	if fe := heldFailureOf(t, err); !fe.Retryable || f.count() != 1 {
		t.Errorf("need = %v after %d reads, want the held failure after the detection read alone", err, f.count())
	}
}

// A write's fresh read joins a preflight in flight on the same client and
// takes its answer, so two overlapping writes send one read.
func TestOverlappingPreflightsShareOneRead(t *testing.T) {
	release := make(chan struct{})
	f := newVersionFake(t, gitlabVersionRoute, versionReply{body: `{"version":"17.11.0"}`, stall: release})
	c := gitlabVersionClient(t, f, newVersionClock())
	answers := make(chan string, 2)
	ask := func(ctx context.Context) {
		_, version, err := c.versions.fresh(ctx)
		if err != nil {
			t.Errorf("fresh = %v, want nil", err)
		}
		answers <- version
	}
	go ask(t.Context())
	<-f.arrived
	joining := newJoinSignal(t.Context())
	go ask(joining)
	<-joining.joined
	close(release)
	for range 2 {
		if version := <-answers; version != "17.11.0" {
			t.Errorf("fresh = %q, want the shared read's 17.11.0", version)
		}
	}
	if got := f.count(); got != 1 {
		t.Errorf("version reads = %d, want 1", got)
	}
}
