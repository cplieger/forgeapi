package forgeapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/giteawire"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// giteaMergeStyles is the merge form's Do set (services/forms/repo_form.go:524-535
// at v1.27.3, the same set at Forgejo v17.0.3).
var giteaMergeStyles = []string{memberMerge, memberRebase, "rebase-merge", memberSquash, "fast-forward-only", giteaManualStyle}

const (
	giteaManualStyle = "manually-merged"
	giteaMergeRow    = "POST /repos/{owner}/{repo}/pulls/{index}/merge"
	giteaCancelRow   = "DELETE /repos/{owner}/{repo}/pulls/{index}/merge"
	giteaPullReadRow = "GET /repos/{owner}/{repo}/pulls/{index}"
)

// giteaWaitingReason is the merge form's 405 message where only the
// required status checks stand between the pull request and its merge,
// which a scheduled merge waits out. Gitea writes the wrapped reason alone
// (services/pull/merge.go:598, modules/util/error.go:35-37,
// routers/api/v1/repo/pull.go:974 at v1.27.3); Forgejo writes it inside
// its ErrNotAllowedToMerge (models/error.go:337, services/pull/merge.go at
// v17.0.3).
var giteaWaitingReason = map[Product]string{
	ProductGitea:   "Not all required status checks successful",
	ProductForgejo: "not allowed to merge [reason: Not all required status checks successful]",
}

func (c *giteaClient) mergePR(ctx context.Context, repo RepoRef, pr PRRef, req *MergeRequest) (MergeOutcome, error) {
	const op = "MergePR"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return MergeOutcome{}, err
	}
	if req.Strategy != "" && !slices.Contains(giteaMergeStyles, req.Strategy) {
		return MergeOutcome{}, localError(CodeStrategyNotAllowed, "the strategy is not one of this family's merge styles: merge, rebase, rebase-merge, squash, fast-forward-only, manually-merged")
	}
	takes := mergeInputs{deleteBranch: true, manualCommit: req.Strategy == giteaManualStyle}
	if err := refuseMergeInputs(req, takes, SupportNo); err != nil {
		return MergeOutcome{}, err
	}
	if req.Strategy == giteaManualStyle && (req.ManualCommit == "" || req.AutoMerge) {
		return MergeOutcome{}, localError(CodeRequestInvalid, "a manually-merged pull request names its merge commit (ManualCommit) and is never armed")
	}
	addr := &giteaAddress{named: repo}
	record, err := c.mergeRead(ctx, op, addr, pr, req.RepoForgeID)
	if err != nil {
		return MergeOutcome{}, err
	}
	if out, done := c.mergeVerdict(ctx, op, addr, &record, req.HeadSHA, req.BaseRef); done {
		return out, nil
	}
	style, refused, err := c.mergeStyle(ctx, op, addr, req)
	if err != nil || refused != nil {
		return valueOrZero(refused), err
	}
	return c.sendMerge(ctx, op, addr, pr, req, style)
}

// mergeRead reads pr, a repository at the address holding another id than
// forgeID answered moved with nothing written.
func (c *giteaClient) mergeRead(ctx context.Context, op string, addr *giteaAddress, pr PRRef, forgeID int64) (giteawire.Pull, error) {
	var record giteawire.Pull
	if err := c.readAt(ctx, op, giteaPullReadRow, addr, giteaPullPath(pr), nil, &record); err != nil {
		return record, err
	}
	if err := c.movedAt(ctx, op, addr); err != nil {
		return record, err
	}
	if record.Base == nil || record.Head == nil || record.Head.SHA == "" {
		return record, c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeMissingSHA, codes.KindUpstream,
			"the pull request answered no head commit or no base")
	}
	if record.Base.RepoID != forgeID {
		fe := c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeRepoRefStale, codes.KindMoved,
			"the repository at this address is not the one you confirmed: it moved, and another took its place")
		return record, movedError(fe, forgeID, nil)
	}
	return record, nil
}

