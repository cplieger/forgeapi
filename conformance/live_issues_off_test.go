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

// GitHub answers the issue list of a repository whose issues are turned off
// 410 Gone, and a pinned 410 that does not echo the pin is a retired version,
// so this case records the 410 as GitHub sends it under the pin, its status,
// its body and its X-GitHub-Api-Version-Selected header, and holds the list's
// answer to the capability's refusal, never the retired version's. It runs on
// the repository the GitHub NO_ISSUES variable names, one made with its
// issues turned off, so no case toggles the sandbox's own settings.
func TestLiveAGitHubRepositoryWithIssuesOffAnswersUnsupported(t *testing.T) {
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

	_, listErr := client.ListIssues(t.Context(), liveRepo(p, repo))
	answers := tap.seen()
	if len(answers) != 1 {
		t.Fatalf("ListIssues on %s reached the issue list %d time(s), want once", repo, len(answers))
	}
	got := answers[0]
	selected := got.header.Get("X-GitHub-Api-Version-Selected")
	t.Logf("ListIssues on %s under pin %q answered %d, X-GitHub-Api-Version-Selected %q, body %s",
		repo, got.pin, got.status, selected, laneSnippet(got.body, token))
	if got.status != http.StatusGone {
		t.Errorf("the issue list of %s answered %d, want 410 for issues turned off", repo, got.status)
	}
	if got.pin != "" && selected != got.pin {
		t.Errorf("the 410 under pin %q echoed X-GitHub-Api-Version-Selected %q, want the pin echoed: without it the list reads issues turned off as a retired version", got.pin, selected)
	}
	fe, ok := errors.AsType[*forgeapi.Error](listErr)
	switch {
	case !ok:
		t.Errorf("ListIssues on %s = %v, want a *forgeapi.Error", repo, listErr)
	case fe.Code == forgeapi.CodeAPIVersionRetired:
		t.Errorf("ListIssues on %s = %v, want %s: the 410 is issues turned off, never a retired version", repo, listErr, forgeapi.CodeCapabilityUnsupported)
	case fe.Kind != forgeapi.KindUnsupported || fe.Code != forgeapi.CodeCapabilityUnsupported:
		t.Errorf("ListIssues on %s = (%v, %q), want (%v, %q)", repo, fe.Kind, fe.Code, forgeapi.KindUnsupported, forgeapi.CodeCapabilityUnsupported)
	}
}
