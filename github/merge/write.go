package merge

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// The rows the writes choose between.
const (
	rowAction           = "QueueAction"
	rowActionEnterprise = "QueueActionEnterprise"
	rowAsync            = "PUT /repos/{owner}/{repo}/pulls/{number}/merge-async"
	rowEnqueue          = "QueueEnqueue"
	rowArm              = "QueueArm"
	rowArmEnterprise    = "QueueArmEnterprise"
	rowDisarm           = "QueueDisarm"
	rowDisarmEnterprise = "QueueDisarmEnterprise"
	rowDequeue          = "QueueDequeue"
)

// The merge-async actions
// (https://docs.github.com/en/rest/pulls/pulls?apiVersion=2026-03-10#merge-a-pull-request-asynchronously).
const (
	actionDefault = "default"
	actionQueue   = "merge_queue"
)

// mergeableNow is the mergeStateStatus members GitHub describes as
// mergeable now, where an auto-merge is not armed but the merge sent
// (https://docs.github.com/en/graphql/reference/enums#mergestatestatus).
var mergeableNow = []string{"CLEAN", "HAS_HOOKS", "UNSTABLE"}

// methods is GitHub's merge methods, the spellings Request.Strategy takes.
var methods = []string{methodMerge, methodSquash, methodRebase}

// The merge methods' spellings.
const (
	methodMerge  = "merge"
	methodSquash = "squash"
	methodRebase = "rebase"
)

// varNumber is the documents' pull request number variable.
const varNumber = "number"

// OutcomeState is what a write through a merge queue or stack did.
type OutcomeState int

// The OutcomeState members.
const (
	// OutcomeUnknown is the zero value: the write may have taken effect and
	// no answer says whether, carried with [forgeapi.CodeOutcomeUnknown] in
	// [Outcome.Refusal]. The caller reconciles with [Status], never by
	// sending the write again.
	OutcomeUnknown OutcomeState = iota
	// OutcomeMerged means the pull request is merged.
	OutcomeMerged
	// OutcomeEnqueued means it is on its merge queue, at [Outcome.Entry].
	OutcomeEnqueued
	// OutcomeAccepted means github.com accepted the merge and runs it in
	// the background; [Outcome.Ticket] is the handle [Status] reads.
	OutcomeAccepted
	// OutcomeArmed means an auto-merge is set: the pull request joins its
	// queue, or merges where its trunk has none, once it can.
	OutcomeArmed
	// OutcomeNotQueued means a read found it open on no queue, unarmed, or
	// closed unmerged.
	OutcomeNotQueued
	// OutcomeRefused means nothing was written or merged, for the reason in
	// [Outcome.Refusal].
	OutcomeRefused
)

// Outcome is what [Merge] and [Status] answer. Its Ticket, Attributed,
// Followup and Observed follow [forgeapi.MergeOutcome]'s rules: the caller
// persists a ticket before its first [Status] and ends it only at a
// merged, refused or enqueued answer, or at [forgeapi.CodeTicketExpired].
type Outcome struct {
	// Refusal is set on OutcomeRefused, and on OutcomeUnknown with
	// [forgeapi.CodeOutcomeUnknown] or [forgeapi.CodeTicketExpired].
	Refusal *forgeapi.Error
	// Followup is set where the write was accepted and its own answer
	// could not be read in full, or a read after it failed.
	Followup *forgeapi.Error
	// Ticket is set on OutcomeAccepted where the answer named the
	// background merge's handle.
	Ticket forgeapi.MergeTicket
	// Entry is the merge queue entry on OutcomeEnqueued: EntryUnknown with
	// no position where the answer names none, as merge-async's does.
	// [EntryNone] on every other state.
	Entry Entry
	State OutcomeState
	// Observed is the pull request's state a read found, where the outcome
	// rests on one.
	Observed forgeapi.PRState
	// Attributed is true only where the forge's answer to this call's own
	// write, or to a ticket minted from it, says it ran or was accepted.
	Attributed bool
}

