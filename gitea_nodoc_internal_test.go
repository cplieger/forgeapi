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
// answers the re-run unknown and refuses it before any write, with no API
// document read.
func TestAGiteaFamilyWithNoVersionRefusesTheRerun(t *testing.T) {
	h := giteaNewAnsweringHarness(t, http.StatusNotFound, nil, `{"message":"Not Found"}`)
	h.named(true)
	if version, _ := h.driver.versions.held(); version != "" {
		t.Fatalf("Setup: the connection holds version %q, want none", version)
	}
	unread := h.client.Caps()
	if s, ev := unread.Support(CapRerunChecks); s != SupportUnknown || ev.Source != EvidenceDefault {
		t.Errorf("Caps()[%s] before any read = %v, %+v, want unknown by default", CapRerunChecks, s, ev)
	}
	if scope, _ := unread.RerunScope(); scope != RerunScopeUnknown || len(h.instance.arrived()) != 0 {
		t.Errorf("Caps().RerunScope before any read = %v after %v, want unknown with nothing sent", scope, h.instance.arrived())
	}
	for range 2 {
		err := h.client.RerunFailedRun(t.Context(), giteaTestRef(), RunRef{ID: 5})
		if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeCapabilityUnsupported || fe.Capability != CapRerunChecks {
			t.Errorf("RerunFailedRun = %v, want %s on %s", err, CodeCapabilityUnsupported, CapRerunChecks)
		}
		if s, ev := h.client.Caps().Support(CapRerunChecks); s != SupportUnknown {
			t.Errorf("Caps()[%s] = %v, %+v, want unknown", CapRerunChecks, s, ev)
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
	h.named(true)
	return h
}

// The routes of a Forgejo re-run: the run's read, then the whole run's re-run.
const (
	noDocRunRoute   = "GET /api/v1/repos/" + giteaTestSelector + "/actions/runs/5"
	noDocRerunRoute = "POST /api/v1/repos/" + giteaTestSelector + "/actions/runs/5/rerun"
)

// noDocFailedRun is noDocRunRoute's answer.
const noDocFailedRun = `{"id":5,"status":"failure"}`

const noDocSettingsRoute = "GET /api/v1/settings/api"

// The version the re-run and Caps answer from is the holder's: a failed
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
					noDocRunRoute:      {body: noDocFailedRun},
					noDocRerunRoute:    {status: http.StatusNoContent},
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
				rerun   Support
			}{
				{"first_read", 0, "16.0.5+gitea-1.22.0", VersionRead, SupportNo},
				{"failed_refresh", versionReadWindow, "16.0.5+gitea-1.22.0", VersionFailed, SupportNo},
				{"upgraded", versionHeldWindow, "17.0.0+gitea-1.22.0", VersionRead, SupportYes},
			} {
				clock.advance(step.after)
				before := len(h.instance.arrived())
				err := h.client.RerunFailedRun(t.Context(), giteaTestRef(), RunRef{ID: 5})
				wrote := slices.Contains(h.instance.arrived()[before:], noDocRerunRoute)
				if step.rerun == SupportYes {
					if err != nil || !wrote {
						t.Errorf("%s: RerunFailedRun = %v, wrote %t, want nil after its write", step.name, err, wrote)
					}
				} else if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeCapabilityUnsupported || wrote {
					t.Errorf("%s: RerunFailedRun = %v, wrote %t, want %s with no write", step.name, err, wrote, CodeCapabilityUnsupported)
				}
				if version, state := h.driver.versions.held(); version != step.version || state != step.state {
					t.Errorf("%s: held = %q, %v, want %q, %v", step.name, version, state, step.version, step.state)
				}
				if s, ev := h.client.Caps().Support(CapRerunChecks); s != step.rerun || ev.Source != EvidenceVersion {
					t.Errorf("%s: Caps()[%s] = %v, %+v, want %v from the version", step.name, CapRerunChecks, s, ev, step.rerun)
				}
			}
			if n.reads != 3 {
				t.Errorf("the version was read %d times, want 3", n.reads)
			}
		})
	}
}

