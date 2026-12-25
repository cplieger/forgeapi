package giteatest_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitea/giteatest"
)

// The canonical subject the conformance fixtures carry.
const (
	sha  = "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d"
	repo = "example/example"
)

var (
	day     = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	user    = giteatest.User{ID: 42, Login: "example-user", FullName: "Example User", Email: "example-user@forge.example", CreatedAt: day}
	org     = giteatest.Org{ID: 7, Login: "example", FullName: "Example"}
	example = giteatest.Repo{
		ID: 3, Owner: "example", Name: "example", Description: "Example repository.", DefaultBranch: "main",
		Topics: []string{"example"}, HasIssues: true, Push: true, Admin: true, CreatedAt: day, UpdatedAt: day.Add(24 * time.Hour),
	}
	exampleRef = forgeapi.RepoRef{Family: forgeapi.FamilyGitea, Selector: repo}
	products   = map[string]forgeapi.Product{"gitea": forgeapi.ProductGitea, "forgejo": forgeapi.ProductForgejo}
)

// seeded is a fake answering as p holding the canonical subject: the user,
// its organization, one repository with an issue, a label, a commit with a
// status, a failed run 31 and a running run 32, a release with an asset,
// and its tag.
func seeded(t *testing.T, p forgeapi.Product) *giteatest.Fake {
	t.Helper()
	f := giteatest.New(t, p)
	f.SetUser(&user)
	f.AddOrg(org)
	f.AddRepo(&example)
	f.Issues.AddLabel(repo, giteatest.Label{ID: 31, Name: "example-label", Color: "ededed", Description: "Example label.", Exclusive: true})
	f.Issues.Add(repo, &giteatest.Issue{
		ID: 11, Number: 1, Title: "Example issue", Body: "Example issue body.", State: "open", Author: "example-user",
		Labels: []int64{31}, Comments: 3, Locked: true, DueDate: day.Add(19 * 24 * time.Hour), CreatedAt: day, UpdatedAt: day.Add(24 * time.Hour),
	})
	f.Pulls.Add(repo, &giteatest.PullRequest{
		Number: 1, Title: "Example pull request", Body: "Example body.", State: "open", Author: "example-user",
		HeadRef: "example-feature", HeadSHA: sha, BaseRef: "main", Labels: []int64{31}, Comments: 2, ReviewComments: 1, Mergeable: true, Scheduled: true,
		BaseSHA: "0a1b2c3d4e5f60718293a4b5c6d7e8f901234567", MergeBase: "0a1b2c3d4e5f60718293a4b5c6d7e8f901234567",
		Requested: []string{"example-user"}, DueDate: day.Add(19 * 24 * time.Hour),
		Reviews: []giteatest.Review{
			{ID: 1, ReviewerID: 1, State: "APPROVED"},
			{ID: 2, ReviewerID: 2, State: "REQUEST_CHANGES"},
			{ID: 3, ReviewerID: 3, State: "REQUEST_REVIEW"},
			{ID: 4, ReviewerID: 4, State: "APPROVED"},
		},
		CreatedAt: day, UpdatedAt: day.Add(24 * time.Hour),
	})
	f.Pulls.AddBranch(repo, &giteatest.Branch{Name: "main"})
	// The canonical commit's parent, a root holding no file: no list under a
	// path lists it.
	f.Checks.AddCommit(repo, &giteatest.Commit{SHA: "9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d", CommittedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	f.Checks.AddCommit(repo, &giteatest.Commit{
		SHA: sha, Message: "Example commit", Author: "Example User", Branches: []string{"main", "example-feature", "example-other"},
		Parents: []string{"9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d"}, AuthoredAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), CommittedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		Files: map[string]giteatest.File{"docs/a.txt": {Content: []byte("hello")}},
	})
	f.Checks.AddStatus(repo, sha, &giteatest.Status{
		ID: 1, State: "success", Context: "example/build", Description: "Example build.", TargetURL: "https://ci.example/build/1", CreatedAt: day, UpdatedAt: day,
	})
	for _, run := range []giteatest.Run{
		{ID: 31, Number: 4, Status: "failure", StartedAt: day.Add(time.Minute), StoppedAt: day.Add(2 * time.Minute)},
		{ID: 32, Number: 5, Status: "running", StartedAt: day.Add(time.Minute)},
	} {
		run.Title, run.WorkflowID, run.Ref, run.SHA, run.Event, run.TriggerUser, run.Attempt = "Example run", "build.yml", "main", sha, "push", "example-user", 1
		run.CreatedAt, run.UpdatedAt = day, day.Add(24*time.Hour)
		f.Checks.AddRun(repo, &run)
	}
	f.Releases.AddTag(repo, &giteatest.Tag{Name: "v1.0.0", Commit: sha, Message: "Example tag.", CreatedAt: day})
	f.Releases.Add(repo, &giteatest.Release{
		ID: 41, TagName: "v1.0.0", Target: "main", Name: "Example release", Body: "Example release notes.", Author: "example-user",
		CreatedAt: day, PublishedAt: day, HideArchiveLinks: p == forgeapi.ProductForgejo,
		Assets: []giteatest.Asset{{ID: 51, Name: "example.tar.gz", Size: 1024, DownloadCount: 5, UUID: "0b8a7e2c-3f1d-4c5e-9a6b-7d8e9f0a1b2c", CreatedAt: day}},
	})
	return f
}

// routeQueries is the query each recorded route is sent with where its
// answer depends on one, as the client sends it, by method and path.
var routeQueries = map[string]string{
	"GET /api/v1/repos/issues/search":                       "type=issues&state=open&created=true",
	"POST /api/v1/repos/example/example/releases/41/assets": "name=other.tar.gz",
}

// fileQueries is the query a recorded read of one fixture is sent with
// where it differs from routeQueries'.
var fileQueries = map[string]string{
	"Client.ListMyPRs.json GET /api/v1/repos/issues/search": "type=pulls&state=open&created=true",
}

// writeRequests is each write route of the fixtures with the body that
// drives it, as the products' option structs name its members
// (gitea-src modules/structs/*.go).
var writeRequests = map[string]string{
	"POST /api/v1/repos/example/example/pulls/1/merge":                     `{"Do":"merge","head_commit_id":"` + sha + `"}`,
	"DELETE /api/v1/repos/example/example/pulls/1/merge":                   ``,
	"POST /api/v1/repos/example/example/issues":                            `{"title":"Example issue","body":"Example issue body.","labels":[31]}`,
	"PATCH /api/v1/repos/example/example/issues/1":                         `{"state":"closed"}`,
	"PUT /api/v1/repos/example/example/issues/1/lock":                      `{"lock_reason":"resolved","reason":"resolved"}`,
	"DELETE /api/v1/repos/example/example/issues/1/lock":                   ``,
	"POST /api/v1/repos/example/example/issues/1/comments":                 `{"body":"Example comment."}`,
	"POST /api/v1/repos/example/example/issues/1/labels":                   `{"labels":[31]}`,
	"DELETE /api/v1/repos/example/example/issues/1/labels/31":              ``,
	"DELETE /api/v1/repos/example/example/issues/1/labels/example-label":   ``,
	"POST /api/v1/repos/example/example/labels":                            `{"name":"other-label","color":"#ededed","description":"Example label."}`,
	"PATCH /api/v1/repos/example/example/labels/31":                        `{"description":"Example label."}`,
	"DELETE /api/v1/repos/example/example/labels/31":                       ``,
	"POST /api/v1/repos/example/example/statuses/" + sha:                   `{"state":"success","context":"example/build","description":"Example build.","target_url":"https://ci.example/build/1"}`,
	"POST /api/v1/repos/example/example/actions/runs/{}/cancel":            ``,
	"POST /api/v1/repos/example/example/actions/runs/{}/rerun-failed-jobs": ``,
	"POST /api/v1/repos/example/example/actions/runs/{}/rerun":             ``,
	"POST /api/v1/repos/example/example/releases":                          `{"tag_name":"v1.0.1","target_commitish":"main","name":"Example release","body":"Example release notes."}`,
	"PATCH /api/v1/repos/example/example/releases/41":                      `{"name":"Example release"}`,
	"DELETE /api/v1/repos/example/example/releases/tags/v1.0.0":            ``,
	"POST /api/v1/repos/example/example/releases/41/assets":                `example bytes`,
	"DELETE /api/v1/repos/example/example/releases/41/assets/51":           ``,
	"POST /api/v1/repos/example/example/tags":                              `{"tag_name":"v1.0.1","target":"main","message":"Example tag."}`,
	"DELETE /api/v1/repos/example/example/tags/v1.0.0":                     ``,
	"PATCH /api/v1/repos/example/example":                                  `{"description":"Example repository."}`,
	"PUT /api/v1/repos/example/example/topics":                             `{"topics":["example"]}`,
	"POST /api/v1/repos/example/example/pulls":                             `{"head":"example-other","base":"main","title":"Example pull request","body":"Example body.","labels":[31]}`,
	"PATCH /api/v1/repos/example/example/pulls/1":                          `{"title":"WIP: Example pull request"}`,
	"POST /api/v1/repos/example/example/pulls/1/reviews":                   `{"event":"COMMENT","body":"Example comment."}`,
	"POST /api/v1/repos/example/example/pulls/1/requested_reviewers":       `{"reviewers":["example-reviewer"]}`,
	"POST /api/v1/repos/example/example/pulls/1/update":                    ``,
}

// unserved is the fixture routes this fake does not answer, with why.
var unserved = map[string]string{
	"GET /api/v1/repos/example/example/pulls/1": "the grant probe reads a pull request, which this fake holds none of",
}

type fixtureRoute struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   json.RawMessage `json:"body"`
	// Query is the keys the recorded request carried, each at its value, or
	// absent where it names null; Text is an answer that is not JSON,
	// compared byte for byte.
	Query  map[string]*string `json:"query"`
	Text   *string            `json:"text"`
	Status int                `json:"status"`
}

