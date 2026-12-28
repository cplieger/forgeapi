package forgeapi

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// IssueRef addresses one issue within a repository.
type IssueRef struct {
	// Number is the issue number the forge's own routes take: GitLab's
	// project-scoped iid, every other forge's number.
	Number int
}

// IssueState is the state of one issue.
type IssueState int

// The IssueState members.
const (
	// IssueStateUnknown is the zero value: the forge sent a state outside its
	// mapping table, which is counted and logged.
	IssueStateUnknown IssueState = iota
	// IssueStateOpen is open.
	IssueStateOpen
	// IssueStateClosed is closed.
	IssueStateClosed
)

// String returns the member's spelling: "unknown", "open" or "closed".
func (i IssueState) String() string {
	return nameOf([]string{nameUnknown, stateOpenName, stateClosedName}, i)
}

var _ fmt.Stringer = IssueState(0)

// The spellings the item states share.
const (
	stateOpenName   = "open"
	stateClosedName = "closed"
)

// CloseReason is why an issue reached its state, as GitHub records it.
type CloseReason int

// The CloseReason members, GitHub's IssueStateReason
// (https://docs.github.com/en/graphql/reference/enums#issuestatereason).
const (
	// CloseReasonUnknown is the zero value: the forge records no reason, as
	// on an issue never closed, or one outside the mapping table, which is
	// counted and logged.
	CloseReasonUnknown CloseReason = iota
	// CloseCompleted is an issue closed as done.
	CloseCompleted
	// CloseNotPlanned is an issue closed as not planned.
	CloseNotPlanned
	// CloseDuplicate is an issue closed as a duplicate of another.
	CloseDuplicate
	// CloseReopened is the reason GitHub records on an issue opened again
	// after a close.
	CloseReopened
)

// String returns the member's spelling: "unknown", "completed",
// "not_planned", "duplicate" or "reopened".
func (r CloseReason) String() string {
	return nameOf([]string{nameUnknown, memberCompleted, memberNotPlan, memberDuplicate, "reopened"}, r)
}

var _ fmt.Stringer = CloseReason(0)

// LockReason is why an issue's conversation was locked, as GitHub records
// it.
type LockReason int

// The LockReason members, GitHub's LockReason
// (https://docs.github.com/en/graphql/reference/enums#lockreason).
const (
	// LockReasonUnknown is the zero value: no reason recorded, as on an
	// unlocked issue or one locked with none, or one outside the mapping
	// table, which is counted and logged.
	LockReasonUnknown LockReason = iota
	// LockOffTopic is a conversation locked as off topic.
	LockOffTopic
	// LockTooHeated is a conversation locked as too heated.
	LockTooHeated
	// LockResolved is a conversation locked as resolved.
	LockResolved
	// LockSpam is a conversation locked as spam.
	LockSpam
)

// String returns the member's spelling: "unknown", "off_topic",
// "too_heated", "resolved" or "spam".
func (r LockReason) String() string {
	return nameOf([]string{nameUnknown, "off_topic", "too_heated", memberResolved, memberSpam}, r)
}

var _ fmt.Stringer = LockReason(0)

// IssueType is the kind of work item a GitLab issue is.
type IssueType int

// The IssueType members, GitLab's issue types
// (app/models/work_items/types_framework/provider.rb, the base types an
// issue can take).
const (
	// IssueTypeUnknown is the zero value: the forge sent no type, as every
	// forge but GitLab, or one outside the mapping table, which is counted
	// and logged.
	IssueTypeUnknown IssueType = iota
	// IssueTypeIssue is a plain issue.
	IssueTypeIssue
	// IssueTypeIncident is an incident.
	IssueTypeIncident
	// IssueTypeTestCase is a test case.
	IssueTypeTestCase
	// IssueTypeRequirement is a requirement.
	IssueTypeRequirement
	// IssueTypeTask is a task.
	IssueTypeTask
	// IssueTypeTicket is a service-desk ticket.
	IssueTypeTicket
)

// String returns the member's spelling: "unknown", "issue", "incident",
// "test_case", "requirement", "task" or "ticket".
func (t IssueType) String() string {
	return nameOf([]string{nameUnknown, "issue", "incident", "test_case", "requirement", "task", "ticket"}, t)
}

var _ fmt.Stringer = IssueType(0)

// IssueLink names an issue by its repository's forge id and its number
// there, which is how GitLab names a related issue.
type IssueLink struct {
	// RepoForgeID is the forge id of the repository the issue lives in.
	RepoForgeID int64
	// Ref is the issue's number there.
	Ref IssueRef
}

