package gitlabtest_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/gitlab/gitlabtest"
)

// The canonical subject the conformance fixtures carry.
const (
	sha       = "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d"
	projectID = 3
)

var (
	user    = gitlabtest.User{ID: 42, NamespaceID: 42, Username: "example-user", Name: "Example User", Email: "example-user@forge.example", Scopes: []string{"api"}, CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	group   = gitlabtest.Namespace{ID: 7, Path: "example", Name: "example", Kind: forgeapi.OwnerOrg}
	project = gitlabtest.Project{
		ID: projectID, Path: "example/example", Name: "Example", Description: "Example repository.", DefaultBranch: "main",
		Visibility: "public", MergeMethod: "merge", SquashOption: "default_off", Topics: []string{"example"}, AccessLevel: 50,
		IssuesEnabled: true, MergeTrains: true, CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), LastActivityAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
	}
	exampleRef = forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: "example/example"}
)

// seeded is a fake holding the canonical subject: the user, its group, one
// project with an issue, a label, a pipeline, a commit with a status, a
// release with a link, and its tag.
func seeded(t *testing.T) *gitlabtest.Fake {
	t.Helper()
	f := gitlabtest.New(t)
	f.SetUser(&user)
	f.Add(group)
	f.Add(gitlabtest.Namespace{ID: 43, UserID: 43, Path: "example-reviewer", Name: "example-reviewer", Kind: forgeapi.OwnerUser})
	f.AddProject(&project)
	f.Issues.AddLabel(projectID, gitlabtest.Label{ID: 31, Name: "example-label", Color: "#EDEDED", Description: "Example label."})
	f.Issues.Add(projectID, &gitlabtest.Issue{
		ID: 11, IID: 1, Title: "Example issue", Description: "Example issue body.", State: "opened", IssueType: "issue",
		Author: "example-user", Labels: []string{"example-label"}, Notes: 3, DueDate: "2026-01-20", Locked: true,
		CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
	})
	f.MergeRequests.Add(projectID, &gitlabtest.MergeRequest{
		IID: 1, Title: "Example pull request", Description: "Example body.", State: "opened", Author: "example-user",
		SourceBranch: "example-feature", SourceProject: "example/example", TargetBranch: "main", HeadSHA: sha,
		Mergeable: true, AutoMerge: true, DetailedMergeStatus: "MERGEABLE", PipelineStatus: "SUCCESS", Labels: []string{"example-label"}, Notes: 3,
		Approvals: 2, Reviewers: []gitlabtest.Reviewer{{UserID: 100, State: "APPROVED"}, {UserID: 101, State: "REQUESTED_CHANGES"}, {UserID: user.ID, State: "UNREVIEWED"}},
		CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		PreparedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), MergeAfter: time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC),
		BuildStartedAt: time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC), BuildFinishedAt: time.Date(2026, 1, 1, 2, 0, 0, 0, time.UTC),
		DeployedAt: time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC),
	})
	f.Pipelines.Add(projectID, &gitlabtest.Pipeline{
		ID: 31, IID: 4, Ref: "main", SHA: sha, Status: "running", Source: "push", Name: "build", User: "example-user",
		CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), UpdatedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		StartedAt: time.Date(2026, 1, 1, 0, 1, 0, 0, time.UTC), Duration: 60, QueuedDuration: 60,
	})
	// The canonical commit's parent, a root holding no file: no list under a
	// path lists it.
	f.Pipelines.AddCommit(projectID, &gitlabtest.Commit{SHA: "9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d", CommittedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	f.Pipelines.AddCommit(projectID, &gitlabtest.Commit{
		SHA: sha, Title: "Example commit.", Message: "Example commit.\n\nThe example body.", Author: "Example User", Branches: []string{"main", "example-feature"},
		Parents: []string{"9e8d7c6b5a4f3e2d1c0b9a8f7e6d5c4b3a2f1e0d"}, AuthoredAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), CommittedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		Files: map[string]gitlabtest.File{"docs/a.txt": {Content: []byte("hello")}},
	})
	f.Pipelines.AddStatus(projectID, sha, &gitlabtest.Status{
		ID: 93, Name: "example/build", Status: "success", Ref: "main", Description: "Example build.", TargetURL: "https://ci.example/build/1",
		PipelineID: 101, CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), StartedAt: time.Date(2026, 1, 1, 0, 1, 0, 0, time.UTC),
		FinishedAt: time.Date(2026, 1, 1, 0, 2, 0, 0, time.UTC),
	})
	f.Releases.AddTag(projectID, &gitlabtest.Tag{Name: "v1.0.0", Commit: sha, Target: sha, Message: "Example tag.", Protected: true, CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	f.Releases.Add(projectID, &gitlabtest.Release{
		TagName: "v1.0.0", Name: "Example release", Description: "Example release notes.", Commit: sha, Author: "example-user",
		CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), ReleasedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Links: []gitlabtest.Link{{ID: 51, Name: "example.tar.gz", URL: "https://forge.example/example.tar.gz", LinkType: "package"}},
	})
	return f
}

