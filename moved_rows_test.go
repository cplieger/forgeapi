package forgeapi

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// movedReply is one route's answer on a moved instance: a 301 to location, or
// status and body.
type movedReply struct {
	location string
	body     string
	status   int
}

// movedInstance answers each "METHOD escaped-path" from replies and records the
// requests that arrived.
func movedInstance(t *testing.T, replies map[string]movedReply) (*httptest.Server, func() []string) {
	t.Helper()
	var (
		mu   sync.Mutex
		sent []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.EscapedPath()
		mu.Lock()
		sent = append(sent, key)
		mu.Unlock()
		reply, ok := replies[key]
		w.Header().Set("Content-Type", "application/json")
		switch {
		case !ok:
			w.WriteHeader(http.StatusInternalServerError)
			reply.body = `{"message":"no route for ` + key + `"}`
		case reply.location != "":
			w.Header().Set("Location", reply.location)
			w.WriteHeader(http.StatusMovedPermanently)
			return
		case reply.status != 0:
			w.WriteHeader(reply.status)
		}
		if _, err := w.Write([]byte(reply.body)); err != nil {
			t.Errorf("Setup: writing the answer for %s: %v", key, err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), sent...)
	}
}

// checkMoved holds err to the moved answer: CodeRepoRefStale under
// KindMoved, the forge id from the redirect's Location, the new home where the
// followed read named one.
func checkMoved(t *testing.T, call string, err error, forgeID int64, home string) {
	t.Helper()
	fe, ok := err.(*Error)
	if !ok || fe.Code != CodeRepoRefStale || fe.Kind != KindMoved || fe.Moved == nil {
		t.Fatalf("%s = %v, want %q on %v with a move", call, err, CodeRepoRefStale, KindMoved)
	}
	if fe.Moved.ForgeID != forgeID {
		t.Errorf("%s = forge id %d, want %d from the Location", call, fe.Moved.ForgeID, forgeID)
	}
	switch {
	case home == "" && fe.Moved.To != nil:
		t.Errorf("%s = new home %+v, want none: the followed read did not answer one", call, fe.Moved.To.Ref)
	case home != "" && (fe.Moved.To == nil || fe.Moved.To.Ref.Selector != home):
		t.Errorf("%s = new home %+v, want %q", call, fe.Moved.To, home)
	}
}

// TestGitLabAMovedProjectIsRefusedMovedWithItsForgeID holds GitLab's moved
// answer on RepoAffordances: the old path's 301 to /projects/{id} names the forge
// id, and the followed read the new home, or none where it is refused.
func TestGitLabAMovedProjectIsRefusedMovedWithItsForgeID(t *testing.T) {
	const old = "GET /api/v4/projects/" + gitlabTestEncoded
	for _, test := range []struct {
		name string
		home movedReply
		want string
	}{
		{name: "the_new_home_answers", home: movedReply{body: `{"id":9,"path_with_namespace":"example/group/example-moved"}`}, want: "example/group/example-moved"},
		{name: "the_new_home_is_refused", home: movedReply{status: http.StatusForbidden, body: `{"message":"403 Forbidden"}`}},
	} {
		t.Run(test.name, func(t *testing.T) {
			srv, sent := movedInstance(t, map[string]movedReply{
				old:                      {location: "/api/v4/projects/9"},
				"GET /api/v4/projects/9": test.home,
			})
			h := gitlabNewHarnessOver(t, &gitlabInstance{own: FakeInstance(), server: srv})
			_, err := h.client.RepoAffordances(t.Context(), gitlabRepoRef(gitlabTestSelector))
			checkMoved(t, "RepoAffordances on a moved project", err, 9, test.want)
			if got := sent(); len(got) != 2 {
				t.Errorf("RepoAffordances on a moved project sent %v, want the old path and the new home", got)
			}
		})
	}
}

// TestGitHubAMovedRepositoryKeepsItsForgeIDWhenItsNewHomeIsUnreadable holds
// GitHub's moved answer: the forge id comes from the Location, so it is known even
// where the read of /repositories/{id} is refused.
func TestGitHubAMovedRepositoryKeepsItsForgeIDWhenItsNewHomeIsUnreadable(t *testing.T) {
	srv, sent := movedInstance(t, map[string]movedReply{
		"GET /api/v3/repos/" + githubTestSelector: {location: "/api/v3/repositories/42"},
		"GET /api/v3/repositories/42":             {status: http.StatusNotFound, body: `{"message":"Not Found"}`},
	})
	h := githubNewHarnessOver(t, &githubInstance{own: FakeInstance(), server: srv})
	_, err := h.client.RepoAffordances(t.Context(), githubTestRef())
	checkMoved(t, "RepoAffordances on a moved repository", err, 42, "")
	if got := sent(); len(got) != 4 {
		t.Errorf("RepoAffordances on a moved repository sent %v, want the connection's versions read, the old path, the hop and one read of the new home", got)
	}
}