// sentQuery is query with the recorded route's keys set as pins names them,
// so a route replays the request the client sent.
func sentQuery(t *testing.T, query string, pins map[string]*string) string {
	t.Helper()
	v, err := url.ParseQuery(query)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	for key, want := range pins {
		if want == nil {
			v.Del(key)
			continue
		}
		v.Set(key, *want)
	}
	return v.Encode()
}

// TestFakesAnswerAsRecorded holds every route of the Gitea and Forgejo
// conformance fixtures to the fake's answer on a freshly seeded fake, at
// the version the fixture's own version route answers: the recorded
// status, and each member the fixture's body holds, held by the fake's
// with the same JSON type.
func TestFakesAnswerAsRecorded(t *testing.T) {
	for dir, p := range products {
		t.Run(dir, func(t *testing.T) {
			files, err := filepath.Glob(filepath.Join("..", "..", "conformance", "testdata", dir, "*.json"))
			if err != nil || len(files) == 0 {
				t.Fatalf("Setup: no %s fixtures: %v", dir, err)
			}
			checked := 0
			for _, file := range files {
				b, err := os.ReadFile(file)
				if err != nil {
					t.Fatalf("Setup: %v", err)
				}
				var fx struct {
					Note   string         `json:"//"`
					Routes []fixtureRoute `json:"routes"`
				}
				if err := json.Unmarshal(b, &fx); err != nil {
					t.Fatalf("Setup: decoding %s: %v", file, err)
				}
				version := versionOf(fx.Routes)
				if p == forgeapi.ProductGitea && strings.Contains(fx.Note, "Gitea v28.4.0") {
					// The answer is the release the note names, whatever
					// version route the fixture borrows.
					version = "28.4.0"
				}
				for _, w := range fx.Routes {
					if _, skip := unserved[w.Method+" "+w.Path]; skip {
						continue
					}
					t.Run(filepath.Base(file)+"_"+w.Method+strings.ReplaceAll(w.Path, "/", "_"), func(t *testing.T) {
						answerAsRecorded(t, p, version, filepath.Base(file), &w)
					})
					checked++
				}
			}
			if checked < 60 {
				t.Errorf("checked %d recorded routes, want every route of the fixtures", checked)
			}
		})
	}
}

