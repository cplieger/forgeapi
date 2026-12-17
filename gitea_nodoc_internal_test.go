package forgeapi

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"
)

// A connection holding no version reads it once, and where that read fails
// answers the lock and the re-run unknown and refuses both before any write,
// with no API document read.
func TestAGiteaFamilyWithNoVersionRefusesTheLockAndTheRerun(t *testing.T) {
	h := giteaNewAnsweringHarness(t, http.StatusNotFound, nil, `{"message":"Not Found"}`)
	h.driver.mu.Lock()
	h.driver.forgejo, h.driver.product = true, ProductForgejo
	h.driver.mu.Unlock()
	if version, _ := h.driver.versions.held(); version != "" {
		t.Fatalf("Setup: the connection holds version %q, want none", version)
	}
	unread := h.client.Caps()
	for _, capability := range []ConnectionCap{CapLockIssues, CapRerunChecks} {
		if s, ev := unread.Support(capability); s != SupportUnknown || ev.Source != EvidenceDefault {
			t.Errorf("Caps()[%s] before any read = %v, %+v, want unknown by default", capability, s, ev)
		}
	}
	if scope, _ := unread.RerunScope(); scope != RerunScopeUnknown || len(h.instance.arrived()) != 0 {
		t.Errorf("Caps().RerunScope before any read = %v after %v, want unknown with nothing sent", scope, h.instance.arrived())
	}
	writes := map[ConnectionCap]error{
		CapLockIssues:  h.client.LockIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7}, IssueLock{Reason: LockResolved}),
		CapRerunChecks: h.client.RerunFailedRun(t.Context(), giteaTestRef(), RunRef{ID: 5}),
	}
	for capability, err := range writes {
		fe, ok := errors.AsType[*Error](err)
		if !ok || fe.Code != CodeCapabilityUnsupported || fe.Capability != capability {
			t.Errorf("the %s write = %v, want %s on it", capability, err, CodeCapabilityUnsupported)
		}
		if s, ev := h.client.Caps().Support(capability); s != SupportUnknown {
			t.Errorf("Caps()[%s] = %v, %+v, want unknown", capability, s, ev)
		}
	}
	if sent := h.instance.arrived(); !slices.Equal(sent, []string{giteaVersionRoute}) {
		t.Errorf("the writes sent %v, want the version read alone", sent)
	}
}

// noDocInstance is a Forgejo serving no API document: its version route
// answers versions in arrival order, the last one again once they run out,
// and every other route answers what routes holds for it, 404 where none.
// A version reply with a stall answers nothing until its request ends.
type noDocInstance struct {
	versions []versionReply
	routes   map[string]versionReply
	reads    int
	mu       sync.Mutex
}

func (n *noDocInstance) harness(t *testing.T, clock func() time.Time, opts ...Option) *giteaHarness {
	t.Helper()
	in := giteaNewInstance()
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route := r.Method + " " + r.URL.EscapedPath()
		in.mu.Lock()
		in.requests = append(in.requests, route)
		in.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		reply, ok := n.routes[route]
		switch {
		case route == "GET /api/v1/version":
			n.mu.Lock()
			reply = n.versions[min(n.reads, len(n.versions)-1)]
			n.reads++
			n.mu.Unlock()
			if reply.stall != nil {
				<-r.Context().Done()
				return
			}
		case !ok:
			reply = versionReply{body: `{"message":"Not Found"}`, status: http.StatusNotFound}
		}
		if reply.status != 0 {
			w.WriteHeader(reply.status)
		}
		if _, err := w.Write([]byte(reply.body)); err != nil {
			t.Errorf("Setup: writing the answer to %s: %v", route, err)
		}
	}))
	t.Cleanup(in.server.Close)
	h := giteaNewHarnessOver(t, in, clock, append([]Option{WithRetries(0)}, opts...)...)
	h.driver.mu.Lock()
	h.driver.forgejo, h.driver.product = true, ProductForgejo
	h.driver.mu.Unlock()
	return h
}

const noDocLockRoute = "PUT /api/v1/repos/" + giteaTestSelector + "/issues/7/lock"

const noDocSettingsRoute = "GET /api/v1/settings/api"

