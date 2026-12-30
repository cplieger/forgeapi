package conformance

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/go/core/textsafe"
)

// The lane's marks. Everything a live mutation makes in a sandbox carries one
// at the start of its name or title, which is what lets a later run find and
// remove what an aborted one left. A branch the sandbox's own CI must run on
// takes the second, because that CI runs on a push to a branch named
// forgeapi-ci-*; every other branch, tag, release, label and issue takes the
// first.
const (
	laneMark   = "forgeapi-live-"
	laneCIMark = "forgeapi-ci-live-"
)

// The lane's bounds: one request, one removal after a case, and the wait
// between two reads of a run.
const (
	laneRequestBound   = 30 * time.Second
	laneCleanupBound   = 2 * time.Minute
	lanePoll           = 5 * time.Second
	laneRunWaitDefault = "5m"
)

// laneOwned reports whether a name or a title is one the lane made, so the
// sweep may remove it. It is the only thing standing between a sweep and a
// sandbox's own objects, which is why it reads a mark at the START of the text
// and nowhere else.
func laneOwned(name string) bool {
	return strings.HasPrefix(name, laneMark) || strings.HasPrefix(name, laneCIMark)
}

// nonName is what a run id may not carry once it becomes part of a branch
// name, a tag name, a label name and a title on every product.
var nonName = regexp.MustCompile(`[^a-z0-9-]+`)

// laneStart is laneRun's real-clock fallback, read at package
// initialization because the first laneRun call can come from inside a
// synctest bubble, whose clock reads 2000.
var laneStart = time.Now()

// laneRun is this process's run id, which every name the run makes carries
// after its mark: the workflow's own run where FORGEAPI_LIVE_RUN names one,
// and the process's start otherwise. It is cut short, so a name built on it
// stays inside every product's name limits.
var laneRun = sync.OnceValue(func() string {
	run := strings.Trim(nonName.ReplaceAllString(strings.ToLower(os.Getenv("FORGEAPI_LIVE_RUN")), "-"), "-")
	if run == "" {
		run = laneStart.UTC().Format("20060102-150405")
	}
	if len(run) > 24 {
		run = strings.Trim(run[:24], "-")
	}
	return run
})

// sandboxGate is why a mutation may not write to the subject's repository,
// and it is empty where it may: the product's own sandbox variable names that
// repository, compared with case folded as the derived repository id is. The
// variable is read per product, so a sandbox named for one product admits no
// write to another.
func sandboxGate(p spec.Product, s subject) string {
	name := liveVar(p, "SANDBOX")
	sandbox := os.Getenv(name)
	switch {
	case sandbox == "":
		return fmt.Sprintf("%s is unset, so no repository on %s is named as a sandbox and a mutation writes nowhere; the offline case covers it", name, p)
	case !strings.EqualFold(sandbox, s.repo.Selector):
		return fmt.Sprintf("%s names %q and the case would write to %q, so it writes nowhere: a mutation runs only on the repository named as the sandbox", name, sandbox, s.repo.Selector)
	}
	return ""
}

// lane is the live lane's reach into one sandbox: the routes it uses to make
// what a mutation writes against, to remove what the mutation made, and to
// list the sandbox before and after a run.
//
// It speaks each product's REST API directly rather than through the library:
// a removal going through the library under test would leave the sandbox
// dirty exactly when that library is wrong, which is when the lane most needs
// it clean.
type lane struct {
	client *http.Client
	// logf takes what the lane retried or set aside, so the case's log
	// holds it; a lane no test is bound to discards it.
	logf    func(format string, args ...any)
	product spec.Product
	api     string
	uploads string
	repo    string
	token   string
	trunk   string
	// settle bounds a wait for the instance to show a write, and poll
	// spaces the reads: laneCleanupBound and lanePoll outside a test of
	// the lane itself.
	settle time.Duration
	poll   time.Duration
}

// newLane is the lane for one product's sandbox, addressed by the instance's
// web base the way the family derives its API root from it.
func newLane(p spec.Product, base, token, repo string) *lane {
	return &lane{
		client:  &http.Client{Timeout: laneRequestBound, Transport: &http.Transport{}},
		product: p,
		api:     laneAPIRoot(p, base),
		uploads: laneUploadRoot(base),
		repo:    repo,
		token:   token,
		logf:    func(string, ...any) {},
		settle:  laneCleanupBound,
		poll:    lanePoll,
	}
}

// memLane answers in memory: in a synctest bubble a goroutine blocked on a
// socket is not durably blocked and keeps the bubble's clock from advancing.
func memLane(p spec.Product, h http.HandlerFunc) *lane {
	l := newLane(p, "http://forge.example", "lane-placeholder", selector)
	l.client.Transport = handlerWire(h)
	return l
}

type handlerWire func(http.ResponseWriter, *http.Request)

func (h handlerWire) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	h(rec, r)
	resp := rec.Result()
	resp.Request = r
	return resp, nil
}

// laneAPIRoot is one product's REST root under an instance's web base: the
// hosted GitHub serves it on a host of its own, an appliance under /api/v3,
// and the other families under their versioned roots.
func laneAPIRoot(p spec.Product, base string) string {
	base = strings.TrimSuffix(base, "/")
	switch p {
	case spec.GitHub:
		if u, err := url.Parse(base); err == nil && u.Hostname() == "github.com" {
			return "https://api.github.com"
		}
		return base + "/api/v3"
	case spec.GitLab:
		return base + "/api/v4"
	case spec.Gitea, spec.Forgejo:
	}
	return base + "/api/v1"
}

// laneUploadRoot is where GitHub takes a release asset's bytes: a host of its
// own on github.com and /api/uploads on an appliance ("Upload a release
// asset", https://docs.github.com/en/rest/releases/assets).
func laneUploadRoot(base string) string {
	base = strings.TrimSuffix(base, "/")
	if u, err := url.Parse(base); err == nil && u.Hostname() == "github.com" {
		return "https://uploads.github.com"
	}
	return base + "/api/uploads"
}

