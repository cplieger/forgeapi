package forgeapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubMergeMethods is the merge route's merge_method set
// (https://docs.github.com/en/rest/pulls/pulls?apiVersion=2026-03-10#merge-a-pull-request-asynchronously).
var githubMergeMethods = []string{memberMerge, memberSquash, memberRebase}

// The merge methods' spellings.
const (
	memberMerge  = "merge"
	memberSquash = "squash"
	memberRebase = "rebase"
)

// githubMergeableNow is the mergeStateStatus members GitHub describes as
// mergeable, and refuses to arm an auto-merge on (fpt schema MergeStateStatus).
var githubMergeableNow = []string{"clean", "has_hooks", "unstable"}

// githubNotMergeableNow is the words of each other documented
// mergeStateStatus member, which GHES's synchronous merge is never sent on.
var githubNotMergeableNow = map[string]string{
	nameUnknown:   "GitHub is still working out whether this can merge; try again",
	memberBlocked: "the branch's rules block this merge, and the library never merges past them",
	memberBehind:  "this pull request is behind its base branch",
	"dirty":       "this pull request conflicts with its base branch",
	memberDraft:   "this pull request is a draft",
}

const (
	githubVarNumber     = "number"
	githubMergeAsyncRow = "PUT /repos/{owner}/{repo}/pulls/{number}/merge-async"
	githubMergeRow      = "PUT /repos/{owner}/{repo}/pulls/{number}/merge"
	githubMergeFunc     = "github/merge.Merge"
	githubTicketPrefix  = "mt1."
	githubTicketOwn     = "own"
	githubTicketAdopted = "adopted"
)

// The exchanges a merge's refusal arrives on: its read, or its REST write.
var (
	githubReadEx  = transport.Document(http.MethodPost)
	githubWriteEx = transport.REST(http.MethodPut)
)

// githubTarget is what a merge's read found.
type githubTarget struct {
	answer *transport.Response
	repo   *githubwire.DocTargetRepo
	pull   *githubwire.DocTargetPull
}

func (c *githubClient) mergePR(ctx context.Context, repo RepoRef, pr PRRef, req *MergeRequest) (MergeOutcome, error) {
	const op = "MergePR"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return MergeOutcome{}, err
	}
	if req.Strategy != "" && !slices.Contains(githubMergeMethods, req.Strategy) {
		return MergeOutcome{}, localError(CodeStrategyNotAllowed, "the strategy is not one of GitHub's merge methods: merge, squash, rebase")
	}
	if err := refuseMergeInputs(req, mergeInputs{authorEmail: true}, SupportUnknown); err != nil {
		return MergeOutcome{}, err
	}
	t, err := c.mergeTarget(ctx, op, repo, pr, req.RepoForgeID)
	if err != nil {
		return MergeOutcome{}, err
	}
	if done, ok := c.targetVerdict(ctx, op, &t, req.HeadSHA, req.BaseRef, githubMergeFunc); ok {
		return done, nil
	}
	method, refused := c.mergeMethod(ctx, op, &t, req)
	if refused != nil {
		return *refused, nil
	}
	now := slices.Contains(githubMergeableNow, transport.FoldASCII(t.pull.MergeStateStatus))
	switch {
	case req.AutoMerge && !now:
		return c.arm(ctx, op, &t, req, method)
	case req.CommitAuthorEmail != "":
		return c.refusedMerge(ctx, op, githubReadEx, t.answer, CodeRequestInvalid, codes.KindUnknown,
			"this pull request can merge now, which GitHub merges rather than arms, and its merge takes no commit author email"), nil
	case c.dotcom:
		return c.mergeAsync(ctx, op, repo, pr, req, method, t.repo.DatabaseID)
	}
	if words, known := githubNotMergeableNow[transport.FoldASCII(t.pull.MergeStateStatus)]; !now {
		if !known {
			return MergeOutcome{}, c.core.Fail(ctx, op, transport.Document(http.MethodPost), t.answer, "", codes.KindUpstream,
				"the pull request answered a merge state outside GitHub's documented set")
		}
		fe := c.core.Fail(ctx, op, githubReadEx, t.answer, CodeNotMergeable, codes.KindNotMergeable, words)
		fe.Retryable = transport.FoldASCII(t.pull.MergeStateStatus) == nameUnknown
		return MergeOutcome{State: MergeRefused, Refusal: errorOf(fe, nil)}, nil
	}
	return c.mergeSync(ctx, op, repo, pr, req, method)
}