// versionOf is the version the fixture's version route answers, empty for
// none.
func versionOf(routes []fixtureRoute) string {
	for _, w := range routes {
		if strings.HasSuffix(w.Path, "/api/v1/version") {
			var v struct {
				Version string `json:"version"`
			}
			if json.Unmarshal(w.Body, &v) == nil {
				return v.Version
			}
		}
	}
	return ""
}

func answerAsRecorded(t *testing.T, p forgeapi.Product, version, file string, w *fixtureRoute) {
	t.Helper()
	f := seeded(t, p)
	if version != "" {
		f.SetVersion(version)
	}
	key := w.Method + " " + w.Path
	run := "/31"
	if strings.HasSuffix(w.Path, "/cancel") {
		run = "/32"
	}
	target := strings.TrimSuffix(f.APIURL(), "/api/v1") + strings.ReplaceAll(w.Path, "/{}", run)
	body := ""
	query, ok := fileQueries[file+" "+key]
	if !ok {
		query = routeQueries[key]
	}
	if w.Method != http.MethodGet {
		req, ok := writeRequests[key]
		if !ok {
			t.Fatalf("Setup: no request for %s", key)
		}
		body = req
	}
	if q := sentQuery(t, query, w.Query); q != "" {
		target += "?" + q
	}
	if strings.HasSuffix(key, "DELETE /api/v1/repos/example/example/tags/v1.0.0") {
		// The products refuse to delete a tag a release holds
		// (gitea-src routers/api/v1/repo/tag.go:274-277), so the release goes first.
		send(t, http.MethodDelete, f.APIURL()+"/repos/"+repo+"/releases/tags/v1.0.0", "")
	}
	status, got := send(t, w.Method, target, body)
	want := w.Status
	if want == 0 {
		want = http.StatusOK
	}
	if status != want {
		t.Fatalf("%s = %d %s, want %d", key, status, got, want)
	}
	if w.Text != nil {
		if string(got) != *w.Text {
			t.Errorf("%s = %q, want %q", key, got, *w.Text)
		}
		return
	}
	if len(w.Body) == 0 || string(w.Body) == "null" {
		return
	}
	for _, d := range shapeDiff("", decode(t, w.Body), decode(t, got)) {
		t.Errorf("%s: %s", key, d)
	}
}

// send sends one request with a token and answers its status and body.
func send(t *testing.T, method, target, body string) (int, []byte) {
	t.Helper()
	return sendAs(t, "example-token", method, target, body)
}

// sendAs is [send] with tok, anonymous where tok is empty.
func sendAs(t *testing.T, tok, method, target, body string) (int, []byte) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if tok != "" {
		r.Header.Set("Authorization", "token "+tok)
	}
	if strings.HasPrefix(body, "{") {
		r.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, got
}

func decode(t *testing.T, b []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("decoding %s: %v", b, err)
	}
	return v
}

// shapeDiff is each member want holds that got lacks or holds at another
// JSON type; a recorded null admits any type.
func shapeDiff(at string, want, got any) []string {
	switch w := want.(type) {
	case nil:
		return nil
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return []string{at + " is not an object"}
		}
		var out []string
		for k, v := range w {
			gv, ok := g[k]
			if !ok {
				out = append(out, at+"."+k+" is missing")
				continue
			}
			out = append(out, shapeDiff(at+"."+k, v, gv)...)
		}
		return out
	case []any:
		g, ok := got.([]any)
		if !ok {
			return []string{at + " is not an array"}
		}
		if len(w) == 0 || len(g) == 0 {
			return nil
		}
		return shapeDiff(at+"[0]", w[0], g[0])
	}
	if got != nil && kindOf(want) != kindOf(got) {
		return []string{at + " has another type"}
	}
	return nil
}

func kindOf(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "bool"
	}
	return "other"
}

// Both products serve a public repository's commits to an anonymous reader
// and answer a private one's 404 (routers/api/v1/api.go reqRepoReader).
func TestAnAnonymousClientResolvesOnlyAPublicRepositorysRefs(t *testing.T) {
	for name, p := range products {
		t.Run(name, func(t *testing.T) {
			f := seeded(t, p)
			secret := example
			secret.ID, secret.Name, secret.Private = 4, "secret", true
			f.AddRepo(&secret)
			f.Checks.AddCommit("example/secret", &giteatest.Commit{SHA: sha, Branches: []string{"main"}})
			c := f.Client(t, "")
			if got, err := c.ResolveRef(t.Context(), exampleRef, "main"); err != nil || got.SHA != sha {
				t.Errorf("anonymous ResolveRef of the public repository = (%+v, %v), want %s", got, err, sha)
			}
			_, err := c.ResolveRef(t.Context(), forgeapi.RepoRef{Family: forgeapi.FamilyGitea, Selector: "example/secret"}, "main")
			if e := asError(t, err); e.Kind != forgeapi.KindNotFound {
				t.Errorf("anonymous ResolveRef of the private repository = %v, want not found", e.Kind)
			}
		})
	}
}

