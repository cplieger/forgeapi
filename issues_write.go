package forgeapi

import (
	"context"
	"strings"
	"time"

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
//	Gitea    POST /api/v1/repos/{owner}/{repo}/issues with title, body and labels by id, which it drops with no error where the account cannot write issues (routers/api/v1/repo/issue.go CreateIssue); for labels, first one page of GET /api/v1/repos/{owner}/{repo}/labels at the instance's max_response_items and, for a name it lacks, the same page of GET /api/v1/orgs/{org}/labels, each name resolved to its id, a name neither holds refused validation, or label_page_truncated where a page came back full; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its labels read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 1 to 5 requests
//	Forgejo  POST /api/v1/repos/{owner}/{repo}/issues with title, body and labels by id, which it drops with no error where the account cannot write issues (routers/api/v1/repo/issue.go CreateIssue); for labels, first one page of GET /api/v1/repos/{owner}/{repo}/labels at the instance's max_response_items and, for a name it lacks, the same page of GET /api/v1/orgs/{org}/labels, each name resolved to its id, a name neither holds refused validation, or label_page_truncated where a page came back full; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its labels read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 1 to 5 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	CreateIssue:nolabels  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (with no Labels)
//	CreateIssue:labels  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (with Labels)
//
// GitHub departs from the normalized contract:
//
//	BodyEditedAt  cannot supply  zero: the REST issue record carries no edit time, which the GraphQL Issue's lastEditedAt holds
//	PublishedAt   cannot supply  zero: the REST issue record carries no publish time, which the GraphQL Issue's publishedAt holds
//	DueDate       cannot supply  zero: GitHub's issues carry no due date
//	RepoForgeID   cannot supply  zero: the REST issue record names its repository by address alone; ListMyIssues's document names the id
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
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	CloseIssue  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	BodyEditedAt  cannot supply  zero: the REST issue record carries no edit time, which the GraphQL Issue's lastEditedAt holds
//	PublishedAt   cannot supply  zero: the REST issue record carries no publish time, which the GraphQL Issue's publishedAt holds
//	DueDate       cannot supply  zero: GitHub's issues carry no due date
//	RepoForgeID   cannot supply  zero: the REST issue record names its repository by address alone; ListMyIssues's document names the id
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
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ReopenIssue  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	BodyEditedAt  cannot supply  zero: the REST issue record carries no edit time, which the GraphQL Issue's lastEditedAt holds
//	PublishedAt   cannot supply  zero: the REST issue record carries no publish time, which the GraphQL Issue's publishedAt holds
//	DueDate       cannot supply  zero: GitHub's issues carry no due date
//	RepoForgeID   cannot supply  zero: the REST issue record names its repository by address alone; ListMyIssues's document names the id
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

// IssueEdit is what [Client.EditIssue] changes on an issue; a nil field is
// left as it is.
type IssueEdit struct {
	// Title is its new title, which may not be empty.
	Title *string
	// Body is its new description.
	Body *string
	// DueDate is its new due date, or the zero time to clear it. GitLab
	// keeps the day it falls on in UTC, Gitea and Forgejo the end of that day
	// in the instance's time zone. GitHub's issues carry none.
	DueDate *time.Time
}

// IssueLock is how [Client.LockIssue] locks an issue's conversation.
type IssueLock struct {
	// Reason is why, or zero to give none, which GitHub and Gitea accept;
	// Forgejo requires one, and GitLab takes none.
	Reason LockReason
}

// NewComment is the comment [Client.AddComment] writes.
type NewComment struct {
	// Body is its text, which may not be empty.
	Body string
}

// Comment is one comment on an issue. A field only some forges send is
// zero on the others, its godoc naming the ones that send it.
type Comment struct {
	// ForgeID is the comment's own id on the instance.
	ForgeID int64
	// Body is its text.
	Body string
	// Author is the login of the account that wrote it.
	Author string
	// AuthorKind is the kind of account Author is.
	AuthorKind AccountKind
	// WebURL is its place on the issue's page. GitLab sends none.
	WebURL string
	// CreatedAt is when it was written.
	CreatedAt time.Time
	// UpdatedAt is its last edit.
	UpdatedAt time.Time
}

// checkEdit refuses an edit no forge sends: one changing nothing, an empty
// title, and a due date where takesDueDate is false.
func checkEdit(req *IssueEdit, takesDueDate bool) error {
	switch {
	case req.Title == nil && req.Body == nil && req.DueDate == nil:
		return localError(CodeRequestInvalid, "the edit changes nothing")
	case req.Title != nil && strings.TrimSpace(*req.Title) == "":
		return localError(CodeRequestInvalid, "the issue's new title is empty, which every forge refuses")
	case req.DueDate != nil && !takesDueDate:
		return localError(CodeRequestInvalid, "this forge's issues carry no due date")
	}
	return nil
}

// checkLock refuses a lock reason no member holds, a reason where
// takesReason is false, and no reason where needsReason is true.
func checkLock(req IssueLock, takesReason, needsReason bool) error {
	switch {
	case req.Reason < LockReasonUnknown || req.Reason > LockSpam:
		return localError(CodeRequestInvalid, "the lock reason is none of off topic, too heated, resolved or spam")
	case req.Reason != LockReasonUnknown && !takesReason:
		return localError(CodeRequestInvalid, "this forge records no lock reason and takes none")
	case req.Reason == LockReasonUnknown && needsReason:
		return localError(CodeRequestInvalid, "this forge locks an issue only with a reason")
	}
	return nil
}

// checkComment refuses a comment with no text, which every forge refuses.
func checkComment(req NewComment) error {
	if strings.TrimSpace(req.Body) == "" {
		return localError(CodeRequestInvalid, "the comment's body is empty, which every forge refuses")
	}
	return nil
}

// EditIssue changes one issue's title, description or due date, the
// fields req sets, and answers the issue as the forge holds it after. An
// edit changing nothing, or a due date on GitHub, is refused
// [CodeRequestInvalid] before any request.
//
// Per forge:
//
//	GitHub   PATCH /repos/{owner}/{repo}/issues/{number} with title and body where the edit sets them; a due date refused before any request, GitHub's issues carrying none; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   PUT /api/v4/projects/{id}/issues/{iid} with title, description and due_date where the edit sets them, the due date as its day in UTC, null to clear it; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    PATCH /api/v1/repos/{owner}/{repo}/issues/{index} with title and body where the edit sets them; for a due date, POST /api/v1/repos/{owner}/{repo}/issues/{index}/deadline with due_date first, null to clear it, which refuses an account that cannot write issues where the edit would drop it with no error, then the edit, whose answer carries it; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 to 2 requests
//	Forgejo  PATCH /api/v1/repos/{owner}/{repo}/issues/{index} with title and body where the edit sets them; for a due date, POST /api/v1/repos/{owner}/{repo}/issues/{index}/deadline with due_date first, null to clear it, which refuses an account that cannot write issues where the edit would drop it with no error, then the edit, whose answer carries it; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 to 2 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	EditIssue  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	BodyEditedAt  cannot supply  zero: the REST issue record carries no edit time, which the GraphQL Issue's lastEditedAt holds
//	PublishedAt   cannot supply  zero: the REST issue record carries no publish time, which the GraphQL Issue's publishedAt holds
//	DueDate       cannot supply  zero: GitHub's issues carry no due date
//	RepoForgeID   cannot supply  zero: the REST issue record names its repository by address alone; ListMyIssues's document names the id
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
func (c *Client) EditIssue(ctx context.Context, repo RepoRef, issue IssueRef, req IssueEdit) (Issue, error) {
	v, err := c.d.editIssue(ctx, repo, issue, &req)
	return v, c.errOf(err)
}

// LockIssue locks one issue's conversation to collaborators, with req's
// reason where the forge takes one. Locking a locked issue is no error, and
// keeps the reason it was locked with.
//
// Per forge:
//
//	GitHub   PUT /repos/{owner}/{repo}/issues/{number}/lock with lock_reason off-topic, too heated, resolved or spam where the lock names a reason; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   PUT /api/v4/projects/{id}/issues/{iid} with discussion_locked=true; a reason refused before any request, GitLab recording none; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    PUT /api/v1/repos/{owner}/{repo}/issues/{index}/lock, served from 1.24 as the version answers, a recognized build past a release's tag checked against that release; refused before any request where the connection holds no version or one it cannot place, such as an unreleased build of that release; GET /api/v1/version is read first where the connection holds no version answer or its answer has lapsed, a version after a day and a refusal or failure after 10 minutes; the route needs repository admin on Gitea and write on Forgejo; Forgejo answers 409 where the issue is already in the state asked, read as done; lock_reason in the words of Gitea's default lock reasons where the lock names one; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 to 2 requests; needs lock_issues
//	Forgejo  PUT /api/v1/repos/{owner}/{repo}/issues/{index}/lock, served from 17 as the version answers, a recognized build past a release's tag checked against that release; refused before any request where the connection holds no version or one it cannot place, such as an unreleased build of that release; GET /api/v1/version is read first where the connection holds no version answer or its answer has lapsed, a version after a day and a refusal or failure after 10 minutes; the route needs repository admin on Gitea and write on Forgejo; Forgejo answers 409 where the issue is already in the state asked, read as done; reason in the words of the default lock reasons, which Forgejo requires, so a lock naming none is refused before any request; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 to 2 requests; needs lock_issues
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	LockIssue  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// Forgejo departs from the normalized contract:
//
//	error, verb absent, before 17  cannot supply  no issue lock route before Forgejo 17, which its version settles
func (c *Client) LockIssue(ctx context.Context, repo RepoRef, issue IssueRef, req IssueLock) error {
	return c.errOf(c.d.lockIssue(ctx, repo, issue, req))
}

// UnlockIssue unlocks one issue's conversation. Unlocking an unlocked issue
// is no error.
//
// Per forge:
//
//	GitHub   DELETE /repos/{owner}/{repo}/issues/{number}/lock; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   PUT /api/v4/projects/{id}/issues/{iid} with discussion_locked=false; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    DELETE /api/v1/repos/{owner}/{repo}/issues/{index}/lock, served from 1.24 as the version answers, a recognized build past a release's tag checked against that release; refused before any request where the connection holds no version or one it cannot place, such as an unreleased build of that release; GET /api/v1/version is read first where the connection holds no version answer or its answer has lapsed, a version after a day and a refusal or failure after 10 minutes; the route needs repository admin on Gitea and write on Forgejo; Forgejo answers 409 where the issue is already in the state asked, read as done; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 to 2 requests; needs lock_issues
//	Forgejo  DELETE /api/v1/repos/{owner}/{repo}/issues/{index}/lock, served from 17 as the version answers, a recognized build past a release's tag checked against that release; refused before any request where the connection holds no version or one it cannot place, such as an unreleased build of that release; GET /api/v1/version is read first where the connection holds no version answer or its answer has lapsed, a version after a day and a refusal or failure after 10 minutes; the route needs repository admin on Gitea and write on Forgejo; Forgejo answers 409 where the issue is already in the state asked, read as done; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 to 2 requests; needs lock_issues
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	UnlockIssue  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// Forgejo departs from the normalized contract:
//
//	error, verb absent, before 17  cannot supply  no issue lock route before Forgejo 17, which its version settles
func (c *Client) UnlockIssue(ctx context.Context, repo RepoRef, issue IssueRef) error {
	return c.errOf(c.d.unlockIssue(ctx, repo, issue))
}

// AddComment writes a comment on one issue and answers it as the forge
// recorded it. An empty body is refused [CodeRequestInvalid] before any
// request. The comment is written once: a retry writes a second one.
//
// Per forge:
//
//	GitHub   POST /repos/{owner}/{repo}/issues/{number}/comments with body; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   POST /api/v4/projects/{id}/issues/{iid}/notes with body; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    POST /api/v1/repos/{owner}/{repo}/issues/{index}/comments with body; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  POST /api/v1/repos/{owner}/{repo}/issues/{index}/comments with body; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	AddComment  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitLab departs from the normalized contract:
//
//	WebURL      cannot supply  empty: the note record carries no web address (lib/api/entities/note.rb)
//	AuthorKind  cannot supply  AccountKindUnknown: the note's author is a UserBasic, which carries no bot key (lib/api/entities/note.rb, user_basic.rb)
//
// Gitea departs from the normalized contract:
//
//	AuthorKind, before 28  cannot supply  AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//
// Forgejo departs from the normalized contract:
//
//	AuthorKind  cannot supply  AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3); its bot mark where a later release sends one
func (c *Client) AddComment(ctx context.Context, repo RepoRef, issue IssueRef, req NewComment) (Comment, error) {
	v, err := c.d.addComment(ctx, repo, issue, req)
	return v, c.errOf(err)
}
