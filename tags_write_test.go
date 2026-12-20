package forgeapi

import (
	"cmp"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
)

// Expected values are each forge's tag writes at its pin: GitHub's "Create
// a tag object" (tag, message, object, type commit) and "Create a
// reference" (ref, sha, both taking a commit id) at API version 2026-03-10;
// GitLab v19.6.3-ee lib/api/tags.rb:127-129 (tag_name, ref required,
// message) and :161-164; Gitea v1.27.3 and Forgejo v17.0.3
// modules/structs/repo_tag.go CreateTagOption and routers/api/v1/api.go's
// /tags/* routes.

const (
	tagCommit    = "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d"
	tagCommit256 = "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d4e5f60718293a4b5c6d7e8f9"
	tagObject    = "9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d"
)

func TestGitHubCreateTagCreatesItsRefAtACommit(t *testing.T) {
	const (
		repo    = "GET /api/v3/repos/example/example"
		commits = "GET /api/v3/repos/example/example/commits/"
		object  = "POST /api/v3/repos/example/example/git/tags"
		refs    = "POST /api/v3/repos/example/example/git/refs"
	)
	for _, test := range []struct {
		name, target, message, refSHA, commit string
		reads                                 []string
	}{
		{name: "lightweight_at_a_commit", target: tagCommit, refSHA: tagCommit},
		{name: "lightweight_at_a_commit_in_upper_case", target: strings.ToUpper(tagCommit), refSHA: tagCommit},
		{name: "lightweight_at_a_sha256_commit_in_mixed_case", target: strings.ToUpper(tagCommit256[:32]) + tagCommit256[32:], refSHA: tagCommit256, commit: tagCommit256},
		{name: "lightweight_at_a_branch", target: "release/1", refSHA: tagCommit, reads: []string{commits + "release%2F1"}},
		{name: "annotated_at_the_default_branch", message: "Tagged.", refSHA: tagObject, reads: []string{repo, commits + "trunk"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{
				repo: `{"full_name":"example/example","default_branch":"trunk"}`, commits + "release%2F1": tagCommit,
				commits + "trunk": tagCommit, object: `{"sha":"` + tagObject + `","message":"Tagged."}`, refs: `{"ref":"refs/tags/v1"}`,
			})
			got, err := h.client.CreateTag(t.Context(), githubTestRef(), NewTag{Name: "v1", Target: test.target, Message: test.message})
			if commit := cmp.Or(test.commit, tagCommit); err != nil || got != (Tag{Name: "v1", Commit: commit, Message: test.message}) {
				t.Errorf("CreateTag = (%+v, %v), want v1 at %s", got, err, commit)
			}
			var reads []string
			for _, sent := range h.instance.arrived() {
				if sent != object && sent != refs && sent != "GET /api/v3/versions" {
					reads = append(reads, sent)
				}
			}
			if !slices.Equal(reads, test.reads) {
				t.Errorf("CreateTag read %v, want %v", reads, test.reads)
			}
			h.instance.mu.Lock()
			sentRef, tag := h.instance.bodies[refs], h.instance.bodies[object]
			h.instance.mu.Unlock()
			if want := `{"message":"Tagged.","object":"` + tagCommit + `","tag":"v1","type":"commit"}`; test.message != "" && tag != want {
				t.Errorf("CreateTag's tag object = %s, want %s", tag, want)
			}
			if test.message == "" && tag != "" {
				t.Errorf("a lightweight CreateTag sent a tag object %s, want none", tag)
			}
			if ref := sentJSON(t, sentRef); ref["ref"] != "refs/tags/v1" || ref["sha"] != test.refSHA || len(ref) != 2 {
				t.Errorf("CreateTag's reference = %v, want refs/tags/v1 at %s", ref, test.refSHA)
			}
		})
	}
}

