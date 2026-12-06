package github

import (
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v4"
)

// attempt is one request an attempt observer saw, with what forgeapi.Mutates read.
type attempt struct {
	route   string
	mutates bool
}

// attempts is an attempt observer recording every request it passes on.
type attempts struct {
	seen []attempt
	mu   sync.Mutex
}

func (a *attempts) observe(next http.RoundTripper) http.RoundTripper {
	return roundTrip(func(r *http.Request) (*http.Response, error) {
		a.mu.Lock()
		a.seen = append(a.seen, attempt{route: r.Method + " " + r.URL.EscapedPath(), mutates: forgeapi.Mutates(r)})
		a.mu.Unlock()
		return next.RoundTrip(r)
	})
}

func (a *attempts) all() []attempt {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.seen)
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// GitHub sends every document as a POST, and a search page is a read.
func TestASearchPageIsNotMarkedAWrite(t *testing.T) {
	seen := &attempts{}
	h := newHarness(t, map[string]string{documentRoute: searchAnswer(0, nil, false)}, forgeapi.WithAttemptObserver(seen.observe))
	if _, err := h.client.ListMyPRs(t.Context()); err != nil {
		t.Fatalf("ListMyPRs = %v, want the page", err)
	}
	if got, want := seen.all(), []attempt{{route: documentRoute}}; !slices.Equal(got, want) {
		t.Errorf("the attempts of a search page = %v, want %v", got, want)
	}
}

func TestACreationWithLabelsMarksBothItsWrites(t *testing.T) {
	recorded := readCaptures(t)
	const create, labels = "POST /api/v3/repos/example/example/pulls", "POST /api/v3/repos/example/example/issues/1/labels"
	seen := &attempts{}
	h := newHarness(t, map[string]string{
		create: recorded.raw(t, "rest_pull"),
		labels: `[{"name":"example-label","color":"ededed"}]`,
	}, forgeapi.WithAttemptObserver(seen.observe))
	if _, err := h.client.CreatePR(t.Context(), testRef(), forgeapi.NewPullRequest{Title: "t", Labels: []string{"example-label"}}); err != nil {
		t.Fatalf("CreatePR = %v, want the pull request", err)
	}
	if got, want := seen.all(), []attempt{{route: create, mutates: true}, {route: labels, mutates: true}}; !slices.Equal(got, want) {
		t.Errorf("the attempts of CreatePR with a label = %v, want %v", got, want)
	}
}

// An addition of two names reads the repository's labels and then writes once, so
// one attempt is marked.
func TestALabelAdditionMarksItsOneWrite(t *testing.T) {
	const read, write = "GET /api/v3/repos/example/example/labels", "POST /api/v3/repos/example/example/issues/1/labels"
	seen := &attempts{}
	h := newHarness(t, map[string]string{
		read:  `[{"name":"a"},{"name":"b"}]`,
		write: `[{"name":"a"},{"name":"b"}]`,
	}, forgeapi.WithAttemptObserver(seen.observe))
	if err := h.client.AddLabels(t.Context(), testRef(), forgeapi.LabelTarget{Issue: forgeapi.IssueRef{Number: 1}}, []string{"a", "b"}); err != nil {
		t.Fatalf("AddLabels = %v, want nil", err)
	}
	if got, want := seen.all(), []attempt{{route: read}, {route: write, mutates: true}}; !slices.Equal(got, want) {
		t.Errorf("the attempts of AddLabels of two names = %v, want %v", got, want)
	}
}

// A removal of two names sends one removal per name, each marked.
func TestALabelRemovalMarksOneWritePerName(t *testing.T) {
	const a, b = "DELETE /api/v3/repos/example/example/issues/1/labels/a", "DELETE /api/v3/repos/example/example/issues/1/labels/b"
	seen := &attempts{}
	h := newHarness(t, map[string]string{a: `[]`, b: `[]`}, forgeapi.WithAttemptObserver(seen.observe))
	if err := h.client.RemoveLabels(t.Context(), testRef(), forgeapi.LabelTarget{Issue: forgeapi.IssueRef{Number: 1}}, []string{"a", "b"}); err != nil {
		t.Fatalf("RemoveLabels = %v, want nil", err)
	}
	if got, want := seen.all(), []attempt{{route: a, mutates: true}, {route: b, mutates: true}}; !slices.Equal(got, want) {
		t.Errorf("the attempts of RemoveLabels of two names = %v, want %v", got, want)
	}
}

// A cancel of an armed merge reads the pull request's record and then sends the
// disarm document, and only the document changes the pull request.
func TestACancelMarksTheDisarmAndNotItsRead(t *testing.T) {
	seen := &attempts{}
	h := newHarness(t, map[string]string{pullsRoute: armedPull, documentRoute: disarmed}, forgeapi.WithAttemptObserver(seen.observe))
	if err := h.client.CancelAutoMerge(t.Context(), testRef(), testPR()); err != nil {
		t.Fatalf("CancelAutoMerge = %v, want nil", err)
	}
	if got, want := seen.all(), []attempt{{route: pullsRoute}, {route: documentRoute, mutates: true}}; !slices.Equal(got, want) {
		t.Errorf("the attempts of CancelAutoMerge of an armed merge = %v, want %v", got, want)
	}
}
