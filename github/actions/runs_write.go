package actions

import (
	"context"
	"fmt"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
)

// runCall is the call naming run runID of repo.
func runCall(repo forgeapi.RepoRef, runID int64) (*seam.Call, error) {
	segments, err := seam.RepoSegments(repo)
	if err != nil {
		return nil, err
	}
	run, err := seam.ID(runID)
	if err != nil {
		return nil, err
	}
	return &seam.Call{Segments: append(segments, run)}, nil
}

// Rerun is how [RerunRun] starts a run again.
type Rerun struct {
	// DebugLogging asks for the runner's debug logs on the new attempt.
	// GHES lists the member from 3.6; an older release lists none.
	DebugLogging bool
}

// RerunRun starts every job of run runID of repo again as a new attempt of
// the run, its passed jobs included; [forgeapi.Client.RerunFailedRun] starts
// only the failed ones. GitHub answers no attempt; read the run to follow
// it.
//
// Per forge:
//
//	GitHub   POST /repos/{owner}/{repo}/actions/runs/{run_id}/rerun, enable_debug_logging sent where Rerun asks for it; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.RerunRun  GitHub core, estimate 1, 5 points
func RerunRun(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, runID int64, r Rerun) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := runCall(repo, runID)
	if err != nil {
		return err
	}
	if r.DebugLogging {
		call.Body = map[string]bool{"enable_debug_logging": true}
	}
	_, err = x.Write(ctx, opRerunRun, call, nil)
	return err
}

// ApproveRun lets run runID of repo, from a public fork's pull request by a
// first-time contributor, start: the run [forgeapi.WaitForkApproval] holds.
// github.com alone serves it; on GHES it is refused
// [forgeapi.CodeCapabilityUnsupported] before any request.
//
// Per forge:
//
//	GitHub   POST /repos/{owner}/{repo}/actions/runs/{run_id}/approve, on github.com alone: no GHES release lists the route; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.ApproveRun  GitHub core, estimate 1, 5 points
func ApproveRun(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, runID int64) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := runCall(repo, runID)
	if err != nil {
		return err
	}
	_, err = x.Write(ctx, opApproveRun, call, nil)
	return err
}

// ReviewerKind is what a deployment's reviewer is.
type ReviewerKind int

// The ReviewerKind members, GitHub's deployment-reviewer-type
// (https://docs.github.com/en/rest/actions/workflow-runs#get-pending-deployments-for-a-workflow-run).
const (
	// ReviewerUnknown is the zero value: GitHub sent no kind, or one outside
	// this table, which is counted and logged.
	ReviewerUnknown ReviewerKind = iota
	// ReviewerUser is a person.
	ReviewerUser
	// ReviewerTeam is an organization's team.
	ReviewerTeam
)

// String returns the member's spelling: "unknown", "user" or "team".
func (k ReviewerKind) String() string {
	names := []string{nameUnknown, "user", "team"}
	if k < 0 || int(k) >= len(names) {
		return nameUnknown
	}
	return names[k]
}

var _ fmt.Stringer = ReviewerKind(0)

// Reviewer is one person or team that may review a deployment.
type Reviewer struct {
	// Login is the person's login, or the team's slug.
	Login string
	// Name is the team's name, empty for a person.
	Name string
	// ID is the account's or the team's id.
	ID   int64
	Kind ReviewerKind
}

// PendingDeployment is one environment a run's deployment waits on.
type PendingDeployment struct {
	// WaitTimerStartedAt is when the environment's wait timer began, zero
	// where it has not.
	WaitTimerStartedAt time.Time
	// EnvironmentName is the environment's name.
	EnvironmentName string
	// EnvironmentURL is the environment's page.
	EnvironmentURL string
	// Reviewers are who may review the deployment; one review settles it.
	Reviewers []Reviewer
	// EnvironmentID is the id [ReviewDeployments] names the environment by.
	EnvironmentID int64
	// WaitTimer is the environment's delay before a job may start.
	WaitTimer time.Duration
	// CanApprove reports whether the connection's account may review it.
	CanApprove bool
}

type wirePending struct {
	WaitTimerStartedAt *time.Time `json:"wait_timer_started_at"`
	Environment        struct {
		Name   string `json:"name"`
		WebURL string `json:"html_url"`
		ID     int64  `json:"id"`
	} `json:"environment"`
	Reviewers []struct {
		Type     string `json:"type"`
		Reviewer struct {
			Login string `json:"login"`
			Slug  string `json:"slug"`
			Name  string `json:"name"`
			ID    int64  `json:"id"`
		} `json:"reviewer"`
	} `json:"reviewers"`
	// WaitTimer is in minutes
	// (https://docs.github.com/en/rest/deployments/environments#create-or-update-an-environment).
	WaitTimer  int64 `json:"wait_timer"`
	CanApprove bool  `json:"current_user_can_approve"`
}

