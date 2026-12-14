package conformance

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// answerTap keeps every answer to a request whose path ends in suffix, its
// one-shot body read whole and put back.
type answerTap struct {
	next    http.RoundTripper
	suffix  string
	answers []tapped
	mu      sync.Mutex
}

// tapped is one answer as it arrived, beside the version pin its request
// sent.
type tapped struct {
	header http.Header
	pin    string
	body   []byte
	status int
}

func (a *answerTap) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := a.next.RoundTrip(r)
	if err != nil || !strings.HasSuffix(r.URL.Path, a.suffix) {
		return resp, err
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxFixtureBody))
	if closeErr := resp.Body.Close(); readErr == nil {
		readErr = closeErr
	}
	if readErr != nil {
		return nil, readErr
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	a.mu.Lock()
	defer a.mu.Unlock()
	a.answers = append(a.answers, tapped{header: resp.Header.Clone(), pin: r.Header.Get("X-GitHub-Api-Version"), body: body, status: resp.StatusCode})
	return resp, nil
}

func (a *answerTap) seen() []tapped {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.answers)
}

// issuesOff is the GitHub client of a live case on the repository the GitHub
// NO_ISSUES variable names, one made with its issues turned off so no case
// toggles the sandbox's own settings, its wire tapped at the issue list's
// route.
type issuesOff struct {
	client            *forgeapi.Client
	tap               *answerTap
	base, token, repo string
}

func liveIssuesOff(t *testing.T) issuesOff {
	t.Helper()
	p := spec.GitHub
	base, token, repo := os.Getenv(liveURLVar(p)), os.Getenv(liveTokenVar(p)), os.Getenv(liveVar(p, "NO_ISSUES"))
	if base == "" || token == "" || repo == "" {
		t.Skipf("%s, %s or %s is unset, so no GitHub repository with its issues turned off is named", liveURLVar(p), liveTokenVar(p), liveVar(p, "NO_ISSUES"))
	}
	tap := &answerTap{next: &http.Transport{}, suffix: "/issues"}
	wire := &counting{next: tap}
	opts := liveOptions(base, wire)
	conn, err := static(pin(forgeapi.Connection{WebBaseURL: base}, family(p)), token, opts...)
	if err != nil {
		t.Fatalf("Setup: NewStaticSource for %s: %v", base, err)
	}
	client, err := guard(func() (*forgeapi.Client, error) { return newClient(p, conn, opts...) })
	if err != nil {
		t.Fatalf("Setup: GitHub client for %s: %v", base, err)
	}
	return issuesOff{client: client, tap: tap, base: base, token: token, repo: repo}
}

// only is the one answer the issue route gave, logged as it arrived.
func (o issuesOff) only(t *testing.T, call string) tapped {
	t.Helper()
	answers := o.tap.seen()
	if len(answers) != 1 {
		t.Fatalf("%s on %s reached the issue route %d time(s), want once", call, o.repo, len(answers))
	}
	got := answers[0]
	t.Logf("%s on %s under pin %q answered %d, X-GitHub-Api-Version-Selected %q, body %s",
		call, o.repo, got.pin, got.status, got.header.Get("X-GitHub-Api-Version-Selected"), laneSnippet(got.body, o.token))
	if got.pin != githubwire.APIVersion {
		t.Errorf("%s on %s carried pin %q, want %q", call, o.repo, got.pin, githubwire.APIVersion)
	}
	if selected := got.header.Get("X-GitHub-Api-Version-Selected"); selected != got.pin {
		t.Errorf("%s under pin %q echoed X-GitHub-Api-Version-Selected %q, want the pin echoed", call, got.pin, selected)
	}
	return got
}

// GitHub answers the issue list of a repository whose issues are turned off
// 200 with an empty page, the pin echoed, as it answers a repository holding
// no issue: the list says nothing of the setting, which
// [forgeapi.Client.RepoAffordances] reads.
func TestLiveAGitHubRepositoryWithIssuesOffListsNoIssues(t *testing.T) {
	o := liveIssuesOff(t)
	page, err := o.client.ListIssues(t.Context(), liveRepo(spec.GitHub, o.repo))
	if got := o.only(t, "ListIssues"); got.status != http.StatusOK {
		t.Errorf("the issue list of %s answered %d, want 200", o.repo, got.status)
	}
	if err != nil || len(page.Items) != 0 {
		t.Errorf("ListIssues on %s = (%d items, %v), want an empty page", o.repo, len(page.Items), err)
	}
}

// "Create an issue" documents a 410 Gone where the repository has its issues
// turned off, so the create is refused with nothing written and the refusal
// is the capability's, under the pin it echoes. A fine-grained token holds no
// access to that repository, and GitHub refuses its write before reading the
// setting.
func TestLiveAGitHubIssueCreateWithIssuesOffIsRefused(t *testing.T) {
	o := liveIssuesOff(t)
	if strings.HasPrefix(o.token, "github_pat_") {
		t.Skip("the token is fine-grained, and GitHub refuses its write to a repository it holds no access to before reading the issues setting")
	}
	made, err := o.client.CreateIssue(t.Context(), liveRepo(spec.GitHub, o.repo), forgeapi.NewIssue{Title: laneTitlePrefix() + "issues off"})
	got := o.only(t, "CreateIssue")
	if err == nil {
		if closeErr := newLane(spec.GitHub, o.base, o.token, o.repo).closeIssue(t.Context(), made.Ref.Number); closeErr != nil {
			t.Errorf("closing issue %d the create made on %s: %v", made.Ref.Number, o.repo, closeErr)
		}
		t.Fatalf("CreateIssue on %s answered %d and made issue %d, want 410 for issues turned off", o.repo, got.status, made.Ref.Number)
	}
	if got.status != http.StatusGone {
		t.Errorf("the create on %s answered %d, want 410 for issues turned off", o.repo, got.status)
	}
	fe, ok := errors.AsType[*forgeapi.Error](err)
	switch {
	case !ok:
		t.Errorf("CreateIssue on %s = %v, want a *forgeapi.Error", o.repo, err)
	case fe.Kind != forgeapi.KindUnsupported || fe.Code != forgeapi.CodeCapabilityUnsupported:
		t.Errorf("CreateIssue on %s = (%v, %q), want (%v, %q): a pinned 410 the pin is echoed on is issues turned off, never a retired version",
			o.repo, fe.Kind, fe.Code, forgeapi.KindUnsupported, forgeapi.CodeCapabilityUnsupported)
	}
}

// The capture of the issue list of a repository whose issues are turned off,
// replayed, is an empty page.
func TestAGitHubIssuesOffListCaptureIsAnEmptyPage(t *testing.T) {
	f, err := loadFixture(spec.GitHub, "issues_off_list")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	client, _ := fixtureClient(t, spec.GitHub, f)
	page, err := client.ListIssues(t.Context(), repoRef(spec.GitHub))
	if err != nil || len(page.Items) != 0 {
		t.Errorf("ListIssues over the issues-off capture = (%d items, %v), want an empty page", len(page.Items), err)
	}
}