// mergeTarget reads what the merge decides on, a repository at the address
// holding another id than the confirmed one answered moved with nothing
// written.
func (c *githubClient) mergeTarget(ctx context.Context, op string, repo RepoRef, pr PRRef, forgeID int64) (githubTarget, error) {
	owner, name, _ := strings.Cut(repo.Selector, "/")
	doc := c.edition(githubwire.MergeTarget, githubwire.MergeTargetEnterprise)
	var payload githubwire.DocTargetPayload
	result, err := c.execute(ctx, op, doc, map[string]any{githubVarOwner: owner, paramName: name, githubVarNumber: pr.Number}, &payload)
	if err != nil {
		return githubTarget{}, err
	}
	ex, r := transport.Document(http.MethodPost), payload.Repository
	switch {
	case result.Partial && !githubwire.OnlyAbsent(result.Errors, githubPullPath...):
		return githubTarget{}, c.refuseDocument(ctx, op, doc, result.Answer, result.Errors)
	case r == nil:
		return githubTarget{}, c.core.Fail(ctx, op, ex, result.Answer, CodeRepoOrPRNotVisible, codes.KindNotFound,
			"the instance resolves no repository of this name the credential can read")
	case r.NameWithOwner == "" || r.DatabaseID <= 0:
		return githubTarget{}, c.core.Fail(ctx, op, ex, result.Answer, CodeValidation, codes.KindUpstream,
			"the "+doc.Name+" document answered a repository without its name or its id")
	case r.DatabaseID != forgeID:
		fe := c.core.Fail(ctx, op, ex, result.Answer, CodeRepoRefStale, codes.KindMoved,
			"the repository at this address is not the one you confirmed: it moved, and another took its place")
		return githubTarget{}, movedError(fe, forgeID, nil)
	case !transport.EqualASCIIFold(r.NameWithOwner, repo.Selector):
		fe := c.core.Fail(ctx, op, ex, result.Answer, CodeRepoRefStale, codes.KindMoved,
			"the repository answered under another name, which on this product is a rename or a transfer; re-point the reference that was stored")
		return githubTarget{}, movedError(fe, r.DatabaseID, c.newHomeOf(ctx, op, r.DatabaseID))
	case r.Pull == nil:
		return githubTarget{}, c.core.Fail(ctx, op, ex, result.Answer, CodePRNotFound, codes.KindNotFound,
			"the repository resolved and holds no pull request of that number")
	case r.Pull.ID == "" || r.Pull.HeadRefOID == "":
		return githubTarget{}, c.core.Fail(ctx, op, ex, result.Answer, CodeValidation, codes.KindUpstream,
			"the "+doc.Name+" document answered a pull request without its node id or its head")
	}
	return githubTarget{answer: result.Answer, repo: r, pull: r.Pull}, nil
}

// targetVerdict is the outcome the read alone gives, in the order the
// facts outrank each other, ok false where the merge goes on: merged since,
// closed, stacked, queued, a head pushed since, a retarget. via names the
// extension function a stack or a queue merges through.
func (c *githubClient) targetVerdict(ctx context.Context, op string, t *githubTarget, head, base, via string) (MergeOutcome, bool) {
	switch transport.FoldASCII(t.pull.State) {
	case memberMerged:
		return MergeOutcome{State: MergeMerged}, true
	case stateClosedName:
		return c.refusedMerge(ctx, op, githubReadEx, t.answer, CodeNotMergeable, codes.KindNotMergeable, "this pull request is closed"), true
	}
	code, kind, words := githubTargetFact(t, head, base, via, githubStaleMerge)
	if code == "" {
		return MergeOutcome{}, false
	}
	return c.refusedMerge(ctx, op, githubReadEx, t.answer, code, kind, words), true
}

