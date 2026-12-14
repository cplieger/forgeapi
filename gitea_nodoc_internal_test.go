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

// A connection holding no version, on an instance serving no API document,
// reads it once, and where that read fails answers the lock and the re-run
// unknown and refuses both before any write.
func TestAGiteaFamilyWithNoDocumentAndNoVersionRefusesTheLockAndTheRerun(t *testing.T) {
	h := giteaNewAnsweringHarness(t, http.StatusNotFound, nil, `{"message":"Not Found"}`)
	h.driver.mu.Lock()
	h.driver.forgejo, h.driver.product = true, ProductForgejo
	h.driver.mu.Unlock()
	if version, _ := h.driver.versions.held(); version != "" {
		t.Fatalf("Setup: the connection holds version %q, want none", version)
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
	if sent := h.instance.arrived(); !slices.Equal(sent, []string{giteaSwaggerRoute, "GET /api/v1/version"}) {
		t.Errorf("the writes sent %v, want the document read and the version read alone", sent)
	}
}

// noDocInstance is a Forgejo serving no API document: its version route
// answers versions in arrival order, the last one again once they run out,
// and every other route answers what routes holds for it, 404 where none.
type noDocInstance struct {
	versions []versionReply
	routes   map[string]versionReply
	reads    int
	mu       sync.Mutex
}

func (n *noDocInstance) harness(t *testing.T, clock func() time.Time) *giteaHarness {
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
	h := giteaNewHarnessOver(t, in, clock, WithRetries(0))
	h.driver.mu.Lock()
	h.driver.forgejo, h.driver.product = true, ProductForgejo
	h.driver.mu.Unlock()
	return h
}

const noDocLockRoute = "PUT /api/v1/repos/" + giteaTestSelector + "/issues/7/lock"

// With no document, the version the lock is answered from is the holder's:
// a failed refresh keeps the version held, and a later read replaces it, so
// an instance upgraded past the floor is served.
func TestAGiteaFamilyWithNoDocumentFollowsTheVersionAcrossRefreshes(t *testing.T) {
	clock := newVersionClock()
	n := &noDocInstance{
		versions: []versionReply{
			{body: `{"version":"16.0.5+gitea-1.22.0"}`},
			{body: `{"message":"Bad Gateway"}`, status: http.StatusBadGateway},
			{body: `{"version":"17.0.0+gitea-1.22.0"}`},
		},
		routes: map[string]versionReply{noDocLockRoute: {status: http.StatusNoContent}},
	}
	h := n.harness(t, clock.now)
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
		if s, ev := h.client.Caps().Support(CapLockIssues); s != step.lock || ev.Source != EvidenceVersion {
			t.Errorf("%s: Caps()[%s] = %v, %+v, want %v from the version", step.name, CapLockIssues, s, ev, step.lock)
		}
	}
	if n.reads != 3 {
		t.Errorf("the version was read %d times, want 3", n.reads)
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
