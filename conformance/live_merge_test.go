package conformance

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/livetap"
	"github.com/cplieger/forgeapi/v3/internal/spec"
)

// resultWait bounds how long a stale-head case follows a merge's ticket.
const resultWait = 2 * time.Minute

// pushTo adds one commit to branch through the contents route, which
// commits to an existing branch in one request, and answers that commit
// (https://docs.github.com/en/rest/repos/contents#create-or-update-file-contents).
func (l *lane) pushTo(ctx context.Context, branch, kind string) (string, error) {
	path := "forgeapi-live/" + laneName(kind) + ".md"
	var file struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	_, err := l.call(ctx, http.MethodPut, l.repoPath("/contents/"+url.PathEscape(path)), map[string]string{
		"message": laneTitlePrefix() + "push for " + kind,
		"content": base64.StdEncoding.EncodeToString([]byte("Written by the forgeapi live lane, run " + laneRun() + ".\n")),
		"branch":  branch,
	}, &file)
	if err == nil && file.Commit.SHA == "" {
		err = fmt.Errorf("the push to %s answered no commit", branch)
	}
	return file.Commit.SHA, err
}

// awaitHead returns once the client's read of the subject's pull request
// shows head, within resultWait: GitHub moves a pull request's head after a
// push asynchronously, so a read sent at once can still show the old one.
func awaitHead(t *testing.T, c *forgeapi.Client, s *subject, head string) {
	t.Helper()
	deadline := time.Now().Add(resultWait)
	for {
		pr, err := c.ReadPR(t.Context(), s.repo, s.pr)
		switch {
		case err != nil:
			t.Fatalf("Setup: reading pull request %d for the pushed head: %v", s.pr.Number, err)
		case pr.HeadSHA == head:
			return
		case time.Now().After(deadline):
			t.Fatalf("Setup: pull request %d still read head %s %s after the push of %s", s.pr.Number, pr.HeadSHA, resultWait, head)
		}
		time.Sleep(lanePoll)
	}
}

// githubDotcomLane is the lane and a client of the GitHub sandbox, where it
// is github.com, with tap on the client's wire; a case skips elsewhere.
func githubDotcomLane(t *testing.T, opts ...forgeapi.Option) (*lane, *forgeapi.Client, subject) {
	t.Helper()
	p := spec.GitHub
	l, ok := sandboxLane(p)
	if !ok {
		t.Skipf("%s, %s or %s is unset, so no GitHub sandbox is named", liveURLVar(p), liveTokenVar(p), liveVar(p, "SANDBOX"))
	}
	base := os.Getenv(liveURLVar(p))
	if u, err := url.Parse(base); err != nil || u.Hostname() != "github.com" {
		t.Skipf("%s names %q; GitHub's merge-async route, which these cases record, is github.com's alone", liveURLVar(p), base)
	}
	bracketLane(t, l)
	conn, err := static(pin(forgeapi.Connection{WebBaseURL: base}, family(p)), os.Getenv(liveTokenVar(p)))
	if err != nil {
		t.Fatalf("Setup: NewStaticSource: %v", err)
	}
	c, err := guard(func() (*forgeapi.Client, error) { return forgeapi.Open(t.Context(), conn, opts...) })
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	s := liveSubject(p)
	prepareMerge(t, l, &s)
	return l, c, s
}

func staleMergeRequest(s *subject) forgeapi.MergeRequest {
	return forgeapi.MergeRequest{RepoForgeID: s.forgeID, HeadSHA: s.ref, BaseRef: s.target, Intent: forgeapi.IntentNoSquash}
}

// A head pushed after the person confirmed it, and before the merge's read,
// is refused by that read: CodeStaleHead, and no write sent.
func TestLiveAGitHubMergeOfAHeadPushedBeforeItsReadIsRefused(t *testing.T) {
	tap := &livetap.Tap{}
	l, c, s := githubDotcomLane(t, tap.Option())
	head, err := l.pushTo(t.Context(), s.source, "stale-before")
	if err != nil {
		t.Fatalf("Setup: pushing to %s: %v", s.source, err)
	}
	awaitHead(t, c, &s, head)
	tap.Mark()
	out, err := c.MergePR(t.Context(), s.repo, s.pr, staleMergeRequest(&s))
	if err != nil || out.State != forgeapi.MergeRefused || out.Refusal == nil || out.Refusal.Code != forgeapi.CodeStaleHead {
		t.Errorf("MergePR = (%+v, %v), want refused, %s", out, err, forgeapi.CodeStaleHead)
	}
	for _, r := range tap.Since() {
		if r.Method != http.MethodPost {
			t.Errorf("MergePR sent %s %s, want the target document alone", r.Method, r.Path)
		}
	}
}

// A head pushed between the merge's read and its write reaches merge-async
// with a sha that no longer matches. GitHub documents only "SHA that pull
// request head must match to allow merge", so this case records its answer,
// the write's status or the ticket's result, and holds the merge to never
// landing the head the person did not confirm.
func TestLiveAGitHubMergeOfAHeadPushedAfterItsReadNeverMergesIt(t *testing.T) {
	tap := &livetap.Tap{}
	var pushed sync.Once
	var l *lane
	var s subject
	push := forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(ctx context.Context, a forgeapi.Attempt) error {
		var err error
		if a.Write && a.Op == "MergePR" {
			pushed.Do(func() { _, err = l.pushTo(ctx, s.source, "stale-after") })
		}
		return err
	}})
	l, c, sub := githubDotcomLane(t, tap.Option(), push)
	s = sub
	tap.Mark()
	out, err := c.MergePR(t.Context(), s.repo, s.pr, staleMergeRequest(&s))
	for _, r := range tap.Since() {
		t.Logf("MergePR sent %s %s, answered %d", r.Method, r.Path, r.Status)
	}
	t.Logf("MergePR answered %+v, %v", out, err)
	deadline := time.Now().Add(resultWait)
	for out.State == forgeapi.MergeAccepted && out.Ticket != "" && time.Now().Before(deadline) {
		time.Sleep(lanePoll)
		out, err = c.MergeResult(t.Context(), s.repo, s.pr, out.Ticket)
		t.Logf("MergeResult answered %+v, %v", out, err)
	}
	if out.State == forgeapi.MergeMerged {
		t.Errorf("the merge landed the head pushed after the read, want it refused or failed")
	}
	status, statusErr := c.MergeStatus(t.Context(), s.repo, s.pr, s.forgeID)
	var fe *forgeapi.Error
	if statusErr != nil && !errors.As(statusErr, &fe) {
		t.Fatalf("MergeStatus = %v", statusErr)
	}
	if status.State == forgeapi.PRStateMerged {
		t.Errorf("the pull request merged, want it open: its head is not the one confirmed")
	}
}