// The version the lock and Caps answer from is the holder's: a failed
// refresh keeps the version held, and a later read replaces it, so an
// instance upgraded past the floor is served, on a pinned connection and on
// one Open's walk set up alike.
func TestAGiteaFamilyFollowsTheVersionAcrossRefreshes(t *testing.T) {
	for _, opened := range []bool{false, true} {
		t.Run(map[bool]string{false: "pinned", true: "opened"}[opened], func(t *testing.T) {
			clock := newVersionClock()
			n := &noDocInstance{
				versions: []versionReply{
					{body: `{"version":"16.0.5+gitea-1.22.0"}`},
					{body: `{"message":"Bad Gateway"}`, status: http.StatusBadGateway},
					{body: `{"version":"17.0.0+gitea-1.22.0"}`},
				},
				routes: map[string]versionReply{
					noDocLockRoute:     {status: http.StatusNoContent},
					noDocSettingsRoute: {body: `{"max_response_items":50}`},
				},
			}
			h := n.harness(t, clock.now)
			if opened {
				if _, err := h.driver.connectionCaps(t.Context()); err != nil {
					t.Fatalf("Setup: connectionCaps = %v", err)
				}
			}
			for _, step := range []struct {
				name    string
				after   time.Duration
				version string
				state   VersionState
				lock    Support
			}{
				{"first_read", 0, "16.0.5+gitea-1.22.0", VersionRead, SupportNo},
				{"failed_refresh", versionReadWindow, "16.0.5+gitea-1.22.0", VersionFailed, SupportNo},
				{"upgraded", versionHeldWindow, "17.0.0+gitea-1.22.0", VersionRead, SupportYes},
			} {
				clock.advance(step.after)
				before := len(h.instance.arrived())
				err := h.client.LockIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7}, IssueLock{Reason: LockResolved})
				wrote := slices.Contains(h.instance.arrived()[before:], noDocLockRoute)
				if step.lock == SupportYes {
					if err != nil || !wrote {
						t.Errorf("%s: LockIssue = %v, wrote %t, want nil after its write", step.name, err, wrote)
					}
				} else if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeCapabilityUnsupported || wrote {
					t.Errorf("%s: LockIssue = %v, wrote %t, want %s with no write", step.name, err, wrote, CodeCapabilityUnsupported)
				}
				if version, state := h.driver.versions.held(); version != step.version || state != step.state {
					t.Errorf("%s: held = %q, %v, want %q, %v", step.name, version, state, step.version, step.state)
				}
				for _, capability := range []ConnectionCap{CapLockIssues, CapRerunChecks} {
					if s, ev := h.client.Caps().Support(capability); s != step.lock || ev.Source != EvidenceVersion {
						t.Errorf("%s: Caps()[%s] = %v, %+v, want %v from the version", step.name, capability, s, ev, step.lock)
					}
				}
			}
			if n.reads != 3 {
				t.Errorf("the version was read %d times, want 3", n.reads)
			}
		})
	}
}

// A refresh that ends in an error the holder does not hold (a throttle)
// returns that error from the lock with no write, whether the stale state
// beside it held a version or only a failure, and never refuses the lock as
// unsupported.
func TestAGiteaFamilyReturnsAnUnheldRefreshError(t *testing.T) {
	badGateway := versionReply{body: `{"message":"Bad Gateway"}`, status: http.StatusBadGateway}
	throttled := versionReply{body: `{"message":"Too Many Requests"}`, status: http.StatusTooManyRequests}
	for _, tc := range []struct {
		name     string
		versions []versionReply
		// setup is the clock's advance before each lock that reads the
		// version ahead of the one under test.
		setup   []time.Duration
		version string
		lock    Support
	}{
		{"failure_held", []versionReply{badGateway, throttled}, []time.Duration{0}, "", SupportUnknown},
		{"version_held", []versionReply{{body: `{"version":"17.0.0+gitea-1.22.0"}`}, badGateway, throttled}, []time.Duration{0, versionReadWindow}, "17.0.0+gitea-1.22.0", SupportYes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := newVersionClock()
			n := &noDocInstance{versions: tc.versions, routes: map[string]versionReply{noDocLockRoute: {status: http.StatusNoContent}}}
			h := n.harness(t, clock.now)
			lock := func() error {
				return h.client.LockIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7}, IssueLock{Reason: LockResolved})
			}
			for _, after := range tc.setup {
				clock.advance(after)
				_ = lock()
			}
			if version, state := h.driver.versions.held(); version != tc.version || state != VersionFailed {
				t.Fatalf("Setup: held = %q, %v, want %q beside a failed read", version, state, tc.version)
			}
			clock.advance(versionHeldWindow)
			before := len(h.instance.arrived())
			err := lock()
			fe, ok := errors.AsType[*Error](err)
			if !ok || fe.Kind != KindRateLimited || fe.Code == CodeCapabilityUnsupported {
				t.Errorf("LockIssue = %v, want the version read's %s", err, KindRateLimited)
			}
			if sent := h.instance.arrived()[before:]; !slices.Equal(sent, []string{"GET /api/v1/version"}) {
				t.Errorf("LockIssue sent %v, want the version read alone", sent)
			}
			if s, ev := h.client.Caps().Support(CapLockIssues); s != tc.lock {
				t.Errorf("Caps()[%s] = %v, %+v, want %v", CapLockIssues, s, ev, tc.lock)
			}
		})
	}
}

