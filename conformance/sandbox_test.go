package conformance

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// sandboxCase is the mutation the gate cases drive: one issue created on the
// Gitea family, which the case closes again, so the instance below needs the
// creation's routes and the close's and nothing a branch or a tag would need.
const sandboxCase = "Client.CreateIssue"

// creationInstance serves the issue creation and the close of what it creates
// the way a forge answers them: the created issue carries the title the
// request sent over the rest of the recorded answer. It points the live lane's
// variables for the product at the instance with the sandbox named as given.
func creationInstance(t *testing.T, p spec.Product, sandbox string) *recorder {
	t.Helper()
	f := joinedFixture(t, p, sandboxCase, "Client.CloseIssue")
	creation := apiRoot(p) + "/repos/" + selector + "/issues"
	rec := &recorder{spent: make([]int, len(f.Routes))}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, maxFixtureBody))
		if err != nil {
			body = nil
		}
		rec.record(sent{method: r.Method, path: r.URL.EscapedPath(), query: r.URL.Query(), body: body})
		route, how := rec.take(f, r, body)
		if how == undeclared && answerWitness(w, r, p) {
			return
		}
		if how != answered {
			rec.miss(r.Method, r.URL.EscapedPath())
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		answer := route.Body
		if r.Method == http.MethodPost && r.URL.EscapedPath() == creation {
			answer = echoedTitle(t, route.Body, body)
		}
		for k, v := range route.Headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(route.Status)
		if _, err := w.Write(answer); err != nil {
			t.Errorf("Setup: writing %s %s: %v", r.Method, r.URL.EscapedPath(), err)
		}
	}))
	t.Cleanup(srv.Close)
	pointLiveLaneAt(t, p, srv.URL, sandbox)
	return rec
}

// joinedFixture is the first fixture with every route of the others after
// its own.
func joinedFixture(t *testing.T, p spec.Product, methods ...string) fixture {
	t.Helper()
	var f fixture
	for i, method := range methods {
		g, err := loadFixture(p, method)
		if err != nil {
			t.Fatalf("Setup: %v", err)
		}
		if i == 0 {
			f = g
			continue
		}
		f.Routes = append(slices.Clone(f.Routes), g.Routes...)
	}
	return f
}

// echoedTitle is the recorded creation answer carrying the title the request
// sent.
func echoedTitle(t *testing.T, recorded, request []byte) []byte {
	t.Helper()
	var asked struct {
		Title string `json:"title"`
	}
	if err := json.Unmarshal(request, &asked); err != nil {
		t.Errorf("Setup: the creation request %q is not a JSON object: %v", request, err)
	}
	var answer map[string]any
	if err := json.Unmarshal(recorded, &answer); err != nil {
		t.Errorf("Setup: the recorded creation answer is not a JSON object: %v", err)
	}
	answer["title"] = asked.Title
	out, err := json.Marshal(answer)
	if err != nil {
		t.Errorf("Setup: re-encoding the creation answer: %v", err)
	}
	return out
}

// pointLiveLaneAt points the live lane's variables for one product at an
// instance, with the canonical subject as its repository and the sandbox named
// as given. Every other product's sandbox names the canonical subject, so a
// case passing here passes on its own product's variable alone.
func pointLiveLaneAt(t *testing.T, p spec.Product, url, sandbox string) {
	t.Helper()
	for _, other := range spec.Products {
		t.Setenv(liveVar(other, "SANDBOX"), selector)
	}
	t.Setenv(liveVar(p, "URL"), url)
	t.Setenv(liveVar(p, "TOKEN"), "conformance-placeholder")
	t.Setenv(liveVar(p, "REPO"), selector)
	t.Setenv(liveVar(p, "SANDBOX"), sandbox)
	t.Setenv(liveVar(p, "LABEL"), labelName)
}

// runMutationLive drives one mutation case through the live lane and reports
// whether it skipped and whether it failed.
func runMutationLive(t *testing.T, p spec.Product, method string) (skipped, failed bool) {
	t.Helper()
	e := requireEntry(t, p, method)
	op, ok := operationFor(method)
	if !ok || !op.mutation {
		t.Fatalf("Setup: the contract declares no mutation case for %s", method)
	}
	t.Run("live", func(t *testing.T) {
		defer func() { skipped, failed = t.Skipped(), t.Failed() }()
		runLive(t, e, op)
	})
	return skipped, failed
}