// readQueries is the query each recorded read is sent with where its
// answer's shape depends on one, as the client sends it.
var readQueries = map[string]string{
	"GET /api/v4/projects/example%2Fexample/issues": "with_labels_details=true",
	"GET /api/v4/issues":                            "scope=created_by_me&state=opened&with_labels_details=true",
	"GET /api/v4/projects/example%2Fexample/labels": "with_counts=true",
}

// writeRequests is each write route of the fixtures with the body that
// drives it, as GitLab's API documentation states the route's parameters.
var writeRequests = map[string]string{
	"PUT /api/v4/projects/3/merge_requests/1/merge":                             `{"sha":"` + sha + `"}`,
	"POST /api/v4/projects/3/merge_requests/1/cancel_auto_merge":                ``,
	"POST /api/v4/projects/example%2Fexample/issues":                            `{"title":"Example issue","description":"Example issue body.","labels":["example-label"],"due_date":"2026-01-20"}`,
	"PUT /api/v4/projects/example%2Fexample/issues/1":                           `{"state_event":"close"}`,
	"POST /api/v4/projects/example%2Fexample/issues/1/notes":                    `{"body":"Example comment."}`,
	"POST /api/v4/projects/example%2Fexample/labels":                            `{"name":"other-label","color":"#EDEDED","description":"Example label."}`,
	"PUT /api/v4/projects/example%2Fexample/labels/example-label":               `{"description":"Example label."}`,
	"DELETE /api/v4/projects/example%2Fexample/labels/example-label":            ``,
	"POST /api/v4/projects/example%2Fexample/pipelines/{}/cancel":               ``,
	"POST /api/v4/projects/example%2Fexample/pipelines/{}/retry":                ``,
	"POST /api/v4/projects/example%2Fexample/statuses/" + sha:                   `{"state":"success","name":"example/build","description":"Example build.","target_url":"https://ci.example/build/1"}`,
	"POST /api/v4/projects/example%2Fexample/releases":                          `{"tag_name":"v1.0.1","ref":"` + sha + `","name":"Example release","description":"Example release notes.","assets":{"links":[{"name":"example.tar.gz","url":"https://forge.example/example.tar.gz","link_type":"package"}]}}`,
	"PUT /api/v4/projects/example%2Fexample/releases/v1.0.0":                    `{"name":"Example release"}`,
	"DELETE /api/v4/projects/example%2Fexample/releases/v1.0.0":                 ``,
	"POST /api/v4/projects/example%2Fexample/releases/v1.0.0/assets/links":      `{"name":"other.tar.gz","url":"https://forge.example/other.tar.gz","link_type":"package"}`,
	"DELETE /api/v4/projects/example%2Fexample/releases/v1.0.0/assets/links/51": ``,
	"POST /api/v4/projects/example%2Fexample/repository/tags":                   `{"tag_name":"v1.0.1","ref":"` + sha + `","message":"Example tag."}`,
	"DELETE /api/v4/projects/example%2Fexample/repository/tags/v1.0.0":          ``,
	"PUT /api/v4/projects/example%2Fexample":                                    `{"description":"Example repository."}`,
	"POST /api/v4/projects/example%2Fexample/archive":                           ``,
	"POST /api/v4/projects/example%2Fexample/unarchive":                         ``,
	"POST /api/v4/projects/example%2Fexample/merge_requests":                    `{"title":"Example pull request","description":"Example body.","source_branch":"example-feature","target_branch":"main","labels":["example-label"]}`,
	"PUT /api/v4/projects/example%2Fexample/merge_requests/1":                   `{"state_event":"close"}`,
	"POST /api/v4/projects/3/pipelines/{}/retry":                                ``,
	"POST /api/v4/projects/example%2Fexample/merge_requests/1/notes":            `{"body":"Example comment."}`,
	"PUT /api/v4/projects/example%2Fexample/merge_requests/1/rebase":            ``,
}

