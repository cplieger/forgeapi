package merge_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/forgeapi/v3/github/merge"
)

// The escarcelle job's variables: the organisation sandbox whose main a
// ruleset's merge_queue rule guards, the ruleset's id, an open pull request
// into main that the lane never merges, and the App installed there with its
// client id, installation id and private key. Unset, every case skips.
const (
	liveSandboxVar      = "FORGEAPI_LIVE_ESCARCELLE_SANDBOX"
	liveRulesetVar      = "FORGEAPI_LIVE_ESCARCELLE_RULESET"
	livePRVar           = "FORGEAPI_LIVE_ESCARCELLE_PR"
	liveAppVar          = "FORGEAPI_LIVE_ESCARCELLE_APP_CLIENT_ID"
	liveInstallationVar = "FORGEAPI_LIVE_ESCARCELLE_INSTALLATION_ID"
	liveKeyVar          = "FORGEAPI_LIVE_ESCARCELLE_APP_KEY"
	liveRunVar          = "FORGEAPI_LIVE_RUN"
)

// liveResultWait bounds how long a case follows a merge's ticket.
const liveResultWait = 3 * time.Minute

// escarcelle is a client of the sandbox on the App's installation token,
// the App source beside it and the sandbox's address.
type escarcelle struct {
	client *forgeapi.Client
	src    *creds.AppSource
	repo   forgeapi.RepoRef
}

func liveEscarcelle(t *testing.T, opts ...forgeapi.Option) escarcelle {
	t.Helper()
	sandbox, app, inst, key := os.Getenv(liveSandboxVar), os.Getenv(liveAppVar), os.Getenv(liveInstallationVar), os.Getenv(liveKeyVar)
	if sandbox == "" || app == "" || inst == "" || key == "" {
		t.Skipf("pending: %s, %s, %s or %s is unset, so the App on the escarcelle sandbox is not installed in this lane", liveSandboxVar, liveAppVar, liveInstallationVar, liveKeyVar)
	}
	id, err := strconv.ParseInt(inst, 10, 64)
	if err != nil {
		t.Fatalf("Setup: %s = %q, want the installation's numeric id", liveInstallationVar, inst)
	}
	k, err := creds.ParseAppKeyPEM(app, []byte(key))
	if err != nil {
		t.Fatalf("Setup: ParseAppKeyPEM: %v", err)
	}
	conn := forgeapi.Connection{WebBaseURL: "https://github.com", Family: forgeapi.FamilyGitHub}
	src, err := creds.NewAppSource(conn, k, creds.AppSourceConfig{Installation: creds.InstallationByID(id), Grant: creds.FullGrant()})
	if err != nil {
		t.Fatalf("Setup: NewAppSource: %v", err)
	}
	conn.Credential = src
	c, err := forgeapi.Open(t.Context(), conn, opts...)
	if err != nil {
		t.Fatalf("Setup: Open: %v", err)
	}
	t.Cleanup(c.Close)
	return escarcelle{client: c, src: src, repo: forgeapi.RepoRef{Family: forgeapi.FamilyGitHub, Selector: sandbox}}
}