// The words a moved head is refused with, by the write it stops.
const (
	githubStaleMerge  = "this pull request's head moved since you confirmed it; read it again"
	githubStaleCancel = "this pull request was pushed to since you looked; its auto-merge may have been set again on the new head: check it again"
)

// githubTargetFact is the refusal an open pull request's read gives a write
// on it before any write, empty where none: a stack, a merge queue (both
// whatever the head), a head other than head, a base other than base.
func githubTargetFact(t *githubTarget, head, base, via, stale string) (code string, kind codes.Kind, words string) {
	p := t.pull
	switch direct, refusal := githubDirect(p.MergeQueue, p.StackEntry != nil); {
	case direct == SupportNo && refusal == CodeStackRequired:
		return refusal, codes.KindNotMergeable, "this pull request sits in a stack, whose merge takes the open pull requests below it; use " + via
	case direct == SupportNo:
		return refusal, codes.KindNotMergeable, "a merge queue decides this pull request's merge; use " + via
	case !transport.EqualASCIIFold(p.HeadRefOID, head):
		return CodeStaleHead, codes.KindConflict, stale
	case p.BaseRefName != base:
		return CodeMergeTargetChanged, codes.KindConflict, "this pull request now merges into " + t.answer.Quote(p.BaseRefName).String() + ", not the branch you confirmed; check it again"
	}
	return "", codes.KindUnknown, ""
}

// mergeMethod is the method the merge sends: the strategy named, the one
// allowed method an intent leaves, or a refusal before any write. GitHub
// configures no default method and its routes default an omitted one to
// merge whatever the repository allows
// (https://docs.github.com/en/graphql/reference/input-objects#mergepullrequestinput),
// so the default intent sends the one the repository allows.
func (c *githubClient) mergeMethod(ctx context.Context, op string, t *githubTarget, req *MergeRequest) (string, *MergeOutcome) {
	r := t.repo
	allowed := map[string]bool{memberMerge: r.MergeAllowed, memberSquash: r.SquashAllowed, memberRebase: r.RebaseAllowed}
	var names []string
	for _, m := range githubMergeMethods {
		if allowed[m] {
			names = append(names, m)
		}
	}
	switch {
	case req.Strategy != "":
		return req.Strategy, nil
	case req.Intent == IntentSquash && r.SquashAllowed:
		return memberSquash, nil
	case req.Intent == IntentNoSquash && r.MergeAllowed:
		return memberMerge, nil
	case req.Intent == IntentNoSquash && r.RebaseAllowed:
		return memberRebase, nil
	case req.Intent != IntentDefault:
		out := c.refusedMerge(ctx, op, githubReadEx, t.answer, CodeStrategyNotAllowed, codes.KindNotMergeable,
			"the repository allows no merge method for intent "+req.Intent.String()+"; it allows "+methodList(names))
		return "", &out
	case len(names) == 1:
		return names[0], nil
	}
	out := c.refusedMerge(ctx, op, githubReadEx, t.answer, CodeStrategyRequired, codes.KindNotMergeable,
		"the repository allows "+methodList(names)+" and configures no default among them, so a merge at the default intent names its strategy")
	return "", &out
}

// methodList is names joined for a message, "no merge method" for none.
func methodList(names []string) string {
	if len(names) == 0 {
		return "no merge method"
	}
	return strings.Join(names, ", ")
}