// sandboxLane is the lane for one product where the live lane may write
// there: an instance and a token are named and the sandbox variable names the
// live subject.
func sandboxLane(p spec.Product) (*lane, bool) {
	base := os.Getenv(liveURLVar(p))
	token := os.Getenv(liveTokenVar(p))
	s := liveSubject(p)
	if base == "" || token == "" || s.repo.Selector == "" || sandboxGate(p, s) != "" {
		return nil, false
	}
	return newLane(p, base, token, s.repo.Selector), true
}

// laneName is a branch, tag, release or label name this run owns, for one
// purpose.
func laneName(kind string) string { return laneMark + laneRun() + "-" + kind }

// laneCIName is a branch name this run owns on which the sandbox's own CI
// runs.
func laneCIName(kind string) string { return laneCIMark + laneRun() + "-" + kind }

// laneTitlePrefix is the text every title and description this run gives
// starts with.
func laneTitlePrefix() string { return laneMark + laneRun() + " " }

// onHost reports whether the lane's API root is on host.
func (l *lane) onHost(host string) bool {
	u, err := url.Parse(l.api)
	return err == nil && u.Hostname() == host
}

// repoPath is the sandbox repository's own route on this product with rest
// after it.
func (l *lane) repoPath(rest string) string {
	if l.product == spec.GitLab {
		return "/projects/" + url.PathEscape(l.repo) + rest
	}
	return "/repos/" + l.repo + rest
}

// call sends one JSON request under the API root and decodes a 2xx answer
// into out where out is not nil. A status listed in also is an answer rather
// than a failure, which is how a removal reads an object that is already gone.
func (l *lane) call(ctx context.Context, method, path string, body, out any, also ...int) (int, error) {
	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, fmt.Errorf("%s %s: encoding the body: %w", method, path, err)
		}
		payload = b
	}
	return l.send(ctx, method, l.api+path, payload, "application/json", out, also...)
}

// send is call for any address and any body type.
func (l *lane) send(ctx context.Context, method, address string, payload []byte, contentType string, out any, also ...int) (int, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return 0, fmt.Errorf("%s %s: %w", method, address, err)
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", contentType)
	}
	switch l.product {
	case spec.Gitea, spec.Forgejo:
		req.Header.Set("Authorization", "token "+l.token)
	default:
		req.Header.Set("Authorization", "Bearer "+l.token)
	}
	answer, err := l.do(req, payload)
	if err != nil {
		return answer.status, fmt.Errorf("%s %s: %w", method, address, err)
	}
	if answer.status == http.StatusTooManyRequests {
		after := retryAfter(answer.header)
		l.logf("%s %s answered 429 (RateLimit-Name %q, RateLimit-Remaining %q, Retry-After %q); retrying once after %s",
			method, address, answer.header.Get("RateLimit-Name"), answer.header.Get("RateLimit-Remaining"), answer.header.Get("Retry-After"), after)
		if err := sleepCtx(ctx, after); err != nil {
			return 0, err
		}
		if answer, err = l.do(req, payload); err != nil {
			return answer.status, fmt.Errorf("%s %s: %w", method, address, err)
		}
	}
	// A read or a removal does no more the second time, and a forge's own
	// failure of one is no finding of a case.
	if answer.status >= http.StatusInternalServerError && (method == http.MethodGet || method == http.MethodDelete) {
		l.logf("%s %s answered %d; retrying once after %s", method, address, answer.status, l.poll)
		if err := sleepCtx(ctx, l.poll); err != nil {
			return 0, err
		}
		if answer, err = l.do(req, payload); err != nil {
			return answer.status, fmt.Errorf("%s %s: %w", method, address, err)
		}
	}
	status, raw := answer.status, answer.body
	if status < 200 || status > 299 {
		if slices.Contains(also, status) {
			return status, nil
		}
		// GitHub's support traces an answer by its request id alone.
		if id := answer.header.Get("X-GitHub-Request-Id"); id != "" {
			return status, fmt.Errorf("%s %s = status %d (X-GitHub-Request-Id %s): %s", method, address, status, id, laneSnippet(raw, l.token))
		}
		return status, fmt.Errorf("%s %s = status %d: %s", method, address, status, laneSnippet(raw, l.token))
	}
	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return status, fmt.Errorf("%s %s: decoding the answer: %w", method, address, err)
		}
	}
	return status, nil
}

// laneAnswer is one answer as the lane reads it, its body read whole.
type laneAnswer struct {
	header http.Header
	body   []byte
	status int
}

// do sends req once, its body rebuilt from payload, after its host's pace
// (paced).
func (l *lane) do(req *http.Request, payload []byte) (laneAnswer, error) {
	if payload != nil {
		req.Body = io.NopCloser(bytes.NewReader(payload))
	}
	if p := paced(req.URL.Hostname()); p != nil {
		if err := p.wait(req.Context()); err != nil {
			return laneAnswer{}, err
		}
	}
	resp, err := l.client.Do(req)
	if err != nil {
		return laneAnswer{}, err
	}
	defer resp.Body.Close()
	a := laneAnswer{header: resp.Header, status: resp.StatusCode}
	if a.body, err = io.ReadAll(io.LimitReader(resp.Body, maxFixtureBody)); err != nil {
		return a, fmt.Errorf("reading the answer: %w", err)
	}
	return a, nil
}

// laneSnippetBytes bounds the refusal text a lane failure quotes.
const laneSnippetBytes = 300

// laneSnippet is the start of a refusal's body on one line, enough to name
// what the instance objected to. The body is the instance's text, which can
// echo the request's credential, so the token is redacted before the cut.
func laneSnippet(raw []byte, token string) string {
	s, _ := textsafe.SanitizeSingleLineCapped(string(raw), laneSnippetBytes, "...", token)
	return s
}

// defaultBranch is the sandbox's default branch, read once and only when a
// case first needs it.
func (l *lane) defaultBranch(ctx context.Context) (string, error) {
	if l.trunk != "" {
		return l.trunk, nil
	}
	r, err := l.repository(ctx)
	if err != nil {
		return "", err
	}
	if r.DefaultBranch == "" {
		return "", fmt.Errorf("the repository record of %s names no default branch", l.repo)
	}
	l.trunk = r.DefaultBranch
	return l.trunk, nil
}