// Issue is one issue. A field only some forges send is zero on the others,
// its godoc naming the ones that send it.
type Issue struct {
	// Ref addresses it.
	Ref IssueRef
	// Repo is the repository it belongs to.
	Repo RepoRef
	// RepoForgeID is the forge id of that repository as the answer names it,
	// zero where it names none, as GitHub's REST routes do.
	RepoForgeID int64
	// ForgeID is the issue's own id on the instance, positive, which a move
	// within the instance does not keep.
	ForgeID int64
	// Title is its title.
	Title string
	// Body is its description.
	Body string
	// Author is the login of the account that filed it, empty where the
	// forge names none, as for a deleted account.
	Author string
	// AuthorKind is the kind of account Author is.
	AuthorKind AccountKind
	// WebURL is its page on the instance.
	WebURL string
	// Labels are the labels on it.
	Labels []Label
	// Assignees are the logins of the accounts it is assigned to: empty for
	// nobody, nil where the answer left them out.
	Assignees []string
	// Comments is the number of comments people wrote on it, system notes
	// excluded, or [CountUnknown] where the read does not carry it.
	Comments int
	// CreatedAt is when it was filed.
	CreatedAt time.Time
	// UpdatedAt is its last update.
	UpdatedAt time.Time
	// ClosedAt is when it was last closed, zero on an open issue.
	ClosedAt time.Time
	// BodyEditedAt is when its description was last edited, zero where it
	// never was. Only GitHub sends it, on a document read.
	BodyEditedAt time.Time
	// PublishedAt is when it was published. Only GitHub sends it, on a
	// document read.
	PublishedAt time.Time
	// DueDate is when it is due, zero where none is set: GitLab sends a day,
	// read as midnight UTC, Gitea and Forgejo an instant.
	DueDate time.Time
	// State is open or closed.
	State IssueState
	// CloseReason is why it reached its state. Only GitHub sends it.
	CloseReason CloseReason
	// DuplicateOf is the issue it was closed as a duplicate of, zero where
	// none or where the credential cannot read that issue. Only GitLab sends
	// it.
	DuplicateOf IssueLink
	// MovedTo is the forge id of the issue it was moved to, zero where it
	// was not moved. Only GitLab sends it.
	MovedTo int64
	// Type is the kind of work item it is. Only GitLab sends it.
	Type IssueType
	// TypeName is the name of the issue type its organization defined, empty
	// where it has none. Only GitHub sends it.
	TypeName string
	// Locked reports a conversation locked to collaborators.
	Locked bool
	// LockReason is why it was locked. Only GitHub sends it.
	LockReason LockReason
	// AssigneesCut reports that the forge sent only the first Assignees.
	AssigneesCut bool
	// LastWords is who wrote the newest comments on it and when, the newest
	// first and at most ten: empty for nobody, nil unless [WithLastWords]
	// asked, and where a list was refused this item's or the forge did not
	// count its comments.
	LastWords []Word
	// Partial is set on the issue a write answers where the forge did only
	// part of what the write asked, nil otherwise and on every read.
	Partial *Partial
}

// Word is one comment or review on an item: who wrote it and when.
type Word struct {
	// At is when it was written.
	At time.Time
	// Author is the account's login, empty where the forge names none. A
	// GitHub App's carries "[bot]" on the reads GitHub answers over REST.
	Author string
	// AuthorKind is the kind of account Author is, which tells a bot that
	// writes after every person from the person before it, on the terms of the
	// item's own AuthorKind.
	AuthorKind AccountKind
}

// lastWords is how many words an item names.
const lastWords = 10

// newest is the last of words, which stand oldest first as far as their forge
// orders them, turned newest first; empty and never nil for none.
func newest(words []Word) []Word {
	slices.SortStableFunc(words, func(a, b Word) int { return a.At.Compare(b.At) })
	slices.Reverse(words)
	return append([]Word{}, words[:min(lastWords, len(words))]...)
}

// lastPage is the page of a list served oldest first that ends with the last
// of its n rows, and a page size of at most most with which it holds the last
// ten and has room for five more, so a row written since n was read is on it.
func lastPage(n, most int) (page, size int) {
	const room = 5
	for size = lastWords + room; size < most; size++ {
		if on := (n-1)%size + 1; on >= min(n, lastWords) && on+room <= size {
			break
		}
	}
	return (n-1)/size + 1, size
}

// worded is page with each item's last words read by words, where asked. One
// item the forge refuses keeps none and costs the page nothing; what stops
// every item, such as a throttle, stops the page.
func worded[T any](page Page[T], asked bool, words func(*T) error) (Page[T], error) {
	if !asked {
		return page, nil
	}
	for i := range page.Items {
		if err := words(&page.Items[i]); err != nil && !refusedAlone(err) {
			return Page[T]{}, err
		}
	}
	return page, nil
}