// Request is the merge the person confirmed, from the [Target] row it was
// shown. Every field is that row's value, never refilled from a later
// read: each is compared with what the call's own read finds before any
// write.
type Request struct {
	// HeadSHA, BaseRef and RepoForgeID are the confirmed head, the branch
	// it merges into, and the repository's forge id; each is required.
	HeadSHA string
	BaseRef string
	// Strategy is a GitHub merge method, "merge", "squash" or "rebase",
	// empty for Intent alone.
	Strategy string
	// Trunk is the stack's trunk the row showed ([Stack.Trunk]), empty
	// where it showed no stack.
	Trunk string
	// MergesWith and MergesWithHeads are the row's [Stack.MergesWith] and
	// [Stack.Heads]: what the merge takes with it, bottom first.
	MergesWith      []int
	MergesWithHeads []string
	RepoForgeID     int64
	// Intent picks the method where no queue sets it: a stack merged with
	// no queue on its trunk, and the method an arm falls back to if the
	// queue is gone when it fires.
	Intent forgeapi.MergeIntent
	// Queue is the row's [Target.Queue]: the write joins a queue only where
	// it is set, and the read must agree.
	Queue bool
	// AutoMerge asks for an auto-merge where the pull request cannot merge
	// now; one that can joins its queue now instead.
	AutoMerge bool
	// ArmLatestHead says the person confirmed an arm that merges whatever
	// head passes later, under [forgeapi.MergeRequest.ArmLatestHead]'s rule.
	ArmLatestHead bool
	// Jump asks for the front of the queue, which an enqueue now takes and
	// an arm does not; it needs the permission GitHub names for it.
	Jump bool
}

// CancelRequest is the cancel or dequeue the person confirmed, from the
// [Target] row it was shown, with Request's meaning for each field; each is
// compared with what the call's own read finds before any write.
type CancelRequest struct {
	HeadSHA         string
	BaseRef         string
	Trunk           string
	MergesWith      []int
	MergesWithHeads []string
	RepoForgeID     int64
}

// answered stamps o's refusals as x answers an error.
func (o *Outcome) answered(x *seam.Conn) {
	o.Refusal, o.Followup = x.Refusal(o.Refusal), x.Refusal(o.Followup)
}

// Merge merges pull request pr through its merge queue or stack as req
// confirms, after one target read whose stack is never paged; a pull request
// with neither is [forgeapi.CodeCapabilityUnsupported], [forgeapi.Client.MergePR]'s
// to merge. A read not matching req's repository id, head, base, queue and stack
// pin is refused before any write; a stack changed in the round trip after the
// read is not seen, since no GitHub route takes the members. The write takes
// one attempt and follows no redirect.
//
// Per forge:
//
//	GitHub   the QueueAction document (QueueActionEnterprise on GHES): the repository's databaseId, nameWithOwner and allowed methods, the pull request's node id, state, head, base, merge state, merge queue entry, the auto-merge request covering it and on github.com its stack with its first 100 entries, never paged; a databaseId other than the confirmed one refused moved, repo_ref_stale, and another nameWithOwner refused moved with the new home; merged since answers merged, closed not_mergeable, a pull request with neither a queue nor a stack capability_unsupported naming MergePR, a stack whose own entry lies past the 100 read stack_too_deep and one with a member below unreadable stack_unreadable, a head other than the confirmed one stale_head, another base merge_target_changed, and a stack other than the confirmed one, its presence, trunk, members in order and their heads, merges_with_changed, all before any write, and a queue other than the confirmed one merge_path_changed; on a queue without AutoMerge, a strategy or an intent other than the default refused strategy_not_allowed before any request; the arm's fallback method, and a stacked direct merge's method, the one the repository allows for the intent, several refused strategy_required; on github.com PUT /repos/{owner}/{repo}/pulls/{number}/merge-async with sha and bypass_rules false, merge_action merge_queue and no merge_method onto a queue, merge_action default and the method for a stack whose trunk has none, 202 pending accepted with its ticket, 200 merged or enqueued, 409 adopted where the pending request's head, action and method match and merge_pending where they differ, 409 naming none upstream, 400 not_mergeable, 422 validation; on GHES, and on either with Jump, the QueueEnqueue document, enqueuePullRequest by pullRequestId with expectedHeadOid the head read and jump, answered enqueued with its entry; under AutoMerge, where the pull request cannot merge now, the QueueArm document (QueueArmEnterprise on GHES), enablePullRequestAutoMerge by pullRequestId with expectedHeadOid, the method, and on a stack includeStack, answered enqueued or armed as its payload shows; a mutation refused with errors and no data not_mergeable with GitHub's message, one answering data beside errors outcome_unknown; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Attempt.Variant] names:
//
//	merge.Merge  GitHub graphql, estimate 1, 1 point
func Merge(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, pr int, req Request) (outcome Outcome, err error) { //nolint:gocritic // hugeParam: the request by value is the published signature's own, as forgeapi.Client.MergePR takes its MergeRequest
	x := seam.Of(c)
	defer func() { outcome.answered(x); err = x.Answer(err) }()
	if s, _ := x.Support(opMerge); s == forgeapi.SupportNo {
		return Outcome{}, x.Require(ctx, opMerge)
	}
	err = checkMerge(c, pr, &req)
	if err != nil {
		return Outcome{}, err
	}
	act, err := readAction(x, repo, pr, req.RepoForgeID, func(d *seam.Doc, into any) (seam.Answer, error) {
		return x.Document(ctx, opMerge, d, into)
	})
	if err != nil {
		return Outcome{}, err
	}
	if act.target.State == forgeapi.PRStateMerged {
		return Outcome{State: OutcomeMerged, Entry: none()}, nil
	}
	if e := act.mergeRefusal(&req); e != nil {
		return refused(e), nil
	}
	method := ""
	if req.AutoMerge || !act.target.Queue {
		var e *forgeapi.Error
		if method, e = act.method(&req); e != nil {
			return refused(e), nil
		}
	}
	switch {
	case req.AutoMerge && !slices.Contains(mergeableNow, act.pull.MergeState):
		return act.arm(ctx, x, method)
	case !act.target.Queue:
		return act.async(ctx, x, repo, &req, actionDefault, method)
	case req.Jump || !x.Hosted():
		return act.enqueue(ctx, x, req.Jump)
	}
	return act.async(ctx, x, repo, &req, actionQueue, "")
}

