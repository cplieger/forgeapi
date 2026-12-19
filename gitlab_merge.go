package forgeapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/gitlabwire"
	"github.com/cplieger/forgeapi/v3/internal/spec"
	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// The versions a GitLab merge's request depends on: the arm's auto_merge,
// the merge-now's execution-time routing and its status gate, and the
// cancel_auto_merge route (doc/api/merge_requests.md at v19.6.3-ee).
const (
	gitlabAutoMergeFloor = "17.11"
	gitlabRoutedFloor    = "19.2"
	gitlabCancelFloor    = "19.5"
)

const (
	gitlabMergeFunc   = "gitlab/merge.Merge"
	gitlabMergeRow    = "PUT /projects/{id}/merge_requests/{iid}/merge"
	gitlabProjectRow  = "GET /projects/{id}"
	gitlabMRRow       = "GET /projects/{id}/merge_requests/{iid}"
	gitlabCarRow      = "GET /projects/{id}/merge_trains/merge_requests/{iid}"
	gitlabCancelRow   = "POST /projects/{id}/merge_requests/{iid}/cancel_auto_merge"
	gitlabCancelOld   = "POST /projects/{id}/merge_requests/{iid}/cancel_merge_when_pipeline_succeeds"
	gitlabTrainCancel = "auto-merge on a project that can run a merge train is cancelled on GitLab's page"
	gitlabStatusMerge = "mergeable"
)

// gitlabEdition is what a write's own version read answered: the version,
// empty on gitlab.com, which runs GitLab's newest release, and whether the
// instance runs Enterprise Edition, nil where the answer names none.
type gitlabEdition struct {
	enterprise *bool
	version    string
	dotcom     bool
}

// atLeast reports the edition's version at floor or past it; gitlab.com
// always is.
func (e gitlabEdition) atLeast(floor string) bool {
	return e.dotcom || spec.VersionAtLeast(e.version, floor)
}

// edition reads the instance's version fresh as op's own preflight, before
// any of op's requests, on a self-managed instance; gitlab.com sends none.
func (c *gitlabClient) edition(ctx context.Context, op string) (gitlabEdition, error) {
	if c.dotcom {
		yes := true
		return gitlabEdition{dotcom: true, enterprise: &yes}, nil
	}
	got, err := c.versions.fresh(ctx, op, func(ctx context.Context) (versionAnswer, error) {
		var meta gitlabwire.RestMetadata
		resp, err := c.readJSON(ctx, op, "GET /metadata", []transport.Part{transport.Literal("/metadata")}, &meta)
		return versionAnswer{resp: resp, raw: meta.Version, shown: resp.Quote(meta.Version).String(), enterprise: meta.Enterprise}, err
	})
	if err != nil {
		return gitlabEdition{}, err
	}
	return gitlabEdition{version: got.raw, enterprise: got.enterprise}, nil
}

// gitlabTarget is what a merge's reads found, both by the confirmed
// project id.
type gitlabTarget struct {
	answer  *transport.Response
	project gitlabwire.RestProject
	mr      gitlabwire.RestMergeTarget
}

// mergeTarget reads the confirmed project and its merge request by the
// project's id, so a project now at the address is never read; a project
// moved since answers moved with its new home.
func (c *gitlabClient) mergeTarget(ctx context.Context, op string, repo RepoRef, pr PRRef, forgeID int64) (gitlabTarget, error) {
	var t gitlabTarget
	t.project.ID = forgeID
	resp, err := c.readJSON(ctx, op, gitlabProjectRow, gitlabProjectParts(&t), &t.project)
	if err != nil {
		return t, err
	}
	if !transport.EqualASCIIFold(t.project.PathWithNamespace, repo.Selector) {
		fe := c.core.Fail(ctx, op, transport.REST(http.MethodGet), resp, CodeRepoRefStale, codes.KindMoved,
			"the project you confirmed now lives at another path; re-point the reference that was stored")
		return t, movedError(fe, forgeID, new(gitlabNormalizeRepo(c.core, &t.project)))
	}
	t.mr.IID = pr.Number
	t.answer, err = c.readJSON(ctx, op, gitlabMRRow, gitlabMRParts(&t, ""), &t.mr)
	return t, err
}

