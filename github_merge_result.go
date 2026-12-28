package forgeapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/githubwire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// githubTicketRetention is how long GitHub keeps a background merge's
// result after its most recent update
// (https://docs.github.com/en/rest/pulls/pulls?apiVersion=2026-03-10#get-the-result-of-an-asynchronous-merge).
const githubTicketRetention = 24 * time.Hour

const (
	githubResultRow       = "GET /repos/{owner}/{repo}/pulls/{number}/merge-async/{uuid}"
	githubCancelFunc      = "github/merge.CancelAutoMerge"
	githubResultEnqueued  = "enqueued"
	githubResultPending   = "pending"
	githubResultFailed    = "failed"
	githubPRStateDocument = "pull request state (document)"
)

func (c *githubClient) mergeResult(ctx context.Context, repo RepoRef, pr PRRef, t MergeTicket) (MergeOutcome, error) {
	const op = "MergeResult"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return MergeOutcome{}, err
	}
	if t == "" {
		return MergeOutcome{}, localError(CodeRequestInvalid, "an empty ticket names no background merge; reconcile by MergeStatus")
	}
	if !c.dotcom {
		return MergeOutcome{}, localError(CodeCursorInvalid, "only github.com runs a merge in the background, so this connection mints no ticket")
	}
	tk, err := c.readTicket(pr, t)
	if err != nil {
		return MergeOutcome{}, err
	}
	sent := &transport.Request{
		Op: op, Method: http.MethodGet, Path: githubRepoRoute(repo, githubPullRoute(pr)+"/merge-async/"+tk.uuid),
		Answers: []int{http.StatusNotFound},
	}
	return c.resultExchange(ctx, op, githubResultRow, sent, &tk, t, func(ctx context.Context) (PRState, error) {
		st, err := c.mergeState(ctx, op, repo, pr, tk.bound.forgeID)
		return st.State, err
	})
}

// resultExchange sends req, the result read of ticket t declared as row,
// and maps its answer: where the answer rests on the pull request's state,
// follow reads it, comparing the ticket's repository id.
func (c *githubClient) resultExchange(ctx context.Context, op, row string, req *transport.Request, tk *githubTicket, t MergeTicket, follow func(context.Context) (PRState, error)) (MergeOutcome, error) {
	own := tk.provenance == githubTicketOwn
	resp, err := c.send(ctx, row, req)
	if err != nil {
		return MergeOutcome{}, err
	}
	if resp.Status == http.StatusNotFound {
		return c.resultNotFound(ctx, op, tk, t, resp, follow)
	}
	var answer githubwire.AsyncResult
	if err := transport.Decode(&req.Row, resp.Body, &answer); err != nil {
		return MergeOutcome{}, c.core.FailDecode(ctx, op, transport.REST(http.MethodGet), resp, err)
	}
	switch answer.Status {
	case githubResultPending:
		minted, _ := c.mintTicket(tk.bound, tk.provenance, tk.uuid)
		return MergeOutcome{State: MergeAccepted, Ticket: minted, Attributed: own}, nil
	case memberMerged:
		return MergeOutcome{State: MergeMerged, Attributed: own}, nil
	case githubResultFailed:
		said := ""
		if answer.Details != nil {
			said = resp.Quote(answer.Details.Message).String()
		}
		return c.refusedMerge(ctx, op, transport.REST(http.MethodGet), resp, CodeMergeRefused, codes.KindNotMergeable, "GitHub refused the merge when it ran: "+said), nil
	case githubResultEnqueued:
		state, err := follow(ctx)
		switch {
		case err != nil:
			return MergeOutcome{}, err
		case state == PRStateMerged:
			return MergeOutcome{State: MergeMerged, Observed: state}, nil
		}
		return MergeOutcome{State: MergeRouted, Attributed: own, Observed: state}, nil
	}
	return MergeOutcome{}, c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, "", codes.KindUpstream,
		"the merge result answered a status outside its documented set: "+resp.Quote(answer.Status).String())
}

// resultNotFound is a 404 on the result route, which GitHub answers for an
// expired result and for one the credential cannot see alike: the pull
// request's state, read by follow, decides, and the ticket's age past the
// later of its acceptance and its last pending answer.
func (c *githubClient) resultNotFound(ctx context.Context, op string, tk *githubTicket, t MergeTicket, resp *transport.Response, follow func(context.Context) (PRState, error)) (MergeOutcome, error) {
	state, err := follow(ctx)
	switch {
	case err != nil:
		return MergeOutcome{}, err
	case state == PRStateMerged:
		return MergeOutcome{State: MergeMerged, Observed: state}, nil
	}
	ex := transport.REST(http.MethodGet)
	if c.now().Sub(tk.at) > githubTicketRetention {
		fe := c.core.Fail(ctx, op, ex, resp, CodeTicketExpired, codes.KindNotFound,
			"GitHub no longer holds this merge's result, past the 24 hours it keeps one; the pull request is shown as it is")
		return MergeOutcome{Refusal: errorOf(fe, nil), Observed: state}, nil
	}
	fe := c.core.Fail(ctx, op, ex, resp, CodeTicketNotVisible, codes.KindNotFound,
		"GitHub did not show this merge's result, which it still keeps; the credential may have lost sight of it, so keep the ticket")
	fe.Retryable = true
	return MergeOutcome{State: MergeAccepted, Ticket: t, Attributed: tk.provenance == githubTicketOwn, Followup: errorOf(fe, nil), Observed: state}, nil
}

