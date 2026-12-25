package forgeapi

import (
	"context"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// NewIssue is the issue [Client.CreateIssue] files.
type NewIssue struct {
	// Title is its title, which every forge requires.
	Title string
	// Body is its description.
	Body string
	// Labels are the names of the labels it is filed with. GitLab creates a
	// project label for a name the project lacks; Gitea and Forgejo take a
	// name the repository or its organization defines.
	Labels []string
}

// IssueClose is how [Client.CloseIssue] closes an issue.
type IssueClose struct {
	// DuplicateOf is the forge id ([Issue.ForgeID]) of the issue this one
	// duplicates, sent with [CloseDuplicate] alone. Only GitHub takes it.
	DuplicateOf int64
	// Reason is why it is closed: [CloseCompleted], [CloseNotPlanned] or
	// [CloseDuplicate], or zero to send none, where the forge records its
	// own. Only GitHub takes one.
	Reason CloseReason
}

// checkNewIssue refuses an issue no forge files: an empty title, and a
// label name empty or holding a comma, which GitLab's labels parameter reads
// as a separator (lib/api/issues.rb:126).
func checkNewIssue(req *NewIssue) error {
	if strings.TrimSpace(req.Title) == "" {
		return localError(CodeRequestInvalid, "the issue's title is empty, which every forge refuses")
	}
	for _, name := range req.Labels {
		if name == "" || strings.Contains(name, ",") {
			return localError(CodeRequestInvalid, "a label name is empty or holds a comma, which GitLab reads as a separator")
		}
	}
	return nil
}

// checkClose refuses a close a forge cannot send: a reason or a duplicate
// where takesReason is false, a reason that closes nothing, and a duplicate
// named without [CloseDuplicate].
func checkClose(req IssueClose, takesReason bool) error {
	switch {
	case !takesReason && (req.Reason != CloseReasonUnknown || req.DuplicateOf != 0):
		return localError(CodeRequestInvalid, "this forge records no close reason and takes none")
	case req.Reason != CloseReasonUnknown && req.Reason != CloseCompleted && req.Reason != CloseNotPlanned && req.Reason != CloseDuplicate:
		return localError(CodeRequestInvalid, "the close reason is none of completed, not planned or duplicate")
	case req.DuplicateOf < 0 || req.DuplicateOf != 0 && req.Reason != CloseDuplicate:
		return localError(CodeRequestInvalid, "a duplicate is named only with CloseDuplicate, by its positive forge id")
	}
	return nil
}

// labelsNotApplied is the marker of a created item whose labels lack a name
// asked for, compared ignoring ASCII case, nil where every name was applied.
func labelsNotApplied(asked []string, got []Label) *Partial {
	missing := 0
	for _, name := range asked {
		found := false
		for i := range got {
			found = found || transport.EqualASCIIFold(got[i].Name, name)
		}
		if !found {
			missing++
		}
	}
	if missing == 0 {
		return nil
	}
	return &Partial{Reason: PartialLabelsNotApplied, Fetched: len(asked) - missing, OmittedAtLeast: missing}
}

// CreateIssue files an issue in repo and answers it as the forge created
// it. An empty title is refused [CodeRequestInvalid] before any request.
// Every forge drops the labels an account may not set with no error, so an
// issue created without a label named carries [Issue.Partial] marked
// [PartialLabelsNotApplied]; it exists, and a retry files a second one.
//
// Per forge:
//
//	GitHub   POST /repos/{owner}/{repo}/issues with title, body and labels by name, which it drops with no error where the account lacks push access; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   POST /api/v4/projects/{id}/issues with title, description and labels by name, which creates a project label for a name the project lacks and drops the labels with no error where the account may not set them; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    POST /api/v1/repos/{owner}/{repo}/issues with title, body and labels by id, which it drops with no error where the account cannot write issues (routers/api/v1/repo/issue.go CreateIssue); for labels, first one page of GET /api/v1/repos/{owner}/{repo}/labels at the instance's max_response_items and, for a name it lacks, the same page of GET /api/v1/orgs/{org}/labels, each name resolved to its id, a name neither holds refused validation, or label_page_truncated where a page came back full; GET /api/v1/settings/api first where the client holds no max_response_items; where the repository moved, the 301 its labels read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 1 to 5 requests
//	Forgejo  POST /api/v1/repos/{owner}/{repo}/issues with title, body and labels by id, which it drops with no error where the account cannot write issues (routers/api/v1/repo/issue.go CreateIssue); for labels, first one page of GET /api/v1/repos/{owner}/{repo}/labels at the instance's max_response_items and, for a name it lacks, the same page of GET /api/v1/orgs/{org}/labels, each name resolved to its id, a name neither holds refused validation, or label_page_truncated where a page came back full; GET /api/v1/settings/api first where the client holds no max_response_items; where the repository moved, the 301 its labels read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 1 to 5 requests
//
// Pools and prices, by the variant [Attempt.Variant] names:
//
//	CreateIssue:nolabels  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (with no Labels)
//	CreateIssue:labels  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (with Labels)
//
// GitHub departs from the normalized contract:
//
//	BodyEditedAt  cannot supply  zero: the REST issue record carries no edit time, which the GraphQL Issue's lastEditedAt holds
//	PublishedAt   cannot supply  zero: the REST issue record carries no publish time, which the GraphQL Issue's publishedAt holds
//	DueDate       cannot supply  zero: GitHub's issues carry no due date
//	DuplicateOf   cannot supply  zero: no record names a duplicate
//	MovedTo       cannot supply  zero: no record names an issue it moved to
//	Type          cannot supply  IssueTypeUnknown: no record carries a work item type
//
// GitLab departs from the normalized contract:
//
//	Ref                   differs in spelling  iid int, the project's own sequence
//	State                 differs in spelling  state string, opened
//	AuthorKind            cannot supply        AccountKindUnknown: the author is a UserBasic, which carries no bot key (lib/api/entities/issue_basic.rb:25, user_basic.rb)
//	BodyEditedAt          cannot supply        zero: the issue record carries no edit time
//	PublishedAt           cannot supply        zero: the issue record carries no publish time
//	CloseReason           cannot supply        CloseReasonUnknown: the issue record carries no reason
//	TypeName              cannot supply        empty: the issue record carries no organization-defined type
//	LockReason            cannot supply        LockReasonUnknown: the issue record carries no lock reason
//	Labels[].Color        cannot supply        empty: the write answers its labels as names (lib/api/entities/issue_basic.rb:13-19)
//	Labels[].Description  cannot supply        empty: the write answers its labels as names
//
// Gitea departs from the normalized contract:
//
//	AuthorKind, before 28  cannot supply  AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	DuplicateOf            cannot supply  zero: no record names a duplicate
//	MovedTo                cannot supply  zero: no record names an issue it moved to
//	Type                   cannot supply  IssueTypeUnknown: no record carries a work item type
//	BodyEditedAt           cannot supply  zero: the issue record carries no edit time
//	PublishedAt            cannot supply  zero: the issue record carries no publish time
//	CloseReason            cannot supply  CloseReasonUnknown: the issue record carries no reason
//	TypeName               cannot supply  empty: the issue record carries no organization-defined type
//	LockReason             cannot supply  LockReasonUnknown: the issue record carries no lock reason
//
// Forgejo departs from the normalized contract:
//
//	AuthorKind    cannot supply  AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3); its bot mark where a later release sends one
//	DuplicateOf   cannot supply  zero: no record names a duplicate
//	MovedTo       cannot supply  zero: no record names an issue it moved to
//	Type          cannot supply  IssueTypeUnknown: no record carries a work item type
//	BodyEditedAt  cannot supply  zero: the issue record carries no edit time
//	PublishedAt   cannot supply  zero: the issue record carries no publish time
//	CloseReason   cannot supply  CloseReasonUnknown: the issue record carries no reason
//	TypeName      cannot supply  empty: the issue record carries no organization-defined type
//	LockReason    cannot supply  LockReasonUnknown: the issue record carries no lock reason
func (c *Client) CreateIssue(ctx context.Context, repo RepoRef, req NewIssue) (Issue, error) {
	v, err := c.d.createIssue(ctx, repo, &req)
	if err != nil {
		return Issue{}, c.errOf(err)
	}
	v.Partial = labelsNotApplied(req.Labels, v.Labels)
	return v, nil
}

// CloseIssue closes one issue, with req's reason where the forge takes
// one, and answers it closed. Closing a closed issue is no error. A reason
// a forge does not take is refused [CodeRequestInvalid] before any request.
// GitHub, Gitea and Forgejo number issues and pull requests in one
// sequence, and their issue route closes a pull request its number names.
//
// Per forge:
//
//	GitHub   PATCH /repos/{owner}/{repo}/issues/{number} with state=closed, and state_reason completed, not_planned or duplicate where the close names a reason, with duplicate_issue_id where it names a duplicate; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   PUT /api/v4/projects/{id}/issues/{iid} with state_event=close; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    PATCH /api/v1/repos/{owner}/{repo}/issues/{index} with state=closed; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  PATCH /api/v1/repos/{owner}/{repo}/issues/{index} with state=closed; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [Attempt.Variant] names:
//
//	CloseIssue  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	BodyEditedAt  cannot supply  zero: the REST issue record carries no edit time, which the GraphQL Issue's lastEditedAt holds
//	PublishedAt   cannot supply  zero: the REST issue record carries no publish time, which the GraphQL Issue's publishedAt holds
//	DueDate       cannot supply  zero: GitHub's issues carry no due date
//	DuplicateOf   cannot supply  zero: no record names a duplicate
//	MovedTo       cannot supply  zero: no record names an issue it moved to
//	Type          cannot supply  IssueTypeUnknown: no record carries a work item type
//
// GitLab departs from the normalized contract:
//
//	Ref                   differs in spelling  iid int, the project's own sequence
//	State                 differs in spelling  state string, opened
//	AuthorKind            cannot supply        AccountKindUnknown: the author is a UserBasic, which carries no bot key (lib/api/entities/issue_basic.rb:25, user_basic.rb)
//	BodyEditedAt          cannot supply        zero: the issue record carries no edit time
//	PublishedAt           cannot supply        zero: the issue record carries no publish time
//	CloseReason           cannot supply        CloseReasonUnknown: the issue record carries no reason
//	TypeName              cannot supply        empty: the issue record carries no organization-defined type
//	LockReason            cannot supply        LockReasonUnknown: the issue record carries no lock reason
//	Labels[].Color        cannot supply        empty: the write answers its labels as names (lib/api/entities/issue_basic.rb:13-19)
//	Labels[].Description  cannot supply        empty: the write answers its labels as names
//
// Gitea departs from the normalized contract:
//
//	AuthorKind, before 28  cannot supply  AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	DuplicateOf            cannot supply  zero: no record names a duplicate
//	MovedTo                cannot supply  zero: no record names an issue it moved to
//	Type                   cannot supply  IssueTypeUnknown: no record carries a work item type
//	BodyEditedAt           cannot supply  zero: the issue record carries no edit time
//	PublishedAt            cannot supply  zero: the issue record carries no publish time
//	CloseReason            cannot supply  CloseReasonUnknown: the issue record carries no reason
//	TypeName               cannot supply  empty: the issue record carries no organization-defined type
//	LockReason             cannot supply  LockReasonUnknown: the issue record carries no lock reason
//
// Forgejo departs from the normalized contract:
//
//	AuthorKind    cannot supply  AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3); its bot mark where a later release sends one
//	DuplicateOf   cannot supply  zero: no record names a duplicate
//	MovedTo       cannot supply  zero: no record names an issue it moved to
//	Type          cannot supply  IssueTypeUnknown: no record carries a work item type
//	BodyEditedAt  cannot supply  zero: the issue record carries no edit time
//	PublishedAt   cannot supply  zero: the issue record carries no publish time
//	CloseReason   cannot supply  CloseReasonUnknown: the issue record carries no reason
//	TypeName      cannot supply  empty: the issue record carries no organization-defined type
//	LockReason    cannot supply  LockReasonUnknown: the issue record carries no lock reason
func (c *Client) CloseIssue(ctx context.Context, repo RepoRef, issue IssueRef, req IssueClose) (Issue, error) {
	v, err := c.d.closeIssue(ctx, repo, issue, req)
	return v, c.errOf(err)
}

// ReopenIssue opens one closed issue again and answers it open. Reopening
// an open issue is no error.
//
// Per forge:
//
//	GitHub   PATCH /repos/{owner}/{repo}/issues/{number} with state=open; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   PUT /api/v4/projects/{id}/issues/{iid} with state_event=reopen; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    PATCH /api/v1/repos/{owner}/{repo}/issues/{index} with state=open; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  PATCH /api/v1/repos/{owner}/{repo}/issues/{index} with state=open; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [Attempt.Variant] names:
//
//	ReopenIssue  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	BodyEditedAt  cannot supply  zero: the REST issue record carries no edit time, which the GraphQL Issue's lastEditedAt holds
//	PublishedAt   cannot supply  zero: the REST issue record carries no publish time, which the GraphQL Issue's publishedAt holds
//	DueDate       cannot supply  zero: GitHub's issues carry no due date
//	DuplicateOf   cannot supply  zero: no record names a duplicate
//	MovedTo       cannot supply  zero: no record names an issue it moved to
//	Type          cannot supply  IssueTypeUnknown: no record carries a work item type
//
// GitLab departs from the normalized contract:
//
//	Ref                   differs in spelling  iid int, the project's own sequence
//	State                 differs in spelling  state string, opened
//	AuthorKind            cannot supply        AccountKindUnknown: the author is a UserBasic, which carries no bot key (lib/api/entities/issue_basic.rb:25, user_basic.rb)
//	BodyEditedAt          cannot supply        zero: the issue record carries no edit time
//	PublishedAt           cannot supply        zero: the issue record carries no publish time
//	CloseReason           cannot supply        CloseReasonUnknown: the issue record carries no reason
//	TypeName              cannot supply        empty: the issue record carries no organization-defined type
//	LockReason            cannot supply        LockReasonUnknown: the issue record carries no lock reason
//	Labels[].Color        cannot supply        empty: the write answers its labels as names (lib/api/entities/issue_basic.rb:13-19)
//	Labels[].Description  cannot supply        empty: the write answers its labels as names
//
// Gitea departs from the normalized contract:
//
//	AuthorKind, before 28  cannot supply  AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	DuplicateOf            cannot supply  zero: no record names a duplicate
//	MovedTo                cannot supply  zero: no record names an issue it moved to
//	Type                   cannot supply  IssueTypeUnknown: no record carries a work item type
//	BodyEditedAt           cannot supply  zero: the issue record carries no edit time
//	PublishedAt            cannot supply  zero: the issue record carries no publish time
//	CloseReason            cannot supply  CloseReasonUnknown: the issue record carries no reason
//	TypeName               cannot supply  empty: the issue record carries no organization-defined type
//	LockReason             cannot supply  LockReasonUnknown: the issue record carries no lock reason
//
// Forgejo departs from the normalized contract:
//
//	AuthorKind    cannot supply  AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3); its bot mark where a later release sends one
//	DuplicateOf   cannot supply  zero: no record names a duplicate
//	MovedTo       cannot supply  zero: no record names an issue it moved to
//	Type          cannot supply  IssueTypeUnknown: no record carries a work item type
//	BodyEditedAt  cannot supply  zero: the issue record carries no edit time
//	PublishedAt   cannot supply  zero: the issue record carries no publish time
//	CloseReason   cannot supply  CloseReasonUnknown: the issue record carries no reason
//	TypeName      cannot supply  empty: the issue record carries no organization-defined type
//	LockReason    cannot supply  LockReasonUnknown: the issue record carries no lock reason
func (c *Client) ReopenIssue(ctx context.Context, repo RepoRef, issue IssueRef) (Issue, error) {
	v, err := c.d.reopenIssue(ctx, repo, issue)
	return v, c.errOf(err)
}