// Both products resolve a ref by git's rules (GetSingleCommit reads it
// through the repository): a full or unique abbreviated id, a branch or a
// tag, bare or qualified as heads/ and tags/, an annotated tag peeled to its
// commit; the combined status of a tag is its commit's.
func TestTheFakeResolvesEveryRefFormTheGiteaFamilyTakes(t *testing.T) {
	const tagged = "2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c"
	for name, p := range products {
		t.Run(name, func(t *testing.T) {
			f := seeded(t, p)
			f.Checks.AddCommit(repo, &giteatest.Commit{SHA: tagged, Message: "Tagged commit", Parents: []string{sha}})
			f.Releases.AddTag(repo, &giteatest.Tag{Name: "v2.0.0", Commit: tagged, Message: "Annotated."})
			f.Releases.AddTag(repo, &giteatest.Tag{Name: "v2.0.1", Commit: tagged})
			c := f.Client(t, "example-token")
			for ref, want := range map[string]string{
				sha: sha, "main": sha, "heads/main": sha, "v1.0.0": sha, "tags/v1.0.0": sha, sha[:12]: sha,
				tagged: tagged, "v2.0.0": tagged, "tags/v2.0.0": tagged, "v2.0.1": tagged, "tags/v2.0.1": tagged, tagged[:7]: tagged,
				"HEAD": sha, strings.ToUpper(tagged[:7]): tagged, strings.ToUpper(sha): sha,
			} {
				if got, err := c.ResolveRef(t.Context(), exampleRef, ref); err != nil || got.SHA != want {
					t.Errorf("ResolveRef(%q) = (%q, %v), want %s", ref, got.SHA, err, want)
				}
			}
			for _, ref := range []string{"gone", "heads/v1.0.0", "tags/main"} {
				_, err := c.ResolveRef(t.Context(), exampleRef, ref)
				if e := asError(t, err); e.Kind != forgeapi.KindNotFound {
					t.Errorf("ResolveRef(%q) = %v, want not found: the repository holds no commit there", ref, e.Kind)
				}
			}
			f.Checks.AddStatus(repo, tagged, &giteatest.Status{ID: 2, State: "failure", Context: "example/lint", CreatedAt: day, UpdatedAt: day})
			if checks, err := c.CommitStatus(t.Context(), exampleRef, "v2.0.0"); err != nil || checks.Total != 1 || checks.Failing != 1 {
				t.Errorf("CommitStatus(v2.0.0) = (%+v, %v), want the tagged commit's one failing status", checks, err)
			}
		})
	}
}

// Both products make a tag from any revision, another tag included, an
// annotated source tag peeled (routers/api/v1/repo/tag.go:204 GetCommit),
// and open a pull request only between branches: a head naming a tag or a
// commit answers 422, one naming nothing 404, a branch wins over a tag of
// the same name (routers/api/v1/repo/pull.go:427), and each guess is an
// exact lookup, so a branch literally named refs/heads/odd is that branch
// and a branch named refs/tags/v9 is no tag v9 (modules/git/repo_ref.go:74-94).
func TestTheFakeTagsFromAnotherTagAndOpensAPullRequestBetweenBranches(t *testing.T) {
	const tagged = "2b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c"
	const odd = "3c2d1e0f9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d"
	for name, p := range products {
		t.Run(name, func(t *testing.T) {
			f := seeded(t, p)
			f.Checks.AddCommit(repo, &giteatest.Commit{SHA: tagged, Message: "Tagged commit", Parents: []string{sha}})
			f.Checks.AddCommit(repo, &giteatest.Commit{SHA: odd, Message: "Odd branches", Parents: []string{sha}, Branches: []string{"refs/heads/odd", "refs/tags/v9"}})
			f.Releases.AddTag(repo, &giteatest.Tag{Name: "heavy", Commit: tagged, Message: "Annotated."})
			f.Releases.AddTag(repo, &giteatest.Tag{Name: "example-other", Commit: tagged})
			c := f.Client(t, "example-token")
			for tagName, source := range map[string]string{"from-light": "v1.0.0", "from-heavy": "heavy"} {
				want := map[string]string{"v1.0.0": sha, "heavy": tagged}[source]
				if tag, err := c.CreateTag(t.Context(), exampleRef, forgeapi.NewTag{Name: tagName, Target: source}); err != nil || tag.Commit != want {
					t.Errorf("CreateTag(%s from %s) = (%q, %v), want %s", tagName, source, tag.Commit, err, want)
				}
			}
			if _, err := c.CreateRelease(t.Context(), exampleRef, forgeapi.NewRelease{TagName: "v3.0.0", Name: "Three", Target: "heavy"}); err != nil {
				t.Fatalf("CreateRelease from the tag heavy = %v", err)
			}
			if got, err := c.ResolveRef(t.Context(), exampleRef, "v3.0.0"); err != nil || got.SHA != tagged {
				t.Errorf("the release's tag names (%q, %v), want %s", got.SHA, err, tagged)
			}
			pr, err := c.CreatePR(t.Context(), exampleRef, forgeapi.NewPullRequest{SourceBranch: "example-other", TargetBranch: "main", Title: "Other"})
			if err != nil || pr.HeadSHA != sha {
				t.Errorf("CreatePR from example-other = (%q, %v), want the branch's head %s, not the tag's", pr.HeadSHA, err, sha)
			}
			for head, status := range map[string]int{
				"heavy": http.StatusUnprocessableEntity, tagged: http.StatusUnprocessableEntity, tagged[:8]: http.StatusUnprocessableEntity,
				"main": http.StatusUnprocessableEntity, "gone": http.StatusNotFound, "heads/example-other": http.StatusNotFound,
				"HEAD": http.StatusNotFound, strings.ToUpper(tagged[:8]): http.StatusNotFound, "0000000000000000000000000000000000000000": http.StatusNotFound,
				"v9": http.StatusNotFound,
			} {
				_, err := c.CreatePR(t.Context(), exampleRef, forgeapi.NewPullRequest{SourceBranch: head, TargetBranch: "main", Title: "Not a branch"})
				if e := asError(t, err); e.Status != status {
					t.Errorf("CreatePR from %s answered %d, want %d", head, e.Status, status)
				}
			}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.APIURL()+"/repos/"+repo+"/pulls", strings.NewReader(`{"title":"Full ref","head":"refs/heads/main","base":"example-other"}`))
			if err != nil {
				t.Fatalf("Setup: NewRequest: %v", err)
			}
			req.Header.Set("Authorization", "token example-token")
			resp, err := http.DefaultTransport.RoundTrip(req)
			if err != nil {
				t.Fatalf("POST the pull request: %v", err)
			}
			defer resp.Body.Close()
			opened, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusCreated || !strings.Contains(string(opened), `"ref":"main"`) {
				t.Errorf("a pull request from refs/heads/main = %d %s, want 201 from the branch main", resp.StatusCode, opened)
			}
			req, err = http.NewRequestWithContext(t.Context(), http.MethodPost, f.APIURL()+"/repos/"+repo+"/pulls", strings.NewReader(`{"title":"Odd","head":"refs/heads/odd","base":"main"}`))
			if err != nil {
				t.Fatalf("Setup: NewRequest: %v", err)
			}
			req.Header.Set("Authorization", "token example-token")
			resp, err = http.DefaultTransport.RoundTrip(req)
			if err != nil {
				t.Fatalf("POST the pull request: %v", err)
			}
			defer resp.Body.Close()
			opened, _ = io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusCreated || !strings.Contains(string(opened), `"ref":"refs/heads/odd"`) || !strings.Contains(string(opened), `"sha":"`+odd+`"`) {
				t.Errorf("a pull request from the branch named refs/heads/odd = %d %s, want 201 from that branch", resp.StatusCode, opened)
			}
		})
	}
}