// checkMerge refuses, before any request, a merge missing what the person
// confirmed or asking what its path cannot take.
func checkMerge(c *forgeapi.Client, pr int, req *Request) error {
	if err := checkConfirmed(c, pr, req.RepoForgeID, req.HeadSHA, req.BaseRef, pin{req.Trunk, req.MergesWith, req.MergesWithHeads}); err != nil {
		return err
	}
	if err := checkMethod(req); err != nil {
		return err
	}
	pins, _ := c.Caps().Field(forgeapi.FieldArmPinsHead)
	switch {
	case req.AutoMerge && !req.ArmLatestHead && pins != forgeapi.SupportYes:
		return seam.Invalid(seam.Say("this forge's arm merges the latest commit once checks pass; confirm that and send ArmLatestHead"))
	case req.Jump && (req.AutoMerge || !req.Queue):
		return seam.Invalid(seam.Say("jump moves a pull request to the front of the merge queue it joins now, which an arm or a merge onto no queue does not"))
	}
	return nil
}

// checkMethod refuses an intent or strategy a merge cannot send: one outside
// the sets, and either on a merge onto a queue, whose rules set the method.
func checkMethod(req *Request) error {
	switch {
	case req.Intent < forgeapi.IntentDefault || req.Intent > forgeapi.IntentNoSquash:
		return seam.Invalid(seam.Say("a merge names an intent outside MergeIntent"))
	case req.Strategy != "" && !slices.Contains(methods, req.Strategy):
		return seam.Decline(forgeapi.CodeStrategyNotAllowed, seam.Say("the strategy is not one of GitHub's merge methods: merge, squash, rebase"))
	case req.Queue && !req.AutoMerge && (req.Strategy != "" || req.Intent != forgeapi.IntentDefault):
		return seam.Decline(forgeapi.CodeStrategyNotAllowed, seam.Say("a merge queue's rules set the merge method, so a merge onto one names no strategy or intent"))
	}
	return nil
}

// pin is the stack a write was confirmed with: its trunk, the members
// below the pull request in order, and their heads.
type pin struct {
	trunk string
	with  []int
	heads []string
}