// laneRepository is the sandbox's own record as the lane reads it; every
// product spells these members alike.
type laneRepository struct {
	ID            int64  `json:"id"`
	DefaultBranch string `json:"default_branch"`
	Description   string `json:"description"`
	Archived      bool   `json:"archived"`
}

func (l *lane) repository(ctx context.Context) (laneRepository, error) {
	var r laneRepository
	_, err := l.call(ctx, http.MethodGet, l.repoPath(""), nil, &r)
	return r, err
}

// describe sets the sandbox's description.
func (l *lane) describe(ctx context.Context, description string) error {
	body := map[string]string{"description": description}
	if l.product == spec.GitLab {
		_, err := l.call(ctx, http.MethodPut, l.repoPath(""), body, nil)
		return err
	}
	_, err := l.call(ctx, http.MethodPatch, l.repoPath(""), body, nil)
	return err
}

// archive archives or unarchives the sandbox, either an answer when the
// sandbox is already in that state on every product, and returns once a read
// of the repository shows the state asked for, so the next case's write meets
// a settled repository. GitHub answers a re-archive sent while its unarchive
// is still settling with a 422 naming no field, so that answer is retried
// within the same bound.
func (l *lane) archive(ctx context.Context, archived bool) error {
	deadline := time.Now().Add(l.settle)
	if err := l.archiveWrite(ctx, archived, deadline); err != nil {
		return err
	}
	for {
		r, err := l.repository(ctx)
		switch {
		case err != nil:
			return err
		case r.Archived == archived:
			return nil
		case time.Now().After(deadline):
			return fmt.Errorf("the repository %s still read archived %t %s after the write asking for %t", l.repo, r.Archived, l.settle, archived)
		}
		if err := l.wait(ctx); err != nil {
			return err
		}
	}
}

// archiveWrite sends the archive state once, and again on each GitHub 422 until
// deadline.
func (l *lane) archiveWrite(ctx context.Context, archived bool, deadline time.Time) error {
	if l.product == spec.GitLab {
		verb := "/unarchive"
		if archived {
			verb = "/archive"
		}
		_, err := l.call(ctx, http.MethodPost, l.repoPath(verb), nil, nil)
		return err
	}
	for {
		status, err := l.call(ctx, http.MethodPatch, l.repoPath(""), map[string]bool{"archived": archived}, nil)
		if err == nil || l.product != spec.GitHub || status != http.StatusUnprocessableEntity || time.Now().After(deadline) {
			return err
		}
		l.logf("retrying the archive write: %v", err)
		if err := l.wait(ctx); err != nil {
			return err
		}
	}
}

// githubHead is the commit a GitHub branch points at.
func (l *lane) githubHead(ctx context.Context, branch string) (string, error) {
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if _, err := l.call(ctx, http.MethodGet, l.repoPath("/git/ref/heads/"+branch), nil, &ref); err != nil {
		return "", err
	}
	if ref.Object.SHA == "" {
		return "", fmt.Errorf("the ref heads/%s of %s names no commit", branch, l.repo)
	}
	return ref.Object.SHA, nil
}

// createBranchWithCommit makes a branch one new commit ahead of the default
// branch and answers that commit. The branch and its commit arrive in ONE
// push on every product, so the sandbox's own CI runs once, on that commit,
// where a branch made first and committed to after would run it twice.
func (l *lane) createBranchWithCommit(ctx context.Context, name string) (string, error) {
	trunk, err := l.defaultBranch(ctx)
	if err != nil {
		return "", err
	}
	return l.commitFile(ctx, trunk, name, name, "commit for "+name)
}

// pushTo adds one commit to an existing branch, in one request, and answers
// that commit.
func (l *lane) pushTo(ctx context.Context, branch, kind string) (string, error) {
	return l.commitFile(ctx, "", branch, laneName(kind), "push for "+kind)
}

// commitFile commits a new file, forgeapi-live/<file>.md, to branch and
// answers the commit: onto a new branch from from's head where from is named,
// else onto branch's own head.
func (l *lane) commitFile(ctx context.Context, from, branch, file, what string) (string, error) {
	path := "forgeapi-live/" + file + ".md"
	content := "Written by the forgeapi live lane, run " + laneRun() + ".\n"
	message := laneTitlePrefix() + what
	switch l.product {
	case spec.GitHub:
		if from != "" {
			return l.githubCommit(ctx, from, branch, path, content, message)
		}
		return l.contentsCommit(ctx, http.MethodPut, map[string]string{"branch": branch}, path, content, message)
	case spec.GitLab:
		body := map[string]any{
			"branch":         branch,
			"commit_message": message,
			"actions":        []map[string]string{{"action": "create", "file_path": path, "content": content}},
		}
		if from != "" {
			body["start_branch"] = from
		}
		var commit struct {
			ID string `json:"id"`
		}
		_, err := l.call(ctx, http.MethodPost, l.repoPath("/repository/commits"), body, &commit)
		if err == nil && commit.ID == "" {
			err = fmt.Errorf("the commit on %s answered no id", branch)
		}
		return commit.ID, err
	case spec.Gitea, spec.Forgejo:
	}
	fields := map[string]string{"branch": branch}
	if from != "" {
		fields = map[string]string{"branch": from, "new_branch": branch}
	}
	return l.contentsCommit(ctx, http.MethodPost, fields, path, content, message)
}

// contentsCommit creates one file through the contents route, PUT on GitHub
// and POST on the Gitea family, and answers its commit
// (https://docs.github.com/en/rest/repos/contents#create-or-update-file-contents).
func (l *lane) contentsCommit(ctx context.Context, method string, fields map[string]string, path, content, message string) (string, error) {
	fields["content"] = base64.StdEncoding.EncodeToString([]byte(content))
	fields["message"] = message
	var file struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	_, err := l.call(ctx, method, l.repoPath("/contents/"+path), fields, &file)
	if err == nil && file.Commit.SHA == "" {
		err = fmt.Errorf("the commit of %s answered no sha", path)
	}
	return file.Commit.SHA, err
}