// Both products store a status written by any revision at that revision's
// commit (CreateCommitStatus reads it through GetCommit).
func TestAStatusWrittenByATagIsTheTaggedCommits(t *testing.T) {
	for name, p := range products {
		t.Run(name, func(t *testing.T) {
			f := seeded(t, p)
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.APIURL()+"/repos/"+repo+"/statuses/v1.0.0", strings.NewReader(`{"state":"failure","context":"example/tagged"}`))
			if err != nil {
				t.Fatalf("Setup: NewRequest: %v", err)
			}
			req.Header.Set("Authorization", "token example-token")
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultTransport.RoundTrip(req)
			if err != nil {
				t.Fatalf("POST the status: %v", err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("POST the status = %d, want 201", resp.StatusCode)
			}
			checks, err := f.Client(t, "example-token").CommitStatus(t.Context(), exampleRef, sha)
			if err != nil || checks.Failing != 1 {
				t.Errorf("CommitStatus(%s) = (%+v, %v), want the status written by the tag v1.0.0", sha, checks, err)
			}
		})
	}
}

func asError(t *testing.T, err error) *forgeapi.Error {
	t.Helper()
	e, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Fatalf("error = %v, want a *forgeapi.Error", err)
	}
	return e
}

// TestTheCombinedStateIsTheProductsRule holds the combined status route to
// the products' rule: failure where any context errored, failed or warned,
// success where every one succeeded or was skipped, pending otherwise
// (gitea-src modules/commitstatus/commit_status.go:61-81).
func TestTheCombinedStateIsTheProductsRule(t *testing.T) {
	for _, c := range []struct {
		name, want string
		states     []string
	}{
		{name: "a_warning", states: []string{"success", "warning"}, want: "failure"},
		{name: "an_error", states: []string{"error", "pending"}, want: "failure"},
		{name: "a_skip", states: []string{"success", "skipped"}, want: "success"},
		{name: "a_pending", states: []string{"success", "pending"}, want: "pending"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := seeded(t, forgeapi.ProductGitea)
			for i, state := range c.states {
				body := `{"state":"` + state + `","context":"ctx` + strconv.Itoa(i) + `"}`
				if status, got := send(t, http.MethodPost, f.APIURL()+"/repos/"+repo+"/statuses/"+sha, body); status != http.StatusCreated {
					t.Fatalf("Setup: status write = %d %s", status, got)
				}
			}
			_, got := send(t, http.MethodGet, f.APIURL()+"/repos/"+repo+"/commits/"+sha+"/status", "")
			var combined struct {
				State string `json:"state"`
			}
			if err := json.Unmarshal(got, &combined); err != nil {
				t.Fatalf("decoding %s: %v", got, err)
			}
			// The seeded example/build success is a third context.
			if combined.State != c.want {
				t.Errorf("combined state of %q and a success = %q, want %q", c.states, combined.State, c.want)
			}
		})
	}
}

func TestFakeServesThePullRequestReads(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitea, forgeapi.ProductForgejo} {
		t.Run(p.String(), func(t *testing.T) {
			f := seeded(t, p)
			c := f.Client(t, "example-token")
			page, err := c.ListPRs(t.Context(), exampleRef)
			if err != nil || len(page.Items) != 1 || page.RepoForgeID != example.ID {
				t.Fatalf("ListPRs = (%+v, %v), want the one pull request of repository %d", page, err, example.ID)
			}
			if a := page.Items[0].Action; a.Checks != forgeapi.CheckPassing || a.Approvals != 2 || a.ChangesRequested != 1 || a.MergeBlocked != forgeapi.MergeBlockNone {
				t.Errorf("ListPRs row action = %+v, want the passing status, two approvals, one change request and an unprotected target", a)
			}
			if !page.Items[0].ReviewRequested || page.Items[0].DueDate.IsZero() {
				t.Errorf("ListPRs row = %+v, want the user's own review asked for and the due date", page.Items[0])
			}
			if page, err := c.ListPRs(t.Context(), exampleRef, forgeapi.WithState(forgeapi.ListStateClosed)); err != nil || len(page.Items) != 0 {
				t.Errorf("ListPRs(closed) = (%+v, %v), want none", page, err)
			}
			if got, err := c.ReadPR(t.Context(), exampleRef, forgeapi.PRRef{Number: 1}); err != nil || got.Comments != 3 {
				t.Errorf("ReadPR(1) = (%+v, %v), want it with both comment counts", got, err)
			}
			var fe *forgeapi.Error
			if _, err := c.ReadPR(t.Context(), exampleRef, forgeapi.PRRef{Number: 2}); !errors.As(err, &fe) || fe.Code != forgeapi.CodeRepoOrPRNotVisible {
				t.Errorf("ReadPR(2) = %v, want %s", err, forgeapi.CodeRepoOrPRNotVisible)
			}
		})
	}
}