// documentRequests is the document each fixture holding one sends, by the
// fixture's file name; unserved is the fixture documents the fake does not
// answer, with why.
var (
	documentRequests = map[string]string{
		"Client.ListOwners.json":        `{"operationName":"CurrentNamespace","variables":{}}`,
		"Client.ListPRs.json":           `{"operationName":"PRList","variables":{"fullPath":"example/example","state":"opened","first":100,"mergeState":true,"reviews":true}}`,
		"Client.ReadPR.json":            `{"operationName":"PRRead","variables":{"fullPath":"example/example","iid":"1","reviews":true}}`,
		"Client.SetDraft.json":          `{"operationName":"SetDraft","variables":{"projectPath":"example/example","iid":"1","draft":true}}`,
		"Client.RequestReview.json":     `{"operationName":"AddReviewers","variables":{"projectPath":"example/example","iid":"1","reviewers":["example-reviewer"]}}`,
		"Client.RerunFailedChecks.json": `{"operationName":"RerunHead","variables":{"fullPath":"example/example","iid":"1"}}`,
	}
	unserved = map[string]string{
		"Client.GrantCaps.json": "the grant probe reads a merge request, which this fake holds none of",
	}
)

type fixtureRoute struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   json.RawMessage `json:"body"`
	// Query is the keys the recorded request carried, each at its value, or
	// absent where it names null; Text is an answer that is not JSON,
	// compared byte for byte.
	Query   map[string]*string `json:"query"`
	Text    *string            `json:"text"`
	Status  int                `json:"status"`
	GraphQL bool               `json:"graphql"`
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

// TestFakesAnswerAsRecorded holds every route of the GitLab conformance
// fixtures to the fake's answer on a freshly seeded fake: the recorded
// status, and each member the fixture's body holds, held by the fake's with
// the same JSON type.
func TestFakesAnswerAsRecorded(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "conformance", "testdata", "gitlab", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("Setup: no GitLab fixtures: %v", err)
	}
	checked := 0
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("Setup: %v", err)
		}
		var fx struct {
			Routes []fixtureRoute `json:"routes"`
		}
		if err := json.Unmarshal(b, &fx); err != nil {
			t.Fatalf("Setup: decoding %s: %v", file, err)
		}
		base := filepath.Base(file)
		for _, w := range fx.Routes {
			if _, skip := unserved[base]; skip && w.GraphQL {
				continue
			}
			t.Run(base+"_"+w.Method+strings.ReplaceAll(w.Path, "/", "_"), func(t *testing.T) {
				answerAsRecorded(t, base, &w)
			})
			checked++
		}
	}
	if checked < 50 {
		t.Errorf("checked %d recorded routes, want every route of the fixtures", checked)
	}
}

