package forgeapi

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Label is one label of a repository, or one on an item. A field only some
// forges send is zero on the others, its godoc naming the ones that send it.
type Label struct {
	// Name is the label's name, which the label routes address it by.
	Name string
	// Color is its colour as #rrggbb in lower case, whatever spelling the
	// forge sends, empty where it sends none or one outside that form.
	Color string
	// Description is its description.
	Description string
	// TextColor is the colour GitLab renders its name in, as #rrggbb in
	// lower case. Only GitLab sends it.
	TextColor string
	// IsDefault reports one of the labels GitHub gives a new repository.
	// Only GitHub sends it.
	IsDefault bool
	// Exclusive reports a scoped label: an item carries one label of its
	// scope, its name before the last "/", so adding it removes the item's
	// other label of that scope. Only Gitea and Forgejo send it.
	Exclusive bool
	// Archived reports a label withdrawn from new use. GitLab, Gitea and
	// Forgejo send it.
	Archived bool
	// OpenIssues is how many open issues carry it, [CountUnknown] where the
	// read carries no count. Only GitLab sends it, on [Client.ListLabels].
	OpenIssues int
	// ClosedIssues is how many closed issues carry it, [CountUnknown] where
	// the read carries no count. Only GitLab sends it, on [Client.ListLabels].
	ClosedIssues int
	// OpenPullRequests is how many open merge requests carry it,
	// [CountUnknown] where the read carries no count. Only GitLab sends it,
	// on [Client.ListLabels].
	OpenPullRequests int
	// CreatedAt is when it was created. Only GitHub sends it, on
	// [Client.ListLabels].
	CreatedAt time.Time
	// UpdatedAt is its last change. Only GitHub sends it, on
	// [Client.ListLabels].
	UpdatedAt time.Time
}

// labelColor is a forge's colour spelling as #rrggbb in lower case: GitHub
// sends six hex digits bare, the other forges with a leading #, GitLab in
// either case. Any other form reads empty.
func labelColor(raw string) string {
	hex := transport.FoldASCII(strings.TrimPrefix(raw, "#"))
	if len(hex) != 6 || strings.Trim(hex, "0123456789abcdef") != "" {
		return ""
	}
	return "#" + hex
}

// uncounted is a label whose read carries no item counts.
func uncounted(l *Label) Label {
	l.OpenIssues, l.ClosedIssues, l.OpenPullRequests = CountUnknown, CountUnknown, CountUnknown
	return *l
}

// labelWholeList is how an unresolved label's refusal names a label page
// shorter than its bound.
const labelWholeList = "which was the whole list"

// PRRef addresses one pull request within a repository.
type PRRef struct {
	// Number is the pull request number the forge's own routes take:
	// GitLab's project-scoped merge request iid, every other forge's number.
	Number int
}

// LabelTarget is the item a label change addresses: exactly one of a pull
// request and an issue, the other left zero.
type LabelTarget struct {
	// PR is set for a pull request.
	PR PRRef
	// Issue is set for an issue.
	Issue IssueRef
}

// number is the item's number, or the refusal of a target naming neither
// item or both, or a number no forge assigns, with [CodeRepoRefInvalid].
func (t LabelTarget) number() (int, error) {
	switch pr, issue := t.PR.Number, t.Issue.Number; {
	case pr == 0 && issue == 0:
		return 0, localError(CodeRepoRefInvalid, "the label target names neither a pull request nor an issue")
	case pr != 0 && issue != 0:
		return 0, localError(CodeRepoRefInvalid, "the label target names both a pull request and an issue")
	case pr < 0 || issue < 0:
		return 0, localError(CodeRepoRefInvalid, "the label target's number is not positive")
	}
	return max(t.PR.Number, t.Issue.Number), nil
}

// NewLabel is the label [Client.CreateLabel] creates.
type NewLabel struct {
	// Name is its name, which may not be empty or hold a comma, GitLab's
	// separator.
	Name string
	// Color is its colour as #rrggbb, which every forge requires.
	Color string
	// Description is its description.
	Description string
	// Exclusive makes it a scoped label ([Label.Exclusive]). Only Gitea and
	// Forgejo take it.
	Exclusive bool
	// Archived creates it withdrawn from new use. GitLab, Gitea and Forgejo
	// take it.
	Archived bool
}