// A protected target counts only official approvals not dismissed
// (models/issues/pull.go:766-781), and an unknown branch is a 404
// (routers/api/v1/repo/branch.go:32-90), which leaves the block unknown.
func TestFakeServesTheTargetBranchAMergeBlockReads(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitea, forgeapi.ProductForgejo} {
		t.Run(p.String(), func(t *testing.T) {
			f := seeded(t, p)
			f.Pulls.AddBranch(repo, &giteatest.Branch{Name: "release", Protected: true, RequiredApprovals: 2, EnableStatusCheck: true, StatusCheckContexts: []string{"example/build"}})
			for _, n := range []int{2, 3} {
				f.Pulls.Add(repo, &giteatest.PullRequest{
					Number: n, Title: "t", State: "open", Author: "example-user", HeadRef: "f", HeadSHA: sha, BaseRef: []string{"", "", "release", "gone"}[n],
					Mergeable: true, BaseSHA: "b1", MergeBase: "b1",
					Reviews: []giteatest.Review{{ID: 1, ReviewerID: 1, State: "APPROVED", Official: true}, {ID: 2, ReviewerID: 2, State: "APPROVED"}},
				})
			}
			c := f.Client(t, "example-token")
			for n, want := range map[int]forgeapi.MergeBlockReason{2: forgeapi.MergeBlockApprovals, 3: forgeapi.MergeBlockUnknown} {
				if got, err := c.ReadPR(t.Context(), exampleRef, forgeapi.PRRef{Number: n}); err != nil || got.Action.MergeBlocked != want {
					t.Errorf("ReadPR(%d) = (%+v, %v), want %v", n, got.Action, err, want)
				}
			}
		})
	}
}

// The fake arms after the merge's waiting reason, refuses a second
// schedule with the standing schedule's 409, which the client reads as
// armed by an earlier call, and cancels, as each product's merge handler
// does.
func TestFakeArmsRefusesASecondScheduleAndCancels(t *testing.T) {
	for _, p := range []forgeapi.Product{forgeapi.ProductGitea, forgeapi.ProductForgejo} {
		t.Run(p.String(), func(t *testing.T) {
			f := giteatest.New(t, p)
			f.SetUser(&giteatest.User{ID: 1, Login: "example-user"})
			f.AddRepo(&giteatest.Repo{ID: 3, Owner: "example", Name: "example", DefaultBranch: "main"})
			f.Pulls.Add("example/example", &giteatest.PullRequest{Number: 1, Title: "t", State: "open", Author: "example-user", HeadRef: "f", HeadSHA: sha, BaseRef: "main", ChecksPending: true})
			c := f.Client(t, "example-token")
			ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitea, Selector: "example/example"}
			req := forgeapi.MergeRequest{RepoForgeID: 3, HeadSHA: sha, BaseRef: "main", Intent: forgeapi.IntentNoSquash, AutoMerge: true, ArmLatestHead: true}
			got, err := c.MergePR(t.Context(), ref, forgeapi.PRRef{Number: 1}, req)
			if err != nil || got.State != forgeapi.MergeArmed {
				t.Fatalf("MergePR = (%+v, %v), want armed after the waiting reason", got, err)
			}
			if again, err := c.MergePR(t.Context(), ref, forgeapi.PRRef{Number: 1}, req); err != nil || again.State != forgeapi.MergeArmed || again.Attributed {
				t.Errorf("MergePR again = (%+v, %v), want the standing schedule's 409 armed and not attributed", again, err)
			}
			if err := c.CancelAutoMerge(t.Context(), ref, forgeapi.PRRef{Number: 1}, forgeapi.CancelRequest{RepoForgeID: 3, HeadSHA: sha, BaseRef: "main"}); err != nil {
				t.Errorf("CancelAutoMerge = %v, want nil", err)
			}
		})
	}
}