// gitlabStatusRefusals is the merge-now's status gate: the detailed merge
// statuses that refuse the merge before any write, with their words
// (lib/api/entities/merge_request_basic.rb:146, doc/api/merge_requests.md
// "Merge status"). Every status but mergeable and the checks' is refused.
var gitlabStatusRefusals = map[string]string{
	"draft_status":      "this merge request is a draft",
	"not_approved":      "this merge request needs its approvals",
	"conflict":          "this merge request conflicts with its target branch",
	"checking":          "GitLab is still checking whether this can merge; try again",
	"unchecked":         "GitLab has not checked whether this can merge yet; try again",
	"preparing":         "GitLab is still preparing this merge request's diff; try again",
	"approvals_syncing": "GitLab is still syncing this merge request's approvals; try again",
}

func (c *gitlabClient) mergePR(ctx context.Context, repo RepoRef, pr PRRef, req *MergeRequest) (MergeOutcome, error) {
	const op = "MergePR"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckPull(repo, pr); err != nil {
		return MergeOutcome{}, err
	}
	if req.Strategy != "" {
		return MergeOutcome{}, localError(CodeStrategyNotAllowed, "GitLab's merge takes no strategy: the project's merge method decides, and Intent asks for a squash")
	}
	if err := refuseMergeInputs(req, mergeInputs{deleteBranch: true}, SupportYes); err != nil {
		return MergeOutcome{}, err
	}
	ed, err := c.edition(ctx, op)
	if err != nil {
		return MergeOutcome{}, err
	}
	t, err := c.mergeTarget(ctx, op, repo, pr, req.RepoForgeID)
	if err != nil {
		return MergeOutcome{}, err
	}
	if out, done := c.mergeVerdict(ctx, op, &t, req, ed); done {
		return out, nil
	}
	return c.sendMerge(ctx, op, &t, req, ed)
}

// mergeVerdict is the outcome the reads alone give, before any write, done
// false where the merge goes on.
func (c *gitlabClient) mergeVerdict(ctx context.Context, op string, t *gitlabTarget, req *MergeRequest, ed gitlabEdition) (MergeOutcome, bool) {
	refuse := func(code string, kind codes.Kind, words string) (MergeOutcome, bool) {
		fe := c.core.Fail(ctx, op, transport.REST(http.MethodGet), t.answer, code, kind, words)
		fe.Retryable = strings.HasSuffix(words, "try again")
		return MergeOutcome{State: MergeRefused, Refusal: errorOf(fe, nil)}, true
	}
	mr := &t.mr
	switch {
	case mr.State == memberMerged:
		return MergeOutcome{State: MergeMerged}, true
	case mr.State != gitlabStateOpened:
		return refuse(CodeNotMergeable, codes.KindNotMergeable, "this merge request is "+t.answer.Quote(mr.State).String())
	case t.project.MergeTrains != nil && *t.project.MergeTrains:
		return refuse(CodeQueueRequired, codes.KindNotMergeable, "a merge train decides this merge request's merge; merge it with "+gitlabMergeFunc)
	case !transport.EqualASCIIFold(mr.SHA, req.HeadSHA):
		return refuse(CodeStaleHead, codes.KindConflict, githubStaleMerge)
	case mr.TargetBranch != req.BaseRef:
		return refuse(CodeMergeTargetChanged, codes.KindConflict, "this merge request now merges into "+t.answer.Quote(mr.TargetBranch).String()+", not the branch you confirmed; check it again")
	}
	if words := gitlabSquashRefusal(&t.project, mr, req.Intent); words != "" {
		return refuse(CodeStrategyNotAllowed, codes.KindNotMergeable, words)
	}
	if req.AutoMerge || !ed.atLeast(gitlabRoutedFloor) {
		return MergeOutcome{}, false
	}
	switch status := mr.DetailedMergeStatus; {
	case status == gitlabStatusMerge:
		return MergeOutcome{}, false
	case status == "ci_still_running" || status == "ci_must_pass":
		if mr.AutoMerge {
			return refuse(CodeAlreadyArmed, codes.KindNotMergeable, "this merge request is already set to merge when its checks pass")
		}
		return refuse(CodeChecksPending, codes.KindNotMergeable, "this merge request's pipeline has not passed; merge it when its checks pass instead")
	case gitlabStatusRefusals[status] != "":
		return refuse(CodeNotMergeable, codes.KindNotMergeable, gitlabStatusRefusals[status])
	default:
		return refuse(CodeNotMergeable, codes.KindNotMergeable, "GitLab answers this merge request "+t.answer.Quote(status).String()+", so it cannot merge now")
	}
}