// refusedMerge is a merge refused with code before any write, or by the
// forge's answer that nothing merged.
func (c *githubClient) refusedMerge(ctx context.Context, op string, ex transport.Exchange, answer *transport.Response, code string, kind codes.Kind, message string) MergeOutcome {
	fe := c.core.Fail(ctx, op, ex, answer, code, kind, message)
	fe.Retryable = code == CodeMergePending
	return MergeOutcome{State: MergeRefused, Refusal: errorOf(fe, nil)}
}

// writeFailure is a merge write's failure: one that may have taken effect,
// a status of 500 or more among them since a handler can fail after its
// effect, is the unknown outcome the caller reconciles by reading; any
// other is the call's error.
func writeFailure(err error) (MergeOutcome, error) {
	fe, ok := errors.AsType[*transport.Failure](err)
	switch {
	case ok && fe.Status >= http.StatusInternalServerError && fe.Kind != codes.KindRateLimited:
		fe.Code, fe.Kind, fe.Retryable = CodeOutcomeUnknown, codes.KindTransient, false
		return MergeOutcome{Refusal: errorOf(fe, nil)}, nil
	case ok && fe.Code == CodeOutcomeUnknown:
		return MergeOutcome{Refusal: errorOf(fe, nil)}, nil
	}
	return MergeOutcome{}, err
}

// unreadOutcome is a write's answer that arrived and could not be read:
// the status, its figures and why carried on [CodeOutcomeUnknown].
func (c *githubClient) unreadOutcome(ctx context.Context, op string, resp *transport.Response, why string) *Error {
	fe := c.core.Fail(ctx, op, transport.REST(http.MethodPut), resp, CodeOutcomeUnknown, codes.KindTransient, why)
	fe.Retryable = false
	return errorOf(fe, nil)
}

// arm sets the pull request's auto-merge, pinned to the head the read
// found, by its node id, so it addresses the confirmed repository's pull
// request whatever its path.
func (c *githubClient) arm(ctx context.Context, op string, t *githubTarget, req *MergeRequest, method string) (MergeOutcome, error) {
	vars := map[string]any{
		"id": t.pull.ID, "head": t.pull.HeadRefOID, "method": strings.ToUpper(method),
		"headline": nullable(req.CommitTitle), "body": nullable(req.CommitMessage), "email": nullable(req.CommitAuthorEmail),
	}
	var payload githubwire.DocArmPayload
	result, err := c.execute(ctx, op, githubwire.EnableAutoMerge, vars, &payload)
	fe, failed := errors.AsType[*transport.Failure](err)
	switch {
	case failed && fe.Kind == codes.KindUpstream && fe.Code == "" && fe.Status < http.StatusInternalServerError:
		fe.Code, fe.Kind = CodeNotMergeable, codes.KindNotMergeable
		return MergeOutcome{State: MergeRefused, Refusal: errorOf(fe, nil)}, nil
	case err != nil:
		return writeFailure(err)
	case result.Partial:
		c.countEnvelope(result.Answer, result.Errors)
		return MergeOutcome{Refusal: c.unreadDocument(ctx, op, result.Answer, "the arm answered its data beside errors, so whether it took effect is not known")}, nil
	case payload.Enable == nil || payload.Enable.PullRequest == nil || payload.Enable.PullRequest.AutoMergeRequest == nil:
		return MergeOutcome{Refusal: c.unreadDocument(ctx, op, result.Answer, "the arm answered no auto-merge request on the pull request")}, nil
	}
	return MergeOutcome{State: MergeArmed, Attributed: true}, nil
}

// unreadDocument is [githubClient.unreadOutcome] for a mutation's answer.
func (c *githubClient) unreadDocument(ctx context.Context, op string, resp *transport.Response, why string) *Error {
	fe := c.core.Fail(ctx, op, transport.Document(http.MethodPost), resp, CodeOutcomeUnknown, codes.KindTransient, why)
	fe.Retryable = false
	return errorOf(fe, nil)
}

