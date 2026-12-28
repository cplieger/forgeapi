package forgeapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// giteaIssueEdit is the issue edit's body (modules/structs/issue.go
// EditIssueOption at v1.27.3, the same keys at Forgejo v17.0.3).
type giteaIssueEdit struct {
	Title *string `json:"title,omitempty"`
	Body  *string `json:"body,omitempty"`
	State string  `json:"state,omitempty"`
}

const giteaIssueRow = "PATCH /repos/{owner}/{repo}/issues/{index}"

func (c *giteaClient) createIssue(ctx context.Context, repo RepoRef, req *NewIssue) (Issue, error) {
	const op = "CreateIssue"
	ctx = call(ctx, c.core, op, createVariant(op, req.Labels))
	if err := giteaCheckRepo(repo); err != nil {
		return Issue{}, err
	}
	if err := checkNewIssue(req); err != nil {
		return Issue{}, err
	}
	addr := &giteaAddress{named: repo}
	ids, err := c.labelIDs(ctx, op, addr, req.Labels)
	if err != nil {
		return Issue{}, err
	}
	body := struct {
		Title  string  `json:"title"`
		Body   string  `json:"body,omitempty"`
		Labels []int64 `json:"labels,omitempty"`
	}{req.Title, req.Body, ids}
	return c.writeIssue(ctx, op, "POST /repos/{owner}/{repo}/issues", http.MethodPost, repo, "/issues", body)
}

func (c *giteaClient) closeIssue(ctx context.Context, repo RepoRef, issue IssueRef, req IssueClose) (Issue, error) {
	const op = "CloseIssue"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckIssue(repo, issue); err != nil {
		return Issue{}, err
	}
	if err := checkClose(req, false); err != nil {
		return Issue{}, err
	}
	return c.writeIssue(ctx, op, giteaIssueRow, http.MethodPatch, repo, giteaIssuePath(issue), giteaIssueEdit{State: stateClosedName})
}

func (c *giteaClient) reopenIssue(ctx context.Context, repo RepoRef, issue IssueRef) (Issue, error) {
	const op = "ReopenIssue"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckIssue(repo, issue); err != nil {
		return Issue{}, err
	}
	return c.writeIssue(ctx, op, giteaIssueRow, http.MethodPatch, repo, giteaIssuePath(issue), giteaIssueEdit{State: stateOpenName})
}

// writeIssue sends one issue write declared as row, method on rest below
// repo, and answers the issue record it returns.
func (c *giteaClient) writeIssue(ctx context.Context, op, row, method string, repo RepoRef, rest string, body any) (Issue, error) {
	var record giteawire.Issue
	if _, err := c.send(ctx, row, &transport.Request{Op: op, Method: method, Path: "/repos/" + repo.Selector + rest, Body: body, Into: &record}); err != nil {
		return Issue{}, err
	}
	return c.normalizeIssue(&record, repo), nil
}