// A refresh that ends in an error the holder does not hold (a throttle)
// returns that error from the re-run with no write, whether the stale state
// beside it held a version or only a failure, and never refuses the re-run
// as unsupported.
func TestAGiteaFamilyReturnsAnUnheldRefreshError(t *testing.T) {
	badGateway := versionReply{body: `{"message":"Bad Gateway"}`, status: http.StatusBadGateway}
	throttled := versionReply{body: `{"message":"Too Many Requests"}`, status: http.StatusTooManyRequests}
	for _, tc := range []struct {
		name     string
		versions []versionReply
		// setup is the clock's advance before each re-run that reads the
		// version ahead of the one under test.
		setup   []time.Duration
		version string
		rerun   Support
	}{
		{"failure_held", []versionReply{badGateway, throttled}, []time.Duration{0}, "", SupportUnknown},
		{"version_held", []versionReply{{body: `{"version":"17.0.0+gitea-1.22.0"}`}, badGateway, throttled}, []time.Duration{0, versionReadWindow}, "17.0.0+gitea-1.22.0", SupportYes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := newVersionClock()
			n := &noDocInstance{versions: tc.versions, routes: map[string]versionReply{noDocRunRoute: {body: noDocFailedRun}, noDocRerunRoute: {status: http.StatusNoContent}}}
			h := n.harness(t, clock.now)
			rerun := func() error { return h.client.RerunFailedRun(t.Context(), giteaTestRef(), RunRef{ID: 5}) }
			for _, after := range tc.setup {
				clock.advance(after)
				_ = rerun()
			}
			if version, state := h.driver.versions.held(); version != tc.version || state != VersionFailed {
				t.Fatalf("Setup: held = %q, %v, want %q beside a failed read", version, state, tc.version)
			}
			clock.advance(versionHeldWindow)
			before := len(h.instance.arrived())
			err := rerun()
			fe, ok := errors.AsType[*Error](err)
			if !ok || fe.Kind != KindRateLimited || fe.Code == CodeCapabilityUnsupported {
				t.Errorf("RerunFailedRun = %v, want the version read's %s", err, KindRateLimited)
			}
			if sent := h.instance.arrived()[before:]; !slices.Equal(sent, []string{"GET /api/v1/version"}) {
				t.Errorf("RerunFailedRun sent %v, want the version read alone", sent)
			}
			if s, ev := h.client.Caps().Support(CapRerunChecks); s != tc.rerun {
				t.Errorf("Caps()[%s] = %v, %+v, want %v", CapRerunChecks, s, ev, tc.rerun)
			}
		})
	}
}

// A day-old refresh that stalls to its own bound spends that bound alone:
// the re-run is then sent from the version held before it, under a bound of
// its own.
func TestAGiteaFamilySendsTheWriteAfterAStalledRefresh(t *testing.T) {
	const bound = 200 * time.Millisecond
	clock := newVersionClock()
	n := &noDocInstance{
		versions: []versionReply{{body: `{"version":"17.0.0+gitea-1.22.0"}`}, {stall: make(chan struct{})}},
		routes:   map[string]versionReply{noDocRunRoute: {body: noDocFailedRun}, noDocRerunRoute: {status: http.StatusNoContent}},
	}
	h := n.harness(t, clock.now, WithOperationTimeout(bound), WithMutationInterval(0))
	rerun := func() error { return h.client.RerunFailedRun(t.Context(), giteaTestRef(), RunRef{ID: 5}) }
	if err := rerun(); err != nil {
		t.Fatalf("Setup: the first RerunFailedRun = %v", err)
	}
	clock.advance(versionReadWindow)
	before := len(h.instance.arrived())
	if err := rerun(); err != nil {
		t.Errorf("RerunFailedRun after a stalled refresh = %v, want nil", err)
	}
	if sent := h.instance.arrived()[before:]; !slices.Equal(sent, []string{"GET /api/v1/version", noDocRunRoute, noDocRerunRoute}) {
		t.Errorf("RerunFailedRun sent %v, want the stalled version read, the run read and one re-run", sent)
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
		routes:   map[string]versionReply{noDocRunRoute: {body: noDocFailedRun}},
	}
	h := n.harness(t, time.Now)
	err := h.client.RerunFailedRun(t.Context(), giteaTestRef(), RunRef{ID: 5})
	fe, ok := errors.AsType[*Error](err)
	if !ok || fe.Status != http.StatusNotFound || fe.Code == CodeCapabilityUnsupported {
		t.Errorf("RerunFailedRun = %v, want the route's 404", err)
	}
	writes := 0
	for _, route := range h.instance.arrived() {
		if route == noDocRerunRoute {
			writes++
		}
	}
	if writes != 1 {
		t.Errorf("RerunFailedRun sent %v, want one %s", h.instance.arrived(), noDocRerunRoute)
	}
}
