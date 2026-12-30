package merge

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// rowAdd is the train add.
const rowAdd = "POST /projects/{id}/merge_trains/merge_requests/{merge_request_iid}"

// autoMergeFloor is the first release whose train add takes auto_merge;
// below it the add takes when_pipeline_succeeds (doc/api/merge_trains.md
// at v17.11.0-ee, gitlab-org/gitlab#521290).
const autoMergeFloor = "17.11"

// staleHead opens the 409 GitLab answers a sha other than the merge
// request's head with (lib/api/helpers.rb:643-647 at v19.6.3-ee).
const staleHead = "SHA does not match HEAD of source branch"

// OutcomeState is what a train add did, or what [Status] observed.
type OutcomeState int

// The OutcomeState members.
const (
	// OutcomeUnknown is the zero value: the add may have taken effect and
	// no answer says whether, carried with [forgeapi.CodeOutcomeUnknown] in
	// [Outcome.Refusal]. The caller reconciles with [Status], never by
	// sending the add again.
	OutcomeUnknown OutcomeState = iota
	// OutcomeMerged means the merge request is merged.
	OutcomeMerged
	// OutcomeEnqueued means it is on its train, at [Outcome.Entry].
	OutcomeEnqueued
	// OutcomeArmed means it joins the train once its checks pass.
	OutcomeArmed
	// OutcomeNotQueued means a read found it on no train and not set to
	// join one, or closed unmerged.
	OutcomeNotQueued
	// OutcomeRefused means nothing was written or merged, for the reason in
	// [Outcome.Refusal].
	OutcomeRefused
)

// String returns the member's spelling: "unknown", "merged", "enqueued", "armed", "not_queued" or
// "refused".
func (s OutcomeState) String() string {
	return seam.NameOf([]string{"unknown", "merged", "enqueued", "armed", "not_queued", "refused"}, s)
}

var _ fmt.Stringer = OutcomeState(0)

// Outcome is what [Merge] and [Status] answer. Attributed, Followup and
// Observed follow [forgeapi.MergeOutcome]'s rules.
type Outcome struct {
	// Refusal is set on OutcomeRefused, and on OutcomeUnknown with
	// [forgeapi.CodeOutcomeUnknown].
	Refusal *forgeapi.Error
	// Followup is set where the add was accepted and its answer could not
	// be read in full.
	Followup *forgeapi.Error
	// Entry is the car on OutcomeEnqueued, EntryUnknown with no position
	// where the answer holds none; [EntryNone] on every other state.
	Entry Entry
	State OutcomeState
	// Observed is the merge request's state a read found, where the outcome
	// rests on one.
	Observed forgeapi.PRState
	// Attributed is true only where GitLab's answer to this call's own add
	// says it ran.
	Attributed bool
}

// Request is the train add the person confirmed. Its RepoForgeID and BaseRef
// come from the base's [forgeapi.Repository] and [forgeapi.PullRequest]
// rows, HeadSHA from that PullRequest, since a car row names no head; each
// is required and compared with what the call's own reads find before any
// write.
type Request struct {
	HeadSHA     string
	BaseRef     string
	RepoForgeID int64
	// Intent is the squash the person expects: IntentDefault takes the
	// merge request's own, IntentSquash only where it squashes,
	// IntentNoSquash only where it does not. The add never sends squash,
	// which GitLab would save on the merge request.
	Intent forgeapi.MergeIntent
	// AutoMerge adds the merge request once its checks pass rather than
	// now.
	AutoMerge bool
}

// answered stamps o's refusals as x answers an error.
func (o *Outcome) answered(x *seam.Conn) {
	o.Refusal, o.Followup = x.Refusal(o.Refusal), x.Refusal(o.Followup)
}