// labelIDs resolves label names to the ids both products' writes take, from
// one page of the repository's labels at the instance's page maximum and,
// where a name is missing from a page that was the whole list, one page of
// its owner organization's. A name missing from a full page is refused
// [CodeLabelPageTruncated], since it may sit past the page; a name neither
// whole list holds [CodeValidation]. A repository that moved is refused with
// its new home, and nothing is written.
func (c *giteaClient) labelIDs(ctx context.Context, op string, addr *giteaAddress, names []string) ([]int64, error) {
	if len(names) == 0 {
		return nil, nil
	}
	limit, err := c.statedMaximum(ctx, op)
	if err != nil {
		return nil, err
	}
	query := url.Values{giteaKeyPage: {"1"}, giteaKeyLimit: {strconv.Itoa(limit)}}
	page, byName, err := c.repoLabels(ctx, op, addr, query)
	if err != nil {
		return nil, err
	}
	limit = wholeAt(addr.answer, len(page), limit)
	read := giteaLabelRead{answer: addr.answer, repo: len(page), limit: limit}
	missing := slices.IndexFunc(names, func(name string) bool { _, ok := byName[name]; return !ok })
	switch {
	case missing >= 0 && read.repo >= limit:
		return nil, c.unresolvedLabel(ctx, op, names[missing], read)
	case missing >= 0:
		if read.org, read.orgFound, err = c.addOrgLabels(ctx, op, addr, limit, byName); err != nil {
			return nil, err
		}
	}
	ids := make([]int64, 0, len(names))
	for _, name := range names {
		id, ok := byName[name]
		if !ok {
			return nil, c.unresolvedLabel(ctx, op, name, read)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// wholeAt is the rows below which a page of rows read at limit is the whole list:
// fewer than limit, or none where the answer's own count says that it left out
// more.
func wholeAt(answer *transport.Response, rows, limit int) int {
	if total, ok := statedTotal(answer.Header, "X-Total-Count"); ok && total != nil && *total > rows {
		return min(rows, limit)
	}
	return limit
}

// repoLabels is the first page of the repository's labels, read under
// query, as each name's id, or the move its read followed.
func (c *giteaClient) repoLabels(ctx context.Context, op string, addr *giteaAddress, query url.Values) ([]giteawire.Label, map[string]int64, error) {
	var page []giteawire.Label
	if err := c.readAt(ctx, op, "GET /repos/{owner}/{repo}/labels", addr, "/labels", query, &page); err != nil {
		return nil, nil, err
	}
	if err := c.movedAt(ctx, op, addr); err != nil {
		return nil, nil, err
	}
	byName := make(map[string]int64, len(page))
	for _, row := range page {
		byName[row.Name] = row.ID
	}
	return page, byName, nil
}

// addOrgLabels adds to byName each label of the owner organization's first
// page whose name the repository's page lacks, so a repository label stays
// first, and answers how many rows that page held, limit where it is not the
// whole list, and whether the owner is an organization.
func (c *giteaClient) addOrgLabels(ctx context.Context, op string, addr *giteaAddress, limit int, byName map[string]int64) (rows int, found bool, err error) {
	org, whole, found, err := c.orgLabels(ctx, op, addr, limit)
	if err != nil {
		return 0, false, err
	}
	rows = len(org)
	if !whole {
		rows = limit
	}
	for _, row := range org {
		if _, ok := byName[row.Name]; !ok {
			byName[row.Name] = row.ID
		}
	}
	return rows, found, nil
}

// orgLabels is the first page of the labels the organization owning the
// call's repository defines, whether that is the whole list, and whether the
// owner is an organization: the route answers 404 for a user, who owns no
// organization label.
func (c *giteaClient) orgLabels(ctx context.Context, op string, addr *giteaAddress, limit int) (rows []giteawire.Label, whole, found bool, err error) {
	owner, _, _ := strings.Cut(addr.current().Selector, "/")
	query := url.Values{giteaKeyPage: {"1"}, giteaKeyLimit: {strconv.Itoa(limit)}}
	resp, err := c.get(ctx, op, "GET /orgs/{org}/labels", "/orgs/"+owner+"/labels", query, http.StatusNotFound, &rows)
	if fe, ok := errors.AsType[*transport.Failure](err); ok && fe.Code == CodeOwnerUnresolved {
		return nil, true, false, nil
	}
	if err != nil {
		return nil, false, false, err
	}
	return rows, len(rows) < wholeAt(resp, len(rows), limit), true, nil
}

// giteaLabelRead is how many rows each label page answered, at the bound
// both were read at, and whether an organization's page was read.
type giteaLabelRead struct {
	answer           *transport.Response
	repo, org, limit int
	orgFound         bool
}

// unresolvedLabel is the refusal of a label name no id stands behind, under
// the code the pages it was looked for in earn: no request carrying it was
// sent.
func (c *giteaClient) unresolvedLabel(ctx context.Context, op, name string, read giteaLabelRead) error {
	code := CodeValidation
	pages, verdict := "the first page of this repository's labels", labelWholeList
	if read.orgFound {
		pages, verdict = "the first page of this repository's labels or of its organization's", "each the whole list"
	}
	if read.repo >= read.limit || read.org >= read.limit {
		code, verdict = CodeLabelPageTruncated, "and a page came back full, so its list continues past it"
	}
	return c.core.Fail(ctx, op, transport.REST(http.MethodGet), read.answer, code, codes.KindUpstream,
		"no label named "+name+" on "+pages+", bounded at "+strconv.Itoa(read.limit)+", "+verdict)
}

// giteaLockReasonsSent is each lock reason in the words of Gitea's default
// lock reasons (modules/setting/repository.go:252 at v1.27.3), which
// Forgejo keeps.
var giteaLockReasonsSent = map[LockReason]string{
	LockOffTopic: "Off-topic", LockTooHeated: "Too heated", LockResolved: "Resolved", LockSpam: "Spam",
}

func (c *giteaClient) editIssue(ctx context.Context, repo RepoRef, issue IssueRef, req *IssueEdit) (Issue, error) {
	const op = "EditIssue"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckIssue(repo, issue); err != nil {
		return Issue{}, err
	}
	if err := checkEdit(req, true); err != nil {
		return Issue{}, err
	}
	if req.DueDate != nil {
		var due *time.Time
		if !req.DueDate.IsZero() {
			due = req.DueDate
		}
		if _, err := c.send(ctx, "POST /repos/{owner}/{repo}/issues/{index}/deadline", &transport.Request{
			Op: op, Method: http.MethodPost, Path: "/repos/" + repo.Selector + giteaIssuePath(issue) + "/deadline",
			Body: struct {
				Deadline *time.Time `json:"due_date"`
			}{due},
		}); err != nil {
			return Issue{}, err
		}
	}
	return c.writeIssue(ctx, op, giteaIssueRow, http.MethodPatch, repo, giteaIssuePath(issue), giteaIssueEdit{Title: req.Title, Body: req.Body})
}

func (c *giteaClient) lockIssue(ctx context.Context, repo RepoRef, issue IssueRef, req IssueLock) error {
	const op = "LockIssue"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckIssue(repo, issue); err != nil {
		return err
	}
	if err := checkLock(req, true, c.heldProduct() == ProductForgejo); err != nil {
		return err
	}
	ctx, err := c.lockRefused(ctx, op, http.MethodPut)
	if err != nil {
		return err
	}
	reason := giteaLockReasonsSent[req.Reason]
	return c.lockWrite(ctx, op, "PUT /repos/{owner}/{repo}/issues/{index}/lock", http.MethodPut, repo, issue, struct {
		Gitea   string `json:"lock_reason,omitempty"`
		Forgejo string `json:"reason,omitempty"`
	}{reason, reason})
}

func (c *giteaClient) unlockIssue(ctx context.Context, repo RepoRef, issue IssueRef) error {
	const op = "UnlockIssue"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckIssue(repo, issue); err != nil {
		return err
	}
	ctx, err := c.lockRefused(ctx, op, http.MethodDelete)
	if err != nil {
		return err
	}
	return c.lockWrite(ctx, op, "DELETE /repos/{owner}/{repo}/issues/{index}/lock", http.MethodDelete, repo, issue, nil)
}

// lockRefused refuses op, sent with method, with nothing of its own sent
// where [giteaLockCapability] answers the lock unserved at the version
// [giteaClient.writeVersion] answers, and answers the context the write is
// sent on.
func (c *giteaClient) lockRefused(ctx context.Context, op, method string) (context.Context, error) {
	ctx, product, version, err := c.writeVersion(ctx, op, method)
	if err != nil {
		return ctx, err
	}
	s, ev := giteaLockCapability(product, version)
	caps := ConnectionCaps{}
	caps.hold(CapLockIssues, s, ev)
	return ctx, capRefused(ctx, c.core, op, &caps, CapLockIssues)
}

// lockWrite sends one lock route write. Forgejo answers 409 to a lock of a
// locked issue and an unlock of an unlocked one
// (routers/api/v1/repo/issue_lock.go at v17.0.3), the state asked for, and
// Gitea answers 204 to both; the request carries both products' reason keys,
// lock_reason and reason, since each decodes only its own.
func (c *giteaClient) lockWrite(ctx context.Context, op, row, method string, repo RepoRef, issue IssueRef, body any) error {
	_, err := c.send(ctx, row, &transport.Request{
		Op: op, Method: method, Path: "/repos/" + repo.Selector + giteaIssuePath(issue) + "/lock", Body: body,
		Answers: []int{http.StatusConflict},
	})
	return err
}

func (c *giteaClient) addComment(ctx context.Context, repo RepoRef, issue IssueRef, req NewComment) (Comment, error) {
	const op = "AddComment"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckIssue(repo, issue); err != nil {
		return Comment{}, err
	}
	if err := checkComment(req); err != nil {
		return Comment{}, err
	}
	var record giteawire.Comment
	if _, err := c.send(ctx, "POST /repos/{owner}/{repo}/issues/{index}/comments", &transport.Request{
		Op: op, Method: http.MethodPost, Path: "/repos/" + repo.Selector + giteaIssuePath(issue) + "/comments", Into: &record,
		Body: struct {
			Body string `json:"body"`
		}{req.Body},
	}); err != nil {
		return Comment{}, err
	}
	out := Comment{ForgeID: record.ID, Body: record.Body, WebURL: record.WebURL, CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt}
	out.Author, out.AuthorKind = c.author(record.User)
	return out, nil
}

// giteaCheckIssue refuses a repository or an issue number no request may
// carry.
func giteaCheckIssue(repo RepoRef, issue IssueRef) error {
	if err := giteaCheckRepo(repo); err != nil {
		return err
	}
	return checkIssueRef(issue)
}

// giteaIssuePath is one issue's route below its repository.
func giteaIssuePath(issue IssueRef) string { return "/issues/" + strconv.Itoa(issue.Number) }