// mergeVerdict is the outcome the read alone gives, done false where the
// merge goes on.
func (c *giteaClient) mergeVerdict(ctx context.Context, op string, addr *giteaAddress, r *giteawire.Pull, head, base string) (MergeOutcome, bool) {
	refuse := func(code string, kind codes.Kind, words string) (MergeOutcome, bool) {
		fe := c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, code, kind, words)
		return MergeOutcome{State: MergeRefused, Refusal: errorOf(fe, nil)}, true
	}
	switch {
	case r.Merged:
		return MergeOutcome{State: MergeMerged}, true
	case r.State != stateOpenName:
		return refuse(CodeNotMergeable, codes.KindNotMergeable, "this pull request is closed")
	case !transport.EqualASCIIFold(r.Head.SHA, head):
		return refuse(CodeStaleHead, codes.KindConflict, githubStaleMerge)
	case r.Base.Ref != base:
		return refuse(CodeMergeTargetChanged, codes.KindConflict, "this pull request now merges into "+addr.answer.Quote(r.Base.Ref).String()+", not the branch you confirmed; check it again")
	}
	return MergeOutcome{}, false
}

// mergeStyle is the Do the merge sends: the strategy named, the intent's,
// or at the default intent the repository's default style where it allows
// it, refused [CodeStrategyRequired] where it does not.
func (c *giteaClient) mergeStyle(ctx context.Context, op string, addr *giteaAddress, req *MergeRequest) (string, *MergeOutcome, error) {
	switch {
	case req.Strategy != "":
		return req.Strategy, nil, nil
	case req.Intent == IntentSquash:
		return memberSquash, nil, nil
	case req.Intent == IntentNoSquash:
		return memberMerge, nil, nil
	}
	var r giteawire.Repo
	if err := c.readAt(ctx, op, "GET /repos/{owner}/{repo}", addr, "", nil, &r); err != nil {
		return "", nil, err
	}
	if slices.Contains(giteawire.ExposedStrategies(&r), r.DefaultMergeStyle) && r.DefaultMergeStyle != giteaManualStyle {
		return r.DefaultMergeStyle, nil, nil
	}
	fe := c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeStrategyRequired, codes.KindNotMergeable,
		"the repository names no default merge style it allows, so a merge at the default intent names its strategy")
	return "", &MergeOutcome{State: MergeRefused, Refusal: errorOf(fe, nil)}, nil
}

// valueOrZero is *o, the zero outcome for nil.
func valueOrZero(o *MergeOutcome) MergeOutcome {
	if o == nil {
		return MergeOutcome{}
	}
	return *o
}

// giteaMergeForm is the merge form's body. Title, message and commit id
// carry the form's Go field names: Forgejo's form tags none of the three, so
// its JSON binding reads only those (services/forms/repo_form.go:459-470 at
// v17.0.3); Gitea before 1.26 tags none of them either, and from 1.26 its
// UnmarshalJSON reads them beside its snake-case tags
// (services/forms/repo_form.go:524-568 at v1.27.3).
type giteaMergeForm struct {
	Delete   *bool  `json:"delete_branch_after_merge,omitempty"`
	Do       string `json:"Do"`
	Title    string `json:"MergeTitleField,omitempty"`
	Message  string `json:"MergeMessageField,omitempty"`
	Manual   string `json:"MergeCommitID,omitempty"`
	Head     string `json:"head_commit_id"`
	Schedule bool   `json:"merge_when_checks_succeed,omitempty"`
}

// sendMerge sends the merge pinned to the head, never force_merge, and on
// an arm whose merge waits only on its checks, after one more read, the
// schedule.
func (c *giteaClient) sendMerge(ctx context.Context, op string, addr *giteaAddress, pr PRRef, req *MergeRequest, style string) (MergeOutcome, error) {
	form := giteaMergeForm{Do: style, Title: req.CommitTitle, Message: req.CommitMessage, Manual: req.ManualCommit, Head: req.HeadSHA}
	if req.DeleteBranch {
		form.Delete = new(true)
	}
	out, resp, err := c.postMerge(ctx, op, addr, pr, &form)
	if err != nil || !req.AutoMerge || resp == nil || resp.Status != http.StatusMethodNotAllowed || !c.waitingOnChecks(resp) {
		return out, err
	}
	record, err := c.mergeRead(ctx, op, addr, pr, req.RepoForgeID)
	if err != nil {
		return MergeOutcome{}, err
	}
	if again, done := c.mergeVerdict(ctx, op, addr, &record, req.HeadSHA, req.BaseRef); done {
		return again, nil
	}
	form.Schedule = true
	out, _, err = c.postMerge(ctx, op, addr, pr, &form)
	return out, err
}

// waitingOnChecks reports a 405 whose message is the product's waiting
// reason, matched on the body and never the status.
func (c *giteaClient) waitingOnChecks(resp *transport.Response) bool {
	var body struct {
		Message string `json:"message"`
	}
	if transport.Decode(&transport.Row{}, resp.Body, &body) != nil {
		return false
	}
	want, ok := giteaWaitingReason[c.heldCaps().Product]
	return ok && body.Message == want
}