// githubCommit builds one commit over the default branch's tree through the
// git data routes and points a new branch at it.
func (l *lane) githubCommit(ctx context.Context, trunk, name, path, content, message string) (string, error) {
	head, err := l.githubHead(ctx, trunk)
	if err != nil {
		return "", err
	}
	var parent struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if _, err := l.call(ctx, http.MethodGet, l.repoPath("/git/commits/"+head), nil, &parent); err != nil {
		return "", err
	}
	var tree, commit struct {
		SHA string `json:"sha"`
	}
	if _, err := l.call(ctx, http.MethodPost, l.repoPath("/git/trees"), map[string]any{
		"base_tree": parent.Tree.SHA,
		"tree":      []map[string]string{{"path": path, "mode": "100644", "type": "blob", "content": content}},
	}, &tree); err != nil {
		return "", err
	}
	if _, err := l.call(ctx, http.MethodPost, l.repoPath("/git/commits"), map[string]any{
		"message": message,
		"tree":    tree.SHA,
		"parents": []string{head},
	}, &commit); err != nil {
		return "", err
	}
	if _, err := l.call(ctx, http.MethodPost, l.repoPath("/git/refs"), map[string]string{"ref": "refs/heads/" + name, "sha": commit.SHA}, nil); err != nil {
		return "", err
	}
	return commit.SHA, nil
}

// laneNumber is the number a creation answers, under the name each product
// gives it: GitLab numbers within a project as iid.
type laneNumber struct {
	Number int `json:"number"`
	IID    int `json:"iid"`
}

func (n laneNumber) of(p spec.Product) int {
	if p == spec.GitLab {
		return n.IID
	}
	return n.Number
}

// issuePath is one issue's own route.
func (l *lane) issuePath(n int) string { return l.repoPath("/issues/" + strconv.Itoa(n)) }

// openIssue opens an issue.
func (l *lane) openIssue(ctx context.Context, title string) (int, error) {
	field := "body"
	if l.product == spec.GitLab {
		field = "description"
	}
	var got laneNumber
	_, err := l.call(ctx, http.MethodPost, l.repoPath("/issues"), map[string]string{"title": title, field: issueBody}, &got)
	if err == nil && got.of(l.product) <= 0 {
		err = errors.New("opening an issue answered no number")
	}
	return got.of(l.product), err
}

// closeIssue closes one issue. Closing a closed issue is an answer on every
// family, so this removal needs no read first.
func (l *lane) closeIssue(ctx context.Context, n int) error {
	if l.product == spec.GitLab {
		_, err := l.call(ctx, http.MethodPut, l.issuePath(n), map[string]string{"state_event": "close"}, nil)
		return err
	}
	_, err := l.call(ctx, http.MethodPatch, l.issuePath(n), map[string]string{"state": "closed"}, nil)
	return err
}

// labelIssue puts one label on one issue by name, which the issue label route
// takes on every product but GitLab, whose update does.
func (l *lane) labelIssue(ctx context.Context, n int, name string) error {
	if l.product == spec.GitLab {
		_, err := l.call(ctx, http.MethodPut, l.issuePath(n), map[string]string{"add_labels": name}, nil)
		return err
	}
	_, err := l.call(ctx, http.MethodPost, l.issuePath(n)+"/labels", map[string][]string{"labels": {name}}, nil)
	return err
}

// assignIssue assigns issue n to the lane's own account.
func (l *lane) assignIssue(ctx context.Context, n int, me forgeapi.Account) error {
	var err error
	switch l.product {
	case spec.GitLab:
		_, err = l.call(ctx, http.MethodPut, l.issuePath(n), map[string][]int64{"assignee_ids": {me.ID}}, nil)
	case spec.GitHub:
		_, err = l.call(ctx, http.MethodPost, l.issuePath(n)+"/assignees", map[string][]string{"assignees": {me.Login}}, nil)
	default:
		_, err = l.call(ctx, http.MethodPatch, l.issuePath(n), map[string][]string{"assignees": {me.Login}}, nil)
	}
	return err
}

// issueLabels reads the names of the labels one issue carries, which GitLab
// answers as bare names and the other products as label objects.
func (l *lane) issueLabels(ctx context.Context, n int) ([]string, error) {
	var record struct {
		Labels []json.RawMessage `json:"labels"`
	}
	if _, err := l.call(ctx, http.MethodGet, l.issuePath(n), nil, &record); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(record.Labels))
	for _, raw := range record.Labels {
		var name string
		if json.Unmarshal(raw, &name) != nil {
			var label struct {
				Name string `json:"name"`
			}
			if err := json.Unmarshal(raw, &label); err != nil {
				return nil, fmt.Errorf("reading issue %d's labels: %w", n, err)
			}
			name = label.Name
		}
		names = append(names, name)
	}
	return names, nil
}

// reopen sends the reopening the library sends to the issue at path, so a case
// can read what the forge answers when the issue is already open.
func (l *lane) reopen(ctx context.Context, path string) error {
	if l.product == spec.GitLab {
		_, err := l.call(ctx, http.MethodPut, path, map[string]string{"state_event": "reopen"}, nil)
		return err
	}
	_, err := l.call(ctx, http.MethodPatch, path, map[string]string{"state": "open"}, nil)
	return err
}

// The statuses a removal reads as "already gone": GitHub answers a missing
// ref with 422 as well as 404.
var (
	goneGitHub = []int{http.StatusNotFound, http.StatusUnprocessableEntity}
	gone       = []int{http.StatusNotFound}
)

// deleteBranch removes one branch.
func (l *lane) deleteBranch(ctx context.Context, name string) error {
	var err error
	switch l.product {
	case spec.GitHub:
		err = l.deleteGitHubRef(ctx, "heads/"+name)
	case spec.GitLab:
		_, err = l.call(ctx, http.MethodDelete, l.repoPath("/repository/branches/"+url.PathEscape(name)), nil, nil, gone...)
	default:
		_, err = l.call(ctx, http.MethodDelete, l.repoPath("/branches/"+name), nil, nil, gone...)
	}
	return err
}

