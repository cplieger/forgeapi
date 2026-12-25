package merge

import (
	"context"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// Status reads where merge request mr of the project whose forge id is
// repoForgeID stands on its train: its car, an active one placed among its
// branch's active cars, or, where it has none, the merge request itself.
// It observes, so Attributed is false; a merge request the project does not
// hold is [forgeapi.CodeRepoOrPRNotVisible].
//
// Per forge:
//
//	GitHub   no route: this product carries no such verb, so the call is refused
//	GitLab   every read by the project's id, so a project now at the address is never read; GET /projects/{id}/merge_trains/merge_requests/{merge_request_iid}: an active or merging car enqueued with its entry, merged or skip_merged merged; an active car's place from GET /projects/{id}/merge_trains/{target_branch}?scope=active&sort=asc&per_page=100, the branch sent as one argument and checked as a ref first, an answered branch that is no ref upstream; a 404 then GET /projects/{id}/merge_requests/{iid}: merged, set to merge when its pipeline succeeds armed, else not queued; each car's merge_request.project_id compared with the project's id, another refused moved, repo_ref_stale, 1 to 22 requests
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Attempt.Variant] names:
//
//	merge.Status  GitLab throttle_authenticated_api, estimate 1
func Status(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, mr int, repoForgeID int64) (outcome Outcome, err error) {
	x := seam.Of(c)
	defer func() { outcome.answered(x); err = x.Answer(err) }()
	if s, _ := x.Support(opStatus); s == forgeapi.SupportNo {
		return Outcome{}, x.Require(ctx, opStatus)
	}
	if _, err = seam.GitLabProject(repo); err != nil {
		return Outcome{}, err
	}
	if mr < 1 {
		return Outcome{}, seam.Invalid(seam.Say("the merge request number is not positive"))
	}
	id, err := projectID(repoForgeID)
	if err != nil {
		return Outcome{}, err
	}
	t := &train{x: x, read: func(ctx context.Context, call *seam.Call, into any) (seam.Answer, error) {
		return x.Read(ctx, opStatus, call, into)
	}, repo: repo, id: id, forgeID: repoForgeID}
	car, a, ok, err := t.car(ctx, mr)
	if err != nil {
		return Outcome{}, err
	}
	if ok {
		return t.carOutcome(ctx, a, &car)
	}
	m, gone, err := t.mr(ctx, mr)
	switch {
	case err != nil:
		return Outcome{}, err
	case gone != nil:
		return Outcome{}, gone
	}
	out := Outcome{Observed: prState(x, m.State), Entry: none()}
	switch {
	case out.Observed == forgeapi.PRStateMerged:
		out.State = OutcomeMerged
	case out.Observed == forgeapi.PRStateOpen && m.AutoMerge:
		out.State = OutcomeArmed
	default:
		out.State = OutcomeNotQueued
	}
	return out, nil
}

// carOutcome is the outcome car, read in answer a, shows: merged where its
// merge request or the car merged, else enqueued at its place.
func (t *train) carOutcome(ctx context.Context, a seam.Answer, car *wireCar) (Outcome, error) {
	row, err := t.placed(ctx, a, car)
	switch {
	case err != nil:
		return Outcome{}, err
	case row.State == forgeapi.PRStateMerged || car.Status == carMerged || car.Status == carSkipMerged:
		return Outcome{State: OutcomeMerged, Observed: forgeapi.PRStateMerged, Entry: none()}, nil
	}
	return Outcome{State: OutcomeEnqueued, Observed: row.State, Entry: row.Entry}, nil
}
