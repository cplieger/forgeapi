package merge

import (
	"context"
	"net/http"
	"strconv"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// The rows Status chooses between.
const (
	rowState           = "QueueState"
	rowStateEnterprise = "QueueStateEnterprise"
	rowResult          = "GET /repos/{owner}/{repo}/pulls/{number}/merge-async/{uuid}"
)

// Status reads where pull request pr's queue or stack merge stands, compared
// with repoForgeID: another id is [forgeapi.KindMoved]. With ticket t it reads
// the background merge as [forgeapi.Client.MergeResult] does, a pending
// answer's re-minted ticket replacing the stored one and an enqueued one read
// through to its entry; a ticket not minted for pr is [forgeapi.CodeCursorInvalid]
// before any request. An empty t observes the pull request and ends no
// accepted action the caller holds.
//
// Per forge:
//
//	GitHub   with a ticket, on github.com GET /repos/{owner}/{repo}/pulls/{number}/merge-async/{uuid}, whose pending answers accepted with the ticket re-minted, merged merged, failed refused merge_refused with GitHub's message, and enqueued the pull request's entry read by the QueueState document, a pull request with none since answered as its state is; a 404 reads the QueueState document and answers merged where it merged, ticket_not_visible as Followup on accepted with the same ticket up to 24 hours after the ticket's last pending answer, ticket_expired past them; a ticket minted for another connection, repository id or pull request, and any ticket on GHES, refused cursor_invalid before any request; without one, the QueueState document (QueueStateEnterprise on GHES): merged, enqueued with its entry, armed, or not queued, with the state it read; every QueueState document's databaseId other than the recorded one refused moved, repo_ref_stale, and another nameWithOwner refused moved; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Attempt.Variant] names:
//
//	merge.Status  GitHub graphql, estimate 1, 1 point
func Status(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, pr int, repoForgeID int64, t forgeapi.MergeTicket) (outcome Outcome, err error) {
	x := seam.Of(c)
	defer func() { outcome.answered(x); err = x.Answer(err) }()
	if s, _ := x.Support(opStatus); s == forgeapi.SupportNo {
		return Outcome{}, x.Require(ctx, opStatus)
	}
	switch {
	case pr < 1:
		return Outcome{}, seam.Invalid(seam.Say("the pull request number is not positive"))
	case repoForgeID < 1:
		return Outcome{}, seam.Invalid(seam.Say("the status read names no confirmed repository id"))
	}
	if t == "" {
		var st state
		st, err = readState(ctx, x, repo, pr, repoForgeID)
		if err != nil {
			return Outcome{}, err
		}
		return st.outcome(), nil
	}
	uuid, bound, err := x.Ticket(pr, t)
	switch {
	case err != nil:
		return Outcome{}, err
	case bound != repoForgeID:
		return Outcome{}, seam.Decline(forgeapi.CodeCursorInvalid, seam.Say("the ticket was minted for another repository than the one confirmed"))
	}
	segments, err := seam.RepoSegments(repo)
	if err != nil {
		return Outcome{}, err
	}
	var entered *state
	o, err := x.MergeResult(ctx, opStatus, &seam.Call{
		Row: rowResult, Segments: append(segments, strconv.Itoa(pr), uuid), Answers: []int{http.StatusNotFound},
	}, pr, t, func(ctx context.Context) (forgeapi.PRState, error) {
		st, readErr := readState(ctx, x, repo, pr, repoForgeID)
		entered = &st
		return st.target.State, readErr
	})
	if err != nil {
		return Outcome{}, err
	}
	out := outcomeOf(&o, "")
	if out.State == OutcomeEnqueued && entered != nil {
		out.Entry = entered.target.Entry
		if out.Entry.State == EntryNone {
			out = entered.outcome()
			out.Attributed = false
		}
	}
	return out, nil
}

// state is a pull request's merge state as the state read answers it.
type state struct {
	target Target
	armed  bool
}

// readState is pr's merge state, compared with the confirmed repository
// id.
func readState(ctx context.Context, x *seam.Conn, repo forgeapi.RepoRef, pr int, repoForgeID int64) (state, error) {
	row := rowStateEnterprise
	if x.Hosted() {
		row = rowState
	}
	var out struct {
		Repository struct {
			PullRequest *struct {
				Entry *wireEntry `json:"mergeQueueEntry"`
				Stack *struct {
					BaseRefName string `json:"baseRefName"`
				} `json:"stack"`
				Arm *struct {
					EnabledAt string `json:"enabledAt"`
				} `json:"autoMergeRequest"`
				State       string `json:"state"`
				BaseRefName string `json:"baseRefName"`
			} `json:"pullRequest"`
		} `json:"repository"`
	}
	a, err := x.Document(ctx, opStatus, &seam.Doc{Row: row, Repo: repo, RepoForgeID: repoForgeID, Vars: map[string]any{varNumber: pr}}, &out)
	if err != nil {
		return state{}, err
	}
	p := out.Repository.PullRequest
	if p == nil {
		return state{}, a.Refuse(forgeapi.CodeRepoOrPRNotVisible, seam.Say("no pull request of this number is visible in this repository"))
	}
	branch := p.BaseRefName
	if p.Stack != nil {
		branch = p.Stack.BaseRefName
	}
	return state{
		target: Target{PR: pr, State: prState(x, p.State), BaseRef: p.BaseRefName, Entry: entry(x, p.Entry, branch)},
		armed:  p.Arm != nil,
	}, nil
}

// outcome is the state as an observation.
func (s *state) outcome() Outcome {
	out := Outcome{Observed: s.target.State, Entry: none()}
	switch {
	case s.target.State == forgeapi.PRStateMerged:
		out.State = OutcomeMerged
	case s.target.Entry.State != EntryNone:
		out.State, out.Entry = OutcomeEnqueued, s.target.Entry
	case s.armed && s.target.State == forgeapi.PRStateOpen:
		out.State = OutcomeArmed
	default:
		out.State = OutcomeNotQueued
	}
	return out
}