// refusedAlone reports whether a forge refused one item's own read, as gone or
// not visible, which says nothing of the next item's.
func refusedAlone(err error) bool {
	fe, ok := errors.AsType[*transport.Failure](err)
	return ok && (fe.Kind == codes.KindNotFound || fe.Kind == codes.KindForbidden)
}

// wordedOne is worded for a single read's item, whose refusal is the read's.
func wordedOne[T any](item T, asked bool, words func(*T) error) (T, error) {
	if asked {
		if err := words(&item); err != nil {
			var none T
			return none, err
		}
	}
	return item, nil
}

func issueReadOptions(opts []ReadOption) (readSettings, error) {
	s := applyRead(opts)
	if s.maxBytesSet || s.reviewsSet {
		return readSettings{}, localError(CodeRequestInvalid, "ReadIssue takes no option but WithLastWords")
	}
	return s, nil
}

// AccountKind is what kind of account authored an item.
type AccountKind int

// The AccountKind members, one per account type a forge names: GitHub's
// Actor implementations, Gitea's user types from 28.
const (
	// AccountKindUnknown is the zero value: the answer named no kind, or one
	// outside the mapping table, which is counted and logged.
	AccountKindUnknown AccountKind = iota
	// AccountKindUser is a person's account.
	AccountKindUser
	// AccountKindBot is an account the forge marks as a bot, such as a
	// GitHub App, whose login on some routes carries no "[bot]" suffix.
	AccountKindBot
	// AccountKindOrganization is an organization acting as an author.
	AccountKindOrganization
	// AccountKindMannequin is GitHub's stand-in for an account an import
	// brought over and nobody has claimed.
	AccountKindMannequin
	// AccountKindEnterpriseUser is a GitHub account an enterprise manages.
	AccountKindEnterpriseUser
	// AccountKindApp is a GitHub App itself, which [Client.Whoami] answers
	// under the App's own JWT.
	AccountKindApp
)

// String returns the member's spelling: "unknown", "user", "bot",
// "organization", "mannequin", "enterprise_user" or "app".
func (a AccountKind) String() string {
	return nameOf([]string{nameUnknown, memberUser, "bot", "organization", "mannequin", "enterprise_user", "app"}, a)
}

var _ fmt.Stringer = AccountKind(0)

// CountUnknown is the value of a count field whose read did not carry it,
// [Issue.Comments]. It is negative because zero is a count.
const CountUnknown = -1

// ListState filters an item list by state.
type ListState int

// The ListState members.
const (
	// ListStateUnknown is the zero value, which no list takes.
	ListStateUnknown ListState = iota
	// ListStateOpen lists open items, the default.
	ListStateOpen
	// ListStateClosed lists closed items.
	ListStateClosed
	// ListStateMerged lists merged pull requests; an issue list refuses it.
	ListStateMerged
	// ListStateAll lists every state.
	ListStateAll
)

// String returns the member's spelling: "unknown", "open", "closed",
// "merged" or "all".
func (l ListState) String() string {
	return nameOf([]string{nameUnknown, stateOpenName, stateClosedName, "merged", memberAll}, l)
}

var _ fmt.Stringer = ListState(0)

// WithState holds an item list to the items in state s. [ListStateUnknown] or
// a value no member holds is refused with [CodeListStateInvalid] before any
// request, as is a state the list has no items in; the option on a list of
// something other than items is refused with [CodeRequestInvalid]. A
// continuation names its state, and a call in another refuses it with
// [CodeCursorInvalid].
//
// Default: [ListStateOpen].
func WithState(s ListState) ListOption {
	return listOptionFunc(func(ls *transport.ListSettings) {
		ls.State = transport.ListState(s)
		ls.StateSet = true
	})
}

// WithUpdatedSince holds [Client.ListPRs], [Client.ListIssues],
// [Client.ListMyPRs] and [Client.ListMyIssues] to the items updated at or after
// the start of t's UTC second, in the states [WithState] names: with
// [ListStateAll] it answers what changed since the last look, what was closed
// or merged too. Any other list refuses it with [CodeListSinceInvalid] before
// any request, as is the zero time; a continuation names its time, and a call
// under another refuses it with [CodeCursorInvalid].
//
// It never takes the place of the whole list, so read that now and then too:
//
//   - An item that left the list for another reason is not in it: a review no
//     longer asked for, an account no longer assigned, an item deleted or moved.
//   - A check that ends and a merge state that changes are no update.
//   - Take for t the newest UpdatedAt you were given, or now where that lies
//     in the future, less a few minutes: a search can lag. Your own clock alone
//     loses changes in silence where it runs ahead. Move t on only when you have
//     read every page.
//   - The rows come in no promised order. One that changes while the pages are
//     read can come twice or be passed over, and GitLab and Forgejo let some
//     accounts set an item's last update by hand: the whole list finds both.
//   - Past the 1,000 results GitHub's search serves, the last page is marked
//     [PartialResultWindow]: read the whole list of open items then.
//
// Default: no bound.
func WithUpdatedSince(t time.Time) ListOption {
	return listOptionFunc(func(ls *transport.ListSettings) {
		ls.UpdatedSince, ls.UpdatedSinceSet = t.UTC().Truncate(time.Second), true
	})
}