// postMerge sends form and maps its answer; the response is the 405 a
// caller reads for the waiting reason.
func (c *giteaClient) postMerge(ctx context.Context, op string, addr *giteaAddress, pr PRRef, form *giteaMergeForm) (MergeOutcome, *transport.Response, error) {
	sent := &transport.Request{
		Op: op, Method: http.MethodPost, Path: "/repos/" + addr.current().Selector + giteaPullPath(pr) + "/merge", Body: form,
		Answers: []int{http.StatusMethodNotAllowed, http.StatusConflict},
	}
	resp, err := c.send(ctx, giteaMergeRow, sent)
	if err != nil {
		if out, failed := c.cleanupFailure(err, form); failed == nil {
			return out, nil, nil
		}
		out, failed := writeFailure(err)
		return out, nil, failed
	}
	var body struct {
		Message string `json:"message"`
	}
	_ = transport.Decode(&sent.Row, resp.Body, &body)
	said := resp.Quote(body.Message).String()
	ex := transport.REST(http.MethodPost)
	switch {
	case resp.Status == http.StatusCreated && form.Schedule:
		return MergeOutcome{State: MergeArmed, Attributed: true}, resp, nil
	case resp.Status == http.StatusConflict && form.Schedule && giteaAlreadyScheduled(body.Message):
		return MergeOutcome{State: MergeArmed}, resp, nil
	case resp.Status == http.StatusOK:
		return MergeOutcome{State: MergeMerged, Attributed: true}, resp, nil
	case resp.Status == http.StatusConflict && body.Message == "head out of date":
		fe := c.core.Fail(ctx, op, ex, resp, CodeStaleHead, codes.KindConflict, "this pull request's head moved since you confirmed it: "+said)
		return MergeOutcome{State: MergeRefused, Refusal: errorOf(fe, nil)}, resp, nil
	case resp.Status == http.StatusMethodNotAllowed, resp.Status == http.StatusConflict:
		fe := c.core.Fail(ctx, op, ex, resp, CodeNotMergeable, codes.KindNotMergeable, "the forge refused the merge: "+said)
		return MergeOutcome{State: MergeRefused, Refusal: errorOf(fe, nil)}, resp, nil
	}
	fe := c.core.Fail(ctx, op, ex, resp, CodeOutcomeUnknown, codes.KindTransient, "the merge answered "+strconv.Itoa(resp.Status)+", outside its documented answers")
	fe.Retryable = false
	return MergeOutcome{Refusal: errorOf(fe, nil)}, resp, nil
}

// giteaAlreadyScheduled reports the 409 both products answer a schedule
// asked of a pull request a schedule already stands on, matched on its
// exact text, the pull request's row id excepted, so other words fail
// closed (models/pull/automerge.go:42-44 at Gitea v1.27.3 and :43-45 at
// Forgejo v17.0.3).
func giteaAlreadyScheduled(message string) bool {
	rest, prefixed := strings.CutPrefix(message, "pull request is already scheduled to auto merge when checks succeed [pull_id: ")
	id, closed := strings.CutSuffix(rest, "]")
	return prefixed && closed && id != "" && strings.Trim(id, "0123456789") == ""
}

// cleanupFailure is a 403 or 404 to a merge sent with the source branch's
// deletion, which Forgejo answers after its merge where the deletion
// fails and Gitea 1.22 to 1.24 answer for a branch already gone
// (routers/api/v1/repo/pull.go:1022-1077 on Forgejo): the merge may have
// run, so it is the unknown outcome.
func (c *giteaClient) cleanupFailure(err error, form *giteaMergeForm) (MergeOutcome, error) {
	fe, ok := errors.AsType[*transport.Failure](err)
	if !ok || form.Delete == nil || (fe.Status != http.StatusForbidden && fe.Status != http.StatusNotFound) {
		return MergeOutcome{}, err
	}
	fe.Code, fe.Kind, fe.Retryable = CodeOutcomeUnknown, codes.KindTransient, false
	return MergeOutcome{Refusal: errorOf(fe, nil)}, nil
}

func (c *giteaClient) mergeResult(ctx context.Context, _ RepoRef, _ PRRef, _ MergeTicket) (MergeOutcome, error) {
	return MergeOutcome{}, mergeNotServed(ctx, c.core, "MergeResult")
}