// LabelEdit is what [Client.EditLabel] changes on a label; a nil field is
// left as it is.
type LabelEdit struct {
	// Name is its new name.
	Name *string
	// Color is its new colour as #rrggbb.
	Color *string
	// Description is its new description.
	Description *string
	// Exclusive changes whether it is a scoped label. Only Gitea and Forgejo
	// take it.
	Exclusive *bool
	// Archived changes whether it is withdrawn from new use. GitLab, Gitea
	// and Forgejo take it.
	Archived *bool
}

// checkLabelName refuses a label name no forge addresses: empty, holding a
// comma, GitLab's separator, or with surrounding space, which GitLab strips
// (lib/api/validations/types/comma_separated_to_array.rb).
func checkLabelName(name string) error {
	if name == "" || name != strings.TrimSpace(name) || strings.Contains(name, ",") {
		return localError(CodeRequestInvalid, "a label name is empty, holds a comma or has surrounding space, which no forge's label carries")
	}
	return nil
}

// checkLabelNames refuses names holding one [checkLabelName] refuses.
func checkLabelNames(names []string) error {
	for _, name := range names {
		if err := checkLabelName(name); err != nil {
			return err
		}
	}
	return nil
}

// distinctNames is names with every repeat after the first dropped, in
// order, so a removal sends one request per label however often the caller
// named it.
func distinctNames(names []string) []string {
	seen := make(map[string]bool, len(names))
	out := make([]string, 0, len(names))
	for _, name := range names {
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// afterRemovals is err, a refusal a removal on conn met after removing the
// labels in removed, with its message naming them: those removals stay.
func afterRemovals(conn *transport.Conn, err error, removed []string) error {
	fe, ok := errors.AsType[*transport.Failure](err)
	if !ok || len(removed) == 0 {
		return err
	}
	note := "removed before this refusal: " + strings.Join(removed, ", ")
	if said := fe.Message.String(); said != "" {
		note = said + "; " + note
	}
	fe.Message = conn.Quote(note)
	return err
}

// fixedListing refuses every option but the page bound and the continuation
// on list, one repository's list whose route fixes what it answers.
func fixedListing(set *transport.ListSettings, list string) error {
	switch {
	case set.OwnerSet:
		return localError(CodeRequestInvalid, list+" lists one repository's items and takes no WithOwner")
	case set.VisibilitySet:
		return localError(CodeRequestInvalid, list+" takes no WithVisibility")
	}
	if err := takesNoItemFilter(set, list); err != nil {
		return err
	}
	return takesNoRunFilter(set, list)
}

// labelTakes is which label inputs a forge takes beside the shared ones.
type labelTakes struct {
	exclusive, archived bool
}

// checkNewLabel refuses a label a forge cannot create: a name
// [checkLabelName] refuses, a colour outside #rrggbb, and an input the forge
// does not take.
func checkNewLabel(req *NewLabel, takes labelTakes) error {
	if err := checkLabelName(req.Name); err != nil {
		return err
	}
	if labelColor(req.Color) == "" || !strings.HasPrefix(req.Color, "#") {
		return localError(CodeRequestInvalid, "the label's colour is not #rrggbb, which every forge requires")
	}
	return takes.refuse(req.Exclusive, req.Archived)
}

// checkLabelEdit refuses an edit a forge cannot send: one changing nothing,
// a name or colour [checkNewLabel] refuses, and an input the forge does not
// take.
func checkLabelEdit(name string, req *LabelEdit, takes labelTakes) error {
	if err := checkLabelName(name); err != nil {
		return err
	}
	switch {
	case req.Name == nil && req.Color == nil && req.Description == nil && req.Exclusive == nil && req.Archived == nil:
		return localError(CodeRequestInvalid, "the edit changes nothing")
	case req.Name != nil && checkLabelName(*req.Name) != nil:
		return checkLabelName(*req.Name)
	case req.Color != nil && (labelColor(*req.Color) == "" || !strings.HasPrefix(*req.Color, "#")):
		return localError(CodeRequestInvalid, "the label's new colour is not #rrggbb, which every forge requires")
	}
	return takes.refuse(req.Exclusive != nil, req.Archived != nil)
}

// refuse refuses an input the forge does not take: Exclusive where
// exclusive is set, Archived where archived is.
func (t labelTakes) refuse(exclusive, archived bool) error {
	switch {
	case exclusive && !t.exclusive:
		return localError(CodeRequestInvalid, "this forge has no scoped label and takes no Exclusive")
	case archived && !t.archived:
		return localError(CodeRequestInvalid, "this forge archives no label and takes no Archived")
	}
	return nil
}

// ListLabels lists one page of the labels repo's items can carry: its own,
// and on GitLab its groups'. It takes [WithPageBound] and [WithAfter].
//
// Per forge:
//
//	GitHub   the RepoLabels document, repository(owner, name).labels with each label's isDefault, createdAt and updatedAt, which the REST label record lacks, and its totalCount; the continuation records no page bound, so a walk resumes under any; where the answer names the repository under another nameWithOwner, a rename the document resolved, GET /repositories/{id} once reads its new home, 0 to 2 requests per page
//	GitLab   GET /api/v4/projects/{id}/labels with with_counts=true, the project's labels and its groups'; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home; X-Total states the page's Total, 1 to 2 requests per page
//	Gitea    GET /api/v1/repos/{owner}/{repo}/labels; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home; X-Total-Count states the page's Total, 1 to 3 requests per page
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/labels; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home; X-Total-Count states the page's Total, 1 to 3 requests per page
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ListLabels  GitHub graphql, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	Items[].TextColor                                                   cannot supply  empty: only GitLab renders a label's name in a colour of its own
//	Items[].Exclusive                                                   cannot supply  false: only Gitea and Forgejo have scoped labels
//	Items[].Archived                                                    cannot supply  false: GitHub archives no label
//	Items[].OpenIssues, Items[].ClosedIssues, Items[].OpenPullRequests  cannot supply  CountUnknown: only GitLab's label list counts the items carrying a label, under with_counts
//
// GitLab departs from the normalized contract:
//
//	Items[].IsDefault                     cannot supply  false: only GitHub gives a new repository default labels
//	Items[].Exclusive                     cannot supply  false: only Gitea and Forgejo have scoped labels
//	Items[].CreatedAt, Items[].UpdatedAt  cannot supply  zero: only GitHub's GraphQL Label carries a label's times, which the labels document reads
//
// Gitea and Forgejo depart from the normalized contract:
//
//	Items[].TextColor                                                   cannot supply  empty: only GitLab renders a label's name in a colour of its own
//	Items[].IsDefault                                                   cannot supply  false: only GitHub gives a new repository default labels
//	Items[].OpenIssues, Items[].ClosedIssues, Items[].OpenPullRequests  cannot supply  CountUnknown: only GitLab's label list counts the items carrying a label, under with_counts
//	Items[].CreatedAt, Items[].UpdatedAt                                cannot supply  zero: only GitHub's GraphQL Label carries a label's times, which the labels document reads
func (c *Client) ListLabels(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Label], error) {
	v, err := c.d.listLabels(ctx, repo, opts...)
	return v, c.errOf(err)
}

// AddLabels puts labels the repository already defines on target, matched
// by name as the repository spells them, and never creates one: a name the
// first page of the labels the repository can use lacks is refused before
// any write, with [CodeValidation], or [CodeLabelPageTruncated] where that
// page came back full. No names send nothing. On Gitea and Forgejo an
// exclusive label ([Label.Exclusive]) removes the item's other label of its
// scope. It answers no item: read it back.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/labels, its first page of 100, since the item route creates a label for a name the repository lacks, a name the page lacks refused validation, or label_page_truncated where it came back full; then POST /repos/{owner}/{repo}/issues/{number}/labels with the names, the issue route a pull request shares; where the repository moved, the read's redirect, followed, then GET /repositories/{id} once, refused repo_ref_stale with its new home and nothing written; on the connection's first REST request, GET /versions first, which decides the API version pin, 0 to 4 requests
//	GitLab   GET /api/v4/projects/{id}/labels, its first page of 100, since add_labels creates a project label for a name the project lacks, a name the page lacks refused validation, or label_page_truncated where it names a page after it; then PUT /api/v4/projects/{id}/issues/{iid} or /api/v4/projects/{id}/merge_requests/{iid} with add_labels; where the project moved, the read's 301, followed, then GET /api/v4/projects/{id} once, refused repo_ref_stale with its new home and nothing written, 0 to 3 requests
//	Gitea    GET /api/v1/repos/{owner}/{repo}/labels, its first page at the instance's max_response_items, and for a name it lacks the same page of GET /api/v1/orgs/{org}/labels, each name resolved to the id the write takes, a name neither holds refused validation, or label_page_truncated where a page came back full; then POST /api/v1/repos/{owner}/{repo}/issues/{index}/labels with the ids, the issue route a pull request shares, where an exclusive label removes the item's other label of its scope; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 0 to 5 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/labels, its first page at the instance's max_response_items, and for a name it lacks the same page of GET /api/v1/orgs/{org}/labels, each name resolved to the id the write takes, a name neither holds refused validation, or label_page_truncated where a page came back full; then POST /api/v1/repos/{owner}/{repo}/issues/{index}/labels with the ids, the issue route a pull request shares, where an exclusive label removes the item's other label of its scope; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 0 to 5 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	AddLabels  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
func (c *Client) AddLabels(ctx context.Context, repo RepoRef, target LabelTarget, names []string) error {
	return c.errOf(c.d.addLabels(ctx, repo, target, names))
}

// RemoveLabels takes names off target. A name the item does not carry is no
// error, and no names send nothing. A refusal met after a name was removed
// leaves that removal in place, and its Message names every label removed
// before it. It answers no item: read it back.
//
// Per forge:
//
//	GitHub   DELETE /repos/{owner}/{repo}/issues/{number}/labels/{name} for each name, the issue route a pull request shares; its 404 answers a label the item lacks and a missing item alike, so the first one is followed by GET /repos/{owner}/{repo}/issues/{number}, which finding the item makes that removal and every later 404 a name not carried; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 0 to 2 requests plus one per label name
//	GitLab   PUT /api/v4/projects/{id}/issues/{iid} or /api/v4/projects/{id}/merge_requests/{iid} with remove_labels, which ignores a name the item does not carry; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 0 to 1 request
//	Gitea    GET /api/v1/repos/{owner}/{repo}/issues/{index}/labels, every label the item carries, an organization's included, then DELETE /api/v1/repos/{owner}/{repo}/issues/{index}/labels/{id} for each name it carries, by every carried label's id on Gitea and by the name on Forgejo, a 404 or 422 for a label or item gone since the read read as a name not carried; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing removed, 0 to 2 requests plus up to 2 per label name
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/issues/{index}/labels, every label the item carries, an organization's included, then DELETE /api/v1/repos/{owner}/{repo}/issues/{index}/labels/{id} for each name it carries, by every carried label's id on Gitea and by the name on Forgejo, a 404 or 422 for a label or item gone since the read read as a name not carried; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing removed, 0 to 2 requests plus up to 2 per label name
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	RemoveLabels  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
func (c *Client) RemoveLabels(ctx context.Context, repo RepoRef, target LabelTarget, names []string) error {
	return c.errOf(c.d.removeLabels(ctx, repo, target, names))
}

// CreateLabel creates a label in repo and answers it as the forge created
// it. A name, colour or input the forge cannot take is refused
// [CodeRequestInvalid] before any request.
//
// Per forge:
//
//	GitHub   POST /repos/{owner}/{repo}/labels with name, color as six hex digits without its # and description; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   POST /api/v4/projects/{id}/labels with name, color, description and archived; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    POST /api/v1/repos/{owner}/{repo}/labels with name, color, description, exclusive and is_archived; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//	Forgejo  POST /api/v1/repos/{owner}/{repo}/labels with name, color, description, exclusive and is_archived; a repository that moved answers its 301, which a write never follows, so nothing is written, 1 request
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	CreateLabel  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	TextColor                                   cannot supply  empty: only GitLab renders a label's name in a colour of its own
//	Exclusive                                   cannot supply  false: only Gitea and Forgejo have scoped labels
//	Archived                                    cannot supply  false: GitHub archives no label
//	OpenIssues, ClosedIssues, OpenPullRequests  cannot supply  CountUnknown: only GitLab's label list counts the items carrying a label, under with_counts
//	CreatedAt, UpdatedAt                        cannot supply  zero: only GitHub's GraphQL Label carries a label's times, which the labels document reads
//
// GitLab departs from the normalized contract:
//
//	IsDefault                                   cannot supply  false: only GitHub gives a new repository default labels
//	Exclusive                                   cannot supply  false: only Gitea and Forgejo have scoped labels
//	OpenIssues, ClosedIssues, OpenPullRequests  cannot supply  CountUnknown: only GitLab's label list counts the items carrying a label, under with_counts
//	CreatedAt, UpdatedAt                        cannot supply  zero: only GitHub's GraphQL Label carries a label's times, which the labels document reads
//
// Gitea and Forgejo depart from the normalized contract:
//
//	TextColor                                   cannot supply  empty: only GitLab renders a label's name in a colour of its own
//	IsDefault                                   cannot supply  false: only GitHub gives a new repository default labels
//	OpenIssues, ClosedIssues, OpenPullRequests  cannot supply  CountUnknown: only GitLab's label list counts the items carrying a label, under with_counts
//	CreatedAt, UpdatedAt                        cannot supply  zero: only GitHub's GraphQL Label carries a label's times, which the labels document reads
func (c *Client) CreateLabel(ctx context.Context, repo RepoRef, req NewLabel) (Label, error) {
	v, err := c.d.createLabel(ctx, repo, &req)
	return v, c.errOf(err)
}

// EditLabel changes repo's label named name, the fields req sets, and
// answers it as the forge holds it after. An edit changing nothing, or an
// input the forge cannot take, is refused [CodeRequestInvalid] before any
// request.
//
// Per forge:
//
//	GitHub   PATCH /repos/{owner}/{repo}/labels/{name} with new_name, color and description where the edit sets them; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   PUT /api/v4/projects/{id}/labels/{name} with new_name, color, description and archived where the edit sets them; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    GET /api/v1/repos/{owner}/{repo}/labels, its first page at the instance's max_response_items, for the id of the repository's label of the name, then PATCH /api/v1/repos/{owner}/{repo}/labels/{id} with the fields the edit sets; a name the page lacks refused validation, or label_page_truncated where it came back full; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 1 to 4 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/labels, its first page at the instance's max_response_items, for the id of the repository's label of the name, then PATCH /api/v1/repos/{owner}/{repo}/labels/{id} with the fields the edit sets; a name the page lacks refused validation, or label_page_truncated where it came back full; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing written, 1 to 4 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	EditLabel  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	TextColor                                   cannot supply  empty: only GitLab renders a label's name in a colour of its own
//	Exclusive                                   cannot supply  false: only Gitea and Forgejo have scoped labels
//	Archived                                    cannot supply  false: GitHub archives no label
//	OpenIssues, ClosedIssues, OpenPullRequests  cannot supply  CountUnknown: only GitLab's label list counts the items carrying a label, under with_counts
//	CreatedAt, UpdatedAt                        cannot supply  zero: only GitHub's GraphQL Label carries a label's times, which the labels document reads
//
// GitLab departs from the normalized contract:
//
//	IsDefault                                   cannot supply  false: only GitHub gives a new repository default labels
//	Exclusive                                   cannot supply  false: only Gitea and Forgejo have scoped labels
//	OpenIssues, ClosedIssues, OpenPullRequests  cannot supply  CountUnknown: only GitLab's label list counts the items carrying a label, under with_counts
//	CreatedAt, UpdatedAt                        cannot supply  zero: only GitHub's GraphQL Label carries a label's times, which the labels document reads
//
// Gitea and Forgejo depart from the normalized contract:
//
//	TextColor                                   cannot supply  empty: only GitLab renders a label's name in a colour of its own
//	IsDefault                                   cannot supply  false: only GitHub gives a new repository default labels
//	OpenIssues, ClosedIssues, OpenPullRequests  cannot supply  CountUnknown: only GitLab's label list counts the items carrying a label, under with_counts
//	CreatedAt, UpdatedAt                        cannot supply  zero: only GitHub's GraphQL Label carries a label's times, which the labels document reads
func (c *Client) EditLabel(ctx context.Context, repo RepoRef, name string, req LabelEdit) (Label, error) {
	v, err := c.d.editLabel(ctx, repo, name, &req)
	return v, c.errOf(err)
}

// DeleteLabel deletes repo's label named name, taking it off every item
// that carries it. A name the repository does not define answers
// [KindNotFound].
//
// Per forge:
//
//	GitHub   DELETE /repos/{owner}/{repo}/labels/{name}; a repository that moved answers its redirect, which a write never follows, so nothing is written; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   DELETE /api/v4/projects/{id}/labels/{name}; a project that moved answers its old path 405, refused repo_ref_stale with nothing written, 1 request
//	Gitea    GET /api/v1/repos/{owner}/{repo}/labels, its first page at the instance's max_response_items, for the id of the repository's label of the name, then DELETE /api/v1/repos/{owner}/{repo}/labels/{id}; a name the page lacks refused validation, or label_page_truncated where it came back full; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing deleted, 1 to 4 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/labels, its first page at the instance's max_response_items, for the id of the repository's label of the name, then DELETE /api/v1/repos/{owner}/{repo}/labels/{id}; a name the page lacks refused validation, or label_page_truncated where it came back full; GET /api/v1/settings/api first where the client read no max_response_items within the last minute; where the repository moved, the 301 its read answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once, refused repo_ref_stale with its new home and nothing deleted, 1 to 4 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	DeleteLabel  GitHub core, estimate 1, 5 points; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
func (c *Client) DeleteLabel(ctx context.Context, repo RepoRef, name string) error {
	return c.errOf(c.d.deleteLabel(ctx, repo, name))
}
