package forgeapi_test

import (
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/forgeapi/v3"
)

// detectAnswer is one answer a detection fake gives a route.
type detectAnswer struct {
	body   string
	status int
}

// Open's walk holds the version its detection read answered: GitLab's
// /metadata, GHES's /meta and the Gitea family's /version, refused on a 401
// or a 403 and failed on a 5xx or an answer naming no version. A pinned
// GitHub or GitLab connection, which reads nothing in Open, holds it unread.
func TestOpenHoldsTheDetectedVersion(t *testing.T) {
	const (
		gitlabMeta = `{"version":"17.10.1-ee"}`
		ghesMeta   = `{"installed_version":"3.9.0"}`
	)
	gitlab := http.Header{"X-Gitlab-Meta": {`{"version":"1"}`}}
	github := http.Header{"X-Github-Request-Id": {"ID"}}
	for _, tc := range []struct {
		name    string
		header  http.Header
		routes  map[string]detectAnswer
		family  forgeapi.Family
		version string
		state   forgeapi.VersionState
	}{
		{
			name: "gitlab_read", header: gitlab,
			routes:  map[string]detectAnswer{"/api/v4/metadata": {body: gitlabMeta}},
			version: "17.10.1-ee", state: forgeapi.VersionRead,
		},
		{
			name: "gitlab_unauthorized", header: gitlab,
			routes: map[string]detectAnswer{"/api/v4/metadata": {body: `{"message":"401 Unauthorized"}`, status: http.StatusUnauthorized}},
			state:  forgeapi.VersionRefused,
		},
		{
			name: "gitlab_granular_denial", header: gitlab,
			routes: map[string]detectAnswer{"/api/v4/metadata": {
				body:   `{"error":"insufficient_granular_scope","error_description":"Access denied: [Metadata: Read]."}`,
				status: http.StatusForbidden,
			}},
			state: forgeapi.VersionRefused,
		},
		{
			name: "gitlab_unavailable", header: gitlab,
			routes: map[string]detectAnswer{"/api/v4/metadata": {body: `{"message":"503"}`, status: http.StatusServiceUnavailable}},
			state:  forgeapi.VersionFailed,
		},
		{
			name: "gitlab_no_version", header: gitlab,
			routes: map[string]detectAnswer{"/api/v4/metadata": {body: `{"revision":"abc"}`}},
			state:  forgeapi.VersionFailed,
		},
		{
			name: "ghes_read", header: github,
			routes:  map[string]detectAnswer{"/api/v3/meta": {body: ghesMeta}, "/api/v3/versions": {body: `["2022-11-28"]`}},
			version: "3.9.0", state: forgeapi.VersionRead,
		},
		{
			name: "ghes_unauthorized", header: github,
			routes: map[string]detectAnswer{"/api/v3/meta": {body: `{"message":"Bad credentials"}`, status: http.StatusUnauthorized}},
			state:  forgeapi.VersionRefused,
		},
		{
			name:    "gitea_read",
			routes:  map[string]detectAnswer{"/api/v1/version": {body: `{"version":"1.22.0"}`}, "/swagger.v1.json": {body: giteaDocument}},
			version: "1.22.0", state: forgeapi.VersionRead,
		},
		{
			name: "gitlab_pinned", header: gitlab, family: forgeapi.FamilyGitLab,
			routes: map[string]detectAnswer{"/api/v4/metadata": {body: gitlabMeta}},
			state:  forgeapi.VersionUnread,
		},
		{
			name: "ghes_pinned", header: github, family: forgeapi.FamilyGitHub,
			routes: map[string]detectAnswer{"/api/v3/meta": {body: ghesMeta}},
			state:  forgeapi.VersionUnread,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				maps.Copy(w.Header(), tc.header)
				w.Header().Set("Content-Type", "application/json")
				route, ok := tc.routes[r.URL.EscapedPath()]
				if !ok {
					route = detectAnswer{body: `{"message":"Not Found"}`, status: http.StatusNotFound}
				}
				if route.status != 0 {
					w.WriteHeader(route.status)
				}
				_, _ = io.WriteString(w, route.body)
			}))
			t.Cleanup(srv.Close)
			opts := []forgeapi.Option{
				forgeapi.WithWireTransport(srv.Client().Transport), forgeapi.WithPlaintextHTTP(true), forgeapi.WithPrivateAddresses(true),
				forgeapi.WithRetries(0), forgeapi.WithLogger(slog.New(slog.DiscardHandler)),
			}
			client, err := forgeapi.Open(t.Context(), withStatic(t, forgeapi.Connection{WebBaseURL: srv.URL, Family: tc.family}, opts...), opts...)
			if err != nil {
				t.Fatalf("Setup: Open = %v", err)
			}
			t.Cleanup(client.Close)
			caps := client.Caps()
			if caps.Version != tc.version || caps.VersionState != tc.state {
				t.Errorf("Caps() version = %q, %v; want %q, %v", caps.Version, caps.VersionState, tc.version, tc.state)
			}
		})
	}
}

// VersionState's zero is unread, and each member crosses the wire in its
// own spelling.
func TestVersionStateSpelling(t *testing.T) {
	caps := forgeapi.ConnectionCaps{}
	if caps.VersionState != forgeapi.VersionUnread || caps.VersionState.String() != "unread" {
		t.Errorf("zero VersionState = %v, want unread", caps.VersionState)
	}
	for state, want := range map[forgeapi.VersionState]string{
		forgeapi.VersionRead: "read", forgeapi.VersionRefused: "refused", forgeapi.VersionFailed: "failed",
	} {
		if got := state.String(); got != want {
			t.Errorf("VersionState(%d).String() = %q, want %q", int(state), got, want)
		}
	}
}
