package forgeapi

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// githubHopInstance answers a request to from with a 302 to the Location
// location builds from it, and every other request with answer.
func githubHopInstance(t *testing.T, from, answer string, location func(*http.Request) string) *githubInstance {
	t.Helper()
	in := githubNewInstance()
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		in.mu.Lock()
		in.requests = append(in.requests, r.Method+" "+r.URL.RequestURI())
		in.mu.Unlock()
		if r.URL.EscapedPath() == from {
			w.Header().Set("Location", location(r))
			w.WriteHeader(http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(answer)); err != nil {
			t.Errorf("Setup: writing the answer: %v", err)
		}
	}))
	t.Cleanup(in.server.Close)
	return in
}

// TestGitHubEachRowFollowsTheRedirectsItDeclares holds the rows' Redirect and
// Query columns through the driver (FA §4.10 "Which rows follow a
// redirect"): the identity read follows none, a list follows a hop inside its
// boundary that carries only the keys its row declares, and refuses one
// adding GitLab's query credential, each refused hop never sent.
func TestGitHubEachRowFollowsTheRedirectsItDeclares(t *testing.T) {
	for _, test := range []struct {
		name, from, answer string
		location           func(*http.Request) string
		call               func(*Client) error
		followed           bool
	}{
		{
			name: "the_identity_read", from: "/api/v3/user", answer: `{}`,
			location: func(*http.Request) string { return "/api/v3/user/elsewhere" },
			call:     func(c *Client) error { _, err := c.Whoami(t.Context()); return err },
		},
		{
			name: "a_list_adding_a_credential", from: "/api/v3/user/repos", answer: `[]`,
			location: func(r *http.Request) string {
				return "/api/v3/elsewhere/repos?" + r.URL.RawQuery + "&private_token=planted"
			},
			call: func(c *Client) error { _, err := c.ListRepos(t.Context()); return err },
		},
		{
			name: "a_list_inside_its_boundary", from: "/api/v3/user/repos", answer: `[]`,
			location: func(r *http.Request) string { return "/api/v3/elsewhere/repos?" + r.URL.RawQuery },
			call:     func(c *Client) error { _, err := c.ListRepos(t.Context()); return err },
			followed: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarnessOver(t, githubHopInstance(t, test.from, test.answer, test.location))
			err := test.call(h.client)
			arrived := slices.DeleteFunc(h.instance.arrived(), func(r string) bool { return r == githubVersionsRoute })
			if test.followed {
				if err != nil || len(arrived) != 2 {
					t.Errorf("the call = %v after %v, want the hop followed", err, arrived)
				}
				return
			}
			fe, ok := errors.AsType[*Error](err)
			if !ok || fe.Code != CodeRedirectRefused || fe.Kind != KindUpstream || fe.Status != 0 {
				t.Errorf("the call = %v, want %q, upstream, no status", err, CodeRedirectRefused)
			}
			if len(arrived) != 1 {
				t.Errorf("the instance saw %v, want the first request alone: a refused hop is never sent", arrived)
			}
		})
	}
}