// rest sends one REST request to the sandbox on the installation's token,
// outside the client under test, so the setup and its removal never depend
// on it.
func (e escarcelle) rest(ctx context.Context, method, path string, body, out any) error {
	var payload io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://api.github.com/repos/"+e.repo.Selector+path, payload)
	if err != nil {
		return err
	}
	tok, err := e.src.Token(ctx)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s answered %d", method, path, resp.StatusCode)
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// forgeID is the sandbox's forge id, read outside the client under test.
func (e escarcelle) forgeID(t *testing.T) int64 {
	t.Helper()
	var r struct {
		ID int64 `json:"id"`
	}
	if err := e.rest(t.Context(), http.MethodGet, "", nil, &r); err != nil || r.ID < 1 {
		t.Fatalf("Setup: reading the sandbox's id = (%d, %v)", r.ID, err)
	}
	return r.ID
}

// openPR makes a branch one commit ahead of main and a pull request from it
// into main, closed and deleted when the test ends, and answers its number
// and head.
func (e escarcelle) openPR(t *testing.T, kind string) (int, string) {
	t.Helper()
	ctx := t.Context()
	branch := "forgeapi-live-" + os.Getenv(liveRunVar) + "-" + kind
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := e.rest(ctx, http.MethodGet, "/git/ref/heads/main", nil, &ref); err != nil {
		t.Fatalf("Setup: reading main: %v", err)
	}
	if err := e.rest(ctx, http.MethodPost, "/git/refs", map[string]string{"ref": "refs/heads/" + branch, "sha": ref.Object.SHA}, nil); err != nil {
		t.Fatalf("Setup: creating %s: %v", branch, err)
	}
	t.Cleanup(func() {
		_ = e.rest(context.Background(), http.MethodDelete, "/git/refs/heads/"+branch, nil, nil)
	})
	var file struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := e.rest(ctx, http.MethodPut, "/contents/forgeapi-live/"+branch+".md", map[string]string{
		"message": branch, "branch": branch, "content": base64.StdEncoding.EncodeToString([]byte(branch + "\n")),
	}, &file); err != nil {
		t.Fatalf("Setup: committing to %s: %v", branch, err)
	}
	var pr struct {
		Number int `json:"number"`
	}
	if err := e.rest(ctx, http.MethodPost, "/pulls", map[string]string{"title": branch, "head": branch, "base": "main"}, &pr); err != nil {
		t.Fatalf("Setup: opening the pull request: %v", err)
	}
	t.Cleanup(func() {
		_ = e.rest(context.Background(), http.MethodPatch, "/pulls/"+strconv.Itoa(pr.Number), map[string]string{"state": "closed"}, nil)
	})
	return pr.Number, file.Commit.SHA
}

// The sandbox's main is guarded by its ruleset's merge queue, so the queue
// reads configured, its pull request reads queued, and the base's merge
// refuses it before any write, naming this package's Merge.
func TestLiveTheEscarcelleQueueIsReadAndTheBaseRefusesIt(t *testing.T) {
	var writes []string
	var mu sync.Mutex
	e := liveEscarcelle(t, forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(_ context.Context, a forgeapi.Attempt) error {
		if a.Write {
			mu.Lock()
			writes = append(writes, a.Op)
			mu.Unlock()
		}
		return nil
	}}))
	n, err := strconv.Atoi(os.Getenv(livePRVar))
	if err != nil || n < 1 {
		t.Skipf("%s = %q names no open pull request into main", livePRVar, os.Getenv(livePRVar))
	}
	q, ok, err := merge.ReadQueue(t.Context(), e.client, e.repo, "main")
	if err != nil || !ok || q.Config == nil {
		t.Fatalf("ReadQueue(main) = (%+v, %v, %v), want main's configured queue", q, ok, err)
	}
	target, err := merge.ReadTarget(t.Context(), e.client, e.repo, n)
	if err != nil || !target.Queue {
		t.Fatalf("ReadTarget(%d) = (%+v, %v), want a pull request a queue takes", n, target, err)
	}
	out, err := e.client.MergePR(t.Context(), e.repo, forgeapi.PRRef{Number: n}, forgeapi.MergeRequest{
		RepoForgeID: e.forgeID(t), HeadSHA: target.HeadSHA, BaseRef: "main",
	})
	if err != nil || out.Refusal == nil || out.Refusal.Code != forgeapi.CodeQueueRequired {
		t.Errorf("MergePR = (%+v, %v), want refused %s", out, err, forgeapi.CodeQueueRequired)
	}
	if len(writes) != 0 {
		t.Errorf("MergePR sent the writes %v, want none", writes)
	}
}

// A queue turned on after the base merge's read is GitHub's to route:
// merge_action default merges directly only where no queue is configured at
// the write and adds the pull request to one where it is
// (https://docs.github.com/en/rest/pulls/pulls?apiVersion=2026-03-10#merge-a-pull-request-asynchronously).
// The ruleset is turned off before the read and on again before the write,
// and the result, followed to its end, is routed, or merged by the queue
// and not credited to the call; a direct merge around the queue fails.
func TestLiveAQueueTurnedOnAfterTheReadIsRoutedNeverBypassed(t *testing.T) {
	var e escarcelle
	var once sync.Once
	ruleset := os.Getenv(liveRulesetVar)
	setEnforcement := func(ctx context.Context, state string) error {
		return e.rest(ctx, http.MethodPut, "/rulesets/"+ruleset, map[string]string{"enforcement": state}, nil)
	}
	e = liveEscarcelle(t, forgeapi.WithAttemptHook(forgeapi.AttemptHook{Before: func(ctx context.Context, a forgeapi.Attempt) error {
		var err error
		if a.Write && a.Op == "MergePR" {
			once.Do(func() { err = setEnforcement(ctx, "active") })
		}
		return err
	}}))
	if ruleset == "" {
		t.Skipf("%s names no ruleset to turn on after the read", liveRulesetVar)
	}
	n, head := e.openPR(t, "queue-after-read")
	if err := setEnforcement(t.Context(), "disabled"); err != nil {
		t.Fatalf("Setup: turning the ruleset off: %v", err)
	}
	t.Cleanup(func() {
		if err := setEnforcement(context.Background(), "active"); err != nil {
			t.Errorf("Cleanup: turning ruleset %s on again: %v", ruleset, err)
		}
	})
	out, err := e.client.MergePR(t.Context(), e.repo, forgeapi.PRRef{Number: n}, forgeapi.MergeRequest{
		RepoForgeID: e.forgeID(t), HeadSHA: head, BaseRef: "main", Intent: forgeapi.IntentNoSquash,
	})
	t.Logf("MergePR answered %+v, %v", out, err)
	for deadline := time.Now().Add(liveResultWait); out.State == forgeapi.MergeAccepted && out.Ticket != "" && time.Now().Before(deadline); {
		time.Sleep(5 * time.Second)
		out, err = e.client.MergeResult(t.Context(), e.repo, forgeapi.PRRef{Number: n}, out.Ticket)
		t.Logf("MergeResult answered %+v, %v", out, err)
	}
	switch {
	case err != nil:
		t.Errorf("the merge = %v, want routed or merged by the queue", err)
	case out.State == forgeapi.MergeRouted:
	case out.State == forgeapi.MergeMerged && !out.Attributed:
	default:
		t.Errorf("the merge = %+v, want routed, or merged by the queue and not credited to this call", out)
	}
}