// checkConfirmed refuses, before any request, a write missing what the
// person confirmed, or a stack pin no stack can answer.
func checkConfirmed(c *forgeapi.Client, pr int, repoForgeID int64, head, base string, p pin) error {
	switch {
	case pr < 1:
		return seam.Invalid(seam.Say("the pull request number is not positive"))
	case repoForgeID < 1:
		return seam.Invalid(seam.Say("the write names no confirmed repository id"))
	case head == "":
		return seam.Invalid(seam.Say("the write names no confirmed head commit"))
	case base == "":
		return seam.Invalid(seam.Say("the write names no confirmed target branch"))
	case len(p.heads) != len(p.with):
		return seam.Invalid(seam.Say("MergesWithHeads names one head for each of MergesWith"))
	}
	if s, _ := Offered(c, FeatureStack); s == forgeapi.SupportNo && (p.trunk != "" || len(p.with) > 0) {
		return seam.Invalid(seam.Say("this instance has no stacks, so a write takes nothing with it"))
	}
	seen := map[int]bool{pr: true}
	for i, n := range p.with {
		if n < 1 || seen[n] {
			return seam.Invalid(seam.Say("every pull request a write takes with it is positive, named once and not the pull request itself"))
		}
		seen[n] = true
		if err := forgeapi.ValidateRef(p.heads[i]); err != nil {
			return err
		}
	}
	return forgeapi.ValidateRef(head)
}

// wireActionPull is the pull request as the action target read selects it.
type wireActionPull struct {
	ID         string `json:"id"`
	MergeState string `json:"mergeStateStatus"`
	wirePull
}

// action is a write's target read: the row it gives, the pull request as
// answered and the answer the write's refusals arrive on.
type action struct {
	pull   *wireActionPull
	answer seam.Answer
	target Target
	// allowed is the repository's allowed methods, in methods' order.
	allowed [3]bool
	// beyond is a stacked pull request whose own entry lies past a page
	// that holds the stack's first entries whole and says more follow:
	// on any other page the own entry may be one it left unreadable.
	beyond bool
}

// documentSender sends one document of a write's own operation.
type documentSender func(d *seam.Doc, into any) (seam.Answer, error)

// readAction is pr's target read for a write, sent by send, compared with
// the confirmed repository id.
func readAction(x *seam.Conn, repo forgeapi.RepoRef, pr int, repoForgeID int64, send documentSender) (action, error) {
	row := rowActionEnterprise
	if x.Hosted() {
		row = rowAction
	}
	var out struct {
		Repository struct {
			PullRequest   *wireActionPull `json:"pullRequest"`
			MergeAllowed  bool            `json:"mergeCommitAllowed"`
			SquashAllowed bool            `json:"squashMergeAllowed"`
			RebaseAllowed bool            `json:"rebaseMergeAllowed"`
		} `json:"repository"`
	}
	a, err := send(&seam.Doc{Row: row, Repo: repo, RepoForgeID: repoForgeID, Vars: map[string]any{varNumber: pr}}, &out)
	if err != nil {
		return action{}, err
	}
	r, w := &out.Repository, out.Repository.PullRequest
	switch {
	case w == nil:
		return action{}, a.Refuse(forgeapi.CodeRepoOrPRNotVisible, seam.Say("no pull request of this number is visible in this repository"))
	case w.ID == "" || w.HeadRefOID == "":
		return action{}, a.Refuse(forgeapi.CodeAnswerMismatch, seam.Say("the target read answered a pull request without its node id or its head"))
	}
	act := action{pull: w, answer: a, target: target(x, &w.wirePull), allowed: [3]bool{r.MergeAllowed, r.SquashAllowed, r.RebaseAllowed}}
	if s := w.Stack; s != nil && w.StackEntry != nil && s.Entries.PageInfo.Continues() {
		act.beyond = prefix(s.Entries.Nodes) && len(s.Entries.Nodes) < w.StackEntry.Position
	}
	return act, nil
}

// prefix reports nodes holding the stack's positions 1 through
// len(nodes), each once and readable.
func prefix(nodes []*wireStackNode) bool {
	seen := make([]bool, len(nodes)+1)
	for _, n := range nodes {
		if n == nil || n.Position == nil || *n.Position < 1 || *n.Position > len(nodes) || seen[*n.Position] {
			return false
		}
		seen[*n.Position] = true
	}
	return len(nodes) > 0
}