func issueUpdated(i *Issue) time.Time { return i.UpdatedAt }

func pullUpdated(p *PullRequest) time.Time { return p.UpdatedAt }

// updatedSince is items without those last updated before the time set names,
// and whether it left one out: a list served newest update first ends there.
func updatedSince[T any](items []T, set *transport.ListSettings, updated func(*T) time.Time) (kept []T, older bool) {
	if !set.UpdatedSinceSet {
		return items, false
	}
	kept = slices.DeleteFunc(items, func(it T) bool { return updated(&it).Before(set.UpdatedSince) })
	return kept, len(kept) < len(items)
}

// WithLabels holds an issue list to issues carrying names: every one on
// GitLab, any one on Gitea and Forgejo, which drop a name the repository
// lacks, and on GitHub as its labels parameter matches, which its docs leave
// unstated. A name empty or holding a comma, every forge's separator, or names
// on another list are refused with [CodeRequestInvalid] before any request,
// and a continuation made under other labels with [CodeCursorInvalid].
//
// Default: no label filter, which an empty names also sets.
func WithLabels(names ...string) ListOption {
	held := append([]string(nil), names...)
	return listOptionFunc(func(ls *transport.ListSettings) {
		ls.Labels = held
		ls.LabelsSet = len(held) > 0
	})
}

// checkItemFilters refuses a state no member holds and a label filter a
// forge cannot carry.
func checkItemFilters(s *transport.ListSettings) error {
	if s.StateSet && (s.State < transport.ListStateOpen || s.State > transport.ListStateAll) {
		return localError(CodeListStateInvalid, "state is none of open, closed, merged or all")
	}
	for _, n := range s.Labels {
		if n == "" || strings.Contains(n, ",") {
			return localError(CodeRequestInvalid, "a label name in the filter is empty or holds a comma, which every forge's filter reads as a separator")
		}
	}
	return nil
}

// takesNoItemFilter refuses a state, label or update filter on list, a list of
// something other than issues, a pull request list's choices
// ([takesNoPullFilter]), an assignment or last-word choice and a tag prefix
// ([takesNoTagFilter]).
func takesNoItemFilter(set *transport.ListSettings, list string) error {
	switch {
	case set.StateSet:
		return localError(CodeRequestInvalid, list+" lists no issues and takes no WithState")
	case set.LabelsSet:
		return localError(CodeRequestInvalid, list+" lists no issues and takes no WithLabels")
	case set.LastWordsSet:
		return localError(CodeRequestInvalid, list+" lists no items people comment on and takes no WithLastWords")
	case set.UpdatedSinceSet:
		return localError(CodeListSinceInvalid, list+" lists no issues or pull requests and takes no WithUpdatedSince")
	}
	if err := takesNoPullFilter(set, list); err != nil {
		return err
	}
	if err := takesNoAssigned(set, list); err != nil {
		return err
	}
	return takesNoTagFilter(set, list)
}

// issueListing resolves one issue list's options: an owner scope, a
// visibility and a run state refused, a merged state refused
// [CodeListStateInvalid], and the state defaulted to open, so a continuation
// minted without [WithState] resumes under WithState(ListStateOpen).
func issueListing(set *transport.ListSettings, list string) error {
	switch {
	case set.OwnerSet:
		return localError(CodeRequestInvalid, list+" lists one repository's issues and takes no WithOwner")
	case set.VisibilitySet:
		return localError(CodeRequestInvalid, list+" takes no WithVisibility")
	case set.StateSet && set.State == transport.ListStateMerged:
		return localError(CodeListStateInvalid, "an issue is never merged, so "+list+" takes no ListStateMerged")
	}
	if err := takesNoRunFilter(set, list); err != nil {
		return err
	}
	if err := takesNoPullFilter(set, list); err != nil {
		return err
	}
	if err := takesNoAssigned(set, list); err != nil {
		return err
	}
	if err := takesNoTagFilter(set, list); err != nil {
		return err
	}
	orOpen(set)
	return nil
}