// A mutation runs only where its own product's sandbox variable names the
// repository it writes to, so an instance a developer points the suite at
// receives no write at all, whatever the other products' sandboxes name.
func TestALiveMutationWithNoSandboxNamedSendsNothing(t *testing.T) {
	rec := creationInstance(t, spec.Gitea, "")

	if skipped, _ := runMutationLive(t, spec.Gitea, sandboxCase); !skipped {
		t.Errorf("%s on %s ran with %s unset, want it skipped", sandboxCase, spec.Gitea, liveVar(spec.Gitea, "SANDBOX"))
	}
	if n := rec.count(); n != 0 {
		t.Errorf("the instance received %d request(s) [%s], want none", n, strings.Join(rec.requests(), ", "))
	}
}

func TestALiveMutationOnARepositoryOtherThanTheSandboxSendsNothing(t *testing.T) {
	rec := creationInstance(t, spec.Gitea, owner+"/another-"+repository)

	if skipped, _ := runMutationLive(t, spec.Gitea, sandboxCase); !skipped {
		t.Errorf("%s on %s ran against %s while the sandbox names another repository, want it skipped", sandboxCase, spec.Gitea, selector)
	}
	if n := rec.count(); n != 0 {
		t.Errorf("the instance received %d request(s) [%s], want none", n, strings.Join(rec.requests(), ", "))
	}
}

// On the sandbox the mutation runs, and it closes what it opened before the
// case ends. The repository is compared with case folded, as the derived
// repository id is.
func TestALiveMutationOnTheSandboxRunsAndClosesWhatItOpened(t *testing.T) {
	for name, sandbox := range map[string]string{"as_spelled": selector, "case_folded": strings.ToUpper(selector)} {
		t.Run(name, func(t *testing.T) {
			rec := creationInstance(t, spec.Gitea, sandbox)

			if skipped, failed := runMutationLive(t, spec.Gitea, sandboxCase); skipped || failed {
				t.Fatalf("%s on %s with %s naming %q = skipped %t, failed %t, want it run and passed [%s]", sandboxCase, spec.Gitea, liveVar(spec.Gitea, "SANDBOX"), sandbox, skipped, failed, strings.Join(rec.requests(), ", "))
			}
			created, closed := -1, -1
			for i, req := range rec.since(0) {
				switch {
				case req.method == http.MethodPost && req.path == "/api/v1/repos/"+selector+"/issues":
					created = i
				case req.method == http.MethodPatch && req.path == "/api/v1/repos/"+selector+"/issues/1":
					if state, ok := bodyField(req.body, "state"); ok && state == "closed" {
						closed = i
					}
				}
			}
			if created < 0 {
				t.Fatalf("the instance received no creation [%s], want the mutation sent", strings.Join(rec.requests(), ", "))
			}
			if closed < created {
				t.Errorf("the instance received no close of issue 1 after its creation [%s], want the case to close what it opened",
					strings.Join(rec.requests(), ", "))
			}
		})
	}
}

// A cell a mutation's setup fixed is held whatever the answer holds: a
// creation answering a title other than the run's fails on that cell, and one
// answering the run's passes.
func TestALiveCreationAnsweringAnotherTitleFails(t *testing.T) {
	e := requireEntry(t, spec.Gitea, sandboxCase)
	op, ok := operationFor(sandboxCase)
	if !ok {
		t.Fatalf("Setup: the contract declares no case for %s", sandboxCase)
	}
	s := canonicalSubject(spec.Gitea)
	titled(&s)
	fixed := liveMutations[sandboxCase].fixes(s)
	for title, want := range map[string]bool{issueTitle: true, s.prefix + issueTitle: false} {
		got := forgeapi.Issue{Title: title, Body: issueBody, State: forgeapi.IssueStateOpen, Labels: []forgeapi.Label{{Name: s.label}}}
		failures := liveCellFailures(e, op, got, fixed, nil)
		if failed := slices.ContainsFunc(failures, func(f string) bool { return strings.Contains(f, "Title") }); failed != want {
			t.Errorf("liveCellFailures over a creation titled %q = %q, want a Title failure %t", title, failures, want)
		}
	}
}

// A case's own fixes say what the lane wrote, so a creation answering none of
// the labels it asked for fails its fixed Labels[].Name on every product: the
// lane is where a forge or the library dropping that label shows.
func TestALiveCreationAnsweringNoLabelFails(t *testing.T) {
	for _, p := range spec.Products {
		e := requireEntry(t, p, sandboxCase)
		op, ok := operationFor(sandboxCase)
		if !ok {
			t.Fatalf("Setup: the contract declares no case for %s", sandboxCase)
		}
		s := canonicalSubject(p)
		titled(&s)
		got := forgeapi.Issue{Title: s.prefix + issueTitle, Body: issueBody, State: forgeapi.IssueStateOpen}
		failures := liveCellFailures(e, op, got, liveMutations[sandboxCase].fixes(s), nil)
		if !slices.ContainsFunc(failures, func(f string) bool { return strings.Contains(f, "Labels[].Name") }) {
			t.Errorf("liveCellFailures on %s over a creation answering no label = %q, want a Labels[].Name failure", p, failures)
		}
	}
}