func TestGitLabCreateTagNamesTheDefaultBranchWhereNoTargetIs(t *testing.T) {
	const (
		project = "GET /api/v4/projects/example%2Fexample"
		create  = "POST /api/v4/projects/example%2Fexample/repository/tags"
	)
	h := gitlabNewHarness(t, map[string]string{project: `{"id":7,"path_with_namespace":"example/example","default_branch":"trunk"}`, create: `{"name":"v1","commit":{"id":"` + tagCommit + `"}}`})
	got, err := h.client.CreateTag(t.Context(), gitlabRepoRef("example/example"), NewTag{Name: "v1", Message: "Tagged."})
	if err != nil || got.Commit != tagCommit {
		t.Fatalf("CreateTag = (%+v, %v), want the tag at its commit", got, err)
	}
	h.instance.mu.Lock()
	body := h.instance.bodies[create]
	h.instance.mu.Unlock()
	if body != `{"tag_name":"v1","ref":"trunk","message":"Tagged."}` {
		t.Errorf("CreateTag sent %s, want the default branch as ref", body)
	}
	direct := gitlabNewHarness(t, map[string]string{create: `{"name":"v1"}`})
	if _, err := direct.client.CreateTag(t.Context(), gitlabRepoRef("example/example"), NewTag{Name: "v1", Target: "main"}); err != nil || slices.Contains(direct.instance.arrived(), project) {
		t.Errorf("CreateTag at a named target = %v, sent %v, want no project read", err, direct.instance.arrived())
	}
}

func TestGiteaCreateTagSendsItsOption(t *testing.T) {
	const create = "POST /api/v1/repos/example/example/tags"
	h := giteaNewHarness(t, map[string]string{create: `{"name":"v1","message":"Tagged.","commit":{"sha":"` + tagCommit + `"}}`})
	got, err := h.client.CreateTag(t.Context(), giteaTestRef(), NewTag{Name: "v1", Target: "main", Message: "Tagged."})
	if err != nil || got != (Tag{Name: "v1", Commit: tagCommit, Message: "Tagged."}) {
		t.Fatalf("CreateTag = (%+v, %v), want the created tag", got, err)
	}
	h.instance.mu.Lock()
	body := h.instance.bodies[create]
	h.instance.mu.Unlock()
	if body != `{"tag_name":"v1","message":"Tagged.","target":"main"}` {
		t.Errorf("CreateTag sent %s, want tag_name, message and target", body)
	}
}

// Gitea 28 answers an annotated tag's message as git stores it, ending in
// the newline git appends (measured on Gitea 28.0.0, 13 Dec).
func TestGiteaATagMessageIsTheMessageSentWithoutGitsNewline(t *testing.T) {
	const (
		create = "POST /api/v1/repos/example/example/tags"
		tags   = "GET /api/v1/repos/example/example/tags"
	)
	h := giteaNewHarness(t, map[string]string{
		create: `{"name":"v1","message":"Example tag.\n","commit":{"sha":"` + tagCommit + `"}}`,
		tags:   `[{"name":"v1","message":"Example tag.\n","commit":{"sha":"a"}},{"name":"v2","message":"Two.\n","commit":{"sha":"b"}}]`,
	})
	h.instance.headers.Set("X-Total-Count", "2")
	got, err := h.client.CreateTag(t.Context(), giteaTestRef(), NewTag{Name: "v1", Target: "main", Message: "Example tag."})
	if err != nil || got.Message != "Example tag." {
		t.Fatalf("CreateTag = (%+v, %v), want the message sent", got, err)
	}
	page, err := h.client.ListTags(t.Context(), giteaTestRef())
	if err != nil || len(page.Items) != 2 || page.Items[0].Message != "Example tag." || page.Items[1].Message != "Two." {
		t.Fatalf("ListTags = (%+v, %v), want each message less one trailing newline", page.Items, err)
	}
}

func TestDeleteTagAddressesTheTagEachForgesWay(t *testing.T) {
	github := githubNewHarness(t, map[string]string{"DELETE /api/v3/repos/example/example/git/refs/tags/release/v1": ``})
	github.instance.status("DELETE /api/v3/repos/example/example/git/refs/tags/release/v1", 204)
	gitlab := gitlabNewHarness(t, map[string]string{"DELETE /api/v4/projects/example%2Fexample/repository/tags/release%2Fv1": ``})
	gitlab.instance.status("DELETE /api/v4/projects/example%2Fexample/repository/tags/release%2Fv1", 204)
	gitea := giteaNewHarness(t, map[string]string{"DELETE /api/v1/repos/example/example/tags/release/v1": ``})
	for name, err := range map[string]error{
		"github": github.client.DeleteTag(t.Context(), githubTestRef(), "release/v1"),
		"gitlab": gitlab.client.DeleteTag(t.Context(), gitlabRepoRef("example/example"), "release/v1"),
		"gitea":  gitea.client.DeleteTag(t.Context(), giteaTestRef(), "release/v1"),
	} {
		if err != nil {
			t.Errorf("DeleteTag on %s = %v, want nil", name, err)
		}
	}
}