func pendingDeployment(x *seam.Conn, w *wirePending) PendingDeployment {
	p := PendingDeployment{
		WaitTimerStartedAt: at(w.WaitTimerStartedAt),
		EnvironmentName:    w.Environment.Name, EnvironmentURL: w.Environment.WebURL, EnvironmentID: w.Environment.ID,
		WaitTimer: time.Duration(w.WaitTimer) * time.Minute, CanApprove: w.CanApprove,
		Reviewers: make([]Reviewer, 0, len(w.Reviewers)),
	}
	for _, r := range w.Reviewers {
		v := Reviewer{ID: r.Reviewer.ID}
		switch member(r.Type) {
		case "user":
			v.Kind, v.Login = ReviewerUser, r.Reviewer.Login
		case "team":
			v.Kind, v.Login, v.Name = ReviewerTeam, r.Reviewer.Slug, r.Reviewer.Name
		default:
			if member(r.Type) != "" {
				x.Unmapped(seam.Say("deployment reviewer type (rest)"), r.Type)
			}
		}
		p.Reviewers = append(p.Reviewers, v)
	}
	return p
}

// PendingDeployments is every environment run runID of repo waits on for
// a review: the run [forgeapi.WaitApproval] holds.
//
// Per forge:
//
//	GitHub   GET /repos/{owner}/{repo}/actions/runs/{run_id}/pending_deployments; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.PendingDeployments  GitHub core, estimate 1, 1 point
func PendingDeployments(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, runID int64) (_ []PendingDeployment, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	call, err := runCall(repo, runID)
	if err != nil {
		return nil, err
	}
	var w []wirePending
	if _, err := x.Read(ctx, opPendingDeployments, call, &w); err != nil {
		return nil, err
	}
	out := make([]PendingDeployment, 0, len(w))
	for i := range w {
		out = append(out, pendingDeployment(x, &w[i]))
	}
	return out, nil
}

// Verdict is a deployment review's decision.
type Verdict int

// The Verdict members. VerdictUnknown, the zero value, is refused
// [forgeapi.CodeRequestInvalid] before any request.
const (
	VerdictUnknown Verdict = iota
	// VerdictApproved lets the deployment go on.
	VerdictApproved
	// VerdictRejected fails the jobs waiting on the environments.
	VerdictRejected
)

// DeploymentReview is the review [ReviewDeployments] sends; a nil one is
// refused [forgeapi.CodeRequestInvalid] before any request.
type DeploymentReview struct {
	// Comment accompanies the review; GitHub requires the member and takes
	// it empty.
	Comment string
	// EnvironmentIDs are the environments reviewed, each a
	// [PendingDeployment.EnvironmentID]; none is refused
	// [forgeapi.CodeRequestInvalid] before any request.
	EnvironmentIDs []int64
	Verdict        Verdict
}

// ReviewDeployments approves or rejects the deployments run runID of repo
// waits on in the environments review names, as a required reviewer of
// each.
//
// Per forge:
//
//	GitHub   POST /repos/{owner}/{repo}/actions/runs/{run_id}/pending_deployments with the environment ids, the state and the comment; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Client.PoolOf] takes:
//
//	actions.ReviewDeployments  GitHub core, estimate 1, 5 points
func ReviewDeployments(ctx context.Context, c *forgeapi.Client, repo forgeapi.RepoRef, runID int64, review *DeploymentReview) (err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	var state string
	switch {
	case review == nil:
		return seam.Invalid(seam.Say("the call names no review"))
	case review.Verdict == VerdictApproved:
		state = "approved"
	case review.Verdict == VerdictRejected:
		state = "rejected"
	default:
		return seam.Invalid(seam.Say("name the verdict: VerdictApproved or VerdictRejected"))
	}
	envs, err := ids(review.EnvironmentIDs)
	if err != nil {
		return err
	}
	if len(envs) == 0 {
		return seam.Invalid(seam.Say("the review names no environment"))
	}
	call, err := runCall(repo, runID)
	if err != nil {
		return err
	}
	call.Body = map[string]any{"environment_ids": envs, "state": state, "comment": review.Comment}
	_, err = x.Write(ctx, opReviewDeployments, call, nil)
	return err
}