// mergeRefusal is the refusal of an open merge the read found, in the
// order the facts outrank each other, nil where the merge goes on.
func (a *action) mergeRefusal(req *Request) *forgeapi.Error {
	switch {
	case a.target.State == forgeapi.PRStateClosed:
		return a.answer.Refuse(forgeapi.CodeNotMergeable, seam.Say("this pull request is closed"))
	case a.direct():
		return a.answer.Refuse(forgeapi.CodeCapabilityUnsupported, seam.Say("this pull request merges directly: use MergePR"))
	}
	if e := a.differs(req.HeadSHA, req.BaseRef, pin{req.Trunk, req.MergesWith, req.MergesWithHeads}, seam.Say(staleMerge)); e != nil {
		return e
	}
	if a.target.Queue != req.Queue {
		return a.answer.Refuse(forgeapi.CodeMergePathChanged, seam.Say("this pull request's merge queue was turned on or off since you read it"))
	}
	return nil
}

// refused is a write refused by e after its read.
func refused(e *forgeapi.Error) Outcome {
	return Outcome{State: OutcomeRefused, Refusal: e, Entry: none()}
}

// direct reports a pull request with neither a merge queue nor a stack,
// which the base merges and cancels.
func (a *action) direct() bool { return a.target.Stack == nil && !a.target.Queue }

// branch is the branch a merge queue entry of the target merges into: a
// stack's trunk, else its own base.
func (a *action) branch() string {
	if a.target.Stack != nil {
		return a.target.Stack.Trunk
	}
	return a.target.BaseRef
}

// The words a moved head is refused with, by the write it stops.
const (
	staleMerge  = "this pull request's head moved since you confirmed it; read it again"
	staleCancel = "this pull request was pushed to since you looked; its auto-merge or queue entry may have changed on the new head: check it again"
)

// differs is the refusal of a write whose read differs from what the
// person confirmed, nil where it does not: a stack it cannot confirm, a
// head, a base, a stack other than the pinned one.
func (a *action) differs(head, base string, p pin, stale seam.Words) *forgeapi.Error {
	t, s := &a.target, a.target.Stack
	switch {
	case a.beyond:
		return a.answer.Refuse(forgeapi.CodeStackTooDeep, seam.Say("the stack below this pull request is too long to confirm in one read; merge it on GitHub's page"))
	case s != nil && !s.Readable:
		return a.answer.Refuse(forgeapi.CodeStackUnreadable, seam.Say("GitHub's answer left this pull request or one below it unreadable in its stack, so what the write takes with it cannot be confirmed; use GitHub's page"))
	case !seamEqual(t.HeadSHA, head):
		return a.answer.Refuse(forgeapi.CodeStaleHead, stale)
	case t.BaseRef != base:
		return a.answer.Refuse(forgeapi.CodeMergeTargetChanged, seam.Say("this pull request now merges into another branch than the one you confirmed; check it again"))
	case (s == nil) != (p.trunk == "") || s != nil && (s.Trunk != p.trunk || !slices.Equal(s.MergesWith, p.with) || !slices.EqualFunc(s.Heads, p.heads, seamEqual)):
		return a.answer.Refuse(forgeapi.CodeMergesWithChanged, seam.Say("the pull requests this merge would take with it changed since you read them"))
	}
	return nil
}

// seamEqual reports two commit ids equal, letter case aside.
func seamEqual(a, b string) bool { return seam.FoldASCII(a) == seam.FoldASCII(b) }

// method is the merge method a stacked direct merge sends and an arm falls
// back to: the strategy named, the method the intent asks that the
// repository allows, or at the default intent the one method it allows;
// else the refusal. GitHub configures no default method and its writes
// default an omitted one to MERGE whatever the repository allows
// (https://docs.github.com/en/graphql/reference/input-objects#enablepullrequestautomergeinput).
func (a *action) method(req *Request) (string, *forgeapi.Error) {
	allows := func(m string) bool { return a.allowed[slices.Index(methods, m)] }
	switch {
	case req.Strategy != "":
		return req.Strategy, nil
	case req.Intent == forgeapi.IntentSquash && allows(methodSquash):
		return methodSquash, nil
	case req.Intent == forgeapi.IntentNoSquash && allows(methodMerge):
		return methodMerge, nil
	case req.Intent == forgeapi.IntentNoSquash && allows(methodRebase):
		return methodRebase, nil
	case req.Intent != forgeapi.IntentDefault:
		return "", a.answer.Refuse(forgeapi.CodeStrategyNotAllowed, seam.Say("the repository allows no merge method for this intent"))
	}
	var only []string
	for _, m := range methods {
		if allows(m) {
			only = append(only, m)
		}
	}
	if len(only) != 1 {
		return "", a.answer.Refuse(forgeapi.CodeStrategyRequired, seam.Say("the repository does not allow exactly one merge method, so a merge at the default intent names its strategy"))
	}
	return only[0], nil
}