// deleteGitHubRef removes one ref and returns once a read of it answers
// 404, sending the deletion again while it is still there, within the
// lane's bound. GitHub answers 422 for a ref already gone and for one it
// could not update, and a merge still writing its base branch can leave
// that branch in place after the deletion answered.
func (l *lane) deleteGitHubRef(ctx context.Context, ref string) error {
	deadline := time.Now().Add(l.settle)
	for {
		if _, err := l.call(ctx, http.MethodDelete, l.repoPath("/git/refs/"+ref), nil, nil, goneGitHub...); err != nil {
			return err
		}
		status, err := l.call(ctx, http.MethodGet, l.repoPath("/git/ref/"+ref), nil, nil, gone...)
		switch {
		case err != nil:
			return err
		case status == http.StatusNotFound:
			return nil
		case time.Now().After(deadline):
			return fmt.Errorf("the ref %s of %s still reads %s after its deletion", ref, l.repo, l.settle)
		}
		if err := l.wait(ctx); err != nil {
			return err
		}
	}
}

// createTag makes a lightweight tag at the default branch's head.
func (l *lane) createTag(ctx context.Context, name string) error {
	trunk, err := l.defaultBranch(ctx)
	if err != nil {
		return err
	}
	switch l.product {
	case spec.GitHub:
		head, err := l.githubHead(ctx, trunk)
		if err != nil {
			return err
		}
		_, err = l.call(ctx, http.MethodPost, l.repoPath("/git/refs"), map[string]string{"ref": "refs/tags/" + name, "sha": head}, nil)
		return err
	case spec.GitLab:
		_, err := l.call(ctx, http.MethodPost, l.repoPath("/repository/tags"), map[string]string{"tag_name": name, "ref": trunk}, nil)
		return err
	case spec.Gitea, spec.Forgejo:
	}
	_, err = l.call(ctx, http.MethodPost, l.repoPath("/tags"), map[string]string{"tag_name": name, "target": trunk}, nil)
	return err
}

// deleteTag removes one tag.
func (l *lane) deleteTag(ctx context.Context, name string) error {
	var err error
	switch l.product {
	case spec.GitHub:
		err = l.deleteGitHubRef(ctx, "tags/"+name)
	case spec.GitLab:
		_, err = l.call(ctx, http.MethodDelete, l.repoPath("/repository/tags/"+url.PathEscape(name)), nil, nil, gone...)
	default:
		_, err = l.call(ctx, http.MethodDelete, l.repoPath("/tags/"+name), nil, nil, gone...)
	}
	return err
}

// laneRelease is one release as the lane reads it: the tag it is named by
// everywhere, and the id GitHub and the Gitea family address it by.
type laneRelease struct {
	tag string
	id  int64
}

// createRelease makes a release and its tag at the default branch's head.
func (l *lane) createRelease(ctx context.Context, tag, name string) (laneRelease, error) {
	trunk, err := l.defaultBranch(ctx)
	if err != nil {
		return laneRelease{}, err
	}
	var row laneRow
	if l.product == spec.GitLab {
		_, err = l.call(ctx, http.MethodPost, l.repoPath("/releases"), map[string]string{
			"tag_name": tag, "ref": trunk, "name": name, "description": releaseBody,
		}, &row)
	} else {
		_, err = l.call(ctx, http.MethodPost, l.repoPath("/releases"), map[string]string{
			"tag_name": tag, "target_commitish": trunk, "name": name, "body": releaseBody,
		}, &row)
	}
	r := laneRelease{tag: tag}
	if err == nil && l.product != spec.GitLab {
		if r.id, err = strconv.ParseInt(string(row.ID), 10, 64); err != nil {
			err = fmt.Errorf("the release created for %s answered no id: %w", tag, err)
		}
	}
	return r, err
}

// addAsset puts one asset on a release: a link on GitLab, whose release
// assets are links, and the bytes elsewhere, GitHub's to its upload root.
func (l *lane) addAsset(ctx context.Context, r laneRelease, name string) error {
	query := "?name=" + url.QueryEscape(name)
	switch l.product {
	case spec.GitLab:
		_, err := l.call(ctx, http.MethodPost, l.repoPath("/releases/"+url.PathEscape(r.tag)+"/assets/links"), map[string]string{"name": name, "url": assetURL}, nil)
		return err
	case spec.GitHub:
		_, err := l.send(ctx, http.MethodPost, l.uploads+l.repoPath("/releases/"+strconv.FormatInt(r.id, 10)+"/assets")+query, []byte("example"), assetType, nil)
		return err
	case spec.Gitea, spec.Forgejo:
	}
	_, err := l.send(ctx, http.MethodPost, l.api+l.repoPath("/releases/"+strconv.FormatInt(r.id, 10)+"/assets")+query, []byte("example"), assetType, nil)
	return err
}

// deleteRelease removes one release, leaving its tag, which deleteTag
// removes.
func (l *lane) deleteRelease(ctx context.Context, r laneRelease) error {
	var err error
	if l.product == spec.GitLab {
		_, err = l.call(ctx, http.MethodDelete, l.repoPath("/releases/"+url.PathEscape(r.tag)), nil, nil, gone...)
	} else {
		_, err = l.call(ctx, http.MethodDelete, l.repoPath("/releases/"+strconv.FormatInt(r.id, 10)), nil, nil, gone...)
	}
	return err
}

// removeRelease removes the release named by one tag, then the tag, in that
// order: the Gitea family refuses to delete a tag a release still names. The
// release is read by its tag first rather than found in the listing, because
// GitHub's listing omits a release for a second or more after its creation
// answered, and the read by tag finds it at once. GitLab answers the deletion
// of a release already deleted 403, which says nothing of whether it is gone,
// so its read says that too.
func (l *lane) removeRelease(ctx context.Context, tag string) error {
	r := laneRelease{tag: tag}
	read := "/releases/tags/" + url.PathEscape(tag)
	if l.product == spec.GitLab {
		read = "/releases/" + url.PathEscape(tag)
	}
	var row laneRow
	status, err := l.call(ctx, http.MethodGet, l.repoPath(read), nil, &row, gone...)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		return l.deleteTag(ctx, tag)
	}
	if l.product != spec.GitLab {
		if r.id, err = strconv.ParseInt(string(row.ID), 10, 64); err != nil {
			return fmt.Errorf("the release named by %s answered no id: %w", tag, err)
		}
	}
	return errors.Join(l.deleteRelease(ctx, r), l.deleteTag(ctx, tag))
}