// gitlabSquashRefusal is why the squash GitLab will apply is not the
// intent, empty where it is: the merge never edits the merge request's
// squash flag, which GitLab's merge would do with squash sent
// (lib/api/merge_requests.rb:187).
func gitlabSquashRefusal(p *gitlabwire.RestProject, mr *gitlabwire.RestMergeTarget, intent MergeIntent) string {
	switch {
	case p.SquashOption == "always" && !mr.Squash:
		return "this project requires squashing commits when merge requests are accepted; turn squash on for the merge request"
	case intent == IntentNoSquash && mr.SquashOnMerge:
		return "this merge request is set to squash on GitLab; turn that off on the merge request to keep its commits"
	case intent == IntentSquash && !mr.SquashOnMerge:
		return "this merge request is not set to squash on GitLab; turn squash on for the merge request, or merge with its default"
	}
	return ""
}

// sendMerge sends the merge, its parameters chosen by the version the
// write's own read answered, and maps the answer.
func (c *gitlabClient) sendMerge(ctx context.Context, op string, t *gitlabTarget, req *MergeRequest, ed gitlabEdition) (MergeOutcome, error) {
	body := gitlabMergeBody(req, ed)
	path, err := transport.BuildPath(gitlabMRParts(t, "/merge")...)
	if err != nil {
		return MergeOutcome{}, err
	}
	sent := &transport.Request{Op: op, Method: http.MethodPut, Built: path, Body: body, Answers: []int{http.StatusMethodNotAllowed, http.StatusConflict, http.StatusUnprocessableEntity}}
	resp, err := c.send(ctx, gitlabMergeRow, sent)
	if err != nil {
		return writeFailure(err)
	}
	var answer gitlabwire.RestMergeTarget
	var message struct {
		Message string `json:"message"`
	}
	ok := resp.Status != http.StatusOK || transport.Decode(&sent.Row, resp.Body, &answer) == nil
	if resp.Status != http.StatusOK {
		ok = transport.Decode(&sent.Row, resp.Body, &message) == nil
	}
	ex := transport.REST(http.MethodPut)
	refused := func(code string, kind codes.Kind) (MergeOutcome, error) {
		fe := c.core.Fail(ctx, op, ex, resp, code, kind, "GitLab refused the merge: "+resp.Quote(message.Message).String())
		return MergeOutcome{State: MergeRefused, Refusal: errorOf(fe, nil)}, nil
	}
	switch {
	case !ok:
		return MergeOutcome{Refusal: c.unread(ctx, op, resp, "the merge's answer could not be read")}, nil
	case resp.Status == http.StatusMethodNotAllowed, resp.Status == http.StatusUnprocessableEntity:
		return refused(CodeNotMergeable, codes.KindNotMergeable)
	case resp.Status == http.StatusConflict:
		return refused(CodeStaleHead, codes.KindConflict)
	case answer.State == memberMerged:
		return MergeOutcome{State: MergeMerged, Attributed: true}, nil
	case answer.State == gitlabStateOpened && answer.AutoMerge:
		return c.armed(ctx, op, t, ed), nil
	}
	return MergeOutcome{Refusal: c.unread(ctx, op, resp, "the merge answered the merge request open and not set to merge")}, nil
}

// gitlabMergeBody is the merge route's body: the pinned head, and the one
// auto-merge parameter the version takes, never both and never squash.
func gitlabMergeBody(req *MergeRequest, ed gitlabEdition) map[string]any {
	body := map[string]any{keySHA: req.HeadSHA}
	if req.DeleteBranch {
		body["should_remove_source_branch"] = true
	}
	if text := gitlabCommitText(req); text != "" {
		body["merge_commit_message"], body["squash_commit_message"] = text, text
	}
	switch {
	case req.AutoMerge && !ed.atLeast(gitlabAutoMergeFloor):
		body["merge_when_pipeline_succeeds"] = true
	case req.AutoMerge || ed.atLeast(gitlabRoutedFloor):
		body["auto_merge"] = true
	}
	return body
}

// gitlabCommitText is the one commit message GitLab's merge takes, whose
// first line is the commit's title: CommitTitle, a blank line, then
// CommitMessage, as git lays a message out (git-commit(1) "DISCUSSION").
// The route takes no title of its own (lib/api/merge_requests.rb:920-929 at
// v19.6.3-ee).
func gitlabCommitText(req *MergeRequest) string {
	switch {
	case req.CommitTitle == "":
		return req.CommitMessage
	case req.CommitMessage == "":
		return req.CommitTitle
	}
	return req.CommitTitle + "\n\n" + req.CommitMessage
}