func answerAsRecorded(t *testing.T, file string, w *fixtureRoute) {
	t.Helper()
	f := seeded(t)
	method, target, body := w.Method, strings.TrimSuffix(f.APIURL(), "/api/v4")+strings.ReplaceAll(w.Path, "/{}", "/31"), ""
	key := w.Method + " " + w.Path
	switch {
	case w.GraphQL:
		doc, ok := documentRequests[file]
		if !ok {
			t.Fatalf("Setup: no document request for %s", file)
		}
		method, target, body = http.MethodPost, f.WebURL()+"/api/graphql", doc
	case w.Method != http.MethodGet:
		req, ok := writeRequests[key]
		if !ok {
			t.Fatalf("Setup: no request for %s", key)
		}
		body = req
	}
	if q := sentQuery(t, readQueries[key], w.Query); q != "" {
		target += "?" + q
	}
	r, err := http.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	r.Header.Set("PRIVATE-TOKEN", "glpat-example")
	r.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatalf("%s: %v", key, err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	want := w.Status
	if want == 0 {
		want = http.StatusOK
	}
	if resp.Header.Get("X-Gitlab-Meta") == "" {
		t.Errorf("%s answered no X-Gitlab-Meta, the witness every GitLab answer carries", key)
	}
	if resp.StatusCode != want {
		t.Fatalf("%s = %d %s, want %d", key, resp.StatusCode, got, want)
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
	recordedBody, servedBody := decode(t, w.Body), decode(t, got)
	for _, d := range shapeDiff("", recordedBody, servedBody) {
		t.Errorf("%s: %s", key, d)
	}
	if _, rest, ok := strings.Cut(w.Path, "/repository/commits"); ok && w.Method == http.MethodGet && (rest == "" || len(rest) > 1 && rest[0] == '/' && !strings.Contains(rest[1:], "/")) {
		recorded, served := commitWebURLs(t, key, recordedBody), commitWebURLs(t, key, servedBody)
		for i := range recorded {
			recorded[i] = strings.Replace(recorded[i], "https://forge.example", f.WebURL(), 1)
		}
		if !slices.Equal(recorded, served) {
			t.Errorf("%s answered the commits' web_url %q, want %q as recorded", key, served, recorded)
		}
	}
}

func commitWebURLs(t *testing.T, key string, v any) []string {
	t.Helper()
	rows, ok := v.([]any)
	if !ok {
		rows = []any{v}
	}
	out := make([]string, len(rows))
	for i, row := range rows {
		m, _ := row.(map[string]any)
		u, ok := m["web_url"].(string)
		if !ok {
			t.Errorf("%s: commit row %d holds no web_url string", key, i)
		}
		out[i] = u
	}
	return out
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

// asError is err as a *forgeapi.Error. Any other error, nil included, is
// reported and answers a zero Error, so the case's later checks still run.
func asError(t *testing.T, err error) *forgeapi.Error {
	t.Helper()
	e, ok := errors.AsType[*forgeapi.Error](err)
	if !ok {
		t.Errorf("error %v (%T), want a *forgeapi.Error", err, err)
		return &forgeapi.Error{}
	}
	return e
}

func TestFakeServesTheMergeRequestReads(t *testing.T) {
	f := seeded(t)
	c := f.Client(t, "glpat-example")
	page, err := c.ListPRs(t.Context(), exampleRef)
	if err != nil || len(page.Items) != 1 || page.RepoForgeID != projectID {
		t.Fatalf("ListPRs = (%+v, %v), want the one merge request of project %d", page, err, projectID)
	}
	if a := page.Items[0].Action; a.Checks != forgeapi.CheckPassing || a.Approvals != 2 || a.ChangesRequested != 1 || a.MergeBlocked != forgeapi.MergeBlockNone {
		t.Errorf("ListPRs row action = %+v, want a passing pipeline, two approvals, one change request and nothing blocking", a)
	}
	if page, err := c.ListPRs(t.Context(), exampleRef, forgeapi.WithState(forgeapi.ListStateMerged)); err != nil || len(page.Items) != 0 {
		t.Errorf("ListPRs(merged) = (%+v, %v), want none", page, err)
	}
	if !page.Items[0].ReviewRequested || page.Items[0].PreparedAt.IsZero() {
		t.Errorf("ListPRs row = %+v, want the user's own review asked for and its prepared time", page.Items[0])
	}
	got, err := c.ReadPR(t.Context(), exampleRef, forgeapi.PRRef{Number: 1})
	if err != nil || got.Title != "Example pull request" || !got.LatestBuildFinishedAt.Equal(time.Date(2026, 1, 1, 2, 0, 0, 0, time.UTC)) {
		t.Errorf("ReadPR(1) = (%+v, %v), want it with the single answer's build times", got, err)
	}
	var fe *forgeapi.Error
	if _, err := c.ReadPR(t.Context(), exampleRef, forgeapi.PRRef{Number: 2}); !errors.As(err, &fe) || fe.Code != forgeapi.CodePRNotFound {
		t.Errorf("ReadPR(2) = %v, want %s", err, forgeapi.CodePRNotFound)
	}
}

// The fake merges, arms onto a train and cancels as GitLab's merge routes
// do, read back through the client.
func TestFakeMergesArmsAndCancels(t *testing.T) {
	const head = "1f0e7b3c9a5d84620ef1c3b7a6d5948e2f0b1c3d"
	for _, test := range []struct {
		name       string
		enterprise bool
		trains     bool
		pipeline   string
		auto       bool
		want       forgeapi.MergeOutcomeState
	}{
		{name: "merge_now", enterprise: true, want: forgeapi.MergeMerged},
		{name: "arm", pipeline: "RUNNING", auto: true, want: forgeapi.MergeArmed},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := gitlabtest.New(t)
			f.SetMetadata("19.6.3-ee", "2fa7bc5d", test.enterprise)
			f.SetUser(&gitlabtest.User{ID: 1, Username: "example-user", Name: "Example User"})
			f.AddProject(&gitlabtest.Project{ID: 3, Path: "example/example", Name: "example", AccessLevel: 40, SquashOption: "default_off", MergeTrains: test.trains})
			f.MergeRequests.Add(3, &gitlabtest.MergeRequest{IID: 1, State: "opened", HeadSHA: head, TargetBranch: "main", SourceBranch: "feature", Title: "t", DetailedMergeStatus: "MERGEABLE", Mergeable: true, PipelineStatus: test.pipeline})
			c := f.Client(t, "glpat-example")
			ref := forgeapi.RepoRef{Family: forgeapi.FamilyGitLab, Selector: "example/example"}
			got, err := c.MergePR(t.Context(), ref, forgeapi.PRRef{Number: 1}, forgeapi.MergeRequest{RepoForgeID: 3, HeadSHA: head, BaseRef: "main", AutoMerge: test.auto})
			if err != nil || got.State != test.want {
				t.Fatalf("MergePR = (%+v, %v), want %s", got, err, test.want)
			}
			if !test.auto {
				return
			}
			if err := c.CancelAutoMerge(t.Context(), ref, forgeapi.PRRef{Number: 1}, forgeapi.CancelRequest{RepoForgeID: 3, HeadSHA: head, BaseRef: "main"}); err != nil {
				t.Fatalf("CancelAutoMerge = %v, want nil on Community Edition", err)
			}
			if st, err := c.MergeStatus(t.Context(), ref, forgeapi.PRRef{Number: 1}, 3); err != nil || st.AutoMergeArmed != forgeapi.SupportNo {
				t.Errorf("MergeStatus after the cancel = (%+v, %v), want nothing armed", st, err)
			}
		})
	}
}