// repoLabel is one repository label as the listing reads it: its name, and
// the id the Gitea family deletes it by.
type repoLabel struct {
	name string
	id   int64
}

// createLabel makes a repository label.
func (l *lane) createLabel(ctx context.Context, name string) error {
	color := strings.TrimPrefix(labelColor, "#")
	if l.product != spec.GitHub {
		color = labelColor
	}
	_, err := l.call(ctx, http.MethodPost, l.repoPath("/labels"), map[string]string{"name": name, "color": color}, nil)
	return err
}

// deleteLabel removes one repository label: GitHub and GitLab by its name,
// the Gitea family by its id.
func (l *lane) deleteLabel(ctx context.Context, label repoLabel) error {
	var err error
	switch l.product {
	case spec.Gitea, spec.Forgejo:
		_, err = l.call(ctx, http.MethodDelete, l.repoPath("/labels/"+strconv.FormatInt(label.id, 10)), nil, nil, gone...)
	default:
		_, err = l.call(ctx, http.MethodDelete, l.repoPath("/labels/"+url.PathEscape(label.name)), nil, nil, gone...)
	}
	return err
}

// removeLabel removes the repository label of one name where it is still
// there, finding its id in the listing on the Gitea family.
func (l *lane) removeLabel(ctx context.Context, name string) error {
	if l.product != spec.Gitea && l.product != spec.Forgejo {
		return l.deleteLabel(ctx, repoLabel{name: name})
	}
	st, err := l.state(ctx)
	if err != nil {
		return err
	}
	for _, label := range st.labels {
		if label.name == name {
			return l.deleteLabel(ctx, label)
		}
	}
	return nil
}

// laneItem is one open issue as the listing reads it.
type laneItem struct {
	title  string
	number int
}

// laneState is a sandbox as the lane lists it: its open issues, every branch,
// tag, release and label, and the repository's own description and archive
// state. Closed issues, finished CI runs and commit statuses are history a
// run leaves behind on purpose, so the listing does not read them.
type laneState struct {
	issues   []laneItem
	branches []string
	tags     []string
	releases []laneRelease
	labels   []repoLabel
	repo     laneRepository
}

// laneRow is the one row shape every listing route is decoded into: each
// product fills the members it has. The id stays raw, because the Gitea
// family's tag row answers its id as the commit's sha where its release row
// answers a number.
type laneRow struct {
	PullRequest json.RawMessage `json:"pull_request"`
	ID          json.RawMessage `json:"id"`
	Title       string          `json:"title"`
	Name        string          `json:"name"`
	TagName     string          `json:"tag_name"`
	laneNumber
}

// pageQuery is the query asking one product for its largest page, and that
// size: the Gitea family's own maximum is smaller than the others'.
func (l *lane) pageQuery() (string, int) {
	switch l.product {
	case spec.Gitea, spec.Forgejo:
		return "limit=50", 50
	case spec.GitHub, spec.GitLab:
	}
	return "per_page=100", 100
}

// rows reads one listing route on one page. A page that comes back full is
// refused, because the lane could not then say it saw everything, and a
// listing that may have missed a row cannot prove the sandbox was left as
// found.
func (l *lane) rows(ctx context.Context, path string) ([]laneRow, error) {
	query, size := l.pageQuery()
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	var rows []laneRow
	if _, err := l.call(ctx, http.MethodGet, path+sep+query, nil, &rows); err != nil {
		return nil, err
	}
	if len(rows) >= size {
		return nil, fmt.Errorf("GET %s answered a full page of %d row(s), so the lane cannot say it saw every row", path, size)
	}
	return rows, nil
}

// state lists the sandbox.
func (l *lane) state(ctx context.Context) (laneState, error) {
	var routes struct{ issues, branches, tags string }
	switch l.product {
	case spec.GitHub:
		routes.issues, routes.branches, routes.tags = "/issues?state=open", "/branches", "/tags"
	case spec.GitLab:
		routes.issues, routes.branches, routes.tags = "/issues?state=opened", "/repository/branches", "/repository/tags"
	default:
		routes.issues, routes.branches, routes.tags = "/issues?state=open&type=issues", "/branches", "/tags"
	}
	var st laneState
	read := func(route string, keep func(laneRow)) error {
		rows, err := l.rows(ctx, l.repoPath(route))
		for _, r := range rows {
			keep(r)
		}
		return err
	}
	repo, repoErr := l.repository(ctx)
	st.repo = laneRepository{Description: repo.Description, Archived: repo.Archived}
	err := errors.Join(
		repoErr,
		read(routes.issues, func(r laneRow) {
			// GitHub's issue list carries its pull requests too, each
			// marked by the member naming it one.
			if len(r.PullRequest) == 0 || string(r.PullRequest) == "null" {
				st.issues = append(st.issues, laneItem{title: r.Title, number: r.of(l.product)})
			}
		}),
		read(routes.branches, func(r laneRow) { st.branches = append(st.branches, r.Name) }),
		read(routes.tags, func(r laneRow) { st.tags = append(st.tags, r.Name) }),
		read("/releases", func(r laneRow) {
			id, _ := strconv.ParseInt(string(r.ID), 10, 64)
			st.releases = append(st.releases, laneRelease{tag: r.TagName, id: id})
		}),
		read("/labels", func(r laneRow) {
			id, _ := strconv.ParseInt(string(r.ID), 10, 64)
			st.labels = append(st.labels, repoLabel{name: r.Name, id: id})
		}),
	)
	return st, err
}

// laneKinds are the kinds of object the lane compares, in the order it names
// them.
var laneKinds = []string{"open issues", "branches", "tags", "releases", "labels", "repository"}