// async is github.com's merge-async write with action, and method where
// one is sent, its answer mapped as the base's merge maps its own.
func (a *action) async(ctx context.Context, x *seam.Conn, repo forgeapi.RepoRef, req *Request, action, method string) (Outcome, error) {
	segments, err := seam.RepoSegments(repo)
	if err != nil {
		return Outcome{}, err
	}
	body := map[string]any{"sha": req.HeadSHA, "merge_action": action, "bypass_rules": false}
	if method != "" {
		body["merge_method"] = method
	}
	o, err := x.MergeAsync(ctx, opMerge, &seam.Call{
		Row: rowAsync, Segments: append(segments, strconv.Itoa(a.target.PR)), Body: body,
		Answers: []int{http.StatusOK, http.StatusAccepted, http.StatusBadRequest, http.StatusConflict, http.StatusUnprocessableEntity},
	}, seam.Async{Head: req.HeadSHA, Method: method, Action: action, RepoForgeID: req.RepoForgeID, PR: a.target.PR})
	if err != nil {
		return Outcome{}, err
	}
	return outcomeOf(&o, a.branch()), nil
}

// enqueue is the enqueuePullRequest mutation by the node id the read
// answered, pinned to the head it read.
func (a *action) enqueue(ctx context.Context, x *seam.Conn, jump bool) (Outcome, error) {
	var out struct {
		Enqueue *struct {
			Entry *wireEntry `json:"mergeQueueEntry"`
		} `json:"enqueuePullRequest"`
	}
	vars := map[string]any{"id": a.pull.ID, "head": a.pull.HeadRefOID, "jump": jump}
	answer, err := x.Document(ctx, opMerge, &seam.Doc{Row: rowEnqueue, Vars: vars, NotMergeable: true}, &out)
	if err != nil {
		return mutationOutcome(err)
	}
	if out.Enqueue == nil || out.Enqueue.Entry == nil {
		return unread(&answer, seam.Say("the enqueue answered no merge queue entry, so whether it took effect is not known")), nil
	}
	return Outcome{State: OutcomeEnqueued, Entry: entry(x, out.Enqueue.Entry, a.branch()), Attributed: true}, nil
}

// arm is the enablePullRequestAutoMerge mutation by the node id the read
// answered, pinned to the head it read, with the fallback method and, on a
// stack, includeStack. GitHub ignores the method on a queue
// (https://docs.github.com/en/graphql/reference/input-objects#enablepullrequestautomergeinput).
func (a *action) arm(ctx context.Context, x *seam.Conn, method string) (Outcome, error) {
	row, vars := rowArmEnterprise, map[string]any{"id": a.pull.ID, "head": a.pull.HeadRefOID, "method": strings.ToUpper(method)}
	if x.Hosted() {
		row, vars["stack"] = rowArm, a.target.Stack != nil
	}
	var out struct {
		Enable *struct {
			PullRequest *struct {
				Entry *wireEntry `json:"mergeQueueEntry"`
				Arm   *struct {
					EnabledAt string `json:"enabledAt"`
				} `json:"autoMergeRequest"`
			} `json:"pullRequest"`
		} `json:"enablePullRequestAutoMerge"`
	}
	answer, err := x.Document(ctx, opMerge, &seam.Doc{Row: row, Vars: vars, NotMergeable: true}, &out)
	if err != nil {
		return mutationOutcome(err)
	}
	switch p := out.Enable; {
	case p == nil || p.PullRequest == nil:
	case p.PullRequest.Entry != nil:
		return Outcome{State: OutcomeEnqueued, Entry: entry(x, p.PullRequest.Entry, a.branch()), Attributed: true}, nil
	case p.PullRequest.Arm != nil:
		return Outcome{State: OutcomeArmed, Entry: none(), Attributed: true}, nil
	}
	return unread(&answer, seam.Say("the arm answered neither a merge queue entry nor an auto-merge request, so whether it took effect is not known")), nil
}