func TestATagWriteNoRouteCarriesIsRefusedBeforeAnyRequest(t *testing.T) {
	readOnly := githubNewHarness(t, nil, WithMutations(false))
	github := githubNewHarness(t, nil)
	gitea := giteaNewHarness(t, nil)
	for name, call := range map[string]func() error{
		"read_only_branch_target": func() error {
			_, err := readOnly.client.CreateTag(t.Context(), githubTestRef(), NewTag{Name: "v1", Target: "main"})
			return err
		},
		"no_name": func() error { _, err := github.client.CreateTag(t.Context(), githubTestRef(), NewTag{}); return err },
		"target_with_a_space": func() error {
			_, err := gitea.client.CreateTag(t.Context(), giteaTestRef(), NewTag{Name: "v1", Target: "a b"})
			return err
		},
		"delete_dot_segment": func() error { return github.client.DeleteTag(t.Context(), githubTestRef(), "a/../b") },
	} {
		t.Run(name, func(t *testing.T) {
			if _, ok := errors.AsType[*Error](call()); !ok {
				t.Errorf("%s answered no refusal", name)
			}
		})
	}
	_, err := readOnly.client.CreateTag(t.Context(), githubTestRef(), NewTag{Name: "v1", Target: "main"})
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeMutationsDisabled {
		t.Errorf("CreateTag on a read-only client = %v, want %s", err, CodeMutationsDisabled)
	}
	if sent := gitea.instance.arrived(); len(sent) != 0 {
		t.Errorf("a refused tag write sent %v, want nothing", sent)
	}
	for _, sent := range append(readOnly.instance.arrived(), github.instance.arrived()...) {
		if sent != "GET /api/v3/versions" {
			t.Errorf("a refused tag write sent %s, want no target read and no write", sent)
		}
	}
}

func TestGitHubCreateTagRefusesATargetReadNamingNoFullID(t *testing.T) {
	const (
		commits = "GET /api/v3/repos/example/example/commits/release%2F1"
		refs    = "POST /api/v3/repos/example/example/git/refs"
	)
	h := githubNewHarness(t, map[string]string{commits: tagCommit[:7], refs: `{"ref":"refs/tags/v1"}`})
	_, err := h.client.CreateTag(t.Context(), githubTestRef(), NewTag{Name: "v1", Target: "release/1"})
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeAnswerMismatch {
		t.Errorf("CreateTag whose target read answers %q = %v, want answer_mismatch", tagCommit[:7], err)
	}
	if slices.Contains(h.instance.arrived(), refs) {
		t.Errorf("CreateTag sent %v, want no reference written", h.instance.arrived())
	}
}

// GitHub answers a ref naming no commit 422 "No commit found for SHA", on
// the commit read and wherever else it reads a ref: not found, ref_invalid,
// for every operation, with no tag written; another 422 stays upstream's
// validation refusal.
func TestGitHubReadsA422NamingNoCommitAsNotFoundForEveryOperation(t *testing.T) {
	const (
		commits  = "GET /api/v3/repos/example/example/commits/gone"
		refs     = "POST /api/v3/repos/example/example/git/refs"
		objects  = "POST /api/v3/repos/example/example/git/tags"
		absent   = "0000000000000000000000000000000000000000"
		statuses = "POST /api/v3/repos/example/example/statuses/" + absent
		missing  = `{"message":"No commit found for SHA: gone","documentation_url":"https://docs.github.com/rest/commits/commits#get-a-commit","status":"422"}`
		unstated = `{"message":"No commit found for SHA: ` + absent + `","documentation_url":"https://docs.github.com/rest/commits/statuses#create-a-commit-status","status":"422"}`
	)
	for _, test := range []struct {
		call              func(h *githubHarness) error
		name, route, body string
		kind              ErrorKind
		code              string
		status            int
	}{
		{name: "ResolveRef", route: commits, body: missing, status: http.StatusUnprocessableEntity, kind: KindNotFound, code: CodeRefInvalid, call: func(h *githubHarness) error {
			_, err := h.client.ResolveRef(t.Context(), githubTestRef(), "gone")
			return err
		}},
		{name: "CreateTag", route: commits, body: missing, status: http.StatusUnprocessableEntity, kind: KindNotFound, code: CodeRefInvalid, call: func(h *githubHarness) error {
			_, err := h.client.CreateTag(t.Context(), githubTestRef(), NewTag{Name: "v1", Target: "gone"})
			return err
		}},
		{name: "CreateTag, annotated", route: commits, body: missing, status: http.StatusUnprocessableEntity, kind: KindNotFound, code: CodeRefInvalid, call: func(h *githubHarness) error {
			_, err := h.client.CreateTag(t.Context(), githubTestRef(), NewTag{Name: "v1", Target: "gone", Message: "Annotated."})
			return err
		}},
		{name: "SetCommitStatus", route: statuses, body: unstated, status: http.StatusUnprocessableEntity, kind: KindNotFound, code: CodeRefInvalid, call: func(h *githubHarness) error {
			_, err := h.client.SetCommitStatus(t.Context(), githubTestRef(), absent, NewCommitStatus{State: StatusSuccess})
			return err
		}},
		{name: "ResolveRef, another 422", route: commits, body: `{"message":"Validation Failed","status":"422"}`, status: http.StatusUnprocessableEntity, kind: KindUpstream, code: CodeValidation, call: func(h *githubHarness) error {
			_, err := h.client.ResolveRef(t.Context(), githubTestRef(), "gone")
			return err
		}},
		{name: "ResolveRef, a 404 with the same message", route: commits, body: missing, status: http.StatusNotFound, kind: KindNotFound, code: CodeRepoOrPRNotVisible, call: func(h *githubHarness) error {
			_, err := h.client.ResolveRef(t.Context(), githubTestRef(), "gone")
			return err
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := githubNewHarness(t, map[string]string{test.route: test.body, refs: `{"ref":"refs/tags/v1"}`, objects: `{"sha":"` + absent + `"}`})
			h.instance.statuses[test.route] = test.status
			err := test.call(h)
			if fe, ok := errors.AsType[*Error](err); !ok || fe.Kind != test.kind || fe.Code != test.code {
				t.Errorf("%s answered %d %s = %v, want %s %s", test.name, test.status, test.body, err, test.kind, test.code)
			}
			if sent := withoutPin(h.instance.arrived()); !slices.Equal(sent, []string{test.route}) {
				t.Errorf("%s sent %v, want only %s", test.name, sent, test.route)
			}
		})
	}
}