// Merge adds merge request mr to its project's train as req confirms,
// after the project and merge request reads by req.RepoForgeID; a project
// running no train is refused [forgeapi.CodeCapabilityUnsupported]
// ([forgeapi.Client.MergePR] merges it). The reads must match req's head,
// base and squash, else a refusal before any write. The add takes one
// attempt and follows no redirect.
//
// Per forge:
//
//	GitHub   no route: this product carries no such verb, so the call is refused
//	GitLab   on self-managed GitLab with AutoMerge, GET /metadata first, sent fresh whatever version is held, its version choosing the parameter, a refused or failed read answered before any write; every read by the project's id, so a project now at the address is never read; GET /projects/{id} for merge_trains_enabled, its id compared with the stored one, another refused moved, repo_ref_stale; a path other than the reference's refused moved with its new home, merge_trains_enabled not true capability_unsupported naming MergePR; then GET /projects/{id}/merge_requests/{iid}: merged answers merged, another state than opened not_mergeable, a sha other than HeadSHA stale_head, another target_branch merge_target_changed, a squash its flags would not apply strategy_not_allowed, all before any write; POST /projects/{id}/merge_trains/merge_requests/{merge_request_iid} with sha, never squash, and with AutoMerge auto_merge=true from 17.11, when_pipeline_succeeds=true below it; 201 enqueued with the car the answer's list holds for the merge request, 202 armed, 409 naming the head stale_head, other 400, 405, 409 and 422 not_mergeable with GitLab's message (ee/lib/api/merge_trains.rb:119-184, lib/api/helpers.rb:643-647 at v19.6.3-ee), 1 to 4 requests
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	merge.Merge  GitLab throttle_authenticated_api, estimate 1
func Merge(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, mr int, req Request) (outcome Outcome, err error) {
	x := seam.Of(c)
	defer func() { outcome.answered(x); err = x.Answer(err) }()
	if s, _ := x.Support(opMerge); s == forgeapi.SupportNo {
		return Outcome{}, x.Require(ctx, opMerge)
	}
	id, err := checkMerge(repo, mr, &req)
	if err != nil {
		return Outcome{}, err
	}
	param := ""
	if req.AutoMerge {
		current, freshErr := x.FreshAtLeast(ctx, opMerge, autoMergeFloor)
		if freshErr != nil {
			return Outcome{}, freshErr
		}
		param = "when_pipeline_succeeds"
		if current {
			param = "auto_merge"
		}
	}
	t := &train{x: x, read: func(ctx context.Context, call *seam.Call, into any) (seam.Answer, error) {
		return x.Read(ctx, opMerge, call, into)
	}, repo: repo, id: id, forgeID: req.RepoForgeID}
	p, a, err := t.project(ctx)
	switch {
	case err != nil:
		return Outcome{}, err
	case seam.FoldASCII(p.Path) != seam.FoldASCII(repo.Selector):
		return Outcome{}, x.Moved(a, seam.Say("the project you confirmed now lives at another path; re-point the reference that was stored"), p.Path, p.ID)
	case p.Trains == nil || !*p.Trains:
		return refused(a.Refuse(forgeapi.CodeCapabilityUnsupported, seam.Say("this merge request merges directly: use MergePR"))), nil
	}
	m, gone, err := t.mr(ctx, mr)
	switch {
	case err != nil:
		return Outcome{}, err
	case gone != nil:
		return Outcome{}, gone
	}
	if out, done := verdict(t, &p, &m, &req); done {
		return out, nil
	}
	return t.add(ctx, m.IID, &req, param)
}

// checkMerge is the project id segment, or the refusal of a request the
// add cannot send, before any request.
func checkMerge(repo forgeapi.RepoRef, mr int, req *Request) (string, error) {
	if _, err := seam.GitLabProject(repo); err != nil {
		return "", err
	}
	switch {
	case mr < 1:
		return "", seam.Invalid(seam.Say("the merge request number is not positive"))
	case req.HeadSHA == "":
		return "", seam.Invalid(seam.Say("the merge names no confirmed head"))
	case req.BaseRef == "":
		return "", seam.Invalid(seam.Say("the merge names no confirmed target branch"))
	case req.Intent != forgeapi.IntentDefault && req.Intent != forgeapi.IntentSquash && req.Intent != forgeapi.IntentNoSquash:
		return "", seam.Invalid(seam.Say("the merge names an intent outside MergeIntent's members"))
	}
	return projectID(req.RepoForgeID)
}