// armed is an accepted write GitLab answered set to merge: where the
// project can run a train, one car read tells a car the write put on it,
// which is a historical observation, never this request's own.
func (c *gitlabClient) armed(ctx context.Context, op string, t *gitlabTarget, ed gitlabEdition) MergeOutcome {
	if t.project.MergeTrains == nil || ed.enterprise == nil || !*ed.enterprise {
		return MergeOutcome{State: MergeArmed, Attributed: true}
	}
	path, err := transport.BuildPath(append(gitlabProjectParts(t), transport.Literal("/merge_trains/merge_requests/"+strconv.Itoa(t.mr.IID)))...)
	if err != nil {
		return MergeOutcome{State: MergeArmed, Attributed: true, Followup: errorOf(transport.Local(CodeValidation, "the car read's path could not be built"), nil)}
	}
	var car gitlabwire.RestCar
	resp, err := c.send(ctx, gitlabCarRow, &transport.Request{Op: op, Method: http.MethodGet, Built: path, Into: &car, Answers: []int{http.StatusNotFound}})
	switch {
	case err != nil:
		followup, _ := errors.AsType[*Error](errOf(err))
		return MergeOutcome{State: MergeArmed, Attributed: true, Followup: followup}
	case resp.Status == http.StatusNotFound:
		return MergeOutcome{State: MergeArmed, Attributed: true}
	}
	return MergeOutcome{State: MergeRouted}
}

// gitlabProjectParts is the confirmed project's route, by its id.
func gitlabProjectParts(t *gitlabTarget) []transport.Part {
	return []transport.Part{transport.Literal("/projects/"), transport.Segment(strconv.FormatInt(t.project.ID, 10))}
}

// gitlabMRParts is the route of verb below the confirmed project's merge request.
func gitlabMRParts(t *gitlabTarget, verb string) []transport.Part {
	return append(gitlabProjectParts(t), transport.Literal("/merge_requests/"+strconv.Itoa(t.mr.IID)+verb))
}

// unread is a write's answer that arrived and could not be read, which may
// have taken effect.
func (c *gitlabClient) unread(ctx context.Context, op string, resp *transport.Response, why string) *Error {
	fe := c.core.Fail(ctx, op, transport.REST(http.MethodPut), resp, CodeOutcomeUnknown, codes.KindTransient, why)
	fe.Retryable = false
	return errorOf(fe, nil)
}

func (c *gitlabClient) mergeResult(ctx context.Context, _ RepoRef, _ PRRef, _ MergeTicket) (MergeOutcome, error) {
	return MergeOutcome{}, mergeNotServed(ctx, c.core, "MergeResult")
}

// mergeNotServed is the refusal of a ticket read on a product that runs no
// merge in the background.
func mergeNotServed(ctx context.Context, conn *transport.Conn, op string) *transport.Failure {
	return conn.Refuse(ctx, op, "background_merge", transport.SupportNo, transport.Evidence{
		Source: string(EvidenceDefault), Detail: transport.Own("only github.com runs a merge in the background and mints a ticket for it"),
	})
}

func (c *gitlabClient) mergeStatus(ctx context.Context, repo RepoRef, pr PRRef, forgeID int64) (MergeStatus, error) {
	const op = "MergeStatus"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckPull(repo, pr); err != nil {
		return MergeStatus{}, err
	}
	route := []transport.Part{
		transport.Literal("/projects/"), transport.Segment(strconv.FormatInt(forgeID, 10)),
		transport.Literal("/merge_requests/" + strconv.Itoa(pr.Number)),
	}
	var mr gitlabwire.RestMergeTarget
	if _, err := c.readJSON(ctx, op, gitlabMRRow, route, &mr); err != nil {
		return MergeStatus{}, err
	}
	out := MergeStatus{
		State: memberOf(c.core, "merge request state (rest)", transport.FoldASCII(mr.State), gitlabPRStates), WebURL: mr.WebURL,
		AutoMergeArmed: gitlabSupportOf(mr.AutoMerge),
	}
	if out.State == PRStateMerged {
		out.MergeCommit = valueOf(mr.MergeCommitSHA)
		if out.MergeCommit == "" {
			out.MergeCommit = valueOf(mr.SquashCommitSHA)
		}
		if mr.MergeUser != nil {
			out.MergedBy = mr.MergeUser.Username
		}
	}
	if mr.AutoMerge && mr.MergeUser != nil {
		out.AutoMerge = &AutoMergeRequest{EnabledBy: mr.MergeUser.Username}
	}
	if path, _, _ := strings.Cut(refFull(&mr), "!"); path != "" && !transport.EqualASCIIFold(path, repo.Selector) {
		out.Moved = &Move{ForgeID: forgeID, To: c.projectByID(ctx, op, forgeID)}
	}
	return out, nil
}