// nullable is s, or nil for the empty string, which a document variable
// sends as null so the forge applies its own.
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// mergeAsync sends github.com's merge with merge_action default and
// bypass_rules false, so GitHub routes it against the branch's live
// configuration and declines any bypass this account is allowed, and maps
// its answer totally.
func (c *githubClient) mergeAsync(ctx context.Context, op string, repo RepoRef, pr PRRef, req *MergeRequest, method string, forgeID int64) (MergeOutcome, error) {
	body := struct {
		SHA           string `json:"sha"`
		MergeMethod   string `json:"merge_method"`
		MergeAction   string `json:"merge_action"`
		CommitTitle   string `json:"commit_title,omitempty"`
		CommitMessage string `json:"commit_message,omitempty"`
		BypassRules   bool   `json:"bypass_rules"`
	}{req.HeadSHA, method, memberDefault, req.CommitTitle, req.CommitMessage, false}
	sent := &transport.Request{
		Op: op, Method: http.MethodPut, Path: githubRepoRoute(repo, githubPullRoute(pr)+"/merge-async"), Body: body,
		Answers: []int{http.StatusOK, http.StatusAccepted, http.StatusBadRequest, http.StatusConflict, http.StatusUnprocessableEntity},
	}
	return c.asyncExchange(ctx, op, githubMergeAsyncRow, sent, &githubAsyncSent{
		head: req.HeadSHA, method: method, action: memberDefault, bound: githubBinding{forgeID: forgeID, pr: pr},
	})
}

// githubAsyncSent is what one merge-async request asked, which a 409's
// pending request is compared with, and what its ticket is bound to.
type githubAsyncSent struct {
	head   string
	method string // empty where the request sent none
	action string
	bound  githubBinding
}

// asyncExchange sends req, a merge-async write declared as row, and maps
// its answer totally.
func (c *githubClient) asyncExchange(ctx context.Context, op, row string, req *transport.Request, sent *githubAsyncSent) (MergeOutcome, error) {
	resp, err := c.send(ctx, row, req)
	fe, failed := errors.AsType[*transport.Failure](err)
	switch {
	case failed && fe.Code == CodeOutcomeUnknown && fe.Status == http.StatusAccepted:
		return MergeOutcome{State: MergeAccepted, Attributed: true, Followup: errorOf(fe, nil)}, nil
	case err != nil:
		return writeFailure(err)
	}
	var answer githubwire.AsyncResult
	if err := transport.Decode(&req.Row, resp.Body, &answer); err != nil {
		if resp.Status == http.StatusAccepted {
			return MergeOutcome{State: MergeAccepted, Attributed: true, Followup: c.unreadOutcome(ctx, op, resp, "the accepted merge's answer could not be read, so its result has no handle")}, nil
		}
		return MergeOutcome{Refusal: c.unreadOutcome(ctx, op, resp, "the merge's answer could not be read")}, nil
	}
	return c.asyncOutcome(ctx, op, resp, &answer, sent)
}

// asyncOutcome maps merge-async's answer by its status and body, a pair
// outside the documented answers the unknown outcome.
func (c *githubClient) asyncOutcome(ctx context.Context, op string, resp *transport.Response, a *githubwire.AsyncResult, sent *githubAsyncSent) (MergeOutcome, error) {
	d := a.Details
	if d == nil {
		d = &githubwire.AsyncDetails{}
	}
	said := resp.Quote(d.Message).String()
	switch {
	case resp.Status == http.StatusAccepted && a.Status == "pending":
		ticket, ok := c.mintTicket(sent.bound, githubTicketOwn, d.UUID)
		if !ok {
			return MergeOutcome{State: MergeAccepted, Attributed: true, Followup: c.unreadOutcome(ctx, op, resp, "the accepted merge's answer names no readable handle")}, nil
		}
		return MergeOutcome{State: MergeAccepted, Ticket: ticket, Attributed: true}, nil
	case resp.Status == http.StatusOK && a.Status == memberMerged:
		return MergeOutcome{State: MergeMerged}, nil
	case resp.Status == http.StatusOK && a.Status == "enqueued":
		return MergeOutcome{State: MergeRouted}, nil
	case resp.Status == http.StatusConflict:
		return c.asyncConflict(ctx, op, resp, d, sent)
	case resp.Status == http.StatusBadRequest:
		return c.refusedMerge(ctx, op, githubWriteEx, resp, CodeNotMergeable, codes.KindNotMergeable, "GitHub refused the merge: "+said), nil
	case resp.Status == http.StatusUnprocessableEntity:
		return c.refusedMerge(ctx, op, githubWriteEx, resp, CodeValidation, codes.KindUpstream, "GitHub refused the merge: "+said), nil
	}
	return MergeOutcome{Refusal: c.unreadOutcome(ctx, op, resp, "the merge answered "+strconv.Itoa(resp.Status)+" with status "+resp.Quote(a.Status).String()+", outside its documented answers")}, nil
}