// rendered is the listing as the sets the lane compares, one per kind of
// object.
func (st *laneState) rendered() map[string][]string {
	issues := make([]string, 0, len(st.issues))
	for _, it := range st.issues {
		issues = append(issues, strconv.Itoa(it.number)+" "+it.title)
	}
	releases := make([]string, 0, len(st.releases))
	for _, r := range st.releases {
		releases = append(releases, r.tag)
	}
	labels := make([]string, 0, len(st.labels))
	for _, label := range st.labels {
		labels = append(labels, label.name)
	}
	return map[string][]string{
		"open issues": issues,
		"branches":    st.branches,
		"tags":        st.tags,
		"releases":    releases,
		"labels":      labels,
		"repository":  {"description " + strconv.Quote(st.repo.Description), "archived " + strconv.FormatBool(st.repo.Archived)},
	}
}

// laneDiff names every object one listing holds and the other does not, by
// kind, and is empty exactly when the two listings agree.
func laneDiff(before, after *laneState) []string {
	b, a := before.rendered(), after.rendered()
	var out []string
	for _, kind := range laneKinds {
		for _, v := range a[kind] {
			if !slices.Contains(b[kind], v) {
				out = append(out, fmt.Sprintf("%s: %q appeared", kind, v))
			}
		}
		for _, v := range b[kind] {
			if !slices.Contains(a[kind], v) {
				out = append(out, fmt.Sprintf("%s: %q disappeared", kind, v))
			}
		}
	}
	return out
}

// sweep removes what an earlier run of the lane left under its marks: it
// closes the open issues whose titles carry one and deletes the releases,
// tags, labels and branches whose names do, releases before tags, since the
// Gitea family refuses to delete a tag a release still names. The
// repository's own description and archive state carry no mark, so a run that
// left them changed fails naming them, for the sandbox's owner to restore.
func (l *lane) sweep(ctx context.Context) error {
	st, err := l.state(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, it := range st.issues {
		if laneOwned(it.title) {
			errs = append(errs, l.closeIssue(ctx, it.number))
		}
	}
	for _, r := range st.releases {
		if laneOwned(r.tag) {
			errs = append(errs, l.deleteRelease(ctx, r))
		}
	}
	for _, tag := range st.tags {
		if laneOwned(tag) {
			errs = append(errs, l.deleteTag(ctx, tag))
		}
	}
	for _, label := range st.labels {
		if laneOwned(label.name) {
			errs = append(errs, l.deleteLabel(ctx, label))
		}
	}
	for _, branch := range st.branches {
		if laneOwned(branch) {
			errs = append(errs, l.deleteBranch(ctx, branch))
		}
	}
	return errors.Join(errs...)
}

// wait sleeps one poll interval, or answers the context's error first.
func (l *lane) wait(ctx context.Context) error {
	timer := time.NewTimer(l.poll)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// runVerdict is what the sandbox's own CI answered on one commit within a
// bound. refused is a run the instance failed before any job started, which
// is how gitlab.com answers every pipeline of an account whose identity it has
// not verified: there is a failed run and no failed job to re-run.
type runVerdict struct {
	summary string
	// first is the id of the first run listed, zero where none is.
	first int64
	// failedRun is the id of the first failed run, zero where none failed.
	failedRun int64
	// firstDone is whether the first run listed had finished.
	firstDone bool
	finished  bool
	failed    bool
	refused   bool
}

// waitForRuns waits up to bound for done to hold of the CI runs on one commit.
func (l *lane) waitForRuns(ctx context.Context, sha string, bound time.Duration, done func(runVerdict) bool) (runVerdict, error) {
	deadline := time.Now().Add(bound)
	for {
		v, err := l.runs(ctx, sha)
		if err != nil || done(v) || time.Now().After(deadline) {
			return v, err
		}
		if err := l.wait(ctx); err != nil {
			return v, err
		}
	}
}

// laneCIRun is one CI run on a commit as the lane reads it. GitLab spells a
// pipeline's outcome in its status and leaves its start out of the list, so
// its arm reads a failed pipeline once more for the start.
type laneCIRun struct {
	StartedAt  *string `json:"started_at"`
	Status     string  `json:"status"`
	Conclusion string  `json:"conclusion"`
	ID         int64   `json:"id"`
}

// runs reads the CI runs on one commit once.
func (l *lane) runs(ctx context.Context, sha string) (runVerdict, error) {
	var rows []laneCIRun
	var err error
	switch l.product {
	case spec.GitLab:
		rows, err = l.pipelines(ctx, sha)
	case spec.GitHub:
		rows, err = l.actionRuns(ctx, "/actions/runs?per_page=20&head_sha="+url.QueryEscape(sha))
	default:
		rows, err = l.actionRuns(ctx, "/actions/runs?page=1&limit=20&head_sha="+url.QueryEscape(sha))
	}
	if err != nil {
		return runVerdict{}, err
	}
	v := runVerdict{finished: len(rows) > 0, refused: len(rows) > 0}
	parts := make([]string, 0, len(rows))
	for i, r := range rows {
		failed := r.Conclusion == "failure" || r.Conclusion == "failed"
		done := r.Status == "completed"
		if i == 0 {
			v.first, v.firstDone = r.ID, done
		}
		v.finished = v.finished && done
		v.failed = v.failed || failed
		if failed && v.failedRun == 0 {
			v.failedRun = r.ID
		}
		v.refused = v.refused && failed && r.StartedAt == nil && l.product == spec.GitLab
		parts = append(parts, r.Status+"/"+r.Conclusion)
	}
	v.summary = fmt.Sprintf("%d run(s) [%s]", len(rows), strings.Join(parts, ", "))
	return v, nil
}

// actionRuns reads one page of the Actions runs route of GitHub or the Gitea
// family.
func (l *lane) actionRuns(ctx context.Context, route string) ([]laneCIRun, error) {
	var page struct {
		Runs []laneCIRun `json:"workflow_runs"`
	}
	_, err := l.call(ctx, http.MethodGet, l.repoPath(route), nil, &page)
	return page.Runs, err
}

// pipelines reads GitLab's pipelines on one commit, each finished one with
// its outcome moved into the conclusion and each failed one with its start.
func (l *lane) pipelines(ctx context.Context, sha string) ([]laneCIRun, error) {
	var rows []laneCIRun
	if _, err := l.call(ctx, http.MethodGet, l.repoPath("/pipelines?per_page=20&sha="+url.QueryEscape(sha)), nil, &rows); err != nil {
		return nil, err
	}
	for i := range rows {
		switch rows[i].Status {
		case "success", "failed", "canceled", "skipped":
			rows[i].Conclusion, rows[i].Status = rows[i].Status, "completed"
		}
		if rows[i].Conclusion != "failed" {
			continue
		}
		var full laneCIRun
		if _, err := l.call(ctx, http.MethodGet, l.repoPath("/pipelines/"+strconv.FormatInt(rows[i].ID, 10)), nil, &full); err != nil {
			return nil, err
		}
		rows[i].StartedAt = full.StartedAt
	}
	return rows, nil
}

// later registers one removal to run after the test, under a context of its
// own: the test's context is cancelled before its cleanups run. A removal
// that fails is a failure of the case, because the lane's closing listing
// then differs from its opening one.
func (l *lane) later(t *testing.T, what string, remove func(context.Context) error) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), laneCleanupBound)
		defer cancel()
		if err := remove(ctx); err != nil {
			t.Errorf("Cleanup: %s in %s on %s: %v", what, l.repo, l.product, err)
		}
	})
}