// Each product declares and serves the issue lock, the run listing and the
// run re-runs from its release: Gitea's lock from 1.24, its run listing from
// 1.25 and both re-runs from 1.26 (the API documents gitea-src v1.23.8,
// v1.24.0, v1.25.0 and v1.26.0 ship), Forgejo's lock and whole-run re-run
// from 17 (forgejo-src v16.0.5 and v17.0.0). A dev build of a release's .0
// may predate the route, so it reads as the release before.
func TestEachProductDeclaresAndServesTheLockAndRerunFromItsRelease(t *testing.T) {
	const (
		document = "/swagger.v1.json"
		lockPath = "/repos/{owner}/{repo}/issues/{index}/lock"
		runsPath = "/repos/{owner}/{repo}/actions/runs"
	)
	type route struct{ declared, sent string }
	giteaReruns := []route{
		{"/repos/{owner}/{repo}/actions/runs/{run}/rerun", "/rerun"},
		{"/repos/{owner}/{repo}/actions/runs/{run}/rerun-failed-jobs", "/rerun-failed-jobs"},
	}
	forgejoReruns := []route{{"/repos/{owner}/{repo}/actions/runs/{run_id}/rerun", "/rerun"}}
	for _, c := range []struct {
		version           string
		product           forgeapi.Product
		lock, runs, rerun bool
	}{
		{"1.23.8", forgeapi.ProductGitea, false, false, false},
		{"1.24.0+dev-12-gabcdef0", forgeapi.ProductGitea, false, false, false},
		{"1.24.0", forgeapi.ProductGitea, true, false, false},
		{"1.25.0", forgeapi.ProductGitea, true, true, false},
		{"1.26.0+dev-1-gabcdef0", forgeapi.ProductGitea, true, true, false},
		{"1.26.0", forgeapi.ProductGitea, true, true, true},
		{"1.26.1+dev-1-gabcdef0", forgeapi.ProductGitea, true, true, true},
		{"28", forgeapi.ProductGitea, true, true, true},
		{"28.0.0", forgeapi.ProductGitea, true, true, true},
		{"16.0.5+gitea-1.22.0", forgeapi.ProductForgejo, false, true, false},
		{"17.0.0-dev-1234-gabcdef0+gitea-1.22.0", forgeapi.ProductForgejo, false, true, false},
		{"17+gitea-1.22.0", forgeapi.ProductForgejo, true, true, true},
		{"17.0.0+gitea-1.22.0", forgeapi.ProductForgejo, true, true, true},
	} {
		t.Run(c.product.String()+"_"+c.version, func(t *testing.T) {
			f := seeded(t, c.product)
			f.SetVersion(c.version)
			reruns := giteaReruns
			if c.product == forgeapi.ProductForgejo {
				reruns = forgejoReruns
			}
			status, got := send(t, http.MethodGet, f.WebURL()+document, "")
			var doc struct {
				Paths map[string]json.RawMessage `json:"paths"`
			}
			if status != http.StatusOK || json.Unmarshal(got, &doc) != nil {
				t.Fatalf("GET %s = %d %s, want the API document", document, status, got)
			}
			if _, ok := doc.Paths[lockPath]; ok != c.lock {
				t.Errorf("document declares the lock %v, want %v", ok, c.lock)
			}
			lock := f.APIURL() + "/repos/" + repo + "/issues/1/lock"
			status, _ = send(t, http.MethodPut, lock, `{"lock_reason":"resolved","reason":"resolved"}`)
			if served := status != http.StatusNotFound; served != c.lock {
				t.Errorf("PUT lock = %d, served %v, want %v", status, served, c.lock)
			}
			if status, _ := sendAs(t, "", http.MethodPut, lock, `{"reason":"resolved"}`); !c.lock && status != http.StatusNotFound {
				t.Errorf("anonymous PUT lock = %d, want the unregistered route's 404", status)
			}
			if _, ok := doc.Paths[runsPath]; ok != c.runs {
				t.Errorf("document declares %s %v, want %v", runsPath, ok, c.runs)
			}
			status, _ = send(t, http.MethodGet, f.APIURL()+"/repos/"+repo+"/actions/runs", "")
			if served := status != http.StatusNotFound; served != c.runs {
				t.Errorf("GET runs = %d, served %v, want %v", status, served, c.runs)
			}
			for _, r := range reruns {
				if _, ok := doc.Paths[r.declared]; ok != c.rerun {
					t.Errorf("document declares %s %v, want %v", r.declared, ok, c.rerun)
				}
				target := f.APIURL() + "/repos/" + repo + "/actions/runs/31" + r.sent
				status, _ := send(t, http.MethodPost, target, "")
				if served := status != http.StatusNotFound; served != c.rerun {
					t.Errorf("POST %s = %d, served %v, want %v", r.sent, status, served, c.rerun)
				}
				if status, _ := sendAs(t, "", http.MethodPost, target, ""); !c.rerun && status != http.StatusNotFound {
					t.Errorf("anonymous POST %s = %d, want the unregistered route's 404", r.sent, status)
				}
			}
		})
	}
}

// Gitea 28 answers an annotated tag's message as git stores it, ending in
// the newline git appends; 1.27 and Forgejo answer it as sent (measured
// on Gitea 28.0.0, 13 Dec).
func TestGitea28AnswersATagMessageAsGitStoresIt(t *testing.T) {
	for _, c := range []struct {
		name, version, want string
		p                   forgeapi.Product
	}{
		{name: "gitea_1.27", p: forgeapi.ProductGitea, want: "Example tag."},
		{name: "gitea_28", p: forgeapi.ProductGitea, version: "28.0.0", want: "Example tag.\n"},
		{name: "forgejo_17", p: forgeapi.ProductForgejo, want: "Example tag."},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := seeded(t, c.p)
			if c.version != "" {
				f.SetVersion(c.version)
			}
			status, got := send(t, http.MethodGet, f.APIURL()+"/repos/"+repo+"/tags", "")
			var rows []struct {
				Message string `json:"message"`
			}
			if status != http.StatusOK || json.Unmarshal(got, &rows) != nil || len(rows) != 1 || rows[0].Message != c.want {
				t.Errorf("GET tags = %d %s, want one tag with message %q", status, got, c.want)
			}
		})
	}
}