// asyncConflict maps merge-async's 409, which names the merge already
// pending on the pull request: one with this call's head and options is
// adopted, another client's is refused, and one naming no handle is
// upstream's.
func (c *githubClient) asyncConflict(ctx context.Context, op string, resp *transport.Response, d *githubwire.AsyncDetails, sent *githubAsyncSent) (MergeOutcome, error) {
	switch {
	case d.UUID == "":
		return MergeOutcome{}, c.core.Fail(ctx, op, githubWriteEx, resp, "", codes.KindUpstream, "the merge route answered 409 naming no pending merge")
	case !transport.EqualASCIIFold(d.ExpectedHeadSHA, sent.head):
		return c.refusedMerge(ctx, op, githubWriteEx, resp, CodeMergePending, codes.KindConflict,
			"another request to merge this pull request is pending at head "+resp.Quote(d.ExpectedHeadSHA).String()), nil
	case d.MergeAction != sent.action || (sent.method != "" && d.MergeMethod != sent.method) || (d.BypassRules != nil && *d.BypassRules):
		return c.refusedMerge(ctx, op, githubWriteEx, resp, CodeMergePending, codes.KindConflict,
			"another request to merge this pull request is pending with merge_action "+resp.Quote(d.MergeAction).String()+
				", merge_method "+resp.Quote(d.MergeMethod).String()+" and bypass_rules "+strconv.FormatBool(d.BypassRules != nil && *d.BypassRules)), nil
	default:
		ticket, ok := c.mintTicket(sent.bound, githubTicketAdopted, d.UUID)
		if !ok {
			return MergeOutcome{Refusal: c.unreadOutcome(ctx, op, resp, "the pending merge's answer names no readable handle")}, nil
		}
		return MergeOutcome{State: MergeAccepted, Ticket: ticket}, nil
	}
}

// githubBinding is what a ticket is bound to beside the connection: the
// repository's forge id and the pull request.
type githubBinding struct {
	forgeID int64
	pr      PRRef
}

// githubTicket is a ticket's contents.
type githubTicket struct {
	at         time.Time
	provenance string
	uuid       string
	bound      githubBinding
}

// ticketCall is the call a ticket's digest names: this connection, bound's
// repository id and pull request.
func (c *githubClient) ticketCall(bound githubBinding) transport.PageCall {
	return c.core.PageCall(transport.CallName{Op: "MergeTicket", Scope: strconv.FormatInt(bound.forgeID, 10) + "#" + strconv.Itoa(bound.pr.Number)}, &transport.ListSettings{})
}

// mintTicket is the ticket for a pending merge's handle, bound to this
// connection and bound and stamped now, ok false for a handle that is not
// a UUID, which the result route's path carries.
func (c *githubClient) mintTicket(bound githubBinding, provenance, uuid string) (MergeTicket, bool) {
	if uuid == "" || len(uuid) > 64 || strings.Trim(uuid, "0123456789abcdefABCDEF-") != "" {
		return "", false
	}
	at := strconv.FormatInt(c.now().Unix(), 10)
	id := strconv.FormatInt(bound.forgeID, 10)
	return MergeTicket(c.ticketCall(bound).MintPosition(githubTicketPrefix, provenance, at, uuid, id)), true
}