// acrossListing resolves one cross-repository issue list's options, which take an
// owner scope and an assignment filter and refuse a visibility, a run state and
// labels, a merged state refused [CodeListStateInvalid] and the state defaulted
// to open as [issueListing] does.
func acrossListing(set *transport.ListSettings, list string) error {
	switch {
	case set.VisibilitySet:
		return localError(CodeRequestInvalid, list+" takes no WithVisibility")
	case set.StateSet && set.State == transport.ListStateMerged:
		return localError(CodeListStateInvalid, "an issue is never merged, so "+list+" takes no ListStateMerged")
	case set.LabelsSet:
		return localError(CodeRequestInvalid, list+" takes no WithLabels")
	}
	if err := takesNoTagFilter(set, list); err != nil {
		return err
	}
	if err := takesNoPullFilter(set, list); err != nil {
		return err
	}
	otherThanOpen(set)
	return takesNoRunFilter(set, list)
}

// orOpen is the state a list reads that was asked for none, so a continuation
// minted without [WithState] resumes under WithState(ListStateOpen).
func orOpen(set *transport.ListSettings) {
	if !set.StateSet {
		set.State, set.StateSet = transport.ListStateOpen, true
	}
}

// otherThanOpen is [orOpen] for the lists across repositories, whose
// continuation names no state where that is open: one stored before they took
// [WithState] resumes too.
func otherThanOpen(set *transport.ListSettings) {
	orOpen(set)
	set.StateSet = set.State != transport.ListStateOpen
}

// loginsOf is the login of each of in, empty and not nil for none.
func loginsOf[T any](in []T, login func(*T) string) []string {
	out := make([]string, 0, len(in))
	for i := range in {
		out = append(out, login(&in[i]))
	}
	return out
}

// checkIssueRef refuses an issue number no forge assigns.
func checkIssueRef(issue IssueRef) error {
	if issue.Number <= 0 {
		return localError(CodeRepoRefInvalid, "the issue number is not positive")
	}
	return nil
}

// ListIssues lists one page of repo's issues, never its pull requests, in
// the forge's default order. It takes [WithState], [WithLabels],
// [WithPageBound] and [WithAfter]. Where repo moved, the rows are its new
// home's and [Page.Moved] names it.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/issues with state open, closed or all and labels, GitHub's comma-separated label filter, whose population is issues and pull requests both, so a row carrying a pull_request key is dropped and a page can hold fewer rows than its bound; where the repository moved, the redirect it answers, followed, then GET /repositories/{id} once to read its new home; on the connection's first REST request, GET /versions first, which decides the API version pin; under WithLastWords GET /repos/{owner}/{repo}/issues/{number}/comments for each issue with a comment, the page that its count of them says holds the last ten, with room for five written since, 0 to 3 requests per page plus up to one per row
//	GitLab   GET /api/v4/projects/{id}/issues with state opened, closed or all, since the route's own default is all, with_labels_details=true for the labels' colours, and labels, every one of which a row carries; no issue_type filter, so an incident, a test case or a task is a row whose Type says so; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read its new home; X-Total states the page's Total; under WithLastWords GET /api/v4/projects/{id}/issues/{iid}/notes with activity_filter=only_comments, newest first and per_page=10, for each issue with a note, 1 to 2 requests per page plus up to one per row
//	Gitea    GET /api/v1/repos/{owner}/{repo}/issues with type=issues, state open, closed or all and labels, the issue search's any-label filter, which drops a name the repository does not define; before the first page, GET /api/v1/settings/api where the client read no max_response_items within the last minute, which Open's walk reads and a pinned connection does not; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home; X-Total-Count states the page's Total; the route reads the issue indexer (routers/api/v1/repo/issue.go ListIssues), so every page is Indexed; under WithLastWords GET /api/v1/repos/{owner}/{repo}/issues/{index}/comments for each issue with a comment, 1 to 3 requests per page plus up to one per row
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/issues with type=issues, state open, closed or all and labels, the issue search's any-label filter, which drops a name the repository does not define; before the first page, GET /api/v1/settings/api where the client read no max_response_items within the last minute, which Open's walk reads and a pinned connection does not; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read its new home; X-Total-Count states the page's Total; the route reads the issue indexer (routers/api/v1/repo/issue.go ListIssues), so every page is Indexed; under WithLastWords GET /api/v1/repos/{owner}/{repo}/issues/{index}/comments for each issue with a comment, 1 to 3 requests per page plus up to one per row
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ListIssues  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
//
// GitHub departs from the normalized contract:
//
//	Items[].BodyEditedAt  cannot supply  zero: the REST issue record carries no edit time, which the GraphQL Issue's lastEditedAt holds
//	Items[].PublishedAt   cannot supply  zero: the REST issue record carries no publish time, which the GraphQL Issue's publishedAt holds
//	Items[].DueDate       cannot supply  zero: GitHub's issues carry no due date
//	Items[].RepoForgeID   cannot supply  zero: the REST issue record names its repository by address alone; ListMyIssues's document names the id
//	Items[].DuplicateOf   cannot supply  zero: no record names a duplicate
//	Items[].MovedTo       cannot supply  zero: no record names an issue it moved to
//	Items[].Type          cannot supply  IssueTypeUnknown: no record carries a work item type
//	Total                 cannot supply  nil: the route states no total
//
// GitLab departs from the normalized contract:
//
//	Items[].Ref           differs in spelling  iid int, the project's own sequence
//	Items[].State         differs in spelling  state string, opened
//	Items[].AuthorKind    cannot supply        AccountKindUnknown: the author is a UserBasic, which carries no bot key (lib/api/entities/issue_basic.rb:25, user_basic.rb)
//	Items[].BodyEditedAt  cannot supply        zero: the issue record carries no edit time
//	Items[].PublishedAt   cannot supply        zero: the issue record carries no publish time
//	Items[].CloseReason   cannot supply        CloseReasonUnknown: the issue record carries no reason
//	Items[].TypeName      cannot supply        empty: the issue record carries no organization-defined type
//	Items[].LockReason    cannot supply        LockReasonUnknown: the issue record carries no lock reason
//
// Gitea departs from the normalized contract:
//
//	Items[].AuthorKind, before 28  cannot supply  AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	Items[].DuplicateOf            cannot supply  zero: no record names a duplicate
//	Items[].MovedTo                cannot supply  zero: no record names an issue it moved to
//	Items[].Type                   cannot supply  IssueTypeUnknown: no record carries a work item type
//	Items[].BodyEditedAt           cannot supply  zero: the issue record carries no edit time
//	Items[].PublishedAt            cannot supply  zero: the issue record carries no publish time
//	Items[].CloseReason            cannot supply  CloseReasonUnknown: the issue record carries no reason
//	Items[].TypeName               cannot supply  empty: the issue record carries no organization-defined type
//	Items[].LockReason             cannot supply  LockReasonUnknown: the issue record carries no lock reason
//
// Forgejo departs from the normalized contract:
//
//	Items[].AuthorKind    cannot supply  AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3); its bot mark where a later release sends one
//	Items[].DuplicateOf   cannot supply  zero: no record names a duplicate
//	Items[].MovedTo       cannot supply  zero: no record names an issue it moved to
//	Items[].Type          cannot supply  IssueTypeUnknown: no record carries a work item type
//	Items[].BodyEditedAt  cannot supply  zero: the issue record carries no edit time
//	Items[].PublishedAt   cannot supply  zero: the issue record carries no publish time
//	Items[].CloseReason   cannot supply  CloseReasonUnknown: the issue record carries no reason
//	Items[].TypeName      cannot supply  empty: the issue record carries no organization-defined type
//	Items[].LockReason    cannot supply  LockReasonUnknown: the issue record carries no lock reason
func (c *Client) ListIssues(ctx context.Context, repo RepoRef, opts ...ListOption) (Page[Issue], error) {
	v, err := c.d.listIssues(ctx, repo, opts...)
	return v, c.errOf(err)
}