func (c *githubClient) mergeStatus(ctx context.Context, repo RepoRef, pr PRRef, forgeID int64) (MergeStatus, error) {
	const op = "MergeStatus"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return MergeStatus{}, err
	}
	return c.mergeState(ctx, op, repo, pr, forgeID)
}

// mergeState reads pr's merge state, another repository at the address
// than forgeID answered moved with no state.
func (c *githubClient) mergeState(ctx context.Context, op string, repo RepoRef, pr PRRef, forgeID int64) (MergeStatus, error) {
	owner, name, _ := strings.Cut(repo.Selector, "/")
	var payload githubwire.DocStatePayload
	result, err := c.execute(ctx, op, githubwire.MergeState, map[string]any{githubVarOwner: owner, paramName: name, githubVarNumber: pr.Number}, &payload)
	if err != nil {
		return MergeStatus{}, err
	}
	ex, r := transport.Document(http.MethodPost), payload.Repository
	switch {
	case result.Partial && !githubwire.OnlyAbsent(result.Errors, githubPullPath...):
		return MergeStatus{}, c.refuseDocument(ctx, op, githubwire.MergeState, result.Answer, result.Errors)
	case r == nil:
		return MergeStatus{}, c.core.Fail(ctx, op, ex, result.Answer, CodeRepoOrPRNotVisible, codes.KindNotFound,
			"the instance resolves no repository of this name the credential can read")
	case r.DatabaseID != forgeID:
		fe := c.core.Fail(ctx, op, ex, result.Answer, CodeRepoRefStale, codes.KindMoved,
			"the repository at this address is not the one you confirmed: it moved, and another took its place")
		return MergeStatus{}, movedError(fe, forgeID, nil)
	case r.Pull == nil:
		return MergeStatus{}, c.core.Fail(ctx, op, ex, result.Answer, CodePRNotFound, codes.KindNotFound,
			"the repository resolved and holds no pull request of that number")
	}
	p := r.Pull
	out := MergeStatus{
		State: githubMapped(c, githubPRStateDocument, p.State, githubPRStates), WebURL: p.URL,
		AutoMergeArmed: githubSupportOf(p.AutoMerge != nil),
	}
	if p.MergeCommit != nil {
		out.MergeCommit = p.MergeCommit.OID
	}
	if p.MergedBy != nil {
		out.MergedBy = p.MergedBy.Login
		out.MergedByKind = githubMapped(c, "merged by type (document)", p.MergedBy.Typename, githubAccountKinds)
	}
	if a := p.AutoMerge; a != nil {
		out.AutoMerge = &AutoMergeRequest{
			EnabledAt: timeOf(a.EnabledAt), Method: transport.FoldASCII(a.Method),
			CommitTitle: valueOf(a.Headline), CommitMessage: valueOf(a.Body), CommitAuthorEmail: valueOf(a.Email),
		}
		if a.EnabledBy != nil {
			out.AutoMerge.EnabledBy = a.EnabledBy.Login
		}
	}
	if !transport.EqualASCIIFold(r.NameWithOwner, repo.Selector) {
		out.Moved = &Move{ForgeID: r.DatabaseID, To: c.newHomeOf(ctx, op, r.DatabaseID)}
	}
	return out, nil
}

// valueOf is *s, empty for nil.
func valueOf(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (c *githubClient) cancelAutoMerge(ctx context.Context, repo RepoRef, pr PRRef, req *CancelRequest) error {
	const op = "CancelAutoMerge"
	ctx = call(ctx, c.core, op, op)
	if err := githubCheckRepo(repo); err != nil {
		return err
	}
	t, err := c.mergeTarget(ctx, op, repo, pr, req.RepoForgeID)
	if err != nil {
		return err
	}
	if s := transport.FoldASCII(t.pull.State); s == memberMerged || s == stateClosedName {
		return nil
	}
	if code, kind, words := githubTargetFact(&t, req.HeadSHA, req.BaseRef, githubCancelFunc, githubStaleCancel); code != "" {
		return c.core.Fail(ctx, op, githubReadEx, t.answer, code, kind, words)
	}
	if t.pull.AutoMerge == nil {
		return nil
	}
	var payload githubwire.DocMutationPayload
	result, err := c.execute(ctx, op, githubwire.DisableAutoMerge, map[string]any{"id": t.pull.ID}, &payload)
	if err != nil {
		if out, failed := writeFailure(err); failed == nil {
			return out.Refusal
		}
		return err
	}
	if result.Partial {
		c.countEnvelope(result.Answer, result.Errors)
		return c.unreadDocument(ctx, op, result.Answer, "the cancel answered its data beside errors, so whether it took effect is not known")
	}
	return nil
}