// bodyField is one top-level string member of a JSON request body.
func bodyField(body []byte, name string) (string, bool) {
	var fields map[string]any
	if json.Unmarshal(body, &fields) != nil {
		return "", false
	}
	v, ok := fields[name].(string)
	return v, ok
}

// labelLaneFixture is one product's label change fixture with the routes the
// live setup and its read-back reach beside it: the issue the setup opens and
// closes, the label it puts on that issue, and the issue read back carrying
// readBack as its labels.
func labelLaneFixture(t *testing.T, p spec.Product, method string, readBack json.RawMessage) fixture {
	t.Helper()
	f, err := loadFixture(p, method)
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	for _, other := range []string{"Client.CreateIssue", "Client.CloseIssue", "Client.AddLabels"} {
		g, err := loadFixture(p, other)
		if err != nil {
			t.Fatalf("Setup: %v", err)
		}
		for _, w := range g.Routes {
			if w.Method != http.MethodGet {
				f.Routes = append(f.Routes, w)
			}
		}
	}
	liveVersionTwice(&f)
	read, err := loadFixture(p, "Client.ReadIssue")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	var record map[string]json.RawMessage
	if err := json.Unmarshal(read.Routes[0].Body, &record); err != nil {
		t.Fatalf("Setup: %s's issue record is not a JSON object: %v", read.path, err)
	}
	record["labels"] = readBack
	body, err := json.Marshal(record)
	if err != nil {
		t.Fatalf("Setup: encoding the read-back record: %v", err)
	}
	f.Routes = append(f.Routes, wire{Method: http.MethodGet, Path: read.Routes[0].Path, Status: http.StatusOK, Body: body, Repeat: 2})
	return f
}

// The live removal labels the issue it opened before the case removes the
// label, and reads the issue back afterwards, which is the only witness of a
// change that answers nothing.
func TestALiveLabelRemovalLabelsItsIssueFirstAndReadsItBack(t *testing.T) {
	for _, p := range []spec.Product{spec.Gitea, spec.GitLab} {
		t.Run(string(p), func(t *testing.T) {
			srv, rec := newFixtureServer(t, p, labelLaneFixture(t, p, "Client.RemoveLabels", json.RawMessage(`[]`)))
			pointLiveLaneAt(t, p, srv.URL, selector)
			if _, failed := runMutationLive(t, p, "Client.RemoveLabels"); failed {
				t.Fatalf("RemoveLabels on %s live failed on an issue read back without the label: %s", p, describeRequests(rec.since(0)))
			}
			if misses := rec.misses(); len(misses) > 0 {
				t.Errorf("RemoveLabels on %s live reached route(s) the instance does not answer: %v", p, misses)
			}
			arrived := rec.since(0)
			labelled, removed := -1, -1
			for i, req := range arrived {
				switch {
				case removed < 0 && labelled < 0 && req.method != http.MethodGet && strings.Contains(string(req.body), labelName):
					labelled = i
				case labelled >= 0 && (req.method == http.MethodDelete || strings.Contains(string(req.body), "remove_labels")):
					removed = i
				}
			}
			if labelled < 0 || removed < labelled {
				t.Errorf("RemoveLabels on %s live sent %s, want the setup's labelling before the case's removal", p, describeRequests(arrived))
			}
		})
	}
}

// The read-back is what fails a live label change whose effect did not land:
// an issue still carrying the label after a removal, or lacking it after an
// addition.
func TestTheLiveReadBackRefusesALabelChangeThatDidNotLand(t *testing.T) {
	for name, tc := range map[string]struct {
		labels string
		want   bool
	}{
		"still_carried_after_a_removal": {labels: `[{"name":"` + labelName + `"}]`, want: false},
		"missing_after_an_addition":     {labels: `[]`, want: true},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := newFixtureServer(t, spec.Gitea, labelLaneFixture(t, spec.Gitea, "Client.RemoveLabels", json.RawMessage(tc.labels)))
			l := newLane(spec.Gitea, srv.URL, "conformance-placeholder", selector)
			s := canonicalSubject(spec.Gitea)
			if err := carriesLabel(t.Context(), l, s, tc.want); err == nil {
				t.Errorf("carriesLabel over labels %s, want %v = nil, want the read-back to refuse it", tc.labels, tc.want)
			}
			if err := carriesLabel(t.Context(), l, s, !tc.want); err != nil {
				t.Errorf("carriesLabel over labels %s, want %v = %v, want nil", tc.labels, !tc.want, err)
			}
		})
	}
}