// bracketSandbox opens the lane on one product's sandbox where the live lane
// may write there: it removes what an aborted run left under the lane's
// marks, lists the sandbox, and registers the listing that must match it once
// every case has run. The opening listing is taken after that removal, so all
// it holds is found state, which no case writes to and the sweep never
// removes. A sandbox the lane cannot list is one it cannot promise to leave as
// found, so a failure here stops the run before any case writes.
func bracketSandbox(t *testing.T, p spec.Product) {
	t.Helper()
	l, ok := sandboxLane(p)
	if !ok {
		return
	}
	bracketLane(t, l)
}

// bracketLane is bracketSandbox's sweep, opening listing and closing check
// on the sandbox l reaches.
func bracketLane(t *testing.T, l *lane) {
	t.Helper()
	p := l.product
	l.logf = t.Logf
	t.Cleanup(l.client.CloseIdleConnections)
	if err := l.sweep(t.Context()); err != nil {
		t.Fatalf("Setup: removing what an earlier run left under the lane's marks in %s on %s: %v", l.repo, p, err)
	}
	before, err := l.state(t.Context())
	if err != nil {
		t.Fatalf("Setup: listing the sandbox %s on %s: %v", l.repo, p, err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), laneCleanupBound)
		defer cancel()
		after, err := l.restore(ctx, &before)
		if err != nil {
			t.Errorf("the run left the sandbox %s on %s other than it found it: %v", l.repo, p, err)
			return
		}
		r := after.rendered()
		t.Logf("the run left the sandbox %s on %s as it found it: %d open issue(s), %d branch(es), %d tag(s), %d release(s), %d label(s)",
			l.repo, p, len(r["open issues"]), len(r["branches"]), len(r["tags"]), len(r["releases"]), len(r["labels"]))
	})
}

// restore holds the sandbox to the listing a run opened on, and returns it to
// that listing where the run left it otherwise. A write the instance committed
// while its answer was lost registers no removal of its own, yet the object it
// made carries the lane's marks, so the sweep that opens a run removes it here
// too, within the run that made it. The run still fails then, naming what it
// left, and fails with what the sweep could not remove where the sandbox still
// differs after it.
func (l *lane) restore(ctx context.Context, before *laneState) (laneState, error) {
	list := func() (laneState, error) {
		st, err := l.state(ctx)
		if err == nil {
			err = l.settleListing(ctx, before, &st)
		}
		return st, err
	}
	after, err := list()
	if err != nil {
		return after, fmt.Errorf("listing the sandbox after the run: %w", err)
	}
	left := laneDiff(before, &after)
	if len(left) == 0 {
		return after, nil
	}
	failure := fmt.Errorf("it left %s", strings.Join(left, "; "))
	if err := l.sweep(ctx); err != nil {
		return after, errors.Join(failure, fmt.Errorf("removing what it left under the lane's marks: %w", err))
	}
	swept, err := list()
	if err != nil {
		return after, errors.Join(failure, fmt.Errorf("listing the sandbox after removing what it left: %w", err))
	}
	if still := laneDiff(before, &swept); len(still) > 0 {
		return swept, errors.Join(failure, fmt.Errorf("and after removing what carried the lane's marks it still differs: %s", strings.Join(still, "; ")))
	}
	return swept, errors.Join(failure, errors.New("what carried the lane's marks was removed, so the sandbox is as the run found it"))
}

// settleListing corrects st where GitHub's open listing lags an issue's own
// read, which is the truth for it. It drops an open issue the opening listing
// did not hold that carries the lane's mark and reads closed: the listing keeps
// serving an issue labelled and then closed at once for a minute or more. It
// restores an issue the opening listing held that the listing now leaves out
// and that still reads open. An unmarked issue is never dropped.
func (l *lane) settleListing(ctx context.Context, before, st *laneState) error {
	var kept []laneItem
	for _, it := range st.issues {
		if !laneOwned(it.title) || slices.Contains(before.issues, it) {
			kept = append(kept, it)
			continue
		}
		var record struct {
			State string `json:"state"`
		}
		if _, err := l.call(ctx, http.MethodGet, l.issuePath(it.number), nil, &record); err != nil {
			return err
		}
		if record.State != "closed" {
			kept = append(kept, it)
			continue
		}
		l.logf("stale listing row: issue %d %q is listed open and reads closed", it.number, it.title)
	}
	for _, it := range before.issues {
		if slices.Contains(kept, it) {
			continue
		}
		var record struct {
			State string `json:"state"`
		}
		if _, err := l.call(ctx, http.MethodGet, l.issuePath(it.number), nil, &record); err != nil {
			return err
		}
		if record.State == "open" {
			kept = append(kept, it)
			l.logf("missing listing row: issue %d %q reads open and is left out of the listing", it.number, it.title)
		}
	}
	st.issues = kept
	return nil
}