// A day-old refresh that stalls to its own bound spends that bound alone:
// the lock is then sent from the version held before it, under a bound of
// its own.
func TestAGiteaFamilySendsTheWriteAfterAStalledRefresh(t *testing.T) {
	const bound = 200 * time.Millisecond
	clock := newVersionClock()
	n := &noDocInstance{
		versions: []versionReply{{body: `{"version":"17.0.0+gitea-1.22.0"}`}, {stall: make(chan struct{})}},
		routes:   map[string]versionReply{noDocLockRoute: {status: http.StatusNoContent}},
	}
	h := n.harness(t, clock.now, WithOperationTimeout(bound), WithMutationInterval(0))
	lock := func() error {
		return h.client.LockIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7}, IssueLock{Reason: LockResolved})
	}
	if err := lock(); err != nil {
		t.Fatalf("Setup: the first LockIssue = %v", err)
	}
	clock.advance(versionReadWindow)
	before := len(h.instance.arrived())
	if err := lock(); err != nil {
		t.Errorf("LockIssue after a stalled refresh = %v, want nil", err)
	}
	if sent := h.instance.arrived()[before:]; !slices.Equal(sent, []string{"GET /api/v1/version", noDocLockRoute}) {
		t.Errorf("LockIssue sent %v, want the stalled version read and one lock", sent)
	}
	if version, state := h.driver.versions.held(); version != "17.0.0+gitea-1.22.0" || state != VersionFailed {
		t.Errorf("held = %q, %v, want the version kept beside the failed read", version, state)
	}
}

// A write the held version answers served, on an instance whose route
// answers 404, returns that 404 as the instance's own refusal: one write
// sent, no capability refusal and no second attempt.
func TestAGiteaFamilyWriteServedByTheVersionReturnsTheRoutes404(t *testing.T) {
	n := &noDocInstance{
		versions: []versionReply{{body: `{"version":"17.0.0+gitea-1.22.0"}`}},
		routes:   map[string]versionReply{"GET /api/v1/repos/" + giteaTestSelector + "/actions/runs/5": {body: `{"id":5,"status":"failure"}`}},
	}
	h := n.harness(t, time.Now)
	rerunRoute := "POST /api/v1/repos/" + giteaTestSelector + "/actions/runs/5/rerun"
	for _, tc := range []struct {
		name, route string
		write       func() error
	}{
		{"LockIssue", noDocLockRoute, func() error {
			return h.client.LockIssue(t.Context(), giteaTestRef(), IssueRef{Number: 7}, IssueLock{Reason: LockResolved})
		}},
		{"RerunFailedRun", rerunRoute, func() error { return h.client.RerunFailedRun(t.Context(), giteaTestRef(), RunRef{ID: 5}) }},
	} {
		before := len(h.instance.arrived())
		err := tc.write()
		fe, ok := errors.AsType[*Error](err)
		if !ok || fe.Status != http.StatusNotFound || fe.Code == CodeCapabilityUnsupported {
			t.Errorf("%s = %v, want the route's 404", tc.name, err)
		}
		writes := 0
		for _, route := range h.instance.arrived()[before:] {
			if route == tc.route {
				writes++
			}
		}
		if writes != 1 {
			t.Errorf("%s sent %v, want one %s", tc.name, h.instance.arrived()[before:], tc.route)
		}
	}
}