// unread is a write whose answer arrived and does not say what it did.
func unread(answer *seam.Answer, words seam.Words) Outcome {
	return Outcome{Refusal: answer.Refuse(forgeapi.CodeOutcomeUnknown, words), Entry: none()}
}

// mutationOutcome is a mutation's failure as an outcome: the unknown
// outcome where it may have taken effect, a refusal where GitHub answered
// errors and no data (the document's Refused code), else the call's error.
func mutationOutcome(err error) (Outcome, error) {
	fe, ok := errors.AsType[*forgeapi.Error](err)
	switch {
	case !ok:
		return Outcome{}, err
	case fe.Code == forgeapi.CodeOutcomeUnknown:
		return Outcome{Refusal: fe, Entry: none()}, nil
	case fe.Code == forgeapi.CodeNotMergeable:
		return refused(fe), nil
	}
	return Outcome{}, err
}

// none is the Entry of a pull request on no queue.
func none() Entry {
	return Entry{State: EntryNone, Position: PositionUnknown, EstimatedTimeToMerge: DurationUnknown}
}

// outcomeOf is the base's merge outcome o as this package's, an enqueue
// on branch answering no entry.
func outcomeOf(o *forgeapi.MergeOutcome, branch string) Outcome {
	out := Outcome{Refusal: o.Refusal, Followup: o.Followup, Ticket: o.Ticket, Observed: o.Observed, Attributed: o.Attributed, Entry: none()}
	switch o.State {
	case forgeapi.MergeMerged:
		out.State = OutcomeMerged
	case forgeapi.MergeAccepted:
		out.State = OutcomeAccepted
	case forgeapi.MergeArmed:
		out.State = OutcomeArmed
	case forgeapi.MergeRouted:
		out.State = OutcomeEnqueued
		out.Entry = Entry{State: EntryUnknown, Branch: branch, Position: PositionUnknown, EstimatedTimeToMerge: DurationUnknown}
	case forgeapi.MergeRefused:
		out.State = OutcomeRefused
	case forgeapi.MergeOutcomeUnknown:
	}
	return out
}

// CancelAutoMerge cancels pull request pr's auto-merge, read and compared as
// [Merge] does before any write; merged, closed or unarmed answers nil, no write.
// A direct pull request is [forgeapi.CodeCapabilityUnsupported], the base's to
// cancel; a queued one, or a stack armed from a pull request above,
// [forgeapi.CodeRequestInvalid]. GitHub's cancel names only the pull request, so
// an arm set above in the round trip after the read is the one stopped; it only
// stops merges, and the next read shows it gone.
//
// Per forge:
//
//	GitHub   the QueueAction document (QueueActionEnterprise on GHES): the repository's databaseId, nameWithOwner and allowed methods, the pull request's node id, state, head, base, merge state, merge queue entry, the auto-merge request covering it and on github.com its stack with its first 100 entries, never paged; a databaseId other than the confirmed one refused moved, repo_ref_stale, and another nameWithOwner refused moved with the new home; merged, closed or with no auto-merge request answers nil with no write, a pull request with neither a queue nor a stack capability_unsupported naming Client.CancelAutoMerge, a head other than the confirmed one stale_head, another base merge_target_changed, and a stack other than the confirmed one, its presence, trunk, members in order and their heads, merges_with_changed, all before any write; one in the merge queue, or whose stack's auto-merge was set on a pull request above it, refused request_invalid; else the QueueDisarm document (QueueDisarmEnterprise on GHES), disablePullRequestAutoMerge by pullRequestId, with includeStack where a stack's auto-merge covers it; one answering data beside errors outcome_unknown, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Attempt.Variant] names:
//
//	merge.CancelAutoMerge  GitHub graphql, estimate 1, 1 point
func CancelAutoMerge(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, pr int, req CancelRequest) (err error) { //nolint:gocritic // hugeParam: the request by value is the published signature's own, as Merge takes its Request
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	if s, _ := x.Support(opCancelAutoMerge); s == forgeapi.SupportNo {
		return x.Require(ctx, opCancelAutoMerge)
	}
	act, err := readConfirmed(x, c, repo, pr, &req, func(d *seam.Doc, into any) (seam.Answer, error) {
		return x.Document(ctx, opCancelAutoMerge, d, into)
	})
	if err != nil || act == nil {
		return err
	}
	switch {
	case act.direct():
		return act.answer.Refuse(forgeapi.CodeCapabilityUnsupported, seam.Say("this pull request merges directly: use CancelAutoMerge of the base client"))
	case act.target.Entry.State != EntryNone:
		return seam.Invalid(seam.Say("this pull request is in the merge queue; remove it with Dequeue"))
	case act.pull.Arm == nil:
		return nil
	case act.target.Stack != nil && act.target.Stack.ArmedBy != pr:
		return seam.Invalid(seam.Say("this auto-merge was set on a pull request above this one and covers the stack below it; cancel it there"))
	}
	row, vars := rowDisarmEnterprise, map[string]any{"id": act.pull.ID}
	if x.Hosted() {
		row, vars["stack"] = rowDisarm, act.target.Stack != nil && act.target.Stack.Armed
	}
	_, err = x.Document(ctx, opCancelAutoMerge, &seam.Doc{Row: row, Vars: vars}, nil)
	return err
}

