package conformance

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"testing"

	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// liveWire is a wire of this test's own for a live client, its idle
// connections closed when the test ends, since the client's Close leaves a
// replaced wire to its owner.
func liveWire(t *testing.T) *http.Transport {
	t.Helper()
	w := &http.Transport{}
	t.Cleanup(w.CloseIdleConnections)
	return w
}

// A push is one request onto the branch's own head on every product and
// names no branch to start from; a new branch's commit on GitLab and the
// Gitea family is one request from the other branch's head.
func TestALanePushIsOneRequestOntoItsBranch(t *testing.T) {
	file := "/contents/forgeapi-live/" + laneName("k") + ".md"
	for _, test := range []struct {
		p                    spec.Product
		from, method, path   string
		answer, key, wantKey string
	}{
		{p: spec.GitHub, method: http.MethodPut, path: "/api/v3/repos/example/example" + file, answer: `{"commit":{"sha":"c1"}}`, key: "new_branch"},
		{p: spec.GitLab, method: http.MethodPost, path: "/api/v4/projects/example%2Fexample/repository/commits", answer: `{"id":"c1"}`, key: "start_branch"},
		{p: spec.GitLab, from: "main", method: http.MethodPost, path: "/api/v4/projects/example%2Fexample/repository/commits", answer: `{"id":"c1"}`, key: "start_branch", wantKey: "main"},
		{p: spec.Gitea, method: http.MethodPost, path: "/api/v1/repos/example/example" + file, answer: `{"commit":{"sha":"c1"}}`, key: "new_branch"},
		{p: spec.Forgejo, from: "main", method: http.MethodPost, path: "/api/v1/repos/example/example" + file, answer: `{"commit":{"sha":"c1"}}`, key: "new_branch", wantKey: "forgeapi-live-x"},
	} {
		t.Run(string(test.p)+"_from_"+test.from, func(t *testing.T) {
			var sent []string
			var body map[string]any
			l := memLane(test.p, func(w http.ResponseWriter, r *http.Request) {
				sent = append(sent, r.Method+" "+r.URL.EscapedPath())
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("Setup: decoding the commit's body: %v", err)
				}
				w.Header().Set("Content-Type", "application/json")
				if _, err := io.WriteString(w, test.answer); err != nil {
					t.Errorf("Setup: answering the commit: %v", err)
				}
			})
			got, err := l.commitFile(t.Context(), test.from, "forgeapi-live-x", laneName("k"), "commit")
			if err != nil || got != "c1" || !slices.Equal(sent, []string{test.method + " " + test.path}) {
				t.Errorf("commitFile from %q on %s = %q, %v after %q, want c1 after %s %s alone", test.from, test.p, got, err, sent, test.method, test.path)
			}
			wantBranch := "forgeapi-live-x"
			if test.p != spec.GitLab && test.from != "" {
				wantBranch = test.from
			}
			key, named := body[test.key]
			if body["branch"] != wantBranch || named != (test.wantKey != "") || named && key != test.wantKey {
				t.Errorf("commitFile from %q on %s sent branch %v and %s %v (%t), want %s and %q", test.from, test.p, body["branch"], test.key, key, named, wantBranch, test.wantKey)
			}
		})
	}
}

// The anonymous live lane runs what the client serves an anonymous connection,
// as SUPPORT.md marks it: the release and tag reads on every product, and
// never the pull request list, which every family's client refuses unsent.
func TestTheAnonymousLiveLaneRunsWhatTheClientServesAnonymously(t *testing.T) {
	for _, p := range spec.Products {
		got := anonymousReadNames(p)
		for _, method := range []string{"Client.ListReleases", "Client.LatestRelease", "Client.ReleaseByTag", "Client.ListTags"} {
			if !slices.Contains(got, method) {
				t.Errorf("the anonymous live lane on %s runs %q, want %s among them", p, got, method)
			}
		}
		if slices.Contains(got, "Client.ListPRs") {
			t.Errorf("the anonymous live lane on %s runs %q, want no Client.ListPRs: the client refuses it an anonymous connection", p, got)
		}
	}
}