// Each release answers a commit's combined status as its route does
// (routers/api/v1/repo/status.go GetCombinedCommitStatusByRef at Forgejo
// v15.0.9 and v17.0.1, Gitea v1.24.0, v1.25.0 and v1.26.0): Forgejo and
// Gitea before 1.25 answer a page holding no status with every field zero
// and no X-Total-Count, Gitea from 1.25 names the commit and the count on
// every page, and Gitea from 1.26 alone links the next page. The client
// reads a commit and a pull request head with no status as no check.
func TestEachReleaseAnswersACommitWithNoStatusAsItsRouteDoes(t *testing.T) {
	const bare = "9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d" // the seeded root, which holds no status
	for _, test := range []struct {
		name, version string
		p             forgeapi.Product
		named, linked bool
	}{
		{"forgejo_15", "15.0.9+gitea-1.22.0", forgeapi.ProductForgejo, false, false},
		{"forgejo_17", "17.0.3+gitea-1.22.0", forgeapi.ProductForgejo, false, false},
		{"gitea_1.24", "1.24.0", forgeapi.ProductGitea, false, false},
		{"gitea_1.25", "1.25.0", forgeapi.ProductGitea, true, false},
		{"gitea_1.26", "1.26.0", forgeapi.ProductGitea, true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := seeded(t, test.p)
			f.SetVersion(test.version)
			for i := range 50 {
				f.Checks.AddStatus(repo, sha, &giteatest.Status{ID: int64(100 + i), State: "success", Context: "example/c" + strconv.Itoa(i), CreatedAt: day, UpdatedAt: day})
			}
			for _, read := range []struct {
				name, at          string
				page, rows, count int
			}{
				{"no_status", bare, 1, 0, 0},
				{"past_the_last", sha, 3, 0, 51},
				{"more_follow", sha, 1, 50, 51},
			} {
				status, header, body := fetch(t, f.APIURL()+"/repos/"+repo+"/commits/"+read.at+"/status?limit=50&page="+strconv.Itoa(read.page))
				var got struct {
					Repository json.RawMessage   `json:"repository"`
					SHA        string            `json:"sha"`
					Statuses   []json.RawMessage `json:"statuses"`
				}
				if status != http.StatusOK || json.Unmarshal(body, &got) != nil {
					t.Fatalf("%s: GET = %d %s, want a combined status", read.name, status, body)
				}
				wantSHA, wantCount := read.at, strconv.Itoa(read.count)
				if read.rows == 0 && !test.named {
					wantSHA, wantCount = "", ""
					if string(got.Repository) != "null" {
						t.Errorf("%s: repository %s, want the zero answer's null", read.name, got.Repository)
					}
				}
				if got.SHA != wantSHA || len(got.Statuses) != read.rows || header.Get("X-Total-Count") != wantCount {
					t.Errorf("%s: sha %q, %d statuses, X-Total-Count %q, want %q, %d, %q", read.name, got.SHA, len(got.Statuses), header.Get("X-Total-Count"), wantSHA, read.rows, wantCount)
				}
				link, want := header.Get("Link"), test.linked && read.rows == 50
				target, isNext := strings.CutSuffix(link, `>; rel="next"`)
				next, err := url.Parse(strings.TrimPrefix(target, "<"))
				route, _ := url.Parse(f.APIURL() + "/repos/" + repo + "/commits/" + read.at + "/status")
				if (link != "") != want || want && (!isNext || err != nil || next.Path != route.Path || next.Query().Get("page") != "2") {
					t.Errorf("%s: Link %q, want a next link to this route's page 2 %v", read.name, link, want)
				}
			}
			f.Pulls.Add(repo, &giteatest.PullRequest{
				Number: 2, Title: "Bare head", State: "open", Author: "example-user", HeadRef: "example-bare", HeadSHA: bare, BaseRef: "main",
				Mergeable: true, CreatedAt: day, UpdatedAt: day,
			})
			c := f.Client(t, "example-token")
			if checks, err := c.CommitStatus(t.Context(), exampleRef, bare); err != nil || checks.Ref != bare || checks.State != forgeapi.CheckUnknown || checks.Total != 0 || checks.Partial != nil {
				t.Errorf("CommitStatus(%s) = (%+v, %v), want no check at the commit asked", bare, checks, err)
			}
			if checks, err := c.CommitStatus(t.Context(), exampleRef, sha); err != nil || checks.Ref != sha || checks.Passing != 51 || checks.Partial != nil {
				t.Errorf("CommitStatus(%s) = (%d passing, %+v, %v), want 51 over two pages", sha, checks.Passing, checks.Partial, err)
			}
			page, err := c.ListPRs(t.Context(), exampleRef)
			at := slices.IndexFunc(page.Items, func(pr forgeapi.PullRequest) bool { return pr.Ref.Number == 2 })
			if err != nil || len(page.Items) != 2 || at < 0 || page.Items[at].Action.Checks != forgeapi.CheckUnknown || page.Items[at].Action.ChecksTotal != 0 || page.Items[at].Partial != nil {
				t.Errorf("ListPRs = (%+v, %v), want both rows, the bare head's checks unknown and unmarked", page.Items, err)
			}
			if got, err := c.ReadPR(t.Context(), exampleRef, forgeapi.PRRef{Number: 2}); err != nil || got.Action.Checks != forgeapi.CheckUnknown || got.Action.ChecksTotal != 0 || got.Partial != nil {
				t.Errorf("ReadPR(2) = (%+v, %v), want its checks unknown and unmarked", got.Action, err)
			}
		})
	}
}

// A bare major is that major's .0 release, so "28" serves Gitea 28's run
// approval and "17" Forgejo 17's lock.
func TestABareMajorIsItsFirstRelease(t *testing.T) {
	gitea := seeded(t, forgeapi.ProductGitea)
	gitea.SetVersion("28")
	if status, got := send(t, http.MethodPost, gitea.APIURL()+"/repos/"+repo+"/actions/runs/31/approve", ""); status == http.StatusNotFound {
		t.Errorf("Gitea 28 POST approve = %d %s, want the route served", status, got)
	}
	forgejo := seeded(t, forgeapi.ProductForgejo)
	forgejo.SetVersion("17")
	if status, got := send(t, http.MethodPut, forgejo.APIURL()+"/repos/"+repo+"/issues/1/lock", `{"reason":"resolved"}`); status == http.StatusNotFound {
		t.Errorf("Forgejo 17 PUT lock = %d %s, want the route served", status, got)
	}
}