func (c *giteaClient) mergeStatus(ctx context.Context, repo RepoRef, pr PRRef, forgeID int64) (MergeStatus, error) {
	const op = "MergeStatus"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return MergeStatus{}, err
	}
	addr := &giteaAddress{named: repo}
	var record giteawire.Pull
	if err := c.readAt(ctx, op, giteaPullReadRow, addr, giteaPullPath(pr), nil, &record); err != nil {
		return MergeStatus{}, err
	}
	moved, err := c.listMoved(ctx, op, addr)
	if err != nil {
		return MergeStatus{}, err
	}
	if record.Base == nil || record.Base.RepoID != forgeID {
		fe := c.core.Fail(ctx, op, transport.REST(http.MethodGet), addr.answer, CodeRepoRefStale, codes.KindMoved,
			"the repository at this address is not the one you confirmed: it moved, and another took its place")
		return MergeStatus{}, movedError(fe, forgeID, nil)
	}
	out := MergeStatus{
		State: memberOf(c.core, "pull request state (rest)", record.State, giteaPRRecordStates), WebURL: record.WebURL,
		AutoMergeArmed: SupportUnknown, Moved: moved,
	}
	if record.Merged {
		out.State, out.MergeCommit = PRStateMerged, valueOf(record.MergeCommitSHA)
		if record.MergedBy != nil {
			out.MergedBy, out.MergedByKind = c.author(record.MergedBy)
		}
	}
	return out, nil
}

// cancelAutoMerge reads the pull request first, as the merge does, then
// sends the cancel; a 404 is followed by one more read, since it answers
// "nothing scheduled", "no such pull request" and a repository replaced
// since the read alike.
func (c *giteaClient) cancelAutoMerge(ctx context.Context, repo RepoRef, pr PRRef, req *CancelRequest) error {
	const op = "CancelAutoMerge"
	ctx = call(ctx, c.core, op, op)
	if err := giteaCheckRepo(repo); err != nil {
		return err
	}
	addr := &giteaAddress{named: repo}
	record, err := c.mergeRead(ctx, op, addr, pr, req.RepoForgeID)
	if err != nil {
		return err
	}
	ex := transport.REST(http.MethodGet)
	switch {
	case record.Merged || record.State != stateOpenName:
		return nil
	case !transport.EqualASCIIFold(record.Head.SHA, req.HeadSHA):
		return c.core.Fail(ctx, op, ex, addr.answer, CodeStaleHead, codes.KindConflict, githubStaleCancel)
	case record.Base.Ref != req.BaseRef:
		return c.core.Fail(ctx, op, ex, addr.answer, CodeMergeTargetChanged, codes.KindConflict,
			"this pull request now merges into "+addr.answer.Quote(record.Base.Ref).String()+", not the branch you confirmed; check it again")
	}
	resp, err := c.send(ctx, giteaCancelRow, &transport.Request{
		Op: op, Method: http.MethodDelete, Path: "/repos/" + addr.current().Selector + giteaPullPath(pr) + "/merge", Answers: []int{http.StatusNotFound},
	})
	switch {
	case err != nil:
		if out, failed := writeFailure(err); failed == nil {
			return out.Refusal
		}
		return err
	case resp.Status == http.StatusNoContent && len(resp.Body) == 0:
		return nil
	case resp.Status == http.StatusNotFound:
		return c.afterCancelNotFound(ctx, op, repo, pr, req.RepoForgeID)
	}
	fe := c.core.Fail(ctx, op, transport.REST(http.MethodDelete), resp, CodeOutcomeUnknown, codes.KindTransient,
		"the cancel answered "+strconv.Itoa(resp.Status)+", not its empty 204, so whether it took effect is not known")
	fe.Retryable = false
	return fe
}

// afterCancelNotFound reads the pull request once more after the cancel's
// 404: the confirmed repository answering means nothing was scheduled, or
// it merged or closed since, which leaves no arm; another or none means
// the repository moved and its arm was not reached.
func (c *giteaClient) afterCancelNotFound(ctx context.Context, op string, repo RepoRef, pr PRRef, forgeID int64) error {
	addr := &giteaAddress{named: repo}
	_, err := c.mergeRead(ctx, op, addr, pr, forgeID)
	if fe, ok := errors.AsType[*transport.Failure](err); ok && fe.Kind == codes.KindNotFound {
		moved := c.core.Fail(ctx, op, transport.REST(http.MethodGet), nil, CodeRepoRefStale, codes.KindMoved,
			"the repository at this address no longer holds the pull request you confirmed, so its auto-merge was not reached")
		return movedError(moved, forgeID, nil)
	}
	return err
}