// A branch or tag target's commit id is read as text under GitHub's sha
// media type, its / sent as %2F.
func TestGitHubCreateTagReadsASymbolicTargetsIDByItsMediaType(t *testing.T) {
	var mu sync.Mutex
	accepts := map[string]string{}
	h := githubServedHarness(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		accepts[r.Method+" "+r.URL.EscapedPath()] = r.Header.Get("Accept")
		mu.Unlock()
		switch r.Method + " " + r.URL.EscapedPath() {
		case "GET /api/v3/repos/example/example/commits/release%2F1":
			if r.Header.Get("Accept") != "application/vnd.github.sha" {
				w.WriteHeader(http.StatusUnsupportedMediaType)
				return
			}
			githubWrite(t, w, tagCommit)
		case "POST /api/v3/repos/example/example/git/refs":
			w.WriteHeader(http.StatusCreated)
			githubWrite(t, w, `{"ref":"refs/tags/v1"}`)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	got, err := h.client.CreateTag(t.Context(), githubTestRef(), NewTag{Name: "v1", Target: "release/1"})
	if err != nil || got.Commit != tagCommit {
		t.Errorf("CreateTag = (%+v, %v), want v1 at %s", got, err, tagCommit)
	}
	mu.Lock()
	defer mu.Unlock()
	if a := accepts["GET /api/v3/repos/example/example/commits/release%2F1"]; a != "application/vnd.github.sha" {
		t.Errorf("the target read asked for %q, want application/vnd.github.sha", a)
	}
}

// A target read that meets a move is the stale refusal, and no tag is
// written at the old address or the new.
func TestGitHubCreateTagRefusesAMoveMetOnTheTargetReadUnwritten(t *testing.T) {
	h := githubServedHarness(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.EscapedPath() {
		case "GET /api/v3/repos/example/example/commits/trunk":
			http.Redirect(w, r, "/api/v3/repositories/77/commits/trunk", http.StatusMovedPermanently)
		case "GET /api/v3/repositories/77/commits/trunk":
			githubWrite(t, w, tagCommit)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	_, err := h.client.CreateTag(t.Context(), githubTestRef(), NewTag{Name: "v1", Target: "trunk"})
	if fe, ok := errors.AsType[*Error](err); !ok || fe.Code != CodeRepoRefStale || fe.Kind != KindMoved {
		t.Errorf("CreateTag whose target read moved = %v, want %s", err, CodeRepoRefStale)
	}
	for _, sent := range h.instance.arrived() {
		if strings.HasPrefix(sent, "POST ") {
			t.Errorf("CreateTag sent %s, want no tag written after a move", sent)
		}
	}
}