// Dequeue removes pull request pr from its merge queue, read and compared
// as [CancelAutoMerge] reads and compares it, before any write. A pull
// request merged, closed or on no queue answers nil with no write.
//
// Per forge:
//
//	GitHub   the QueueAction document (QueueActionEnterprise on GHES): the repository's databaseId, nameWithOwner and allowed methods, the pull request's node id, state, head, base, merge state, merge queue entry, the auto-merge request covering it and on github.com its stack with its first 100 entries, never paged; a databaseId other than the confirmed one refused moved, repo_ref_stale, and another nameWithOwner refused moved with the new home; merged, closed or on no merge queue answers nil with no write, a head other than the confirmed one stale_head, another base merge_target_changed, and a stack other than the confirmed one, its presence, trunk, members in order and their heads, merges_with_changed, all before any write; else the QueueDequeue document, dequeuePullRequest by the pull request's node id; one answering data beside errors outcome_unknown, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Attempt.Variant] names:
//
//	merge.Dequeue  GitHub graphql, estimate 1, 1 point
func Dequeue(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, pr int, req CancelRequest) (err error) { //nolint:gocritic // hugeParam: the request by value is the published signature's own, as Merge takes its Request
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	if s, _ := x.Support(opDequeue); s == forgeapi.SupportNo {
		return x.Require(ctx, opDequeue)
	}
	act, err := readConfirmed(x, c, repo, pr, &req, func(d *seam.Doc, into any) (seam.Answer, error) {
		return x.Document(ctx, opDequeue, d, into)
	})
	if err != nil || act == nil || act.target.Entry.State == EntryNone {
		return err
	}
	_, err = x.Document(ctx, opDequeue, &seam.Doc{Row: rowDequeue, Vars: map[string]any{"id": act.pull.ID}}, nil)
	return err
}

// readConfirmed is the target read of a cancel or dequeue, nil with no
// error where the pull request is merged or closed, refused where it
// differs from req.
func readConfirmed(x *seam.Conn, c *forgeapi.Client, repo forgeapi.RepoRef, pr int, req *CancelRequest, send documentSender) (*action, error) {
	p := pin{req.Trunk, req.MergesWith, req.MergesWithHeads}
	if err := checkConfirmed(c, pr, req.RepoForgeID, req.HeadSHA, req.BaseRef, p); err != nil {
		return nil, err
	}
	act, err := readAction(x, repo, pr, req.RepoForgeID, send)
	switch {
	case err != nil:
		return nil, err
	case act.target.State == forgeapi.PRStateMerged || act.target.State == forgeapi.PRStateClosed:
		return nil, nil
	}
	if e := act.differs(req.HeadSHA, req.BaseRef, p, seam.Say(staleCancel)); e != nil {
		return nil, e
	}
	return &act, nil
}