// readTicket is t's contents, refused [CodeCursorInvalid] where this
// connection did not mint it for pr.
func (c *githubClient) readTicket(pr PRRef, t MergeTicket) (githubTicket, error) {
	invalid := localError(CodeCursorInvalid, "the ticket was not minted by this connection for this pull request")
	parts := strings.Split(string(t), ".")
	if len(parts) != 6 || parts[0]+"." != githubTicketPrefix {
		return githubTicket{}, invalid
	}
	forgeID, err := strconv.ParseInt(parts[4], 10, 64)
	if err != nil || forgeID <= 0 {
		return githubTicket{}, invalid
	}
	bound := githubBinding{forgeID: forgeID, pr: pr}
	fields, err := c.ticketCall(bound).ResumePosition(transport.Cursor(t), githubTicketPrefix, 4)
	if err != nil {
		return githubTicket{}, invalid
	}
	at, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil || (fields[0] != githubTicketOwn && fields[0] != githubTicketAdopted) {
		return githubTicket{}, invalid
	}
	return githubTicket{at: time.Unix(at, 0), provenance: fields[0], uuid: fields[2], bound: bound}, nil
}

// mergeSync is GHES's synchronous merge, its only merge route, sent only on
// a pull request GitHub reports mergeable now.
func (c *githubClient) mergeSync(ctx context.Context, op string, repo RepoRef, pr PRRef, req *MergeRequest, method string) (MergeOutcome, error) {
	body := struct {
		SHA           string `json:"sha"`
		MergeMethod   string `json:"merge_method"`
		CommitTitle   string `json:"commit_title,omitempty"`
		CommitMessage string `json:"commit_message,omitempty"`
	}{req.HeadSHA, method, req.CommitTitle, req.CommitMessage}
	sent := &transport.Request{
		Op: op, Method: http.MethodPut, Path: githubRepoRoute(repo, githubPullRoute(pr)+"/merge"), Body: body,
		Answers: []int{http.StatusMethodNotAllowed, http.StatusConflict, http.StatusUnprocessableEntity},
	}
	resp, err := c.send(ctx, githubMergeRow, sent)
	if err != nil {
		return writeFailure(err)
	}
	var answer struct {
		Message string `json:"message"`
		Merged  bool   `json:"merged"`
	}
	if err := transport.Decode(&sent.Row, resp.Body, &answer); err != nil {
		return MergeOutcome{Refusal: c.unreadOutcome(ctx, op, resp, "the merge's answer could not be read")}, nil
	}
	said := resp.Quote(answer.Message).String()
	switch resp.Status {
	case http.StatusOK:
		if !answer.Merged {
			return MergeOutcome{Refusal: c.unreadOutcome(ctx, op, resp, "the merge answered 200 and not merged")}, nil
		}
		return MergeOutcome{State: MergeMerged, Attributed: true}, nil
	case http.StatusMethodNotAllowed:
		return c.refusedMerge(ctx, op, githubWriteEx, resp, CodeNotMergeable, codes.KindNotMergeable, "GitHub refused the merge: "+said), nil
	case http.StatusConflict:
		return c.refusedMerge(ctx, op, githubWriteEx, resp, CodeStaleHead, codes.KindConflict, "this pull request's head moved since you confirmed it: "+said), nil
	case http.StatusUnprocessableEntity:
		return c.refusedMerge(ctx, op, githubWriteEx, resp, CodeValidation, codes.KindUpstream, "GitHub refused the merge: "+said), nil
	}
	return MergeOutcome{Refusal: c.unreadOutcome(ctx, op, resp, "the merge answered "+strconv.Itoa(resp.Status)+", outside its documented answers")}, nil
}