// ListMyIssues lists one page of the open issues the account filed, in every
// repository it can read, or under [WithOwner] every open issue in that
// owner's repositories. It takes [WithOwner], [WithPageBound] and
// [WithAfter]. Each row names its own repository in [Issue.Repo].
//
// Per forge:
//
//	GitHub   the IssueMine search document, search(type: ISSUE) for type:issue author:@me state:open or WithState's, updated:>= under WithUpdatedSince, or user:{owner} in the author keyword's place under an owner scope, every open issue in that owner's repositories, or assignee:@me under WithAssigned; every page is Indexed, and a walk past the search's 1,000th result ends with result_window; the continuation records no page bound, so a walk resumes under any; under WithLastWords the document's last ten comments, 0 to 1 request per page
//	GitLab   GET /api/v4/issues with scope=created_by_me and state=opened or WithState's, updated_after under WithUpdatedSince, or scope=assigned_to_me under WithAssigned, which every route below then takes too; under an owner scope the owner's kind first, by name through the OwnerLookup document, which answers any group or user the token can see where GET /api/v4/namespaces/{owner} answers only the token's own user and its groups, a group before a user, a continuation recording another kind of owner than the lookup now finds refused cursor_invalid and one whose owner the lookup now resolves to neither answered owner_unresolved, both under a positive page budget, since a zero one sends no lookup; a group's open issues by GET /api/v4/groups/{id}/issues with state=opened; a user's by one page of its projects, GET /api/v4/users/{owner}/projects with simple=true, order_by=id, sort=desc and per_page=20, from the project the walk stands at by id_before, so a project created or removed between two pages moves no other, an answer out of that order or past that project refused answer_mismatch, then each project's GET /api/v4/projects/{id}/issues with state=opened and per_page=100, the page ending at a project whose issues continue, so a page can hold more rows than its bound, and its continuation records the page bound though these sizes are fixed; an empty first page of a user's projects that states the list ends, GitLab's answer for a private profile too, is marked profile_hidden; every route with with_labels_details=true; each row names its project by its full reference; under WithLastWords GET /api/v4/projects/{id}/issues/{iid}/notes with activity_filter=only_comments, newest first and per_page=10, for each issue with a note, 1 to 22 requests per page plus up to one per row
//	Gitea    GET /api/v1/repos/issues/search with type=issues and state=open or WithState's, under WithUpdatedSince since, and created=true, the account's own, or owner={owner} under an owner scope, every open issue in that owner's repositories, or assigned=true under WithAssigned; before the first page, GET /api/v1/settings/api where the client read no max_response_items within the last minute, which Open's walk reads and a pinned connection does not; the route reads the issue indexer (routers/api/v1/repo/issue.go SearchIssues), so every page is Indexed; X-Total-Count states the page's Total; under WithLastWords GET /api/v1/repos/{owner}/{repo}/issues/{index}/comments for each issue with a comment, 1 to 2 requests per page plus up to one per row
//	Forgejo  GET /api/v1/repos/issues/search with type=issues and state=open or WithState's, under WithUpdatedSince since, and created=true, the account's own, or owner={owner} under an owner scope, every open issue in that owner's repositories, or assigned=true under WithAssigned; before the first page, GET /api/v1/settings/api where the client read no max_response_items within the last minute, which Open's walk reads and a pinned connection does not; the route reads the issue indexer (routers/api/v1/repo/issue.go SearchIssues), so every page is Indexed; X-Total-Count states the page's Total; under WithLastWords GET /api/v1/repos/{owner}/{repo}/issues/{index}/comments for each issue with a comment, 1 to 2 requests per page plus up to one per row
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ListMyIssues:credential  GitHub graphql, estimate 4, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (without WithOwner)
//	ListMyIssues:owner  GitHub graphql, estimate 4, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (WithOwner naming a login with a character other than a digit)
//	ListMyIssues:digitowner  GitHub graphql, estimate 4, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1 (WithOwner naming a login of digits alone)
//
// GitHub departs from the normalized contract:
//
//	Items[].DueDate          cannot supply  zero: GitHub's issues carry no due date
//	Items[].MovedTo          cannot supply  zero: no record names an issue it moved to
//	Items[].Type             cannot supply  IssueTypeUnknown: no record carries a work item type
//	Total                    cannot supply  nil: the issueCount counts results the search's window does not serve past the 1,000th
//	error, owner unresolved  cannot supply  empty: an owner the search index holds no account for answers issueCount 0 and no error
//
// GitLab departs from the normalized contract:
//
//	Items[].Ref                        differs in spelling  iid int, the project's own sequence
//	Items[].State                      differs in spelling  state string, opened
//	Items[].AuthorKind                 cannot supply        AccountKindUnknown: the author is a UserBasic, which carries no bot key (lib/api/entities/issue_basic.rb:25, user_basic.rb)
//	Items[].BodyEditedAt               cannot supply        zero: the issue record carries no edit time
//	Items[].PublishedAt                cannot supply        zero: the issue record carries no publish time
//	Items[].CloseReason                cannot supply        CloseReasonUnknown: the issue record carries no reason
//	Items[].TypeName                   cannot supply        empty: the issue record carries no organization-defined type
//	Items[].LockReason                 cannot supply        LockReasonUnknown: the issue record carries no lock reason
//	Total, under a user's owner scope  cannot supply        nil: the walk reads one route per project and none states the user's total
//
// Gitea departs from the normalized contract:
//
//	Items[].AuthorKind, before 28  cannot supply  AccountKindUnknown before 28, whose user record carries no type (modules/structs/user.go at v1.27.3); from 28 its type
//	Items[].DuplicateOf            cannot supply  zero: no record names a duplicate
//	Items[].MovedTo                cannot supply  zero: no record names an issue it moved to
//	Items[].Type                   cannot supply  IssueTypeUnknown: no record carries a work item type
//	Items[].BodyEditedAt           cannot supply  zero: the issue record carries no edit time
//	Items[].PublishedAt            cannot supply  zero: the issue record carries no publish time
//	Items[].CloseReason            cannot supply  CloseReasonUnknown: the issue record carries no reason
//	Items[].TypeName               cannot supply  empty: the issue record carries no organization-defined type
//	Items[].LockReason             cannot supply  LockReasonUnknown: the issue record carries no lock reason
//
// Forgejo departs from the normalized contract:
//
//	Items[].AuthorKind    cannot supply  AccountKindUnknown: Forgejo 17's user record carries no type and no is_bot (modules/structs/user.go at v17.0.3); its bot mark where a later release sends one
//	Items[].DuplicateOf   cannot supply  zero: no record names a duplicate
//	Items[].MovedTo       cannot supply  zero: no record names an issue it moved to
//	Items[].Type          cannot supply  IssueTypeUnknown: no record carries a work item type
//	Items[].BodyEditedAt  cannot supply  zero: the issue record carries no edit time
//	Items[].PublishedAt   cannot supply  zero: the issue record carries no publish time
//	Items[].CloseReason   cannot supply  CloseReasonUnknown: the issue record carries no reason
//	Items[].TypeName      cannot supply  empty: the issue record carries no organization-defined type
//	Items[].LockReason    cannot supply  LockReasonUnknown: the issue record carries no lock reason
func (c *Client) ListMyIssues(ctx context.Context, opts ...ListOption) (Page[Issue], error) {
	v, err := c.d.listMyIssues(ctx, opts...)
	return v, c.errOf(err)
}