// verdict is the outcome the reads alone give, before any write, done
// false where the add goes on.
func verdict(t *train, p *wireProject, m *wireMR, req *Request) (Outcome, bool) {
	state := prState(t.x, m.State)
	if state == forgeapi.PRStateMerged {
		return Outcome{State: OutcomeMerged, Observed: state, Entry: none()}, true
	}
	refuse := func(code string, words seam.Words) (Outcome, bool) {
		e, _ := seam.Decline(code, words).(*forgeapi.Error)
		out := refused(e)
		out.Observed = state
		return out, true
	}
	switch {
	case state != forgeapi.PRStateOpen || m.State != "opened":
		return refuse(forgeapi.CodeNotMergeable, seam.Say("this merge request is not open"))
	case seam.FoldASCII(m.SHA) != seam.FoldASCII(req.HeadSHA):
		return refuse(forgeapi.CodeStaleHead, seam.Say("this merge request's head moved since you read it; check it again"))
	case m.TargetBranch != req.BaseRef:
		return refuse(forgeapi.CodeMergeTargetChanged, seam.Say("this merge request now merges into another branch than the one you confirmed; check it again"))
	}
	switch {
	case p.SquashOption == "always" && !m.Squash:
		return refuse(forgeapi.CodeStrategyNotAllowed, seam.Say("this project requires squashing commits when merge requests are accepted; turn squash on for the merge request"))
	case req.Intent == forgeapi.IntentNoSquash && m.SquashOnMerge:
		return refuse(forgeapi.CodeStrategyNotAllowed, seam.Say("this merge request is set to squash on GitLab; turn that off on the merge request to keep its commits"))
	case req.Intent == forgeapi.IntentSquash && !m.SquashOnMerge:
		return refuse(forgeapi.CodeStrategyNotAllowed, seam.Say("this merge request is not set to squash on GitLab; turn squash on for the merge request, or merge with its default"))
	}
	return Outcome{}, false
}

// add sends the train add of merge request iid with the head confirmed and
// param, the auto-merge parameter the version takes, where one is sent,
// and maps its answer.
func (t *train) add(ctx context.Context, iid int, req *Request, param string) (Outcome, error) {
	body := map[string]any{"sha": req.HeadSHA}
	if param != "" {
		body[param] = true
	}
	var raw json.RawMessage
	a, err := t.x.Write(ctx, opMerge, &seam.Call{
		Row: rowAdd, Segments: []string{t.id, strconv.Itoa(iid)}, Body: body,
		Answers:   []int{http.StatusBadRequest, http.StatusMethodNotAllowed, http.StatusConflict, http.StatusUnprocessableEntity},
		Unsettled: true,
	}, &raw)
	if err != nil {
		return written(err, req.BaseRef)
	}
	if a.Status >= http.StatusBadRequest {
		var message struct {
			Message string `json:"message"`
		}
		_ = jsonv2.Unmarshal(raw, &message)
		code := forgeapi.CodeNotMergeable
		if a.Status == http.StatusConflict && strings.HasPrefix(message.Message, staleHead) {
			code = forgeapi.CodeStaleHead
		}
		return refused(a.RefuseQuoting(code, seam.Say("GitLab refused to add the merge request to its train"), message.Message)), nil
	}
	if a.Status == http.StatusAccepted {
		return Outcome{State: OutcomeArmed, Entry: none(), Attributed: true}, nil
	}
	out := Outcome{State: OutcomeEnqueued, Attributed: true, Entry: unknownEntry(req.BaseRef)}
	var cars []wireCar
	if jsonv2.Unmarshal(raw, &cars) != nil {
		out.Followup = a.Refuse(forgeapi.CodeAnswerMismatch, seam.Say("the train's answer to the add is no list of cars"))
		return out, nil
	}
	for i := range cars {
		if cars[i].iid() == iid {
			out.Entry = t.entry(&cars[i], cars, nil)
		}
	}
	return out, nil
}

// written is an add's failure as an outcome: an answer of 201 or 202
// whose body could not be read the add it reports, on branch, with the
// failure as its Followup; the unknown outcome where it may have taken
// effect; else the call's error.
func written(err error, branch string) (Outcome, error) {
	e, ok := errors.AsType[*forgeapi.Error](err)
	switch {
	case ok && e.Status == http.StatusCreated:
		return Outcome{State: OutcomeEnqueued, Attributed: true, Entry: unknownEntry(branch), Followup: e}, nil
	case ok && e.Status == http.StatusAccepted:
		return Outcome{State: OutcomeArmed, Attributed: true, Entry: none(), Followup: e}, nil
	}
	if ok && e.Code == forgeapi.CodeOutcomeUnknown {
		return Outcome{Refusal: e, Entry: none()}, nil
	}
	return Outcome{}, err
}

// refused is the outcome of a refusal e.
func refused(e *forgeapi.Error) Outcome {
	return Outcome{State: OutcomeRefused, Refusal: e, Entry: none()}
}

// none is the Entry of a merge request on no train.
func none() Entry {
	return Entry{State: EntryNone, Position: PositionUnknown, Duration: DurationUnknown}
}

// unknownEntry is the Entry of a car on branch the answer did not show.
func unknownEntry(branch string) Entry {
	return Entry{State: EntryUnknown, Branch: branch, Position: PositionUnknown, Duration: DurationUnknown}
}