// The lane reads an issue's labels as GitLab answers them, bare names, and as
// the other products do, label objects.
func TestTheLaneReadsAnIssuesLabelsInEitherShape(t *testing.T) {
	for _, p := range spec.Products {
		t.Run(string(p), func(t *testing.T) {
			labels := `[{"name":"a"},{"name":"b"}]`
			if p == spec.GitLab {
				labels = `["a","b"]`
			}
			read, err := loadFixture(p, "Client.ReadIssue")
			if err != nil {
				t.Fatalf("Setup: %v", err)
			}
			route := read.Routes[0]
			var record map[string]json.RawMessage
			if err := json.Unmarshal(route.Body, &record); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			record["labels"] = json.RawMessage(labels)
			if route.Body, err = json.Marshal(record); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			srv, _ := newFixtureServer(t, p, fixture{path: read.path, Routes: []wire{route}})
			l := newLane(p, srv.URL, "conformance-placeholder", selector)
			l.api = srv.URL + apiRoot(p)
			got, err := l.issueLabels(t.Context(), issueNumber)
			if err != nil || !slices.Equal(got, []string{"a", "b"}) {
				t.Errorf("issueLabels on %s = %v, %v, want [a b]", p, got, err)
			}
		})
	}
}

// GitHub's release listing omits a release for a second or more after its
// creation answered, while a read of the release by its tag finds it at once,
// so a removal finds the release by its tag: one that looked for it in the
// listing would delete the tag alone and leave the release behind.
func TestAReleaseIsRemovedByItsTagWhileTheListingOmitsIt(t *testing.T) {
	const tag = laneMark + "20261002-120000-release"
	for _, p := range []spec.Product{spec.GitHub, spec.Gitea} {
		var mu sync.Mutex
		var seen []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			seen = append(seen, r.Method+" "+r.URL.Path)
			if r.Method != http.MethodGet {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			// GitHub's ref read of the deleted tag.
			if strings.Contains(r.URL.Path, "/git/ref/") {
				http.NotFound(w, r)
				return
			}
			answer := `[]`
			if strings.HasSuffix(r.URL.Path, "/releases/tags/"+tag) {
				answer = `{"id":42,"tag_name":"` + tag + `"}`
			}
			w.Header().Set("Content-Type", "application/json")
			if _, err := io.WriteString(w, answer); err != nil {
				t.Errorf("Setup: answering %s: %v", r.URL.Path, err)
			}
		}))
		l := newLane(p, srv.URL, "lane-token", selector)
		err := l.removeRelease(t.Context(), tag)
		srv.Close()
		if err != nil {
			t.Fatalf("%s: removeRelease(%q) = %v, want nil", p, tag, err)
		}
		root := strings.TrimPrefix(laneAPIRoot(p, srv.URL), srv.URL)
		release := slices.Index(seen, "DELETE "+root+"/repos/"+selector+"/releases/42")
		if release < 0 {
			t.Errorf("%s: requests [%s], want the release the read by its tag found deleted by its id", p, strings.Join(seen, ", "))
		}
		tagRoute := "/repos/" + selector + "/tags/" + tag
		if p == spec.GitHub {
			tagRoute = "/repos/" + selector + "/git/refs/tags/" + tag
		}
		if removal := slices.Index(seen, "DELETE "+root+tagRoute); removal < release {
			t.Errorf("%s: requests [%s], want the tag deleted after its release", p, strings.Join(seen, ", "))
		}
	}
}