// ReadIssue reads one issue by its number. A number naming a pull request
// answers [KindNotFound]. An issue transferred to another repository is read
// where it now lives, [Issue.Repo] naming that repository; a repository that
// moved answers [CodeRepoRefStale] with [Error.Moved].
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/issues/{number}, whose population is issues and pull requests both, so a record carrying a pull_request key answers not found; a 410, the issue deleted from a repository the caller reads, answers gone; where the issue was transferred, the redirect its old address answers, whose name-addressed location is the issue where it now lives, read there; where the repository moved, the redirect to its id-addressed location, followed, then GET /repositories/{id} once to read the new home the stale refusal carries; on the connection's first REST request, GET /versions first, which decides the API version pin; under WithLastWords GET /repos/{owner}/{repo}/issues/{number}/comments for each issue with a comment, the page that its count of them says holds the last ten, with room for five written since, 0 to 4 requests
//	GitLab   GET /api/v4/projects/{id}/issues/{iid}; where the project moved, the 301 its old path answers, followed, then GET /api/v4/projects/{id} once to read the new home the stale refusal carries; under WithLastWords GET /api/v4/projects/{id}/issues/{iid}/notes with activity_filter=only_comments, newest first and per_page=10, for each issue with a note, 1 to 3 requests
//	Gitea    GET /api/v1/repos/{owner}/{repo}/issues/{index}, whose population is issues and pull requests both, so a record carrying a pull_request key answers not found; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read the new home the stale refusal carries; under WithLastWords GET /api/v1/repos/{owner}/{repo}/issues/{index}/comments for each issue with a comment, 1 to 3 requests
//	Forgejo  GET /api/v1/repos/{owner}/{repo}/issues/{index}, whose population is issues and pull requests both, so a record carrying a pull_request key answers not found; where the repository moved, the 301 its old path answers, followed, then GET /api/v1/repos/{owner}/{repo} at the new path once to read the new home the stale refusal carries; under WithLastWords GET /api/v1/repos/{owner}/{repo}/issues/{index}/comments for each issue with a comment, 1 to 3 requests
//
// Pools and prices, by the variant [Client.PoolOf] takes:
//
//	ReadIssue  GitHub core, estimate 1, 1 point; GitLab throttle_authenticated_api, estimate 1; Gitea service, estimate 1; Forgejo service, estimate 1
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
//	Labels[].Color        cannot supply        empty: the single read answers its labels as names (lib/api/entities/issue_basic.rb:13-19), the label detail parameter belonging to the list routes
//	Labels[].Description  cannot supply        empty: the single read answers its labels as names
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
func (c *Client) ReadIssue(ctx context.Context, repo RepoRef, issue IssueRef, opts ...ReadOption) (Issue, error) {
	v, err := c.d.readIssue(ctx, repo, issue, opts...)
	return v, c.errOf(err)
}

// memberOf maps raw, a forge's spelling read in field, through table on
// conn: an absent value unknown and uncounted, a value outside table unknown
// and counted.
func memberOf[T ~int](conn *transport.Conn, field, raw string, table map[string]T) T {
	if raw == "" {
		return 0
	}
	v, ok := table[raw]
	if !ok {
		unmappedOn(conn, field, raw)
	}
	return v
}

// unmappedOn counts and logs raw, a value read in field no table on conn
// maps.
func unmappedOn(conn *transport.Conn, field, raw string) {
	if counters := conn.Counters(); counters.UnknownEnumValue != nil {
		counters.UnknownEnumValue(conn.Product(), transport.Own(field))
	}
	conn.Logger().Warn("forgeapi unmapped enumeration value",
		"family", Family(conn.Product()).String(), "field", field, "value", conn.Enumerated(nil, raw))
}