// refFull is the merge request's full reference, empty for none.
func refFull(mr *gitlabwire.RestMergeTarget) string {
	if mr.References == nil {
		return ""
	}
	return mr.References.Full
}

// projectByID is the project of id, nil where it cannot be read.
func (c *gitlabClient) projectByID(ctx context.Context, op string, id int64) *Repository {
	var p gitlabwire.RestProject
	if _, err := c.readJSON(ctx, op, gitlabProjectRow, []transport.Part{transport.Literal("/projects/"), transport.Segment(strconv.FormatInt(id, 10))}, &p); err != nil {
		return nil
	}
	return new(gitlabNormalizeRepo(c.core, &p))
}

// cancelVerdict is whether the reads leave a cancel to send, and the
// refusal where they refuse one before any write.
func (c *gitlabClient) cancelVerdict(ctx context.Context, op string, t *gitlabTarget, req *CancelRequest) (bool, error) {
	ex := transport.REST(http.MethodGet)
	switch mr := &t.mr; {
	case t.project.MergeTrains != nil:
		return false, localError(CodeRequestInvalid, gitlabTrainCancel)
	case mr.State != gitlabStateOpened || !mr.AutoMerge:
		return false, nil
	case !transport.EqualASCIIFold(mr.SHA, req.HeadSHA):
		return false, c.core.Fail(ctx, op, ex, t.answer, CodeStaleHead, codes.KindConflict, githubStaleCancel)
	case mr.TargetBranch != req.BaseRef:
		return false, c.core.Fail(ctx, op, ex, t.answer, CodeMergeTargetChanged, codes.KindConflict,
			"this merge request now merges into "+t.answer.Quote(mr.TargetBranch).String()+", not the branch you confirmed; check it again")
	}
	return true, nil
}

// cancelAutoMerge cancels an auto-merge only where no train can take the
// cancel: GitLab dispatches a cancel to the merge request's strategy when it
// runs it, and a train's destroys its car
// (app/services/auto_merge_service.rb:54-60, ee/app/services/auto_merge/merge_train_service.rb:36-47).
// So it is sent only on Community Edition, which carries no train code, and
// refused on gitlab.com and on a project that can run a train.
func (c *gitlabClient) cancelAutoMerge(ctx context.Context, repo RepoRef, pr PRRef, req *CancelRequest) error {
	const op = "CancelAutoMerge"
	ctx = call(ctx, c.core, op, op)
	if err := gitlabCheckPull(repo, pr); err != nil {
		return err
	}
	if c.dotcom {
		return localError(CodeRequestInvalid, gitlabTrainCancel)
	}
	ed, err := c.edition(ctx, op)
	if err != nil {
		return err
	}
	if ed.enterprise == nil || *ed.enterprise {
		return localError(CodeRequestInvalid, gitlabTrainCancel)
	}
	t, err := c.mergeTarget(ctx, op, repo, pr, req.RepoForgeID)
	if err != nil {
		return err
	}
	if send, refused := c.cancelVerdict(ctx, op, &t, req); !send {
		return refused
	}
	row, verb := gitlabCancelRow, "/cancel_auto_merge"
	if !ed.atLeast(gitlabCancelFloor) {
		row, verb = gitlabCancelOld, "/cancel_merge_when_pipeline_succeeds"
	}
	path, err := transport.BuildPath(gitlabMRParts(&t, verb)...)
	if err != nil {
		return err
	}
	// A 409 is cancel_auto_merge's answer to a merge request with no
	// auto-merge left to cancel (lib/api/merge_requests.rb:1027).
	if _, err := c.send(ctx, row, &transport.Request{Op: op, Method: http.MethodPost, Built: path, Answers: []int{http.StatusConflict}}); err != nil {
		if out, failed := writeFailure(err); failed == nil {
			return out.Refusal
		}
		return err
	}
	return nil
}