// GitLab answers the deletion of a release already deleted 403, so a removal
// reads the release by its tag first and, finding none, deletes the tag alone:
// a 403 to a blind deletion would fail a cleanup that had nothing to remove.
func TestAGitLabReleaseAlreadyGoneIsNotDeletedAgain(t *testing.T) {
	const tag = laneMark + "20261002-120000-release"
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, r.Method+" "+r.URL.EscapedPath())
		switch {
		case strings.Contains(r.URL.EscapedPath(), "/releases/"):
			if r.Method == http.MethodGet {
				http.Error(w, `{"message":"404 Not Found"}`, http.StatusNotFound)
				return
			}
			http.Error(w, `{"message":"403 Forbidden"}`, http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	t.Cleanup(srv.Close)
	l := newLane(spec.GitLab, srv.URL, "lane-token", selector)

	if err := l.removeRelease(t.Context(), tag); err != nil {
		t.Errorf("removeRelease(%q) with the release gone = %v, want nil", tag, err)
	}
	project := "/api/v4/projects/" + url.PathEscape(selector)
	want := []string{"GET " + project + "/releases/" + tag, "DELETE " + project + "/repository/tags/" + tag}
	if !slices.Equal(seen, want) {
		t.Errorf("removeRelease(%q) sent [%s], want [%s]: the read by tag, then the tag alone", tag, strings.Join(seen, ", "), strings.Join(want, ", "))
	}
}

// GitHub takes a release asset's bytes at an upload root of its own,
// uploads.github.com beside github.com and /api/uploads on an appliance
// ("Upload a release asset", https://docs.github.com/en/rest/releases/assets).
func TestTheLaneUploadsAGitHubAssetToTheUploadRoot(t *testing.T) {
	for base, want := range map[string]string{
		"https://github.com":   "https://uploads.github.com",
		"https://github.com/":  "https://uploads.github.com",
		"https://ghe.example":  "https://ghe.example/api/uploads",
		"https://ghe.example/": "https://ghe.example/api/uploads",
	} {
		if got := laneUploadRoot(base); got != want {
			t.Errorf("laneUploadRoot(%q) = %q, want %q", base, got, want)
		}
	}
}

// A lane request's refusal quotes the instance's body, and the instance can
// echo the credential the request carried, so the quoted text holds no part
// of the token, no control an instance sent, and no rune the bound cut in
// half.
func TestALaneRefusalQuotesTheInstanceWithoutTheTokenItCarried(t *testing.T) {
	const token = "lane-held-token-0123456789"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		echo := "refused " + r.Header.Get("Authorization") + " \x1b[31m" + token + "\u202e x" + strings.Repeat("é", 400)
		if _, err := io.WriteString(w, echo); err != nil {
			t.Errorf("Setup: writing the refusal: %v", err)
		}
	}))
	t.Cleanup(srv.Close)

	_, err := newLane(spec.Gitea, srv.URL, token, selector).call(t.Context(), http.MethodGet, "/repos/"+selector, nil, nil)
	if err == nil {
		t.Fatalf("lane.call against a 403 = nil, want the refusal")
	}
	text := err.Error()
	if strings.Contains(text, token) || strings.Contains(text, token[:len(token)/2]) {
		t.Errorf("lane.call refusal = %q, want no part of the token the request carried", text)
	}
	if strings.ContainsAny(text, "\x1b\u202e") {
		t.Errorf("lane.call refusal = %q, want no terminal escape and no bidirectional override from the instance's body", text)
	}
	if !utf8.ValidString(text) {
		t.Errorf("lane.call refusal = %q, want valid UTF-8: the bound cuts on a rune boundary", text)
	}
	if !strings.Contains(text, "refused") {
		t.Errorf("lane.call refusal = %q, want it to quote what the instance said", text)
	}
}

// A token carrying a space, echoed with a control byte in that place, is only
// whole once the sanitizer has turned the control into the space, and the
// refusal holds it in neither form.
func TestALaneRefusalRedactsTheTokenTheSanitizerRebuilds(t *testing.T) {
	const token = "lane held-0123"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		if _, err := io.WriteString(w, "x lane\x1bheld-0123 y"); err != nil {
			t.Errorf("Setup: writing the refusal: %v", err)
		}
	}))
	t.Cleanup(srv.Close)

	_, err := newLane(spec.Gitea, srv.URL, token, selector).call(t.Context(), http.MethodGet, "/repos/"+selector, nil, nil)
	if err == nil {
		t.Fatalf("lane.call against a 403 = nil, want the refusal")
	}
	if text := err.Error(); strings.Contains(text, "held-0123") {
		t.Errorf("lane.call refusal = %q, want no part of the token the request carried", text)
	}
}

// The marks are the only thing that lets a sweep remove an object, so a name
// without one at its start, a sandbox's own branch above all, is never
// removed.
func TestTheSweepRemovesOnlyWhatCarriesTheLanesMark(t *testing.T) {
	for _, tc := range []struct {
		name string
		want bool
	}{
		{name: laneMark + "20261001-120000-release", want: true},
		{name: laneCIMark + "20261001-120000-rerun", want: true},
		{name: laneMark + "20261001-120000 Example issue", want: true},
		{name: "main", want: false},
		{name: "forgeapi-ci-probe", want: false},
		{name: "forgeapi-a", want: false},
		{name: "Seed issue " + laneMark, want: false},
		{name: "x" + laneMark + "branch", want: false},
		{name: "", want: false},
	} {
		if got := laneOwned(tc.name); got != tc.want {
			t.Errorf("laneOwned(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A listing differing in any kind of object is a sandbox not left as found,
// and two listings holding the same objects in another order are the same
// sandbox.
func TestTheLaneComparesTheSandboxBeforeAndAfterByKind(t *testing.T) {
	before := laneState{
		issues:   []laneItem{{number: 4, title: "Seed issue"}},
		branches: []string{"main", "seed"},
		tags:     []string{"v0.1.0"},
		releases: []laneRelease{{tag: "v0.1.0", id: 9}},
		labels:   []repoLabel{{name: "forgeapi-a", id: 3}, {name: "bug", id: 1}},
		repo:     laneRepository{Description: "Sandbox."},
	}
	same := before
	same.branches = []string{"seed", "main"}
	same.labels = []repoLabel{{name: "bug", id: 1}, {name: "forgeapi-a", id: 3}}
	if diff := laneDiff(&before, &same); len(diff) != 0 {
		t.Errorf("laneDiff of one sandbox listed in two orders = %q, want none", diff)
	}
	for name, change := range map[string]func(*laneState){
		"open issue": func(st *laneState) { st.issues = nil },
		"branch":     func(st *laneState) { st.branches = append(slices.Clone(st.branches), laneMark+"x-status") },
		"tag":        func(st *laneState) { st.tags = append(slices.Clone(st.tags), laneMark+"x-tag") },
		"release":    func(st *laneState) { st.releases = nil },
		"label": func(st *laneState) {
			st.labels = append(slices.Clone(st.labels), repoLabel{name: laneMark + "x-label"})
		},
		"description": func(st *laneState) { st.repo.Description = laneMark + "x Example repository." },
		"archive":     func(st *laneState) { st.repo.Archived = true },
	} {
		after := before
		change(&after)
		want := 1
		if name == "description" || name == "archive" {
			want = 2
		}
		if diff := laneDiff(&before, &after); len(diff) != want {
			t.Errorf("laneDiff with the %s changed = %q, want %d difference(s)", name, diff, want)
		}
	}
}

// The plaintext and private-address statements are made for a throwaway
// instance on the same machine and for nothing else, so a live run pointed at
// any other instance keeps the library's refusals.
func TestTheLiveLaneStatesPlaintextOnlyForALoopbackInstance(t *testing.T) {
	for base, want := range map[string]bool{
		"http://127.0.0.1:3000":        true,
		"http://127.0.0.2:3000/":       true,
		"http://[::1]:3000":            true,
		"http://localhost:3000":        true,
		"https://127.0.0.1:3000":       false,
		"http://10.0.0.1:3000":         false,
		"http://forge.example":         false,
		"http://127.0.0.1.nip.io:3000": false,
		"https://gitlab.com":           false,
		"":                             false,
	} {
		if got := loopbackPlaintext(base); got != want {
			t.Errorf("loopbackPlaintext(%q) = %v, want %v", base, got, want)
		}
	}
}

// The run's names all start with a mark and carry the run, so a run's objects
// are both found by the next sweep and told apart from another run's.
func TestEveryNameTheRunGivesCarriesTheLanesMarkAndTheRun(t *testing.T) {
	for _, got := range []string{laneName("release"), laneCIName("rerun"), laneTitlePrefix() + issueTitle} {
		if !laneOwned(got) {
			t.Errorf("%q carries no lane mark at its start, want one: the next run's sweep could not find it", got)
		}
		if !strings.HasPrefix(got, laneMark+laneRun()) && !strings.HasPrefix(got, laneCIMark+laneRun()) {
			t.Errorf("%q does not carry the run %q after its mark, want it: two runs' objects would share one name", got, laneRun())
		}
	}
}

// sandboxIssues is a Gitea-family sandbox holding issues and nothing else,
// enough for the lane to list it and to close what it finds. The listing also
// serves each stale issue as open while its own read says closed.
type sandboxIssues struct {
	open   map[int]string
	stale  map[int]string
	hidden map[int]bool
	mu     sync.Mutex
}

func (sb *sandboxIssues) add(n int, title string) {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	sb.open[n] = title
}

func (sb *sandboxIssues) isOpen(n int) bool {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	_, ok := sb.open[n]
	return ok
}

func (sb *sandboxIssues) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	root := "/api/v1/repos/" + selector
	w.Header().Set("Content-Type", "application/json")
	switch rest := strings.TrimPrefix(r.URL.Path, root); {
	case r.Method == http.MethodGet && rest == "":
		_, _ = w.Write([]byte(`{"default_branch":"main"}`))
	case r.Method == http.MethodGet && rest == "/issues":
		rows := []map[string]any{}
		for n, title := range sb.open {
			if sb.hidden[n] {
				continue
			}
			rows = append(rows, map[string]any{"number": n, "title": title})
		}
		for n, title := range sb.stale {
			rows = append(rows, map[string]any{"number": n, "title": title})
		}
		if err := json.NewEncoder(w).Encode(rows); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	case r.Method == http.MethodGet && strings.HasPrefix(rest, "/issues/"):
		n, err := strconv.Atoi(strings.TrimPrefix(rest, "/issues/"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		state := "closed"
		if _, ok := sb.open[n]; ok {
			state = "open"
		}
		_, _ = fmt.Fprintf(w, `{"number":%d,"state":%q}`, n, state)
	case r.Method == http.MethodGet:
		_, _ = w.Write([]byte("[]"))
	case r.Method == http.MethodPatch && strings.HasPrefix(rest, "/issues/"):
		n, err := strconv.Atoi(strings.TrimPrefix(rest, "/issues/"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		delete(sb.open, n)
		_, _ = w.Write([]byte(`{}`))
	default:
		http.NotFound(w, r)
	}
}

// A write the instance committed while its answer was lost registered no
// removal, yet what it made carries the lane's marks, so the run that made it
// removes it before it ends. The run still fails, naming what it left; and an
// object without the marks is never removed, so a sandbox that still differs
// after the sweep fails naming that too.
func TestTheLaneRemovesWhatALostAnswerLeftWithinTheRun(t *testing.T) {
	for _, test := range []struct {
		name    string
		title   string
		removed bool
		names   string
	}{
		{name: "carrying_the_lanes_mark", title: laneMark + laneRun() + " Example issue", removed: true, names: "was removed"},
		{name: "carrying_no_mark", title: "Someone's own issue", removed: false, names: "still differs"},
	} {
		t.Run(test.name, func(t *testing.T) {
			sb := &sandboxIssues{open: map[int]string{1: "Seed issue"}}
			srv := httptest.NewServer(sb)
			t.Cleanup(srv.Close)
			l := newLane(spec.Gitea, srv.URL, "lane-placeholder", selector)
			before, err := l.state(t.Context())
			if err != nil {
				t.Fatalf("Setup: listing the sandbox: %v", err)
			}
			sb.add(2, test.title)

			_, err = l.restore(t.Context(), &before)
			if err == nil || !strings.Contains(err.Error(), "appeared") || !strings.Contains(err.Error(), test.names) {
				t.Errorf("restore with %q left open = %v, want a failure naming what appeared and saying it %s", test.title, err, test.names)
			}
			if gone := !sb.isOpen(2); gone != test.removed {
				t.Errorf("restore with %q left open: removed = %v, want %v", test.title, gone, test.removed)
			}
			if !sb.isOpen(1) {
				t.Errorf("restore closed the sandbox's own issue, want it left open")
			}
		})
	}
}

// sandboxArchive is a GitHub sandbox whose archive state a read shows only
// lag reads after a write changed it, and which refuses its first refuse
// writes with GitHub's fieldless 422.
type sandboxArchive struct {
	archived bool
	shown    bool
	lag      int
	refuse   int
	patches  int
	mu       sync.Mutex
}

func (sb *sandboxArchive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	if r.URL.Path != "/api/v3/repos/"+selector {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.Method {
	case http.MethodPatch:
		sb.patches++
		if sb.refuse > 0 {
			sb.refuse--
			w.Header().Set("X-GitHub-Request-Id", "EXAMPLE:1")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"message":"Validation Failed","errors":[]}`))
			return
		}
		var body struct {
			Archived bool `json:"archived"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		sb.archived = body.Archived
		_, _ = w.Write([]byte(`{}`))
	case http.MethodGet:
		if sb.shown != sb.archived {
			if sb.lag > 0 {
				sb.lag--
			} else {
				sb.shown = sb.archived
			}
		}
		_, _ = fmt.Fprintf(w, `{"default_branch":"main","archived":%t}`, sb.shown)
	default:
		http.NotFound(w, r)
	}
}

// The archive a case sets up returns only once a read shows it, so the case's
// own write meets a settled repository, and GitHub's fieldless 422 to a write
// sent while the last one settled is retried, its request id logged. A
// repository that never shows the state fails within the bound, naming the
// state it read.
func TestTheLaneArchivesOnlyOnceTheRepositoryShowsIt(t *testing.T) {
	for _, test := range []struct {
		name        string
		lag         int
		wantErr     string
		wantPatches int
	}{
		{name: "settling_after_two_reads", lag: 2, wantPatches: 2},
		{name: "never_settling", lag: 1 << 20, wantErr: "still read archived false", wantPatches: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				sb := &sandboxArchive{lag: test.lag, refuse: 1}
				l := memLane(spec.GitHub, sb.ServeHTTP)
				l.settle, l.poll = 200*time.Millisecond, time.Millisecond
				var logged []string
				l.logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }

				err := l.archive(t.Context(), true)
				switch {
				case test.wantErr == "" && err != nil:
					t.Errorf("archive(true) = %v, want nil once the read shows it archived", err)
				case test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)):
					t.Errorf("archive(true) = %v, want a failure saying it %s", err, test.wantErr)
				}
				if sb.patches != test.wantPatches {
					t.Errorf("archive(true) sent %d write(s), want %d: the 422 retried once", sb.patches, test.wantPatches)
				}
				if len(logged) != 1 || !strings.Contains(logged[0], "X-GitHub-Request-Id EXAMPLE:1") {
					t.Errorf("archive(true) logged %q, want the one retried 422 with its request id", logged)
				}
			})
		})
	}
}

// An issue the run found open that the open listing then leaves out is a
// missing listing row, which the issue's own read shows still open: the run
// leaves the sandbox as found and logs the row. A found issue whose own read
// says closed did change, so the run fails naming it.
func TestTheLaneKeepsAFoundIssueTheListingLeavesOutOnlyWhileItReadsOpen(t *testing.T) {
	for _, test := range []struct {
		name   string
		closed bool
		passes bool
	}{
		{name: "still_open", passes: true},
		{name: "closed", closed: true, passes: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			sb := &sandboxIssues{open: map[int]string{1: "Seed issue"}, stale: map[int]string{}, hidden: map[int]bool{}}
			srv := httptest.NewServer(sb)
			t.Cleanup(srv.Close)
			l := newLane(spec.Gitea, srv.URL, "lane-placeholder", selector)
			var logged []string
			l.logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
			before, err := l.state(t.Context())
			if err != nil {
				t.Fatalf("Setup: listing the sandbox: %v", err)
			}
			sb.mu.Lock()
			if test.closed {
				delete(sb.open, 1)
			} else {
				sb.hidden[1] = true
			}
			sb.mu.Unlock()

			_, err = l.restore(t.Context(), &before)
			if test.passes && (err != nil || len(logged) != 1 || !strings.Contains(logged[0], "missing listing row: issue 1")) {
				t.Errorf("restore with the found issue left out of the listing = (%v, logged %q), want nil and the missing row logged", err, logged)
			}
			if !test.passes && (err == nil || !strings.Contains(err.Error(), "disappeared")) {
				t.Errorf("restore with the found issue closed = %v, want a failure naming it disappeared", err)
			}
		})
	}
}

// An issue the run made and closed that the open listing still serves is a
// stale listing row, which the issue's own read shows closed: the run leaves
// the sandbox as found and logs the row. A stale row without the lane's mark
// is not the lane's to judge, so the run still fails naming it.
func TestTheLaneSetsAsideAStaleListingRowOnlyWhereItCarriesTheMark(t *testing.T) {
	for _, test := range []struct {
		name   string
		title  string
		passes bool
	}{
		{name: "carrying_the_lanes_mark", title: laneMark + laneRun() + " Example issue", passes: true},
		{name: "carrying_no_mark", title: "Someone's own issue", passes: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			sb := &sandboxIssues{open: map[int]string{1: "Seed issue"}, stale: map[int]string{}}
			srv := httptest.NewServer(sb)
			t.Cleanup(srv.Close)
			l := newLane(spec.Gitea, srv.URL, "lane-placeholder", selector)
			var logged []string
			l.logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
			before, err := l.state(t.Context())
			if err != nil {
				t.Fatalf("Setup: listing the sandbox: %v", err)
			}
			sb.mu.Lock()
			sb.stale[2] = test.title
			sb.mu.Unlock()

			_, err = l.restore(t.Context(), &before)
			if test.passes && (err != nil || len(logged) != 1 || !strings.Contains(logged[0], "stale listing row: issue 2")) {
				t.Errorf("restore with %q listed open and closed = (%v, logged %q), want nil and the stale row logged", test.title, err, logged)
			}
			if !test.passes && (err == nil || !strings.Contains(err.Error(), "still differs")) {
				t.Errorf("restore with %q listed open and closed = %v, want a failure saying the sandbox still differs", test.title, err)
			}
		})
	}
}

// A forge that fails a removal once is asked again, and a failed write is not:
// it may have been done.
func TestTheLaneAsksARemovalAgainAndAWriteNever(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		asked := map[string]int{}
		l := memLane(spec.GitHub, func(w http.ResponseWriter, r *http.Request) {
			if asked[r.Method]++; asked[r.Method] == 1 {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
		if _, err := l.call(t.Context(), http.MethodDelete, "/thing", nil, nil); err != nil || asked[http.MethodDelete] != 2 {
			t.Errorf("a removal failed once = %v after %d requests, want it done by the second", err, asked[http.MethodDelete])
		}
		if _, err := l.call(t.Context(), http.MethodGet, "/thing", nil, nil); err != nil || asked[http.MethodGet] != 2 {
			t.Errorf("a read failed once = %v after %d requests, want it answered by the second", err, asked[http.MethodGet])
		}
		if _, err := l.call(t.Context(), http.MethodPost, "/thing", nil, nil); err == nil || asked[http.MethodPost] != 1 {
			t.Errorf("a write failed once = %v after %d requests, want the failure and no second", err, asked[http.MethodPost])
		}
	})
}
